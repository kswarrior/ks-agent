#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."

ROOT="$(mktemp -d /tmp/ks-smoke.XXXXXX)"
PORT="${KS_SMOKE_PORT:-18099}"
MOCK_PORT="${KS_SMOKE_MOCK_PORT:-18098}"
BASE="http://127.0.0.1:${PORT}"
SERVER_PID=""
MOCK_PID=""

cleanup() {
  [[ -n "$SERVER_PID" ]] && kill "$SERVER_PID" 2>/dev/null || true
  [[ -n "$MOCK_PID" ]] && kill "$MOCK_PID" 2>/dev/null || true
  wait 2>/dev/null || true
}
trap cleanup EXIT INT TERM

if [[ ! -x bin/ks-agent || ! -x bin/ks-engine ]]; then
  echo "Building binaries..."
  bash scripts/build.sh
fi

mkdir -p "$ROOT/projects/demo"
cat > "$ROOT/mock.py" <<PY
import http.server, json, time
class H(http.server.BaseHTTPRequestHandler):
    calls = 0
    def log_message(self, *a): pass
    def do_POST(self):
        n = int(self.headers.get('Content-Length', '0'))
        self.rfile.read(n)
        H.calls += 1
        self.send_response(200)
        self.send_header('Content-Type', 'text/event-stream')
        self.end_headers()
        if H.calls == 1:
            time.sleep(1)
            chunks = [
                {'choices':[{'delta':{'tool_calls':[{'index':0,'id':'call_1','type':'function','function':{'name':'write_file','arguments':'{\"path\":\"made.txt\",\"content\":\"hi\"}'}}]},'finish_reason':'tool_calls'}]},
            ]
        else:
            chunks = [
                {'choices':[{'delta':{'content':'Done.'}}]},
                {'choices':[{'delta':{},'finish_reason':'stop'}]},
            ]
        for c in chunks:
            self.wfile.write(('data: ' + json.dumps(c) + '\n\n').encode())
            self.wfile.flush()
        self.wfile.write(b'data: [DONE]\n\n')
        self.wfile.flush()
http.server.ThreadingHTTPServer(('127.0.0.1', $MOCK_PORT), H).serve_forever()
PY
python3 "$ROOT/mock.py" &
MOCK_PID=$!

echo "Starting server..."
KS_ROOT_DIR="$ROOT" \
KS_PROJECTS_DIR="$ROOT/projects" \
KS_DATA_DIR="$ROOT/data" \
KS_ENGINE_BIN="$PWD/bin/ks-engine" \
PORT="$PORT" \
bin/ks-agent > "$ROOT/server.log" 2>&1 &
SERVER_PID=$!

for _ in $(seq 1 100); do
  if curl -fsS "$BASE/api/health" >/dev/null 2>&1; then break; fi
  if ! kill -0 "$SERVER_PID" 2>/dev/null; then
    cat "$ROOT/server.log"
    exit 1
  fi
  sleep 0.2
done
curl -fsS "$BASE/api/health" >/dev/null

curl -fsS -X POST "$BASE/api/providers" -H 'Content-Type: application/json' \
  -d "{\"name\":\"mock\",\"baseUrl\":\"http://127.0.0.1:${MOCK_PORT}/v1\",\"apiKey\":\"test\"}" >/dev/null
MODEL_ID="$(curl -fsS -X POST "$BASE/api/models" -H 'Content-Type: application/json' \
  -d '{"providerId":"'$(curl -fsS "$BASE/api/providers" | python3 -c 'import json,sys; print(json.load(sys.stdin)[0]["id"])')'","name":"mock","modelId":"mock-model","contextWindow":128000}' \
  | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])')"
PROJECT_ID="$(curl -fsS -X POST "$BASE/api/projects" -H 'Content-Type: application/json' \
  -d '{"name":"demo"}' | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])')"
CHAT_ID="$(curl -fsS "$BASE/api/projects/$PROJECT_ID/chats" | python3 -c 'import json,sys; print(json.load(sys.stdin)[0]["id"])')"

curl -fsS -X POST "$BASE/api/chats/$CHAT_ID/messages" -H 'Content-Type: application/json' \
  -d '{"content":"create made.txt","modelId":"'"$MODEL_ID"'"}' >/dev/null
sleep 0.3
curl -fsS -N --max-time 20 "$BASE/api/chats/$CHAT_ID/events" > "$ROOT/events.txt" || true

grep -q 'tool_end' "$ROOT/events.txt"
grep -q 'done' "$ROOT/events.txt"
grep -q 'hi' "$ROOT/projects/demo/made.txt"

echo "Smoke test passed."
echo "Artifacts: $ROOT"
