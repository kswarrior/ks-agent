#!/usr/bin/env bash
# Rebuild KS Agent from the latest source and publish a self-contained
# release "library" folder at ./release/ containing:
#
#   release/ks-agent   - runnable CLI: ./ks-agent launch [--port 8080]
#                        ./ks-agent stop | status | help | version
#   release/ks-engine  - Rust engine binary (auto-discovered next to ks-agent)
#   release/dist/      - built frontend (served by the server)
#   release/README.md  - what this folder is + how to run it
#   release/MANIFEST.json - build timestamp, commit, artifact info
#
# The release folder is standalone: copy it elsewhere and run
#   ./ks-agent launch --port 8080
# (launch defaults to port 8080 even without --port).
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
mkdir -p "$RELEASE_DIR"

# Required build artifacts must exist before publishing.
for artifact in bin/ks-agent bin/ks-engine dist/index.html; do
  if [[ ! -e "$REPO/$artifact" ]]; then
    echo "Missing $artifact - run scripts/build.sh (or bash rebuild.sh without KS_SKIP_SOURCE_BUILD) first." >&2
    exit 1
  fi
done

# ks-agent lives at the release root so `./ks-agent launch` works directly.
cp bin/ks-agent "$RELEASE_DIR/ks-agent"
chmod +x "$RELEASE_DIR/ks-agent"
cp bin/ks-engine "$RELEASE_DIR/ks-engine"
chmod +x "$RELEASE_DIR/ks-engine"
cp -R dist "$RELEASE_DIR/dist"

COMMIT="$(git -C "$REPO" rev-parse --short HEAD 2>/dev/null || echo unknown)"
BRANCH="$(git -C "$REPO" rev-parse --abbrev-ref HEAD 2>/dev/null || echo unknown)"
cat > "$RELEASE_DIR/MANIFEST.json" <<EOF
{
  "name": "ks-agent",
  "builtAt": "$(date -u +%Y-%m-%dT%H:%M:%SZ)",
  "commit": "$COMMIT",
  "branch": "$BRANCH",
  "artifacts": {
    "server": "ks-agent",
    "engine": "ks-engine",
    "frontend": "dist/"
  }
}
EOF

cat > "$RELEASE_DIR/README.md" <<'EOF'
# KS Agent release

Self-contained build of KS Agent (Go server + Rust engine + React frontend).

Launch (default port 8080):

    ./ks-agent launch --port 8080
    ./ks-agent launch            # same: 8080 is the default

Background daemon:

    ./ks-agent launch --daemon
    ./ks-agent status
    ./ks-agent stop

Other commands:

    ./ks-agent help
    ./ks-agent version

The server automatically serves the frontend from the sibling `dist/`
directory and discovers `./ks-engine` next to itself. Runtime state
(database, uploads, browser profile, logs) defaults under `./.ks-agent/`;
point it elsewhere with `KS_ROOT_DIR`, `KS_DATA_DIR`,
`KS_BROWSER_PROFILE_DIR`, etc. (see the repository README for all env vars).
Foreground launch stops with Ctrl+C. MANIFEST.json records the build commit
and timestamp.
EOF

echo "Release published:"
echo "  $RELEASE_DIR/ks-agent"
echo "  $RELEASE_DIR/ks-engine"
echo "  $RELEASE_DIR/dist/        ($(du -sh "$RELEASE_DIR/dist" | cut -f1))"
echo "  $RELEASE_DIR/MANIFEST.json"
