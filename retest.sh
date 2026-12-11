#!/usr/bin/env bash
# Build (if needed), start KS Agent on $PORT (default 8080), wait for health.
# Usage: bash retest.sh | bash retest.sh stop | KS_REBUILD=1 bash retest.sh
set -euo pipefail
cd "$(dirname "$0")"

PORT="${PORT:-8080}"
PID_FILE="/tmp/ks-agent-${PORT}.pid"
LOG_FILE="/tmp/ks-agent-${PORT}.log"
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
  if pgrep -f "$PWD/bin/ks-agent" >/dev/null 2>&1; then
    pkill -f "$PWD/bin/ks-agent" 2>/dev/null || true
    [[ $stopped -eq 0 ]] && echo "Stopped KS Agent"
    stopped=1
  fi
  [[ $stopped -eq 0 ]] && echo "Nothing to stop"
  return 0
}

if [[ "${1:-}" == "stop" ]]; then stop_agent; exit 0; fi

stop_agent

if [[ "${KS_REBUILD:-0}" == "1" || ! -x bin/ks-agent || ! -x bin/ks-engine || ! -f dist/index.html ]]; then
  bash scripts/build.sh
fi

echo "Starting KS Agent on :$PORT ..."
PORT="$PORT" KS_ENGINE_BIN="$PWD/bin/ks-engine" nohup bin/ks-agent > "$LOG_FILE" 2>&1 &
PID=$!
echo "$PID" > "$PID_FILE"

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
