#!/usr/bin/env bash
# Rebuild KS Agent from the latest source and publish a self-contained
# release "library" folder at ./release/ containing:
#
#   release/bin/ks-agent   - Go server binary
#   release/bin/ks-engine  - Rust engine binary
#   release/dist/          - built frontend (served by the server)
#   release/README.md      - what this folder is + how to run it
#   release/MANIFEST.json  - build timestamp, commit, artifact sizes
#
# The release folder is standalone: copy it elsewhere and run
#   KS_ENGINE_BIN=<dir>/bin/ks-engine <dir>/bin/ks-agent
# to start it (the server auto-serves the sibling dist/ frontend).
#
# Usage: bash rebuild.sh | KS_SKIP_SOURCE_BUILD=1 bash rebuild.sh (package
# the already-built bin/ + dist/ into release/ without recompiling)
set -euo pipefail

REPO="$(cd "$(dirname "$0")" && pwd)"
cd "$REPO"

RELEASE_DIR="${KS_RELEASE_DIR:-$REPO/release}"

if [[ "${KS_SKIP_SOURCE_BUILD:-0}" != "1" ]]; then
  echo "Building KS Agent (frontend, Go server, Rust engine)..."
  bash scripts/build.sh
fi

echo "Publishing release to $RELEASE_DIR ..."
rm -rf "$RELEASE_DIR"
mkdir -p "$RELEASE_DIR/bin" "$RELEASE_DIR"

# Required build artifacts must exist before publishing.
for artifact in bin/ks-agent bin/ks-engine dist/index.html; do
  if [[ ! -e "$REPO/$artifact" ]]; then
    echo "Missing $artifact - run scripts/build.sh (or bash rebuild.sh without KS_SKIP_SOURCE_BUILD) first." >&2
    exit 1
  fi
done

cp bin/ks-agent "$RELEASE_DIR/bin/ks-agent"
cp bin/ks-engine "$RELEASE_DIR/bin/ks-engine"
cp -R dist "$RELEASE_DIR/dist"

# Frontend served from the release folder itself; make the layout explicit.
mkdir -p "$RELEASE_DIR/bin"

COMMIT="$(git -C "$REPO" rev-parse --short HEAD 2>/dev/null || echo unknown)"
BRANCH="$(git -C "$REPO" rev-parse --abbrev-ref HEAD 2>/dev/null || echo unknown)"
cat > "$RELEASE_DIR/MANIFEST.json" <<EOF
{
  "name": "ks-agent",
  "builtAt": "$(date -u +%Y-%m-%dT%H:%M:%SZ)",
  "commit": "$COMMIT",
  "branch": "$BRANCH",
  "artifacts": {
    "server": "bin/ks-agent",
    "engine": "bin/ks-engine",
    "frontend": "dist/"
  }
}
EOF

cat > "$RELEASE_DIR/README.md" <<'EOF'
# KS Agent release

Self-contained build of KS Agent (Go server + Rust engine + React frontend).

Run it (port 8080):

    PORT=8080 KS_ENGINE_BIN="$PWD/bin/ks-engine" ./bin/ks-agent

The server automatically serves the frontend from the sibling `dist/`
directory. Runtime state (database, uploads, browser profile, logs) defaults
under `./.ks-agent/`; point it elsewhere with `KS_DATA_DIR`,
`KS_BROWSER_PROFILE_DIR`, etc. (see the repository README for all env vars).

Stop it with Ctrl+C. MANIFEST.json records the build commit and timestamp.
EOF

echo "Release published:"
echo "  $RELEASE_DIR/bin/ks-agent"
echo "  $RELEASE_DIR/bin/ks-engine"
echo "  $RELEASE_DIR/dist/        ($(du -sh "$RELEASE_DIR/dist" | cut -f1))"
echo "  $RELEASE_DIR/MANIFEST.json"
