# JobDB Client

Install the combined `jobdb` command from a delivered Client revision:

```sh
go install github.com/colony-2/jobdb-client/cmd/jobdb@<revision>
```

Replace `<revision>` with the delivered commit or its Go pseudo-version. Go puts
`jobdb` in `GOBIN` (normally `$(go env GOPATH)/bin` if `GOBIN` is unset).
The install path has moved from the old JobDB module; the executable name and
supported command-line invocations are unchanged. No `jobdb-server` install is
needed to run it.

- `jobdb` and `jobdb sqlite` serve SQLite at `127.0.0.1:9047`, using `jobdb.db`
  in the current directory by default. `jobdb toy` serves an in-memory runtime.
  Use `--listen` and, for SQLite, `--db` to override those defaults.
- `jobdb healthcheck http://127.0.0.1:9047` checks readiness. Use `jobdb project
  installation` or the SQLite maintenance subcommands for offline maintenance.
- `jobdb project list --url http://127.0.0.1:9047` uses the HTTP API. The `project`
  group includes both local and remote commands; use the deployment's normal
  authentication (for example, `JOBDB_BEARER_TOKEN` for remote project commands).

The separate `github.com/colony-2/jobdb/cmd/jobdb-server` command is for serving,
health checks, and offline maintenance without remote administration. The Client
Go SDK and remote HTTP client do not compile server implementation packages.

## Verify the command

Build the candidate and install the Server and old combined controls separately:

```sh
scratch=$(mktemp -d)
export GOWORK=off
go build -mod=readonly -o "$scratch/jobdb" ./cmd/jobdb
GOBIN="$scratch/server" go install github.com/colony-2/jobdb/cmd/jobdb-server@v0.0.99-0.20261231234154-8d21e82c1b56
GOBIN="$scratch/old" go install github.com/colony-2/jobdb/cmd/jobdb@fe80300f20e5c90d627388bc04d6d203c338d1ef
python3 scripts/check-jobdb-cli.py "$scratch/jobdb" "$scratch/server/jobdb-server" "$scratch/old/jobdb"
```

After source delivery, repeat with the Client binary installed by the versioned
`go install` command from outside this checkout with a fresh module cache and
bin directory.
