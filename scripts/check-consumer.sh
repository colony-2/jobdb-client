#!/usr/bin/env bash
set -euo pipefail
if [[ $# != 3 ]]; then echo 'usage: check-consumer.sh PROXY_DIRECTORY PSEUDO_VERSION RECEIPT_DIRECTORY' >&2; exit 2; fi
proxy=$(cd "$1" && pwd)
version=$2
receipt=$(cd "$3" && pwd)
fixture=$(cd "$(dirname "$0")/testdata/remote-consumer" && pwd)
module=github.com/colony-2/jobdb-client
scratch=$(mktemp -d)
trap 'rm -rf "$scratch"' EXIT
mkdir "$scratch/app"
cp "$fixture"/*.go "$scratch/app/"
cd "$scratch/app"
export GOWORK=off GOFLAGS= GOTOOLCHAIN=local GOMODCACHE="$scratch/mod" GOCACHE="$scratch/cache"
export GOPRIVATE= GONOPROXY=none GONOSUMDB="$module"
set -x
go mod init example.invalid/jobdb-remote-only
go mod edit -require="$module@$version"
# Fetch the pinned client through the private file proxy only. All subsequent
# dependency resolution uses the cached client and may fetch public dependencies.
GOPROXY="file://$proxy" go mod download -json "$module@$version" >"$receipt/consumer.download.json"
export GOPROXY=https://proxy.golang.org
[[ $(go env GOWORK) == off ]]
go mod tidy
cp go.mod "$receipt/consumer.go.mod"
cp go.sum "$receipt/consumer.go.sum"
! grep -Eq '^replace[[:space:]]' go.mod
go list -mod=readonly -m all >"$receipt/consumer.modules"
go list -mod=readonly -deps -test ./... >"$receipt/consumer.packages"
go list -mod=readonly -deps -test -tags integration ./... >"$receipt/consumer.integration.packages"
ban='(^|[[:space:]])(github\.com/colony-2/jobdb(/|[[:space:]]|$)|modernc\.org/sqlite([[:space:]/]|$)|github\.com/(mattn/go-sqlite3|jackc/pgx|lib/pq|fergusstrange/embedded-postgres)([[:space:]/]|$)|gorm\.io/([a-z/]+))|=>'
if grep -E "$ban" "$receipt/consumer.modules" "$receipt/consumer.packages" "$receipt/consumer.integration.packages"; then exit 1; fi
grep -Fx "$module $version" "$receipt/consumer.modules"
go build -mod=readonly -o consumer .
go test -mod=readonly -count=1 -json ./... >"$receipt/consumer.normal.jsonl"
go test -mod=readonly -count=1 -tags integration -json ./... >"$receipt/consumer.integration.jsonl"
go version -m consumer >"$receipt/consumer.buildinfo.txt"
grep -F "$module" "$receipt/consumer.buildinfo.txt" | grep -F "$version"
