#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
export GOWORK=off
module=github.com/colony-2/jobdb
pin=$(go list -mod=readonly -m -f '{{if not .Replace}}{{.Version}}{{end}}' "$module")
[[ -n "$pin" ]] || { echo 'JobDB must have a versioned Go module pin without a replacement' >&2; exit 1; }
go mod download "$module@$pin"
directory=$(go list -mod=readonly -m -f '{{.Dir}}' "$module")
spec="$directory/openapi/jobdb-runtime.yaml"
[[ -n "$directory" && -f "$spec" ]] || { echo 'Pinned JobDB module lacks the runtime OpenAPI specification' >&2; exit 1; }
printf '%s\n' "$spec"
