#!/usr/bin/env bash
# Build KS Agent as a single self-contained executable:
#
#   release/ks-agent   ← one file (Go server + embedded Rust engine + embedded React frontend)
#
# Usage: bash rebuild.sh | KS_SKIP_SOURCE_BUILD=1 bash rebuild.sh
set -euo pipefail

REPO="$(cd "$(dirname "$0")" && pwd)"
cd "$REPO"

ASSET_DIR="internal/embedded/_assets"

if [[ "${KS_SKIP_SOURCE_BUILD:-0}" != "1" ]]; then
  echo "Installing frontend dependencies (if needed)..."
  if [[ ! -d node_modules ]]; then
    npm install --no-audit --no-fund
  fi

  echo "Building frontend..."
  npm run build

  echo "Building Rust engine..."
  cargo build --release --manifest-path engine/Cargo.toml
fi

echo "Preparing embedded assets..."
rm -rf "$ASSET_DIR"
mkdir -p "$ASSET_DIR/dist"
cp -r dist/* "$ASSET_DIR/dist/"
cp engine/target/release/ks-engine "$ASSET_DIR/ks-engine"

echo "Building single-file release (release tag)..."
mkdir -p release
go build -trimpath -tags release -o release/ks-agent ./cmd/ks-agent

# Clean up build-time asset staging (embedded into the binary now).
rm -rf "$ASSET_DIR"

echo ""
echo "Release published:"
echo "  release/ks-agent   ($(du -sh release/ks-agent | cut -f1)) — single executable"
echo ""
echo "Run it:"
echo "  ./release/ks-agent launch --port 8080"
echo "  ./release/ks-agent launch          # defaults to port 8080"
echo "  ./release/ks-agent launch --daemon"
echo "  ./release/ks-agent status --port 8080"
echo "  ./release/ks-agent stop --port 8080"
echo "  ./release/ks-agent help"
