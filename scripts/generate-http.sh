#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
export GOWORK=off
spec=$(bash scripts/jobdb-runtime-spec.sh)
case "${1:-all}" in
runtime|all)
  go run github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@v2.5.0 \
    -package runtimeapi -exclude-tags projects,cell-secret-administration \
    -generate types,client -response-type-suffix HTTPResponse \
    -o pkg/jobdb/internal/runtimeapi/zz_generated.go "$spec"
  ;;
project) ;;
*) exit 2 ;;
esac
if [[ "${1:-all}" != runtime ]]; then
  go run -mod=readonly ./internal/projectspec "$spec"
fi
