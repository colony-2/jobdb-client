#!/usr/bin/env bash
set -euo pipefail
if [[ $# != 1 ]]; then echo 'usage: check-standalone.sh RECEIPT_DIRECTORY' >&2; exit 2; fi
mkdir -p "$1"
receipt=$(cd "$1" && pwd)
cd "$(dirname "$0")/.."
export GOWORK=off GOFLAGS= GOTOOLCHAIN=local
unset GOPACKAGESDRIVER
module=github.com/colony-2/jobdb-client
ban='(^|[[:space:]])(github\.com/colony-2/jobdb(/|[[:space:]]|$)|modernc\.org/sqlite([[:space:]/]|$)|github\.com/(mattn/go-sqlite3|jackc/pgx|lib/pq|fergusstrange/embedded-postgres)([[:space:]/]|$)|gorm\.io/([a-z/]+))|=>'
check_graphs() {
  local name=$1
  go list -mod=readonly -m all >"$receipt/$name.modules"
  go list -mod=readonly -deps -test ./... >"$receipt/$name.packages"
  go list -mod=readonly -deps -test -tags integration ./... >"$receipt/$name.integration.packages"
  if grep -E "$ban" "$receipt/$name.modules" "$receipt/$name.packages" "$receipt/$name.integration.packages"; then
    echo "Forbidden dependency or replacement ($name)" >&2; return 1
  fi
}
export -f check_graphs
export receipt ban
if [[ $(go list -m) != "$module" ]]; then echo 'Not in client checkout' >&2; exit 2; fi
# Reject even inactive replacement directives.
if grep -Eq '^[[:space:]]*replace[[:space:]]' go.mod; then
  echo 'Replacement directive in standalone go.mod' >&2; exit 1
fi
(go version; go env GOOS GOARCH CGO_ENABLED GOWORK GOFLAGS GOTOOLCHAIN) >"$receipt/toolchain.txt"
check_graphs checkout
for tool in 'github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@v2.5.0' 'google.golang.org/protobuf/cmd/protoc-gen-go@v1.36.11'; do
  scratch=$(mktemp -d)
  tool_name=${tool%@*}; tool_name=${tool_name##*/}
  (
    cd "$scratch"
    go mod init example.invalid/check-tool
    go get -t "$tool"
    go list -mod=readonly -m all >"$receipt/tool.$tool_name.modules"
    go list -mod=readonly -deps -test "${tool%@*}" >"$receipt/tool.$tool_name.packages"
    ! grep -E "$ban" "$receipt/tool.$tool_name.modules" "$receipt/tool.$tool_name.packages"
  )
  rm -rf "$scratch"
done
find openapi pkg -type f \( -path '*/testdata/*' -o -path 'openapi/*' -o -name '*.proto' -o -name 'zz_generated.go' -o -name 'zz_project_routes.go' \) -print0 | sort -z | xargs -0 sha256sum >"$receipt/fixtures-and-specs.sha256"
set -x
go build -mod=readonly ./...
go test -mod=readonly -count=1 -json ./... >"$receipt/checkout.normal.jsonl"
go test -mod=readonly -count=1 -tags integration -json ./... >"$receipt/checkout.integration.jsonl"
go test -mod=readonly -count=1 -race -json ./... >"$receipt/checkout.race.jsonl"
