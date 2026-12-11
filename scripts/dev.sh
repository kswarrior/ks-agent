#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."

if [[ ! -d node_modules ]]; then
  npm install --no-audit --no-fund
fi

echo "Building Rust engine (debug)..."
cargo build --manifest-path engine/Cargo.toml

cleanup() {
  if [[ -n "${VITE_PID:-}" ]] && kill -0 "$VITE_PID" 2>/dev/null; then
    kill "$VITE_PID" 2>/dev/null || true
  fi
}
trap cleanup EXIT INT TERM

npm run dev:web &
VITE_PID=$!

export PORT="${PORT:-8080}"
export KS_ENGINE_BIN="$PWD/engine/target/debug/ks-engine"
echo "API:  http://localhost:${PORT}"
echo "Web:  http://localhost:5173"
go run ./cmd/ks-agent
