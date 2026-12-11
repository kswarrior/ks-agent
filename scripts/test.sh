#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."

echo "== gofmt =="
UNFORMATTED="$(gofmt -l cmd internal)"
if [[ -n "$UNFORMATTED" ]]; then
  echo "Unformatted Go files:"
  echo "$UNFORMATTED"
  exit 1
fi

echo "== go vet =="
go vet ./...

echo "== go test =="
go test ./...

echo "== cargo check =="
cargo check --manifest-path engine/Cargo.toml

echo "== frontend typecheck =="
if [[ ! -d node_modules ]]; then
  npm install --no-audit --no-fund
fi
npm run typecheck

echo "All checks passed."
