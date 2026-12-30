#!/usr/bin/env bash
set -euo pipefail
if [[ $# != 2 ]]; then echo 'usage: private-handoff.sh TESTED_FULL_SHA NEW_PRIVATE_ARTIFACT_DIRECTORY' >&2; exit 2; fi
umask 077
revision=$1
mkdir "$2"
receipt=$(cd "$2" && pwd)
repo=$(cd "$(dirname "$0")/.." && pwd)
if [[ "$receipt/" == "$repo/"* ]]; then echo 'Artifact directory must be outside the checkout' >&2; exit 2; fi
export GOWORK=off GOFLAGS= GOTOOLCHAIN=local
module=github.com/colony-2/jobdb-client
source_revision=fe80300f20e5c90d627388bc04d6d203c338d1ef
scratch=$(mktemp -d)
trap 'rm -rf "$scratch"' EXIT
exec > >(tee "$receipt/commands.log") 2>&1
set -x
# Give the bundle a named ref in a disposable repository only.
git clone --quiet --no-checkout --no-local "$repo" "$scratch/client"
git -C "$scratch/client" checkout --quiet --detach "$revision"
[[ "$(git -C "$scratch/client" rev-parse HEAD)" == "$revision" ]]
[[ -z "$(git -C "$scratch/client" status --porcelain)" ]]
git -C "$scratch/client" update-ref refs/heads/private-handoff "$revision"
git -C "$scratch/client" bundle create "$receipt/client.bundle" refs/heads/private-handoff
git -C "$scratch/client" bundle verify "$receipt/client.bundle"
cd "$scratch/client"
version=$(go run -mod=readonly ./internal/moduleproxy . "$revision" "$receipt/proxy")
server_pin=$(go list -mod=readonly -m -f '{{.Version}}' github.com/colony-2/jobdb)
go mod download -json "github.com/colony-2/jobdb@$server_pin" >"$receipt/server.download.json"
printf 'source=%s\nclient=%s\ntree=%s\nmodule=%s\nversion=%s\njobdb=%s\n' \
  "$source_revision" "$revision" "$(git rev-parse HEAD^{tree})" "$module" "$version" "$server_pin" >"$receipt/revisions.txt"
scripts/check-standalone.sh "$receipt"
scripts/generate-http.sh
scripts/generate-history.sh
[[ -z "$(git status --porcelain)" ]]
(cd "$receipt" && sha256sum client.bundle "proxy/$module/@v/$version."{info,mod,zip}) >"$receipt/artifacts.sha256"
"$scratch/client/scripts/check-consumer.sh" "$receipt/proxy" "$version" "$receipt"
