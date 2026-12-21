#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
export GOWORK=off
scratch=$(mktemp -d)
trap 'rm -rf "$scratch"' EXIT
GOBIN="$scratch" go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.36.11
protoc --version
includes=(-I .)
if [[ -n "${PROTOC_INCLUDE:-}" ]]; then includes+=(-I "$PROTOC_INCLUDE"); fi
PATH="$scratch:$PATH" protoc "${includes[@]}" --go_out=. --go_opt=paths=source_relative \
  pkg/jobdb/historycodec/internal/identitypb/identity.proto
