#!/usr/bin/env bash
set -euo pipefail
if [[ $# != 3 ]]; then echo 'usage: check-consumer.sh --normal|PROXY_DIRECTORY CLIENT_VERSION RECEIPT_DIRECTORY' >&2; exit 2; fi
proxy=$1
if [[ "$proxy" != --normal ]]; then proxy=$(cd "$proxy" && pwd); fi
version=$2
mkdir -p "$3"
receipt=$(cd "$3" && pwd)
cd "$(dirname "$0")/.."
. scripts/check-client-graph.sh
fixture="$PWD/scripts/testdata/remote-consumer"
module=github.com/colony-2/jobdb-client
server=github.com/colony-2/jobdb
export GOWORK=off GOFLAGS= GOTOOLCHAIN=local
unset GOPACKAGESDRIVER
server_pin=$(go list -mod=readonly -m -f '{{if not .Replace}}{{.Version}}{{end}}' "$server")
[[ -n "$server_pin" ]]
scratch=$(mktemp -d)
trap 'rm -rf "$scratch"' EXIT
mkdir "$scratch/app"
cp "$fixture"/*.go "$scratch/app/"
cd "$scratch/app"
export GOMODCACHE="$scratch/mod" GOCACHE="$scratch/cache"
set -x
go mod init example.invalid/jobdb-remote-only
go mod edit -require="$module@$version"
if [[ "$proxy" == --normal ]]; then
  go mod download -json "$module@$version" >"$receipt/consumer.download.json"
else
  sumdb_exclusions=$(go env GONOSUMDB)
  export GONOSUMDB="${sumdb_exclusions:+$sumdb_exclusions,}$module"
  GONOPROXY=none GOPROXY="file://$proxy" go mod download -json "$module@$version" >"$receipt/consumer.download.json"
fi
go mod download -json "$server@$server_pin" >"$receipt/consumer.server.download.json"
go mod tidy
cp go.mod "$receipt/consumer.go.mod"
cp go.sum "$receipt/consumer.go.sum"
go list -mod=readonly -m all >"$receipt/consumer.modules"
check_no_replacements "$receipt/consumer.modules"
go list -mod=readonly -deps -test ./... >"$receipt/consumer.packages"
go list -mod=readonly -deps -test -tags integration ./... >"$receipt/consumer.integration.packages"
check_client_packages "$receipt/consumer.packages" "$receipt/consumer.integration.packages"
grep -Fx "$module $version" "$receipt/consumer.modules"
grep -Fx "$server $server_pin" "$receipt/consumer.modules"
go build -mod=readonly -o consumer .
go test -mod=readonly -count=1 -json ./... >"$receipt/consumer.normal.jsonl"
go test -mod=readonly -count=1 -tags integration -json ./... >"$receipt/consumer.integration.jsonl"
go test -mod=readonly -count=1 -race -json ./... >"$receipt/consumer.race.jsonl"
check_no_test_skips "$receipt/consumer.normal.jsonl" "$receipt/consumer.integration.jsonl" "$receipt/consumer.race.jsonl"
for mode in normal integration race; do
  grep -qE '"Action":"pass".*"Test":"TestPinnedRemoteConsumer"' "$receipt/consumer.$mode.jsonl"
done
go version -m consumer >"$receipt/consumer.buildinfo.txt"
grep -F $'\tdep\t' "$receipt/consumer.buildinfo.txt" | grep -F "$module"$'\t'"$version"$'\t'
grep -F $'\tdep\t' "$receipt/consumer.buildinfo.txt" | grep -F "$server"$'\t'"$server_pin"$'\t'
