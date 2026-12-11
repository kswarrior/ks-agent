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
