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

OpenCode free models can be exposed as an OpenAI-compatible provider with the
bundled proxy: run `go run ./opencode-proxy` (or `./opencode-proxy/start.sh`),
then use base URL `http://localhost:6060/v1` and any placeholder API key. It
routes requests through the installed OpenCode CLI without extracting
credentials. See [`opencode-proxy/README.md`](opencode-proxy/README.md).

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
KS_SUBAGENT_MAX_TOTAL=20                 # hard cap on delegated subagents per run
KS_PREVIEW_BIND=0.0.0.0
KS_PROVIDER_RETRIES=3
KS_PROVIDER_RETRY_DELAY_MS=1000
KS_BROWSER_BIN=/usr/bin/chromium          # optional explicit Chromium/Chrome executable
KS_BROWSER_PROFILE_DIR=/data/browser/profile
KS_BROWSER_HEADLESS=1                     # 0/false for a visible window (human verification)
KS_BROWSER_IDLE_TIMEOUT_SEC=1800
KS_BROWSER_DOWNLOAD_DIR=/data/browser/downloads
KS_BROWSER_UPLOAD_DIRS=/data/uploads      # path-list separated extra approved upload dirs
KS_BROWSER_NO_SANDBOX=1                   # auto-enabled when running as root on Linux
KS_ANDROID_SDK=/opt/android-sdk           # or ANDROID_HOME / ANDROID_SDK_ROOT
KS_ANDROID_AVD_HOME=/data/android/avd
KS_ANDROID_IMAGE=system-images;android-35;default;x86_64
KS_ANDROID_RAM_MB=2048
KS_ANDROID_CORES=2
KS_ANDROID_BOOT_TIMEOUT_SEC=600
KS_ANDROID_IDLE_TIMEOUT_SEC=180
KS_ANDROID_BUILD_TIMEOUT_SEC=600
KS_ANDROID_INSTALL_TIMEOUT_SEC=300
KS_ANDROID_CMDLINE_TOOLS_URL=            # optional command-line tools download mirror
KS_LOGIN_PASSWORD=secret                  # optional UI login password (KS_AUTH_PASSWORD alias)
```

### Optional login protection

KS Agent has no built-in accounts. Set `KS_LOGIN_PASSWORD` (or
`KS_AUTH_PASSWORD`) on the server, then turn **Login** on in
Settings → Security. The password is required to use the UI/API; sessions
last 7 days via an HttpOnly cookie (`/api/health`, `/api/auth/*` stay open,
and repeated wrong passwords are rate-limited). With no password configured
the toggle cannot be enabled and the app stays open exactly as before. The
enabled flag persists in the database; turning Login off requires
authentication once it is on.

Previews are proxied through the agent's own origin at
`/preview/<projectId>/` (HTTP + HMR WebSockets), so a single exposed port is
enough. `KS_PREVIEW_BIND` controls the optional direct proxy bind address.
The running preview can also be captured into chat: `preview_app` with
`action=screenshot` renders the app in a dedicated browser tab at a phone
(390×844), tablet (768×1024), desktop (1440×900) or custom viewport, saves the
shot under `.ks-agent/media`, shows it inline and can add a vision-model
description with `analyze=true`.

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
  webfetch/websearch, plan/task updates, previews (with inline device-viewport
  screenshots), skills, questions, MCP tools
- Media: project images, GIFs and videos open, preview and analyze inline in
  chat; vision analysis (images, GIF frames, video frames + audio) renders the
  analyzed media alongside the description, with automatic previews for
  formats browsers cannot display
- AI browser: native Chromium/Chrome control over CDP (no Node browser runtime
  and no search API keys) with persistent profiles, multi-tab/window support,
  Bing/DuckDuckGo search + pagination (Google available but often
  CAPTCHA-blocks server IPs), page reading/summaries, forms, uploads and
  downloads, screenshots with inline vision analysis, cookies/storage/session
  save-restore, console/network/dialog inspection, emulation, and human
  verification handling
- Android emulator toolkit: live Android Preview plus `android_apps`,
  `android_screen`, `android_input`, `android_ui`, `android_logs`,
  `android_device` and `android_test` for app lifecycle, screenshots with
  optional vision analysis, gestures, UI hierarchy selectors, logs/crashes/
  network diagnostics, device controls, automated flows with assertions and
  bug detection, and reproducible reports with screenshots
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

## AI browser

The Go server launches a real Chromium/Chrome process lazily on the first
`browser_*` tool call and talks to it through the DevTools Protocol over the
existing WebSocket dependency. No extra browser service, Node runtime or search
API keys are required. The persistent profile keeps logins and cookies between
runs, and an idle reaper closes Chromium after `KS_BROWSER_IDLE_TIMEOUT_SEC`
seconds without browser activity. If no browser is installed, `browser_install`
can run the platform package manager after explicit user confirmation.

Tool groups (all named `browser_*`; 143 tools in total). Many extended names
are thin aliases of the canonical tools so both vocabularies work:

- Lifecycle/management: `browser_launch`, `browser_close`, `browser_status`,
  `browser_install`, `browser_restart`, `browser_get_info` (alias of status),
  `browser_set_zoom`
- Navigation: `browser_navigate`, `browser_back`, `browser_forward`,
  `browser_reload`, `browser_stop`, `browser_scroll`, `browser_wait`,
  `browser_wait_for`, `browser_wait_for_load`, `browser_open` /
  `browser_go_to_url` (aliases of navigate), `browser_get_url`,
  `browser_get_title`, `browser_get_history`
- Search: `browser_search` (Bing by default; DuckDuckGo or Google via
  `engine`), `browser_search_bing`, `browser_search_duckduckgo`,
  `browser_search_google`, `browser_search_next`, `browser_search_prev`,
  `browser_open_result`, `browser_get_search_results`,
  `browser_extract_search_links`, `browser_next_results_page`,
  `browser_prev_results_page`, `browser_open_search_result` (aliases)
- Reading/DOM: `browser_snapshot`, `browser_read_page`, `browser_summarize_page`,
  `browser_get_text`, `browser_get_html`, `browser_get_dom`, `browser_query`,
  `browser_get_attributes`, `browser_get_page_info`, `browser_find_text`,
  `browser_evaluate`, `browser_get_page_text` / `browser_get_page_html`
  (aliases), `browser_get_accessibility_tree`, `browser_find_element`,
  `browser_get_element_info`, `browser_get_element_attributes` (alias),
  `browser_get_links`, `browser_get_images`, `browser_get_tables`,
  `browser_get_metadata`, `browser_extract_data`,
  `browser_extract_structured_data`
- Interaction/forms: `browser_click`, `browser_double_click`,
  `browser_right_click`, `browser_hover`, `browser_mouse_move`, `browser_drag`,
  `browser_type`, `browser_press_key`, `browser_select_option`,
  `browser_fill_form`, `browser_submit_form`, `browser_upload_file`,
  `browser_download`, `browser_downloads`, `browser_move_mouse` /
  `browser_drag_and_drop` / `browser_key_combination` /
  `browser_download_file` / `browser_get_downloads` (aliases),
  `browser_scroll_to_element`, `browser_clear_input`, `browser_focus`,
  `browser_blur`, `browser_check_checkbox`, `browser_uncheck_checkbox`,
  `browser_select_radio`
- Screenshots/vision: `browser_screenshot`, `browser_screenshot_element`,
  `browser_analyze_screenshot` (requires a Vision-enabled model; screenshots are
  saved in the project and render inline in chat),
  `browser_screenshot_full_page` (alias), `browser_get_visible_elements`,
  `browser_inspect_visual_layout`, `browser_compare_screenshots`,
  `browser_print_page`, `browser_save_page`, `browser_wait_for_download`
- Tabs/windows: `browser_tabs`, `browser_tab_new`, `browser_tab_switch`,
  `browser_tab_close`, `browser_window_new`, `browser_window_resize`,
  `browser_new_tab` / `browser_close_tab` / `browser_switch_tab` /
  `browser_list_tabs` / `browser_new_window` (aliases), `browser_duplicate_tab`,
  `browser_close_window`, `browser_get_active_tab`
- Storage/sessions: `browser_cookies_get`, `browser_cookies_set`,
  `browser_cookies_clear`, `browser_storage_get`, `browser_storage_set`,
  `browser_session_save`, `browser_session_restore`, `browser_clear_data`,
  `browser_get_cookies` / `browser_set_cookie` / `browser_clear_cookies` /
  `browser_save_session` / `browser_restore_session` (aliases),
  `browser_clear_session`, `browser_get_local_storage`,
  `browser_get_session_storage`
- Events/emulation: `browser_console`, `browser_errors`, `browser_network`,
  `browser_dialogs`, `browser_handle_dialog`, `browser_verification_status`,
  `browser_verification_resume`, `browser_set_viewport`,
  `browser_set_user_agent`, `browser_emulate_media`, `browser_performance`,
  `browser_get_console_logs` / `browser_get_page_errors` /
  `browser_get_network_requests` / `browser_get_page_performance` (aliases),
  `browser_wait_for_element`, `browser_wait_for_text`,
  `browser_wait_for_navigation`, `browser_wait_for_popup`,
  `browser_accept_dialog`, `browser_dismiss_dialog`,
  `browser_evaluate_readonly` (read-only script evaluation; mutating
  expressions are rejected instead of executed)

Safety and human verification:

- Consequential actions (purchases/payments, deletions, important form
  submissions, sensitive-field input, clearing cookies/data/storage, browser
  installation, downloads/uploads outside approved directories) create an
  interactive confirmation card and pause until the user explicitly approves.
- Downloads/upload paths are restricted to the project root, download root and
  `KS_BROWSER_UPLOAD_DIRS` unless the user confirms an outside location.
- Cookie values, passwords, auth tokens and session secrets are redacted or
  masked in every tool result. Saved session files are `0600` and stay under the
  profile config directory by default.
- CAPTCHA, Cloudflare/access challenges, OTP and login verification are detected
  and pause automation; the agent never solves or bypasses them. In a headless
  environment `browser_verification_resume` with `headed=true` restarts Chromium
  in a visible window, the user completes verification manually, and resumption
  continues only after `browser_verification_resume` confirms the challenge is
  gone.

## Android emulator

The Android toolkit drives a real Android emulator through `adb` and the
emulator binary. If no SDK is found (`KS_ANDROID_SDK`, `ANDROID_HOME`,
`ANDROID_SDK_ROOT`, common install paths, or the managed
`.ks-agent/android/sdk` directory), command-line tools, a system image and an
AVD are provisioned on demand under `.ks-agent/android/`. The first run needs
Java and network access to download the SDK; KVM acceleration is recommended.
Project builds use the Gradle wrapper (or Gradle) in the Android project.

- **Lazy lifecycle**: `android_preview` keeps its compatible actions (`auto`,
  `launch`, `start`, `build`, `install`, `restart`, `status`, `stop`,
  `screenshot`, and input actions). The toolkit tools start the emulator only
  on first use, reuse a ready emulator, and an idle reaper stops it after
  `KS_ANDROID_IDLE_TIMEOUT_SEC` seconds (default 180) without activity,
  releasing RAM. Explicit `stop` also wins.
- **Android Preview window**: only non-`status`/non-`stop` `android_preview`
  actions auto-open the live preview window; toolkit tools stay headless
  unless the window is already open.
- **Toolkit tools** (all usable directly by the agent):
  - `android_apps`: list/info, install, launch, close/restart, deep links,
    and confirmed uninstall/clear-data.
  - `android_screen`: screenshots saved under `.ks-agent/media/android` and
    rendered inline, optional vision analysis, screen state, and rotation.
    `action=analyze` or `analyze=true` requires a Vision-enabled model and
    fails clearly when the current model lacks vision (details are never
    guessed); `output_dir` overrides the project-relative save directory.
  - `android_input`: tap, long-press, swipe, scroll, drag, pinch via
    `getevent`/`sendevent`, text/clear-text, keys, back/home/recents, rotate.
  - `android_ui`: `uiautomator` hierarchy dump/find/tap/fill/clear/wait and
    assertions using selectors (`text`, `text_contains`, `text_regex`,
    `resource_id`, `content_desc`, `class`, `package`, flags, match index).
    For `fill`, `value` or `input_text` is typed when `text` is the selector.
  - `android_logs`: filtered logcat, crash/ANR extraction, error logs, network
    diagnostics, and confirmed log clearing.
  - `android_device`: device info, runtime permissions (grant, confirmed
    revoke), notifications and shade, orientation lock/auto-rotate, dialog
    detection and button taps, and lifecycle steps.
  - `android_test`: reproducible multi-step flows with UI assertions, taps,
    text, screenshots/analysis, app actions, waits, and crash/ANR plus error
    log bug detection. Saves `report.json`, `report.md` and screenshots under
    `.ks-agent/reports/android/<slug>-<id>/` (or `report_dir`), renders
    screenshots inline, and returns `OK=false` when the flow fails without
    marking the emulator session as crashed. `continue_on_failure`,
    `detect_bugs` (default on), and `fail_on_errors` control flow behavior.
- **Confirmations**: consequential actions (uninstall, clear app data, revoke
  permission, clear logs) use the same confirmation-card flow as other agent
  tools and are not performed when confirmation is unavailable or declined.
- **Errors**: tool-level failures and failed assertions are reported in the
  tool result and leave the emulator healthy; only emulator startup failures
  mark the preview session as errored.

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
opencode-proxy/      Local OpenAI-compatible proxy for OpenCode free models
web/                 React + TypeScript frontend (unchanged)
scripts/             build, dev, test, smoke
nodejs-backup/       frozen Node reference implementation (not built)
```
