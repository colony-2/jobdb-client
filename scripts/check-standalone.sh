#!/usr/bin/env bash
set -euo pipefail
if [[ $# != 1 ]]; then echo 'usage: check-standalone.sh RECEIPT_DIRECTORY' >&2; exit 2; fi
mkdir -p "$1"
receipt=$(cd "$1" && pwd)
cd "$(dirname "$0")/.."
export GOWORK=off GOFLAGS= GOTOOLCHAIN=local
unset GOPACKAGESDRIVER
module=github.com/colony-2/jobdb-client
. scripts/check-client-graph.sh
if [[ $(go list -m) != "$module" ]]; then echo 'Not in client checkout' >&2; exit 2; fi
(go version; go env GOOS GOARCH CGO_ENABLED GOWORK GOFLAGS GOTOOLCHAIN) >"$receipt/toolchain.txt"
go list -mod=readonly -m all >"$receipt/checkout.modules"
check_no_replacements "$receipt/checkout.modules"
check_graph() {
  local prefix="$receipt/checkout$1"
  shift
  local -a client_packages command_packages
  go list -mod=readonly "$@" ./... >"$prefix.roots"
  mapfile -t client_packages < <(awk -v module="$module" 'index($0, module "/cmd/") != 1' "$prefix.roots")
  mapfile -t command_packages < <(awk -v module="$module" 'index($0, module "/cmd/") == 1' "$prefix.roots")
  go list -mod=readonly -deps -test "$@" "${client_packages[@]}" >"$prefix.packages"
  check_client_packages "$prefix.packages"
  if ((${#command_packages[@]})); then
    go list -mod=readonly -deps "$@" "${command_packages[@]}" >"$prefix.command.packages"
  fi
}
check_graph ''
check_graph .integration -tags integration
scratch=$(mktemp -d)
trap 'rm -rf "$scratch"' EXIT
for tool in 'github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@v2.5.0' 'google.golang.org/protobuf/cmd/protoc-gen-go@v1.36.11'; do
  tool_name=${tool%@*}; tool_name=${tool_name##*/}
  mkdir "$scratch/$tool_name"
  (
    cd "$scratch/$tool_name"
    go mod init example.invalid/check-tool
    go get -t "$tool"
    go list -mod=readonly -m all >"$receipt/tool.$tool_name.modules"
    go list -mod=readonly -deps -test "${tool%@*}" >"$receipt/tool.$tool_name.packages"
    check_no_replacements "$receipt/tool.$tool_name.modules"
    check_client_packages "$receipt/tool.$tool_name.packages"
    if grep -E '^github\.com/colony-2/jobdb([[:space:]]|/|$)' "$receipt/tool.$tool_name.modules" "$receipt/tool.$tool_name.packages"; then
      exit 1
    fi
  )
done
spec=$(bash scripts/jobdb-runtime-spec.sh)
printf '%s  jobdb-runtime.yaml\n' "$(sha256sum <"$spec" | cut -d' ' -f1)" >"$receipt/fixtures-and-specs.sha256"
find pkg -type f \( -path '*/testdata/*' -o -name '*.proto' -o -name 'zz_generated.go' -o -name 'zz_project_routes.go' \) -print0 | sort -z | xargs -0 sha256sum >>"$receipt/fixtures-and-specs.sha256"
set -x
go build -mod=readonly ./...
go test -mod=readonly -count=1 -json ./... >"$receipt/checkout.normal.jsonl"
go test -mod=readonly -count=1 -tags integration -json ./... >"$receipt/checkout.integration.jsonl"
go test -mod=readonly -count=1 -race -json ./... >"$receipt/checkout.race.jsonl"
check_no_test_skips "$receipt/checkout.normal.jsonl" "$receipt/checkout.integration.jsonl" "$receipt/checkout.race.jsonl"
