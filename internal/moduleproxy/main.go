package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"
	modzip "golang.org/x/mod/zip"
)

const clientModule = "github.com/colony-2/jobdb-client"

func main() {
	if len(os.Args) != 4 {
		fmt.Fprintln(os.Stderr, "usage: moduleproxy REPOSITORY FULL_SHA PROXY_DIRECTORY")
		os.Exit(2)
	}
	if err := writeModule(os.Args[1], os.Args[2], os.Args[3]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func writeModule(repo, revision, proxy string) error {
	git := func(args ...string) ([]byte, error) {
		return exec.Command("git", append([]string{"-C", repo}, args...)...).Output()
	}
	resolved, err := git("rev-parse", "--verify", revision+"^{commit}")
	if err != nil || strings.TrimSpace(string(resolved)) != revision || len(revision) != 40 {
		return fmt.Errorf("expected full commit SHA: %q", revision)
	}
	timestamp, err := git("show", "-s", "--format=%cI", revision)
	if err != nil {
		return err
	}
	commitTime, err := time.Parse(time.RFC3339, strings.TrimSpace(string(timestamp)))
	if err != nil {
		return err
	}
	version := module.PseudoVersion("v0", "", commitTime, revision[:12])
	manifest, err := git("show", revision+":go.mod")
	if err != nil {
		return err
	}
	parsed, err := modfile.Parse("go.mod", manifest, nil)
	if err != nil {
		return err
	}
	if parsed.Module == nil || parsed.Module.Mod.Path != clientModule || len(parsed.Replace) != 0 {
		return fmt.Errorf("unexpected module path or replace directive")
	}
	dir := filepath.Join(proxy, filepath.FromSlash(clientModule), "@v")
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	info, err := json.Marshal(struct {
		Version string
		Time    time.Time
	}{version, commitTime.UTC()})
	if err != nil {
		return err
	}
	entry := filepath.Join(dir, version)
	if err := os.WriteFile(entry+".info", append(info, '\n'), 0644); err != nil {
		return err
	}
	if err := os.WriteFile(entry+".mod", manifest, 0644); err != nil {
		return err
	}
	archive, err := os.Create(entry + ".zip")
	if err != nil {
		return err
	}
	zipErr := modzip.CreateFromVCS(archive, module.Version{Path: clientModule, Version: version}, repo, revision, "")
	closeErr := archive.Close()
	if zipErr != nil {
		return zipErr
	}
	if closeErr != nil {
		return closeErr
	}
	fmt.Println(version)
	return nil
}
