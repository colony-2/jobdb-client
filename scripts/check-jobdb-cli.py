#!/usr/bin/env python3
"""Exercise the combined executable and its pinned CLI controls (POSIX)."""

import contextlib
import difflib
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import time


def invoke(binary, args, work, *, check=True):
    result = subprocess.run(
        [binary, *args], cwd=work, env={"PATH": str(binary.parent)},
        text=True, capture_output=True, timeout=10,
    )
    if check and result.returncode:
        raise RuntimeError(f"{binary.name} {args}: {result.stderr or result.stdout}")
    return result


def command_tree(binary, work):
    tree = {}
    pending = [()]
    while pending:
        path = pending.pop()
        help_text = invoke(binary, (*path, "--help"), work).stdout
        sections = {}
        section = None
        for line in help_text.splitlines():
            if re.fullmatch(r"[A-Z][a-zA-Z ]*:", line):
                section = line[:-1]
            elif section and line.strip():
                sections.setdefault(section, []).append(line.strip())
            else:
                section = None
        tree[" ".join(path)] = {
            "usage": sections["Usage"],
            "aliases": sections.get("Aliases", []),
        }
        for heading in ("Flags", "Global Flags"):
            flags = []
            for line in sections.get(heading, []):
                declaration, *description = re.split(r" {2,}|\t", line, maxsplit=1)
                if declaration.startswith("-"):
                    default = re.search(r"\(default .+\)$", "".join(description))
                    flags.append([declaration, default.group() if default else ""])
            tree[" ".join(path)][heading] = sorted(flags)
        children = [line.split()[0] for line in sections.get("Available Commands", [])]
        if len(children) != len(set(children)):
            raise RuntimeError(f"duplicate commands at {path}: {children}")
        pending.extend((*path, child) for child in children)
    return tree


@contextlib.contextmanager
def serve(binary, args, work, log_name):
    log_path = work / log_name
    with log_path.open("w") as log_file:
        process = subprocess.Popen(
            [binary, *args, "--listen", "127.0.0.1:0"], cwd=work,
            env={"PATH": str(binary.parent)}, stdout=log_file, stderr=log_file,
        )
        try:
            deadline = time.monotonic() + 15
            while time.monotonic() < deadline and process.poll() is None:
                bound = re.search(r"serving runtime API on (http://127\.0\.0\.1:\d+)", log_path.read_text())
                if bound and invoke(binary, ("healthcheck", bound[1]), work, check=False).returncode == 0:
                    break
                time.sleep(0.05)
            else:
                raise RuntimeError(f"server did not become ready:\n{log_path.read_text()}")
            yield bound[1]
        finally:
            process.terminate()
            try:
                process.wait(timeout=15)
            except subprocess.TimeoutExpired:
                process.kill()
                process.wait()
        if process.returncode:
            raise RuntimeError(f"server failed to stop gracefully:\n{log_path.read_text()}")


def record_json(results, label, result):
    payload = json.loads(result.stdout)
    results[label] = (result.returncode, payload)
    return payload


def project_round_trip(binary, endpoint, work, results):
    created = record_json(results, "project create", invoke(binary, (
        "project", "create", "cli-smoke", "--request-id", "cli-smoke", "--url", endpoint,
    ), work))
    for field in ("id", "revision", "createdAt"):
        if not isinstance(created.get(field), str) or not created[field]:
            raise RuntimeError(f"project create returned an invalid {field}: {created}")
    fetched = record_json(results, "project get", invoke(
        binary, ("project", "get", created["id"], "-u", endpoint), work,
    ))
    if fetched != created or fetched["name"] != "cli-smoke":
        raise RuntimeError(f"unexpected project: {fetched}")
    return fetched


def configuration_round_trip(binary, endpoint, work, project_id, results):
    value = {"region": "test", "enabled": False}
    (work / "config.json").write_text(json.dumps(value))
    flags = ("--project", project_id, "-u", endpoint)
    for action, args, want in (
        ("set", ("config", "set", "smoke", "--json", "--value-file", "config.json"), {"smoke": value}),
        ("remove", ("config", "remove", "smoke"), {}),
    ):
        result = invoke(binary, (*args, *flags), work)
        stdout = result.stdout.replace(f'for project "{project_id}"', 'for project "<id>"')
        stdout, matches = re.subn(r'\(ETag "cfg-[0-9A-Za-z]{27}"\)', '(ETag "cfg-<revision>")', stdout)
        if matches != 1:
            raise RuntimeError(f"unexpected configuration receipt after {action}: {result.stdout}")
        results[f"config {action}"] = (result.returncode, stdout)
        listed = record_json(results, f"config list after {action}", invoke(binary, ("config", "list", *flags), work))
        if json.dumps(listed, sort_keys=True) != json.dumps(want, sort_keys=True):
            raise RuntimeError(f"unexpected configuration after {action}: {listed}")


def normalize_projects(results, project):
    for label in ("project create", "project get", "project get after reopen"):
        if label in results:
            status, payload = results[label]
            results[label] = (status, {
                field: f"<{field}>" if field in ("id", "revision", "createdAt") and value == project[field] else value
                for field, value in payload.items()
            })


def sqlite_check(binary, work, remote_admin):
    results = {}
    participants = hashlib.sha256(b"disposable CLI check").hexdigest()
    options = ("--database", "state.db", "--participants-sha256", participants)
    initialized = invoke(binary, ("project", "installation", "initialize", *options), work)
    results["project installation initialize"] = (initialized.returncode, initialized.stdout)
    with serve(binary, ("sqlite", "--db", "state.db"), work, "sqlite.log") as endpoint:
        if remote_admin:
            project = project_round_trip(binary, endpoint, work, results)
    record_json(results, "project installation inspect", invoke(
        binary, ("project", "installation", "inspect", *options), work,
    ))
    with serve(binary, ("--db", "state.db"), work, "bare.log") as endpoint:
        if remote_admin:
            reopened = record_json(results, "project get after reopen", invoke(
                binary, ("project", "get", project["id"], "-u", endpoint), work,
            ))
            if reopened != project:
                raise RuntimeError(f"SQLite project did not persist: {reopened}")
            normalize_projects(results, project)
    return results


def check(candidate, server, old, work):
    old_tree = command_tree(old, work)
    new_tree = command_tree(candidate, work)
    if old_tree != new_tree:
        old_json = json.dumps(old_tree, sort_keys=True, indent=2).splitlines()
        new_json = json.dumps(new_tree, sort_keys=True, indent=2).splitlines()
        raise RuntimeError("CLI surface differs:\n" + "\n".join(
            difflib.unified_diff(old_json, new_json, "old", "candidate", lineterm="")
        ))
    if not {"project create", "project installation inspect", "jobs get"} <= new_tree.keys():
        raise RuntimeError("combined command tree is incomplete")
    print(f"PASS command surface ({len(new_tree)} paths)")

    transcripts = {}
    for name, binary in (("candidate", candidate), ("old", old), ("server", server)):
        case = work / name
        case.mkdir()
        toy_results = {}
        with serve(binary, ("toy",), case, "toy.log") as endpoint:
            if name != "server":
                project = project_round_trip(binary, endpoint, case, toy_results)
                configuration_round_trip(binary, endpoint, case, project["id"], toy_results)
                missing = invoke(binary, ("project", "get", "not-a-project", "-u", endpoint), case, check=False)
                if missing.returncode != 1 or missing.stdout:
                    raise RuntimeError(f"unexpected status or stdout for a missing project: {missing}")
                toy_results["project get missing"] = (missing.returncode, missing.stdout)
                normalize_projects(toy_results, project)
        sqlite_results = sqlite_check(binary, case, remote_admin=name != "server")
        transcripts[name] = json.dumps({"toy": toy_results, "sqlite": sqlite_results}, sort_keys=True, indent=2)
        print(f"PASS {name}: toy, explicit and bare SQLite, healthcheck, offline maintenance")

    if transcripts["old"] != transcripts["candidate"]:
        raise RuntimeError("CLI JSON or exit statuses differ:\n" + "\n".join(difflib.unified_diff(
            transcripts["old"].splitlines(), transcripts["candidate"].splitlines(),
            "old", "candidate", lineterm="",
        )))
    print("PASS normalized project, configuration, and offline JSON with matching exit statuses")
    server_tree = command_tree(server, work)
    if {"cell", "config", "jobs", "secrets", "dependency-waits", "project create"} & server_tree.keys():
        raise RuntimeError("Server-only executable exposes Client remote administration")
    print("PASS remote administration, SQLite reopen, and Server-only boundary")


if __name__ == "__main__":
    if len(sys.argv) != 4:
        sys.exit("usage: check-jobdb-cli.py JOBDB JOBDB_SERVER OLD_JOBDB")
    candidate_bin, server_bin, old_bin = (Path(path).resolve(strict=True) for path in sys.argv[1:])
    if os.path.lexists(candidate_bin.parent / "jobdb-server"):
        sys.exit("candidate bin directory must not contain jobdb-server")
    with tempfile.TemporaryDirectory(prefix="jobdb-cli-") as work_dir:
        check(candidate_bin, server_bin, old_bin, Path(work_dir))
