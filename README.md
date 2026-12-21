# KS Agent

A local-first coding agent with a **Go server** and a **Rust agent engine**. The
React + TypeScript frontend in `web/` is unchanged from the previous Node
implementation and talks to the same REST, SSE, and WebSocket APIs.

## Architecture

- **Go server** (`cmd/ks-agent`, `internal/`): HTTP API, SSE run streaming,
  terminal WebSockets, SQLite storage, configuration, project/file management,
  previews, backups, skills/MCP/LSP management, and run fan-out.
- **Rust engine** (`engine/`): agent loop, OpenAI-compatible provider streaming,
  context grouping/trimming/summarization, retries, and all builtin tools.
- **IPC**: persistent newline-delimited JSON over the Rust child process's
  stdin/stdout. Go sends `run.start`, `run.cancel`, `llm.complete`, and
  `shutdown`; Rust asks Go for storage and tool execution via `store.*` and
  `tool.execute`, and emits `agent.event` events.
- **Storage**: SQLite (WAL) at `storage/ksagent.db` by default, with the live
  location persisted in `.ks-agent/database-location.json` unless pinned by env.
- **Frontend**: React 18 + Vite, built into the root `dist/` directory and
  served by the Go server.

## Requirements

- Go 1.22+
- Rust stable (2021 edition)
- Node.js 22+ (frontend build only)

## Quick start

```bash
npm install
bash scripts/build.sh     # frontend + Go server + release Rust engine
bash retest.sh            # build if needed, start on :8080, wait for health
```

Open <http://localhost:8080>. `bash retest.sh stop` stops the server.

Then in the UI:

1. Create a project (sidebar `+`), which creates `project/<name>`.
2. Add a provider in Settings (base URL + API key; keys are masked server-side).
   Available models are discovered automatically from `GET {base URL}/models`
   using Bearer auth. An optional custom **Models endpoint** path or full URL can
   be entered for providers with a different discovery route.
3. Pick the discovered models you want, or add a model manually (provider + model
   id + context window, default 128000) if the endpoint uses a custom format.
   Existing providers keep a **Find models** action to search their endpoint and
   add models later, and the same view lets you edit and save the models endpoint.
4. Pick the model in the composer and send a message.

Ollama works with base URL `http://localhost:11434/v1` and no API key; discovery
auto-detects both OpenAI-compatible `/v1/models` and native `/api/tags`.

Development: `bash scripts/dev.sh` runs the Rust engine in debug mode, Vite on
:5173, and the Go API on :8080 (Vite proxies `/api`).

## Scripts

| Command | Description |
| --- | --- |
| `scripts/build.sh` | Build the frontend, Go server, and release Rust engine into `bin/` |
| `scripts/dev.sh` | Run the API, Vite dev server, and debug Rust engine |
| `scripts/test.sh` | `gofmt`, `go vet`, `go test`, `cargo check`, frontend typecheck |
| `scripts/smoke.sh` | End-to-end smoke test with a mock streaming provider |
| `retest.sh` | Start/stop a built server and probe `/api/health` |

## Environment overrides

```bash
PORT=8080
KS_ROOT_DIR=/app
KS_PROJECTS_DIR=/data/projects      # or KS_WORKSPACE
KS_DATA_DIR=/data
KS_DB_PATH=/data/ksagent.db         # or KS_SQLITE_PATH
KS_SKILLS_DIR=/data/skills          # path-list separated
KS_MCP_CONFIG=/data/mcp.json
KS_LSP_CONFIG=/data/lsp.json
KS_ENGINE_BIN=/app/bin/ks-engine
KS_ENGINE_DEBUG=1
KS_SHELL_TIMEOUT_MS=120000
KS_TOOL_OUTPUT_LIMIT_CHARS=30000
KS_MAX_STEPS=0                    # default main-agent step limit; 0 = unlimited
KS_MAX_CONTEXT_CHARS=0
KS_MAX_HISTORY_MESSAGES=0
KS_PREVIEW_BIND=0.0.0.0
KS_PROVIDER_RETRIES=3
KS_PROVIDER_RETRY_DELAY_MS=1000
```

Previews are proxied through the agent's own origin at
`/preview/<projectId>/` (HTTP + HMR WebSockets), so a single exposed port is
enough. `KS_PREVIEW_BIND` controls the optional direct proxy bind address.

## Features

- Projects (auto-created directories) and per-project chats
- Streaming responses over SSE with stop, auto-retry, and continue
- Settings → Retry: enabled, attempt limits, backoff, jitter, Retry-After,
  network/5xx and custom status codes
- Plans, activities, questions, and previews persisted per chat
- Skills, knowledge, MCP servers, and LSP servers (global or per-project)
- Automatic context compaction when nearing the model window (summaries are
  saved per chat and applied only to covered messages)
- Builtin tools: file read/write/edit/patch, directory tree, glob, grep, find,
  git (init/status/diff/log/branch/commit/push/pull), shell with path jail,
  webfetch/websearch, plan/task updates, previews, skills, questions, MCP tools
- Provider presets with automatic model discovery (OpenAI-compatible, Ollama,
  and plain model-list adapters), manual Model ID fallback, auto-titled chats,
  message model/duration footer, context meter, and an in-app terminal backed by
  a PTY

## Agent config (`.ks-agent/`)

```
.ks-agent/
├── skills/            # one folder per skill, each with SKILL.md
├── mcp.json           # MCP servers (mcpServers)
└── lsp.json           # language servers (languageServers)
```

- **Skills** are discovered from `.ks-agent/skills/` (primary), `skills/`
  (legacy), and `.opencode/skills/` (fallback). Each skill is a folder with a
  `SKILL.md` whose frontmatter may set `projects: all` or a list of project ids.
- **MCP** supports `stdio`, `http`, and `sse` transports. Tool names are exposed
  as `mcp_<server>_<tool>`; empty `projects` means all projects. Enabled servers
  start in the background on server startup and on reload.
- **LSP** entries are managed and reported in the Extensions UI; diagnostics are
  currently a compatibility stub.
- **Knowledge** lives in SQLite with global and project scopes. Generation scans
  the project and asks the configured model through the Rust engine, then saves
  a generated project summary. Only enabled and chat-enabled entries are
  injected into the system prompt.

## Data and backups

SQLite tables: `projects`, `chats`, `messages`, `chat_summaries`, `questions`,
`providers`, `models`, `knowledge`, `settings`, `backups`, and
`chat_disabled_extensions`. Backups are zip archives with a
`.ks-agent-backup.json` manifest; restore imports chats and projects. The
backup zip itself is stored inside the project directory.

## Layout

```
cmd/ks-agent/        Go entrypoint and wiring
internal/            Go server packages (httpapi, store, agentrunner, ...)
engine/              Rust agent engine
web/                 React + TypeScript frontend (unchanged)
scripts/             build, dev, test, smoke
nodejs-backup/       frozen Node reference implementation (not built)
```
