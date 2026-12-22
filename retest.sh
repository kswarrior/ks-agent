#!/usr/bin/env bash
# Rebuild the latest code into the ./release/ library folder, then start the
# release build on $PORT (default 8080) from a temp runtime directory under
# /tmp, with its database also in /tmp.
# Usage: bash retest.sh | bash retest.sh stop | KS_SKIP_BUILD=1 bash retest.sh
set -euo pipefail

REPO="$(cd "$(dirname "$0")" && pwd)"
cd "$REPO"

PORT="${PORT:-8080}"
RELEASE_DIR="${KS_RELEASE_DIR:-$REPO/release}"
RUN_DIR="${KS_RUN_DIR:-/tmp/ks-agent-${PORT}}"
PID_FILE="$RUN_DIR/ks-agent.pid"
LOG_FILE="$RUN_DIR/ks-agent.log"
DB_PATH="$RUN_DIR/storage/ksagent.db"
URL="http://127.0.0.1:${PORT}"

stop_agent() {
  local stopped=0
  if [[ -f "$PID_FILE" ]]; then
    local pid
    pid="$(cat "$PID_FILE" 2>/dev/null || true)"
    if [[ -n "$pid" ]] && kill "$pid" 2>/dev/null; then
      for _ in $(seq 1 25); do kill -0 "$pid" 2>/dev/null || break; sleep 0.2; done
      kill -9 "$pid" 2>/dev/null || true
      printf 'Stopped KS Agent (pid %s)\n' "$pid"
      stopped=1
    fi
    rm -f "$PID_FILE"
  fi
  for pattern in "$REPO/release/bin/ks-agent" "$REPO/bin/ks-agent"; do
    if pgrep -f "$pattern" >/dev/null 2>&1; then
      pkill -f "$pattern" 2>/dev/null || true
      [[ $stopped -eq 0 ]] && echo "Stopped KS Agent"
      stopped=1
    fi
  done
  [[ $stopped -eq 0 ]] && echo "Nothing to stop"
  return 0
}

if [[ "${1:-}" == "stop" ]]; then stop_agent; exit 0; fi

stop_agent

if [[ "${KS_SKIP_BUILD:-0}" != "1" ]]; then
  echo "Rebuilding latest code into the release library..."
  bash "$REPO/rebuild.sh"
fi
if [[ ! -x "$RELEASE_DIR/bin/ks-agent" ]]; then
  echo "Release build missing: $RELEASE_DIR/bin/ks-agent. Run bash rebuild.sh first." >&2
  exit 1
fi

# Isolated runtime state under /tmp (database, workspace, config, logs).
mkdir -p "$RUN_DIR/.ks-agent" "$RUN_DIR/storage" "$RUN_DIR/project"

# Serve the freshly built release frontend from the temp runtime root.
rm -rf "$RUN_DIR/dist"
ln -sfn "$RELEASE_DIR/dist" "$RUN_DIR/dist"

# Seed temp runtime config/skills from the repo without mutating the repo.
if [[ ! -d "$RUN_DIR/.ks-agent/skills" && -d "$REPO/.ks-agent/skills" ]]; then
  cp -R "$REPO/.ks-agent/skills" "$RUN_DIR/.ks-agent/skills"
fi
for cfg in mcp.json lsp.json; do
  if [[ ! -f "$RUN_DIR/.ks-agent/$cfg" && -f "$REPO/.ks-agent/$cfg" ]]; then
    cp "$REPO/.ks-agent/$cfg" "$RUN_DIR/.ks-agent/$cfg"
  fi
done

echo "Starting KS Agent on :$PORT ..."
echo "Run dir: $RUN_DIR"
echo "Database: $DB_PATH"
(
  cd "$RUN_DIR"
  PORT="$PORT" \
  KS_ROOT_DIR="$RUN_DIR" \
  KS_PROJECTS_DIR="$RUN_DIR/project" \
  KS_DATA_DIR="$RUN_DIR/storage" \
  KS_DB_PATH="$DB_PATH" \
  KS_ENGINE_BIN="$RELEASE_DIR/bin/ks-engine" \
  KS_BROWSER_HEADLESS="${KS_BROWSER_HEADLESS:-1}" \
  nohup "$RELEASE_DIR/bin/ks-agent" > "$LOG_FILE" 2>&1 &
  echo $! > "$PID_FILE"
)
PID="$(cat "$PID_FILE")"

READY=0
for _ in $(seq 1 100); do
  if curl -fsS "$URL/api/health" >/dev/null 2>&1; then READY=1; break; fi
  if ! kill -0 "$PID" 2>/dev/null; then
    echo "KS Agent exited during startup. Log: $LOG_FILE"
    tail -n 50 "$LOG_FILE" 2>/dev/null || true
    exit 1
  fi
  sleep 0.2
done

if [[ "$READY" -ne 1 ]]; then
  echo "KS Agent did not become healthy. Log: $LOG_FILE"
  tail -n 50 "$LOG_FILE" 2>/dev/null || true
  exit 1
fi

echo "KS Agent running: $URL"
echo "Log: $LOG_FILE"
