#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
export GOWORK=off
case "${1:-all}" in
runtime|all)
  temporary=$(mktemp)
  trap 'rm -f "$temporary"' EXIT
  go run github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@v2.5.0 \
    -package runtimeapi -exclude-tags projects,cell-secret-administration \
    -generate types,client -response-type-suffix HTTPResponse \
    -o "$temporary" openapi/jobdb-runtime.yaml
  sed 's@github.com/colony-2/jobdb/pkg/@github.com/colony-2/jobdb-client/pkg/@g' \
    "$temporary" >pkg/jobdb/internal/runtimeapi/zz_generated.go
  ;;
project) ;;
*) exit 2 ;;
esac
if [[ "${1:-all}" != runtime ]]; then
  go run -mod=readonly ./internal/projectspec .
fi
