# KS Agent

Local-first coding agent with a **Go server** and a **Rust agent engine**. The React 18 frontend is unchanged from the original Node build.

- **Go** (`cmd/`, `internal/`): HTTP/SSE/WebSocket APIs, SQLite, projects/files, previews, terminal, backups, knowledge, skills, MCP/LSP configuration, run fan-out.
- **Rust** (`engine/`): agent loop, OpenAI-compatible streaming, retries, context compaction, builtin tools and tool delegation.
- **Frontend** (`web/`): Vite + React, built to `dist/`.

## Quick start

```bash
npm install
bash scripts/build.sh     # frontend + bin/ks-agent + bin/ks-engine
bash retest.sh            # start on :8080 and wait for /api/health
```

Open http://localhost:8080, create a project, then add a provider and model in Settings. `bash retest.sh stop` stops the server.

Development: `bash scripts/dev.sh` runs the Go API on `:8080` and Vite on `:5173`.

## Checks

```bash
bash scripts/test.sh      # gofmt, go vet, go test, cargo check, frontend typecheck
bash scripts/smoke.sh     # isolated end-to-end run with a mock OpenAI provider
```

## Layout

```
cmd/ks-agent/             server entrypoint and wiring
internal/
  agentrunner/            run manager, prompt assembly, engine RPC bridge
  store/                  SQLite schema and persistence
  httpapi/                REST/SSE/terminal/file APIs
  engine/                 NDJSON IPC client for the Rust engine
  preview/ terminal/      live app preview and PTY terminals
  backup/ knowledge/      project backups and knowledge generation
  skills/ mcp/ lsp/       extension configuration
  config/ fsx/ model/     configuration, path safety, shared types
engine/src/               Rust engine (IPC, LLM, context, tools, agent)
web/                      React frontend (unchanged)
scripts/                  build, dev, test and smoke workflows
```

## Runtime data

Defaults: `storage/ksagent.db`, `project/`, `.ks-agent/` (MCP/LSP/skills) and `dist/`. Override with:

```bash
PORT=8080
KS_ROOT_DIR=/app
KS_PROJECTS_DIR=/data/projects
KS_DATA_DIR=/data
KS_DB_PATH=/data/ksagent.db
KS_SKILLS_DIR=/data/skills
KS_MCP_CONFIG=/data/mcp.json
KS_LSP_CONFIG=/data/lsp.json
KS_ENGINE_BIN=/app/bin/ks-engine
KS_MAX_STEPS=30
KS_MAX_CONTEXT_CHARS=240000
KS_MAX_HISTORY_MESSAGES=120
KS_SHELL_TIMEOUT_MS=120000
KS_TOOL_OUTPUT_LIMIT_CHARS=30000
KS_PREVIEW_BIND=0.0.0.0
KS_PROVIDER_RETRIES=4
KS_PROVIDER_RETRY_DELAY_MS=1000
```

The agent only writes inside the active project. Shell commands are time-limited, output-capped and checked against path/privilege escapes.
