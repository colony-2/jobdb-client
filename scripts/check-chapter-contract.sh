#!/usr/bin/env bash
set -euo pipefail
if [[ $# != 2 ]]; then echo 'usage: bash scripts/check-chapter-contract.sh --checkout|CLIENT_VERSION RECEIPT_DIRECTORY' >&2; exit 2; fi
version=$1
mkdir -p "$2"
receipt=$(cd "$2" && pwd)
cd "$(dirname "$0")/.."
. scripts/check-client-graph.sh
export GOWORK=off GOFLAGS= GOTOOLCHAIN=local
server=github.com/colony-2/jobdb
client=github.com/colony-2/jobdb-client
server_pin=$(go list -mod=readonly -m -f '{{if not .Replace}}{{.Version}}{{end}}' "$server")
[[ -n "$server_pin" ]]
scratch=$(mktemp -d)
trap 'rm -rf "$scratch"' EXIT
modflags=()
fixture=./scripts/testdata/chapter-contract
go version >"$receipt/toolchain.txt"
go mod download -json "$server@$server_pin" >"$receipt/server.download.json"
if [[ "$version" == --checkout ]]; then
  git rev-parse HEAD >"$receipt/checkout-base.txt"
  git status --short >"$receipt/checkout-status.txt"
  cp go.mod "$scratch/fixture.mod"
  cp go.sum "$scratch/fixture.sum"
  go get -modfile="$scratch/fixture.mod" -t "$fixture"
  modflags=(-modfile="$scratch/fixture.mod")
else
  cp "$fixture"/*.go "$scratch/"
  cd "$scratch"
  go mod init example.invalid/chapter-contract
  go mod edit -require="$server@$server_pin" -require="$client@$version"
  go mod download -json "$client@$version" >"$receipt/client.download.json"
  go mod tidy
  fixture=.
fi
go list -mod=readonly "${modflags[@]}" -m all >"$receipt/fixture.modules"
check_no_replacements "$receipt/fixture.modules"
grep -Fx "$server $server_pin" "$receipt/fixture.modules"
if [[ "$version" != --checkout ]]; then grep -Fx "$client $version" "$receipt/fixture.modules"; fi
go build -mod=readonly "${modflags[@]}" -o "$scratch/jobdb" "$fixture"
go version -m "$scratch/jobdb" >"$receipt/fixture.buildinfo.txt"
"$scratch/jobdb" project --help >"$receipt/project.help.txt"
go test -mod=readonly "${modflags[@]}" -count=1 -json "$fixture" >"$receipt/fixture.normal.jsonl"
go test -mod=readonly "${modflags[@]}" -count=1 -tags integration -json "$fixture" >"$receipt/fixture.integration.jsonl"
go test -mod=readonly "${modflags[@]}" -count=1 -race -json "$fixture" >"$receipt/fixture.race.jsonl"
check_no_test_skips "$receipt/fixture.normal.jsonl" "$receipt/fixture.integration.jsonl" "$receipt/fixture.race.jsonl"
for mode in normal integration race; do
  for test in TestCombinedCLIWithLandedHTTPServer TestLandedChapterContractHTTP/tenants TestLandedChapterContractHTTP/projects TestTaskInterludeListenerAndReplay; do
    grep -qE '"Action":"pass".*"Test":"'"$test"'"' "$receipt/fixture.$mode.jsonl"
  done
  for pair in toy/embedded toy/http sqlite/embedded sqlite/http; do
    grep -qF '"Test":"TestPairedRuntimeRoundTrip/'"$pair"'"' <(grep -F '"Action":"pass"' "$receipt/fixture.$mode.jsonl")
  done
done
