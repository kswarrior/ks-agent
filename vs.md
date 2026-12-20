# Honesty vs Hype: KS Agent vs OpenCode V2 vs Claude Code

> **Snapshot:** 2026-12-20 · **KS Agent** current Go/Rust tree · **OpenCode V2** latest public release v2.6.5 (2026-12-19) · **Claude Code** latest public v2.1.x docs
>
> **Reading note:** This file is written as an *honest* comparison, not a ranking sheet. “Honesty” here means evidence-first: what each tool actually does today, where it is strong, and where it falls short. “Clouda code” is interpreted as **Claude Code**. If “Honesty” was meant to be a specific product, tell me and I will rewrite this.

---

## TL;DR

| If you need… | Pick | Why |
|---|---|---|
| Self-hosted web agent, phone-friendly, any OpenAI-compatible model, local SQLite history, delegator/multi-agent modes | **KS Agent** | Local-first, transparent run/subagent records, no model lock-in |
| Terminal-first open-source agent with a huge plugin/model ecosystem, TUI + desktop + web | **OpenCode V2** | Fast, extensible, BYOK, active releases |
| Best-in-class reasoning on large codebases, mature governance (permissions, checkpoints, hooks, plugins), cloud/CI surfaces | **Claude Code** | Anthropic harness, deep agentic loop, strongest orchestration tooling |

No tool is “honest” by default. All three can produce plausible but wrong claims. The difference is how much **observable evidence** you get to verify what happened.

---

## 1) What each one is

### KS Agent

A local-first coding agent in this repo:

- **Go server** (`cmd/ks-agent`, `internal/`): HTTP API, SSE run streaming, terminal WebSockets, SQLite storage, project/file management, previews, backups, skills/MCP/LSP management.
- **Rust engine** (`engine/`): agent loop, OpenAI-compatible streaming, context grouping/trimming/summarization, retries, builtin tools.
- **React + TypeScript frontend** (`web/`): web UI served by the Go server, desktop and mobile browser usable.
- **Storage:** SQLite (WAL) for projects, chats, messages, summaries, questions, subagent records, settings, backups.
- **Agent modes:** Single Agent, Multi-Agent, Parallel Subagents, Delegator, Delegator + Parallel Subagents.
- **Subagents:** roles `explore`, `execute`, `debug`, `test`, `preview`, `general`; `delegate_task`; per-role model assignment; max steps; max parallel; persisted subagent tool history and context-handoff summaries.
- **Tools:** file read/write/edit/patch, list/tree/glob/find/grep, file move/copy/delete/append, shell with project-path jail, git status/diff/log/branch/commit/push/pull, `preview_app`/`open_preview`, `webfetch`/`websearch`, skills, `ask_question`, MCP tools.
- **Preview:** live preview proxied through the agent origin (`/preview/<projectId>/`), preview window UI, selected-element prompts.
- **Extensibility:** skills (`.ks-agent/skills/`), MCP (`stdio`/`http`/`sse`), LSP entries, knowledge entries, backups.
- **Model support:** any OpenAI-compatible endpoint, including Ollama/LM Studio/vLLM; keys stored server-side and masked.

### OpenCode V2 (latest)

Open-source coding agent from the OpenCode team. Current public line is **OpenCode V2**, latest release **v2.6.5** (2026-12-19).

- **Surfaces:** terminal TUI, desktop app, web app (`opencode pair`), Docker images.
- **Models:** BYOK / pluggable providers; built-in provider support and `models.dev` catalogs; custom OpenAI-compatible endpoints.
- **Agent work:** sessions, subagents/background tasks, worktrees, automations, Code Mode, shell tool, file/edit/patch tools, MCP servers, skills, plugins, hooks, SDK/HTTP contracts.
- **Extensibility:** plugins (including GUI plugin SDK), MCP, skills, custom commands, themes/keybindings.
- **Recent V2 themes:** background subagents, worktree isolation, persistent sessions, plugin/SDK stability, web browser support on more browsers, model picker improvements, MCP resilience.

### Claude Code (latest)

Anthropic’s agentic coding tool, primarily terminal-native with desktop, IDE extensions, web (`claude.ai/code`), CI, and cloud/self-hosted environments.

- **Models:** Claude models only. Current public docs reference Opus 4.x/4.8 series and related Claude models.
- **Agentic loop:** gather context → take action → verify results, with tools for file ops, search, shell/git, web, code intelligence plugins.
- **Subagents:** custom subagents with own context windows, foreground/background, max turns, hooks, resumable partial output.
- **Extensibility:** skills, MCP, hooks, plugins, slash commands, output styles, Agent SDK, headless CLI.
- **Governance:** permission modes (Auto/Manual/Accept edits/Plan), allow rules, checkpoints/rewind, auto memory, `CLAUDE.md`/`AGENTS.md`, session JSONL transcripts.
- **Surfaces:** terminal, desktop, VS Code/JetBrains, web, GitHub Actions, cloud VMs, self-hosted environments, Remote Control.

---

## 2) At a glance

| Dimension | KS Agent | OpenCode V2 | Claude Code |
|---|---|---|---|
| Maker | ks warrior (this repo) | OpenCode team | Anthropic |
| Open source | Yes (this repo) | Yes | No (closed CLI; open ecosystem docs) |
| Primary UI | Web app (desktop + mobile browser) | TUI + desktop + web | Terminal + desktop + IDE + web |
| Self-host server | Yes, single Go binary + Rust engine | Yes, `opencode serve` / Docker | Partial: self-hosted environments exist, but model is Anthropic cloud |
| Model lock-in | None — any OpenAI-compatible | None — pluggable/BYOK | Yes — Claude models |
| Local history | SQLite (WAL) | Sessions/DB + transcripts | Local JSONL under `~/.claude/projects/` |
| Streaming | SSE with stop/continue/auto-retry | Yes | Yes |
| Subagents | Yes: roles, parallel, delegator, persisted records | Yes: background subagents/tasks | Yes: custom subagents, background, max turns |
| Live preview proxy | Yes, built-in `/preview/<projectId>/` | Browser pane / dev server, not a first-class project preview proxy like KS | Not built-in; use shell/browser tools |
| Terminal in UI | Yes, PTY + xterm + WebSocket | Yes, terminal-first | Yes, shell tool |
| Skills | Yes, `.ks-agent/skills/` | Yes | Yes, `.claude/skills/` |
| MCP | Yes: stdio/http/sse | Yes | Yes |
| LSP | Yes, managed entries; diagnostics currently a compatibility stub | Yes / plugin-based | Code intelligence plugins |
| Git tools | Yes, native git tools + shell | Yes | Yes |
| Checkpoints/rewind | No built-in file checkpoint/rewind | Worktrees help isolate changes | Yes, checkpoints + `/rewind` |
| Permission/governance | Project path jail for shell; no fine-grained permission policy UI | Permissions/hooks policy, worktrees | Mature: permission modes, allow rules, hooks, sandboxed Bash |
| Cloud/background workers | No | Automations/background tasks | Cloud VMs, GitHub Actions, scheduled jobs |
| Mobile/phone usable | Yes, responsive web UI | Web app now supports more mobile browsers | Remote Control / web surfaces, but not a self-hosted phone-first UI |
| Cost model | Free tool + your model/API cost | Free tool + your model/API cost | Anthropic plan or API pay-go |

---

## 3) Honest score board (0–100)

> **These are subjective, evidence-weighted marks, not benchmark results.** They reflect current public docs and this repo’s code as of 2026-12-20. A 5-point difference is noise; a 15-point difference is a real gap. No tool is “perfect.”

### 3.1 Weighted categories

| Category | Weight | KS Agent | OpenCode V2 | Claude Code |
|---|---:|---:|---:|---:|
| Model flexibility / BYOK | 15 | 14 | 14 | 6 |
| Self-host & privacy | 15 | 14 | 12 | 8 |
| UI & mobile access | 10 | 9 | 8 | 8 |
| Agent orchestration / subagents | 15 | 12 | 13 | 14 |
| Tooling & code operations | 10 | 8 | 9 | 9 |
| Verification & governance | 10 | 6 | 7 | 9 |
| Extensibility (skills/MCP/LSP/plugins) | 10 | 7 | 10 | 10 |
| Preview / terminal / dev loop | 5 | 5 | 4 | 4 |
| Cost efficiency | 5 | 5 | 5 | 2 |
| Maturity & ecosystem | 5 | 3 | 5 | 5 |
| **Total** | **100** | **83** | **87** | **75** |

### 3.2 Why the scores look like this

- **KS Agent 83/100** — strong local-first self-hosting, any-model support, mobile web UI, built-in preview/PTY, and engine-enforced Delegator mode. Loses marks for missing checkpoints/rewind, hooks, semantic search, Docker/worktree isolation, plugin marketplace, and a young solo-project ecosystem.
- **OpenCode V2 87/100** — strong open-source ecosystem, terminal/desktop/web surfaces, background subagents, worktrees, automations, hooks/permissions, and active releases. Loses marks for not being a self-hosted project workspace with a first-class preview proxy, and for configuration complexity.
- **Claude Code 75/100** — strongest reasoning/orchestration and best governance primitives (permissions, hooks, checkpoints, sandboxed Bash). Loses heavily on model lock-in (Claude only), closed harness, cost, and not being local-first/self-hosted in the same way.

### 3.3 Persona-adjusted totals

The “best” tool depends on what you optimize for. These are the same tools, re-weighted:

| Persona | KS Agent | OpenCode V2 | Claude Code |
|---|---:|---:|---:|
| **Self-host / BYO / phone** | 90 | 86 | 60 |
| **Terminal / ecosystem / plugins** | 74 | 92 | 82 |
| **Frontier reasoning / governance** | 70 | 80 | 92 |
| **Cheap daily driver / local model** | 88 | 84 | 40 |

**Honest overall pick by category:** OpenCode V2 for ecosystem breadth, Claude Code for reasoning/governance, KS Agent for self-hosted local-first control with enforced delegator isolation.

---

## 4) Honesty lens: what can you verify?

All three can hallucinate or claim success prematurely. The practical difference is **evidence you can inspect**.

| Evidence | KS Agent | OpenCode V2 | Claude Code |
|---|---|---|---|
| Persistent message/tool history | Yes, SQLite messages + run events + subagent records | Yes, session transcripts + tool calls | Yes, JSONL transcripts |
| Subagent reports persisted | Yes, `subagent_records` with summary + context summary + tool events | Yes, task/subagent results in session state | Yes, subagent output + task list/panel |
| Run event stream | Yes, SSE events, tool_start/tool_end, subagent events | Yes, event streams + SDK | Yes, session stream + transcripts |
| File-change safety | Project jail for shell; no snapshot/rewind | Worktrees isolate changes; no built-in rewind like Claude | Checkpoints + rewind |
| Deterministic enforcement | Prompt-level delegator restrictions + engine tool rejection; no hook system | Hooks/permissions policy | Hooks can run deterministic code at lifecycle points |
| Audit of “did it actually run?” | Tool events + shell output + git state | Tool calls + shell output + worktrees | Tool calls + shell output + checkpoints + hooks |
| Model claims vs reality gap | Still model-dependent; verify with tests/git | Still model-dependent; verify with tests/worktrees | Still model-dependent; verify with tests/checkpoints/hooks |

**Honest conclusion:** none of these tools is inherently “honest.” They differ in how much you can see and enforce:

- **KS Agent** gives you a local, inspectable record of runs and subagents, and the engine rejects direct coding tool calls in Delegator mode. It does not yet have a checkpoint/rewind system or a hook engine.
- **OpenCode V2** gives you open-source visibility, worktrees, hooks/permissions, and a large plugin surface. Verification still depends on the model and the checks you run.
- **Claude Code** gives the most mature governance primitives: permissions, hooks, checkpoints, subagents, and cloud/CI surfaces. It is also the most locked-in and closed.

---

## 5) Feature matrix

Legend: ✅ native · 🔶 partial / needs setup · ❌ no · — n/a

| Feature | KS Agent | OpenCode V2 | Claude Code |
|---|---|---|---|
| Any OpenAI-compatible provider | ✅ | ✅ | ❌ Claude only |
| Offline / local model (Ollama etc.) | ✅ | ✅ | ❌ |
| Streaming + stop/resume | ✅ | ✅ | ✅ |
| Auto-retry with backoff | ✅ configurable | 🔶 provider-level | ✅ retry/fallback models |
| Plans / task reports | ✅ persisted plans + run reports | 🔶 via prompts/tasks | 🔶 via prompts/plan mode |
| Tool calls (read/write/edit/shell/grep/glob) | ✅ | ✅ | ✅ |
| Ask question (blocking) | ✅ | ✅ question/form UI | ✅ |
| Live preview window | ✅ one per project, proxied | 🔶 browser/dev server | ❌ not built-in |
| Real PTY terminal | ✅ per project | ✅ terminal-first | ✅ shell tool |
| Subagents / parallel | ✅ roles + parallel + delegator | ✅ background subagents/tasks | ✅ subagents + background + max turns |
| Delegator mode (main agent cannot code) | ✅ engine-enforced | ❌ not a first-class mode | ❌ not a first-class mode |
| Codebase search | ✅ grep/glob/find/tree | ✅ grep/glob + plugins | ✅ grep/glob + plugins |
| Semantic/vector search | ❌ not in current tree | 🔶 via plugins/MCP | 🔶 via plugins/MCP |
| Git integration | ✅ native tools | ✅ | ✅ |
| Checkpoints / rewind | ❌ | 🔶 worktrees | ✅ |
| Hooks / deterministic rules | ❌ prompt-level only | ✅ hooks/permissions | ✅ hooks |
| Skills | ✅ | ✅ | ✅ |
| MCP | ✅ stdio/http/sse | ✅ | ✅ |
| LSP | 🔶 managed, diagnostics stub | ✅ / plugins | ✅ code intelligence plugins |
| Plugins / marketplace | ❌ not in current tree | ✅ plugins + GUI SDK | ✅ plugins + marketplaces |
| Mobile / phone usable | ✅ responsive web | ✅ web app (modern browsers) | 🔶 web/Remote Control |
| Self-host + SQLite persistence | ✅ | 🔶 serve/Docker, sessions | 🔶 local CLI, cloud model |
| Cloud/background workers | ❌ | ✅ automations | ✅ cloud VMs/Actions |
| Untrusted-code sandbox | ❌ no Docker jail in current tree | 🔶 worktrees/sandbox options | ✅ sandboxed Bash tool |

---

## 6) Strengths and weaknesses (honest)

### KS Agent

**Strengths**

- Truly local-first: Go server + Rust engine + React UI, SQLite persistence, one port.
- Any OpenAI-compatible model, including Ollama; no model lock-in.
- Phone-friendly responsive web UI.
- Built-in live preview proxy and preview window; selected-element prompts.
- Real PTY terminal per project.
- Delegator mode is engine-enforced: main agent only gets `ask_question` + `delegate_task`; direct coding tool calls are rejected.
- Subagent records, tool history, context-handoff summaries, max steps, and parallel limits are persisted.
- Project-path jail for shell commands; keys stored server-side and masked.
- Simple self-host: `bash scripts/build.sh`, `bash retest.sh`.

**Weaknesses**

- No built-in file checkpoints or rewind; recovery relies on git.
- No hook system for deterministic enforcement; delegator restrictions are prompt + engine tool filtering.
- No semantic/vector code search in the current Go/Rust tree.
- No Docker jail or worktree isolation per subagent yet.
- LSP diagnostics are a compatibility stub.
- Single-tenant by default; put auth/TLS in front for multi-user.
- No cloud PR worker or scheduled background fleet.

### OpenCode V2

**Strengths**

- Open source, fast terminal TUI, plus desktop and web surfaces.
- Huge plugin/model ecosystem; BYOK and custom providers.
- Background subagents/tasks, worktrees, automations, Code Mode.
- Mature hooks/permissions and plugin/SDK contracts.
- Active release cadence (v2.6.x in Dec 2026).
- Web app now works on Safari, Firefox, Chrome/Edge and modern iOS.

**Weaknesses**

- Not a self-hosted project workspace with a first-class live preview proxy like KS Agent.
- Terminal-first; phone use is web-app dependent, not a dedicated mobile UX.
- More moving parts (plugins, desktop, web, MCP) to configure.
- Open ecosystem means quality varies by plugin.

### Claude Code

**Strengths**

- Strongest public reasoning/orchestration reputation on large codebases.
- Mature agentic loop: gather context → act → verify.
- Best governance primitives: permission modes, allow rules, hooks, checkpoints/rewind.
- Subagents with own context windows, background execution, max turns, resumable partials.
- Skills, MCP, plugins, hooks, Agent SDK, headless CLI, GitHub Actions, cloud VMs.
- Auto memory and `CLAUDE.md`/`AGENTS.md` project instructions.

**Weaknesses**

- Anthropic-only; no BYOK or local model.
- Closed CLI; you do not own the harness source.
- Cost can be high at scale; plans/API pay-go.
- Not local-first self-hosted in the same way as KS Agent.
- No built-in live preview proxy; you wire preview yourself.

---

## 7) When to choose what

| Scenario | Best pick | Runner-up |
|---|---|---|
| Self-host on VPS, use from laptop + phone, any model | **KS Agent** | OpenCode + SSH |
| Live terminal all day, lowest latency, plugin ecosystem | **OpenCode V2** | Claude Code |
| Huge refactor, need deep reasoning and governance | **Claude Code** | KS Agent / OpenCode |
| Delegator mode where main agent must not code | **KS Agent** | — |
| Subagent fan-out with persisted records | **KS Agent** | OpenCode / Claude Code |
| Untrusted code, need sandbox | **Claude Code** sandboxed Bash | OpenCode worktrees |
| Cheapest daily driver with local model | **KS Agent + Ollama** | OpenCode + Ollama |
| CI / scheduled background jobs | **Claude Code** Actions | OpenCode automations |
| Git-heavy pair programming | **Aider** (outside this comparison) | Claude Code |
| IDE-native inline completion | **Cursor/Copilot** (outside this comparison) | — |

Mix-and-match is normal: **KS Agent** for self-hosted orchestration + **Claude Code** for deep reasoning + **OpenCode** for terminal/plugin work. Git is the sync layer.

---

## 8) Methodology & honesty note

- **KS Agent** facts are checked against this repo’s current tree: `README.md`, `internal/agentrunner/runner.go`, `engine/src/agent.rs`, `engine/src/tools.rs`, `internal/httpapi/`, `web/src/`. Claims from the old `nodejs-backup/old/vs.md` (Node/Hono implementation, vector search, Docker jail, IDE ghost text, VS Code extension) are **not** carried over unless present in the current Go/Rust tree. They are not.
- **OpenCode V2** facts are from `opencode.ai/changelog` (v2.6.5, 2026-12-19) and `opencode.ai/docs`.
- **Claude Code** facts are from `code.claude.com/docs` (How Claude Code works, sub-agents, permissions, checkpoints, what’s new).
- The §3 score board is subjective and evidence-weighted, not a benchmark. It uses rounded 0–100 marks to make tradeoffs explicit; do not treat 3–5 point gaps as meaningful. Persona-adjusted totals (§3.3) matter more than the single overall number.
- Features move fast. Re-verify before purchase/deploy.

---

*Written for builders who want to know what an agent actually did, not just what it claims it did.*
