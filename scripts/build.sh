#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."

if [[ ! -d node_modules ]]; then
  echo "Installing frontend dependencies..."
  npm install --no-audit --no-fund
fi

echo "Building frontend..."
npm run build

echo "Building Go server..."
mkdir -p bin
go build -trimpath -o bin/ks-agent ./cmd/ks-agent

echo "Building Rust engine..."
cargo build --release --manifest-path engine/Cargo.toml
cp engine/target/release/ks-engine bin/ks-engine.tmp
mv -f bin/ks-engine.tmp bin/ks-engine

echo "Build complete: bin/ks-agent, bin/ks-engine, dist/"

# Warn (never fail the build) when no Chromium/Chrome is discoverable: the
# AI browser tools need one at runtime (browser_launch / browser_install).
BROWSER_BIN="${KS_BROWSER_BIN:-}"
if [[ -z "$BROWSER_BIN" ]]; then
  for candidate in chromium chromium-browser google-chrome google-chrome-stable chrome; do
    if command -v "$candidate" >/dev/null 2>&1; then BROWSER_BIN="$candidate"; break; fi
  done
fi
if [[ -z "$BROWSER_BIN" ]]; then
  echo "WARNING: no Chromium/Chrome executable found; browser_* tools will be unavailable until one is installed (or set KS_BROWSER_BIN)."
elif [[ "$BROWSER_BIN" = /* && ! -x "$BROWSER_BIN" ]]; then
  echo "WARNING: KS_BROWSER_BIN=$BROWSER_BIN is not executable; browser_* tools will fail to launch."
fi
