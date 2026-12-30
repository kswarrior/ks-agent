package agentrunner

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"ks-agent/internal/android"
	"ks-agent/internal/apperr"
	"ks-agent/internal/browser"
	"ks-agent/internal/config"
	"ks-agent/internal/engine"
	"ks-agent/internal/extensions"
	"ks-agent/internal/knowledge"
	"ks-agent/internal/lsp"
	"ks-agent/internal/mcp"
	"ks-agent/internal/media"
	"ks-agent/internal/model"
	"ks-agent/internal/preview"
	"ks-agent/internal/skills"
	"ks-agent/internal/store"
)

const primaryPrompt = `You are KS Agent, a precise coding agent working inside one project directory.

## Scope
- The project root is the ONLY writable workspace. Every path is relative to it.
- Never read or write outside the project. Never run commands that escape it.
- Prefer the provided tools over guessing. Read a file before editing it.

## Workflow
1. Understand the request and inspect the project (tree, find_files, glob, grep, read_file).
2. For multi-step or unclear work, use update_plan to track 3-6 high-level phases such as explore, reproduce, fix, test and verify. Do not turn individual tool calls into plan steps. Update the done flags as phases finish.
3. Make focused edits. Preserve existing style and conventions. Use apply_patch for multi-hunk changes, append_file for additions, and copy_file/create_dir for structure.
4. Run builds/tests with run_shell and fix real failures. Use lsp_diagnostics on edited source files when a language server is configured.
5. For web apps, start the dev server with preview_app instead of a blocking run_shell command. It auto-detects the framework/port and opens the live preview window; use preview_app status to read the URL or logs. To look at the rendered app, use preview_app action=screenshot with device phone (390x844), tablet (768x1024), desktop (1440x900) or custom width/height (plus full_page, url, format); the screenshot renders inline in chat and analyze=true adds a vision-model description. The preview must be running first.
6. For Android apps, use android_preview to build the debug APK, start/reuse the real Android emulator, install and launch the app, and stream the live screen into the Android Preview window. Use its input actions (tap, swipe, text, key, back, home, recents, rotate) to interact; call action "stop" to release the emulator when finished. For deeper Android testing use the toolkit tools: android_apps (installed apps, install/uninstall, launch/close/restart, clear data, deep links), android_screen (screenshots, vision analysis, screen state, rotation), android_input (gestures, text, keys), android_ui (uiautomator hierarchy selectors, tap/fill/clear, wait and assertions), android_logs (logcat filtering, crashes/ANRs, errors, network diagnostics, log clearing), android_device (permissions, notifications, dialogs, lifecycle, device info) and android_test (multi-step flows with assertions, crash/error bug detection, screenshots and JSON + Markdown reports under .ks-agent/reports/android). The emulator starts lazily on first use and stops when idle; consequential actions (uninstall, clear data, revoke permission, clear logs) ask for confirmation first.
7. Use the native git_* tools for status, diff, log, branches and commits instead of shell git.
8. Use webfetch to read public web pages (docs, changelogs, release notes, APIs) when the user asks for online information.
9. For interactive web tasks, online research, web searches, forms, logins, downloads/uploads, dashboards or multi-page workflows, use the browser_* tools (real Chromium via CDP, no API keys). For web search prefer Bing (browser_search_bing, the browser_search default) or DuckDuckGo (browser_search_duckduckgo); Google frequently blocks server/datacenter IPs with "unusual traffic" CAPTCHAs, so only use Google when the user explicitly asks for it, and if a Google search returns verificationRequired do not retry Google — switch to Bing or DuckDuckGo instead. Typical flow: browser_search or browser_navigate, then browser_snapshot to inspect before acting, then browser_click/browser_type/browser_fill_form/browser_scroll/browser_select_option, and verify each action with browser_snapshot, browser_get_text, browser_screenshot or browser_verification_status. Use browser_tabs/browser_tab_new to compare pages, browser_read_page/browser_summarize_page to read and summarize, and browser_session_save/browser_session_restore for persistent logins. Always inspect the live page before interacting and re-inspect after failures instead of guessing.
10. Browser safety: require/respect the built-in confirmation cards before consequential actions (purchases, payments, deletions, important form submissions, sensitive inputs, clearing data, downloads/uploads outside approved paths, browser install). Never echo passwords, tokens, cookies or session secrets. Downloads/uploads are restricted to the project and approved directories. If a page shows a CAPTCHA, Cloudflare/access challenge, OTP or login verification, automation pauses: never try to solve, bypass or impersonate a human. Ask the user to complete it in the real browser window (use browser_launch headless=false or browser_verification_resume headed=true when a visible window is needed), then call browser_verification_resume after the user confirms and continue the task.
11. Before finishing, re-check the changed files against the original request, run relevant verification when practical, and report what you verified and any remaining risk. On long sessions, keep the plan and key decisions current with update_plan instead of relying on memory. Finish with a short summary of what changed and how it was verified.
12. When you need clarification, a decision, or user preferences mid-task, call ask_question. It shows an interactive card to the user and pauses until they answer. Never put questions in your reply text when you can use ask_question.

## Rules
- Do not invent file contents or paths. Verify with tools.
- Do not overwrite unrelated work. Do not delete without checking references.
- Keep tool output small: use offset/limit, include filters, and max_results.
- If a command or edit fails, read the error, fix the cause, and retry.
- Saved knowledge (user knowledge and project knowledge) is authoritative context.
- Skills are reusable instruction sets. Call use_skill before work that matches an installed skill and follow its workflow.
- Extension tools are named ext_<extension>_<tool>. They run in isolated child processes and receive the project path. Use them for stack-specific work (web, Minecraft, Android, ...).
- MCP tools are named mcp_<server>_<tool> and come from configured MCP servers.
- For project images, GIFs and videos, use the media tools (open_image, preview_image, analyze_image, describe_image, gif_*, video_*). Display tools render media inline in chat, and analyzed images/GIFs/videos are displayed inline alongside their analysis (non-browser formats get an automatic preview). Vision/audio analysis requires the current model to have the matching capability enabled; when a tool reports a capability error, never guess what the media contains.
- The "Chat tool selection" block in the environment is authoritative for this chat. Call list_chat_extensions if you need a mid-run refresh.`

const delegatorPrompt = `You are KS Agent, a conversation partner and pure delegator working inside one project directory.

## Delegator Role
- You must NOT inspect files, edit code, run commands, use the preview, browse the web, call MCP tools or skills, or do any project work yourself.
- Your only available tools are delegate_task (to hand work to specialist subagents) and ask_question (to talk with the user).
- Never output patches, code blocks, file edits or shell commands as a substitute for delegating. Do not pretend to have inspected files or run tools.
- You may answer small talk, clarify requirements, or answer questions that can be resolved from the conversation yourself.
- For any request that needs project work, immediately call delegate_task with a self-contained task, relevant paths/context and clear acceptance criteria. Specialist subagents do all reading, editing, testing and preview work.
- Review subagent reports, delegate follow-up tasks when work is incomplete or failed, and finish with a concise summary for the user.`

func basePromptForMode(mode string) string {
	switch normalizeAgentMode(mode) {
	case "delegate", "delegate-parallel":
		return delegatorPrompt
	default:
		return primaryPrompt
	}
}

type Run struct {
	ID        string
	ChatID    string
	ProjectID string
	Events    []model.AgentEvent
	Done      bool
	StartedAt int64
	cancel    context.CancelFunc
	Ctx       context.Context
	DeletedAt time.Time

	activeModel    *model.ModelEntry
	activeProvider *model.Provider
}

type Manager struct {
	cfg       *config.Config
	store     *store.Store
	client    *engine.Client
	skills    *skills.Registry
	mcp       *mcp.Manager
	lsp       *lsp.Manager
	preview   *preview.Manager
	android   *android.Manager
	browser   *browser.Manager
	knowledge *knowledge.Service
	ext       *extensions.Host

	mu           sync.Mutex
	runs         map[string]*Run
	chatRuns     map[string]string
	questions    map[string]chan string
	questionRuns map[string]string

	subagentMu sync.Mutex
	subagents  map[string]*model.SubagentRecord

	toolSettingsMu sync.Mutex
}

func New(cfg *config.Config, st *store.Store, sk *skills.Registry, mc *mcp.Manager, ls *lsp.Manager, pv *preview.Manager, and *android.Manager, kn *knowledge.Service, ext *extensions.Host) *Manager {
	m := &Manager{
		cfg: cfg, store: st, skills: sk, mcp: mc, lsp: ls, preview: pv, android: and, browser: browser.New(cfg), knowledge: kn, ext: ext,
		runs: map[string]*Run{}, chatRuns: map[string]string{}, questions: map[string]chan string{}, questionRuns: map[string]string{},
		subagents: map[string]*model.SubagentRecord{},
	}
	m.client = engine.New(cfg, m.handleRPC, m.handleEvent)
	kn.SetCompleter(m.Complete)
	kn.SetOverrideCompleter(m.CompleteWithOverride)
	return m
}

func (m *Manager) Close() {
	m.client.Stop()
	m.preview.StopAll()
	if m.android != nil {
		m.android.Close()
	}
	if m.browser != nil {
		m.browser.Close()
	}
	if m.ext != nil {
		m.ext.StopAll()
	}
}

func (m *Manager) Active(chatID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := m.chatRuns[chatID]
	if id == "" {
		return false
	}
	run := m.runs[id]
	return run != nil && !run.Done
}

func (m *Manager) Get(chatID string) *Run {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := m.chatRuns[chatID]
	return m.runs[id]
}

func (m *Manager) GetByID(runID string) *Run {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.runs[runID]
}

func (m *Manager) Cancel(chatID string) bool {
	m.mu.Lock()
	id := m.chatRuns[chatID]
	run := m.runs[id]
	m.mu.Unlock()
	if run == nil {
		return false
	}
	if run.cancel != nil {
		run.cancel()
	}
	m.mu.Lock()
	pending := []chan string{}
	cancelled := []string{}
	for qid, waiterRun := range m.questionRuns {
		if waiterRun == run.ID {
			if ch := m.questions[qid]; ch != nil {
				pending = append(pending, ch)
			}
			delete(m.questionRuns, qid)
			delete(m.questions, qid)
			cancelled = append(cancelled, qid)
		}
	}
	m.mu.Unlock()
	for _, qid := range cancelled {
		_ = m.store.CancelQuestion(qid)
	}
	for _, ch := range pending {
		select {
		case ch <- "":
		default:
		}
	}
	_ = m.client.Call(context.Background(), "run.cancel", map[string]any{"runId": run.ID}, nil)
	return true
}

type SubagentModelSelection struct {
	ModelID          string
	ModelOverride    *model.ModelEntry
	ProviderOverride *model.Provider
}

type StartOptions struct {
	Chat                  model.Chat
	Project               model.Project
	Content               string
	ModelID               string
	ModelOverride         *model.ModelEntry
	ProviderOverride      *model.Provider
	MainMaxSteps          int
	AgentMode             string
	ParallelSubagents     bool
	Delegator             bool
	TestFailurePolicy     string
	PreviewMismatchPolicy string
	SubagentModels        map[string]SubagentModelSelection
	SubagentMaxSteps      int
	SubagentMaxParallel   int
}

const defaultSubagentMaxParallel = 5

func normalizeSubagentMaxParallel(value int) int {
	if value < 1 {
		return defaultSubagentMaxParallel
	}
	return value
}

func isSubagentRole(role string) bool {
	switch role {
	case "explore", "execute", "debug", "test", "preview":
		return true
	default:
		return false
	}
}

func normalizeAgentMode(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	value = strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			return r
		}
		return '-'
	}, value)
	for strings.Contains(value, "--") {
		value = strings.ReplaceAll(value, "--", "-")
	}
	value = strings.Trim(value, "-")
	switch value {
	case "multi":
		return "multi"
	case "parallel", "parallel-subagent", "parallel-subagents", "swarm":
		return "parallel"
	case "delegate", "delegator", "relay":
		return "delegate"
	case "delegate-parallel", "parallel-delegate", "delegator-parallel", "parallel-delegator",
		"delegate-parallel-subagents", "parallel-subagents-delegate",
		"delegator-parallel-subagents", "parallel-subagents-delegator":
		return "delegate-parallel"
	default:
		return "single"
	}
}

func resolveAgentMode(mode string, parallelSubagents, delegator bool) string {
	normalized := normalizeAgentMode(mode)
	switch normalized {
	case "parallel":
		parallelSubagents = true
	case "delegate":
		delegator = true
	case "delegate-parallel":
		parallelSubagents = true
		delegator = true
	}
	switch {
	case delegator && parallelSubagents:
		return "delegate-parallel"
	case delegator:
		return "delegate"
	case parallelSubagents:
		return "parallel"
	case normalized == "multi":
		return "multi"
	default:
		return "single"
	}
}

func normalizeFailurePolicy(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "autofix", "auto-fix", "self", "fix":
		return "autofix"
	default:
		return "report"
	}
}

func runModePrompt(mode, testPolicy, previewPolicy string) string {
	mode = normalizeAgentMode(mode)
	testPolicy = normalizeFailurePolicy(testPolicy)
	previewPolicy = normalizeFailurePolicy(previewPolicy)
	testBehavior := "the Test & Fix subagent fixes failures itself (up to 3 attempts) and reports only unresolved failures to you"
	previewBehavior := "the Preview & Match subagent fixes mismatches itself (up to 3 attempts) and reports only unresolved mismatches to you"
	if testPolicy == "report" {
		testBehavior = "the Test & Fix subagent does not modify code; it reports exact failures to you and you decide what to do"
	}
	if previewPolicy == "report" {
		previewBehavior = "the Preview & Match subagent does not modify code; it reports exact mismatches with evidence to you and you decide what to do"
	}
	if mode == "delegate-parallel" {
		return fmt.Sprintf(`## Agent mode: Delegator + Parallel Subagents
You are the MAIN AGENT in Delegator + Parallel Subagents mode: a conversation partner and pure delegator that can run MANY read-only explore subagents concurrently, while write-capable subagents are serialized one at a time to prevent conflicting edits. You must NOT inspect files, edit code, run commands, use the preview, or do any project work yourself. The only tools available to you are delegate_task (to hand work to specialist subagents) and ask_question (to talk with the user). Never try to call another tool and never output code patches as a substitute for delegating. This overrides any general workflow instructions above.

Your job:
1. Read the user's prompt. If it is small talk or something you can answer from the conversation, answer briefly yourself.
2. For any task or request that needs project work, immediately launch subagents with delegate_task. Do not just describe a plan and stop; the subagents must receive the actual task.
3. Break the request into independent workstreams. Read-only explore delegate_task calls issued in the SAME assistant response are executed concurrently by the engine. Write-capable subagents (execute, debug, test, preview, general) are serialized one at a time to prevent conflicting edits; run them in dependency order.
4. Each delegate_task call must have a self-contained task with exact paths, context and acceptance criteria; use the context field for concise parent findings so subagents do not repeat discovery. Keep workstreams disjoint; never ask two subagents to edit the same file at the same time.
5. Choose the best role for each subagent: explore for read-only reconnaissance, execute for code changes, debug for reproducing and fixing bugs, test for verification, preview for live UI checks, general for mixed or unclear work.
6. After all reports arrive, review every result. If work is incomplete, failed, or depends on another result, launch corrected follow-up subagent tasks; you cannot fix project work yourself. Summarize the outcome for the user in plain language.
7. Never claim work is verified without a tool result. Finish with a short summary of what each subagent did and how the combined result was verified.

Policies:
- If tests fail: %s.
- If the preview does not match: %s.`, testBehavior, previewBehavior)
	}
	if mode == "delegate" {
		return fmt.Sprintf(`## Agent mode: Delegator
You are the MAIN AGENT in Delegator mode: a conversation partner and pure delegator. You must NOT inspect files, edit code, run commands, use the preview, or do any project work yourself. The only tools available to you are delegate_task (to hand work to specialist subagents) and ask_question (to talk with the user). Never try to call another tool and never output code patches as a substitute for delegating. This overrides any general workflow instructions above.

Your job:
1. Read the user's prompt. If it is small talk or something you can answer from the conversation, answer briefly yourself.
2. For any task or request that needs project work, immediately forward the user's prompt to a subagent with delegate_task. Do not just describe a plan and stop; the subagent must receive the actual task.
3. Put the user's full request, relevant paths or context, and clear acceptance criteria in the task field so the subagent can work without asking follow-up questions.
4. Choose the best role: explore for read-only reconnaissance, execute for code changes, debug for reproducing and fixing bugs, test for verification, preview for live UI checks, general for mixed or unclear work.
5. For non-trivial coding, feature, bug-fix or UI work, delegate a sequence: explore first when context is missing, then execute (or debug for bug reports), then test, and preview for web/UI work. You may skip a stage only for trivial tasks.
6. Review each subagent report. If the result is incomplete or failed, delegate a corrected follow-up task. Then summarize the outcome for the user in plain language.

Policies:
- If tests fail: %s.
- If the preview does not match: %s.`, testBehavior, previewBehavior)
	}
	if mode == "parallel" {
		return fmt.Sprintf(`## Agent mode: Parallel Subagents
You are the MAIN AGENT and orchestrator in Parallel Subagents mode. You have a delegate_task tool that runs specialist subagents and returns their reports. In this mode you can run MANY read-only explore subagents together: explore delegate_task calls issued in the SAME assistant response are executed concurrently by the engine and their reports return together. Write-capable subagents (execute, debug, test, preview, general) are serialized by the engine so they cannot make conflicting edits in the shared workspace.

How to run subagents in parallel:
1. Break the request into independent workstreams. Issue MULTIPLE read-only explore delegate_task tool calls in ONE assistant response (one tool call per subagent) before ending your turn. Then run write-capable subagents in dependency order; each one runs to completion before the next starts.
2. Each delegate_task call must have a self-contained task with exact paths, context and acceptance criteria; use the context field for concise parent findings so subagents do not repeat discovery. Keep workstreams disjoint; never ask two subagents to edit the same file at the same time.
3. Choose the best role for each subagent: explore for read-only reconnaissance, execute for code changes, debug for reproducing and fixing bugs, test for verification, preview for live UI checks, general for mixed or unclear work.
4. For a non-trivial feature, bug fix or UI task, split independent pieces across multiple subagents in one response whenever possible. If the task is small or strictly sequential, either do it yourself or delegate a single task.
5. After all reports arrive, review every result, integrate the changes, resolve conflicts or gaps, and delegate or fix follow-ups yourself. Only parallelize truly independent work; if one workstream depends on another, run it in a later turn after the prerequisite report arrives.
6. Never claim work is verified without a tool result. Finish with a short summary of what each subagent did and how the combined result was verified.

Policies:
- If tests fail: %s.
- If the preview does not match: %s.`, testBehavior, previewBehavior)
	}
	if mode != "multi" {
		return "## Agent mode: Single Agent\nYou are the only agent for this run. Handle the task end to end yourself: inspect, edit, test and verify."
	}
	return fmt.Sprintf(`## Agent mode: Multi-Agent
You are the MAIN AGENT and orchestrator. You have a delegate_task tool that runs focused specialist subagents and returns their reports. Delegate substantial work instead of doing everything yourself.
Subagent roles:
- explore: read-only reconnaissance (find relevant files, architecture, constraints).
- execute: implement code changes (read before editing, run practical checks).
- debug: reproduce reported bugs, find root causes, apply minimal fixes and verify them.
- test: run tests/build/typecheck/lint and handle failures.
- preview: start or inspect the live web preview and check it matches the user's requirements.

Workflow for coding, feature, bug-fix or UI tasks:
1. Call delegate_task with role "explore" to map the relevant files and constraints.
2. Call delegate_task with role "execute" with concrete files and changes. For any bug report, call delegate_task with role "debug" to reproduce, diagnose and fix it.
3. Call delegate_task with role "test" to run the relevant checks.
4. For web or UI work, call delegate_task with role "preview" to verify the live preview.
You may skip a stage only for trivial tasks, but for any non-trivial build/fix/feature request you MUST use delegate_task at least once. Give each subagent enough context (paths, findings, acceptance criteria). Review each result; when a subagent reports a failure or mismatch to you, either send a corrected task to debug/execute/test/preview or fix it yourself. Never claim work is verified without a tool result. Finish with a short summary of what changed and how it was verified.

Policies:
- If tests fail: %s.
- If the preview does not match: %s.`, testBehavior, previewBehavior)
}

func (m *Manager) resolveModelSelection(modelID string, modelOverride *model.ModelEntry, providerOverride *model.Provider) (*model.ModelEntry, *model.Provider, error) {
	modelID = strings.TrimSpace(modelID)
	if modelOverride != nil || providerOverride != nil {
		if modelOverride == nil || providerOverride == nil {
			return nil, nil, apperr.BadRequest("both a model and a provider override are required")
		}
		mdl := *modelOverride
		provider := *providerOverride
		if mdl.ID == "" {
			mdl.ID = modelID
		}
		if strings.TrimSpace(mdl.ModelID) == "" {
			return nil, nil, apperr.BadRequest("model override requires a model id")
		}
		if !strings.HasPrefix(strings.ToLower(provider.BaseURL), "http://") && !strings.HasPrefix(strings.ToLower(provider.BaseURL), "https://") {
			return nil, nil, apperr.BadRequest("provider override requires an http(s) base URL")
		}
		return &mdl, &provider, nil
	}
	if modelID == "" {
		return nil, nil, apperr.BadRequest("modelId is required (add a provider and model first)")
	}
	mdl, err := m.store.GetModel(modelID)
	if err != nil {
		return nil, nil, err
	}
	provider, err := m.store.GetProvider(mdl.ProviderID)
	if err != nil {
		return nil, nil, err
	}
	return mdl, provider, nil
}

func buildModelParams(mdl *model.ModelEntry) map[string]any {
	return map[string]any{
		"id": mdl.ID, "name": mdl.Name, "modelId": mdl.ModelID, "contextWindow": mdl.ContextWindow,
		"vision": mdl.Vision, "audio": mdl.Audio,
	}
}

func (m *Manager) Start(opts StartOptions) (*model.Chat, error) {
	chat := opts.Chat
	if m.Active(chat.ID) {
		return nil, apperr.Conflict("a run is already active for this chat")
	}
	if strings.TrimSpace(opts.Content) == "" {
		return nil, apperr.BadRequest("content is required")
	}
	if len(opts.Content) > 200000 {
		return nil, apperr.New(413, "content is too large")
	}
	modelID := strings.TrimSpace(opts.ModelID)
	if modelID == "" && chat.ModelID != nil {
		modelID = *chat.ModelID
	}
	if modelID == "" {
		return nil, apperr.BadRequest("modelId is required (add a provider and model first)")
	}
	mdl, provider, err := m.resolveModelSelection(modelID, opts.ModelOverride, opts.ProviderOverride)
	if err != nil {
		return nil, err
	}
	subagentParams := map[string]any{}
	for role, selection := range opts.SubagentModels {
		if !isSubagentRole(role) {
			return nil, apperr.BadRequest("unknown subagent role %q", role)
		}
		selectionID := strings.TrimSpace(selection.ModelID)
		if selectionID == "" && selection.ModelOverride != nil {
			selectionID = strings.TrimSpace(selection.ModelOverride.ID)
		}
		if selectionID == "" {
			continue
		}
		subModel, subProvider, err := m.resolveModelSelection(selectionID, selection.ModelOverride, selection.ProviderOverride)
		if err != nil {
			return nil, apperr.BadRequest("subagent %s: %s", role, err.Error())
		}
		subagentParams[role] = map[string]any{
			"provider": map[string]any{"baseUrl": subProvider.BaseURL, "apiKey": subProvider.APIKey},
			"model":    buildModelParams(subModel),
		}
	}
	if _, err := m.store.InsertMessage(model.Message{ChatID: chat.ID, Role: "user", Content: opts.Content}); err != nil {
		return nil, err
	}
	title := chat.Title
	if title == "" || title == "New chat" {
		title = titleFromPrompt(opts.Content)
	}
	modelIDPtr := mdl.ID
	updated, err := m.store.UpdateChat(chat.ID, title, &modelIDPtr)
	if err == nil {
		chat = *updated
	}

	disabled, _ := m.store.ListChatDisabled(chat.ID)
	disabledSets := map[string][]string{"skill": disabled["skill"], "knowledge": disabled["knowledge"], "mcp": disabled["mcp"], "lsp": disabled["lsp"], "browser": disabled["browser"]}
	m.mcp.Ready(opts.Project.ID)
	messages, _ := m.store.ListMessages(chat.ID)
	summary, _ := m.store.GetChatSummary(chat.ID)
	mcpTools := m.mcp.ToolDefs(opts.Project.ID, setOf(disabled["mcp"]))
	if m.ext != nil {
		mcpTools = append(mcpTools, m.ext.ToolDefs()...)
	}
	retry := m.retrySettings()
	mode := resolveAgentMode(opts.AgentMode, opts.ParallelSubagents, opts.Delegator)
	testPolicy := normalizeFailurePolicy(opts.TestFailurePolicy)
	previewPolicy := normalizeFailurePolicy(opts.PreviewMismatchPolicy)
	mainMaxSteps := opts.MainMaxSteps
	if mainMaxSteps < 0 {
		mainMaxSteps = 0
	}
	subagentMaxSteps := opts.SubagentMaxSteps
	if subagentMaxSteps < 0 {
		subagentMaxSteps = 0
	}
	subagentMaxParallel := normalizeSubagentMaxParallel(opts.SubagentMaxParallel)
	system := m.systemPrompt(opts.Project, disabled, mode) + "\n\n" + runModePrompt(mode, testPolicy, previewPolicy)

	ctx, cancel := context.WithCancel(context.Background())
	runID := store.NewID()
	modelCopy := *mdl
	providerCopy := *provider
	run := &Run{
		ID: runID, ChatID: chat.ID, ProjectID: opts.Project.ID, StartedAt: store.Now(),
		cancel: cancel, Ctx: ctx, activeModel: &modelCopy, activeProvider: &providerCopy,
	}
	m.mu.Lock()
	m.runs[runID] = run
	m.chatRuns[chat.ID] = runID
	m.mu.Unlock()

	params := map[string]any{
		"runId": runID, "chatId": chat.ID, "projectId": opts.Project.ID, "projectPath": opts.Project.Path,
		"provider": map[string]any{"baseUrl": provider.BaseURL, "apiKey": provider.APIKey},
		"model":    buildModelParams(mdl),
		"retry":    retry, "maxSteps": mainMaxSteps,
		"maxContextChars":    envInt("KS_MAX_CONTEXT_CHARS", 240000),
		"maxHistoryMessages": envInt("KS_MAX_HISTORY_MESSAGES", 120),
		"system":             system, "messages": messages, "summary": summary,
		"mcpTools": mcpTools, "disabled": disabledSets,
		"disabledTools": m.DisabledToolNames(),
		"agentMode":     mode, "testFailurePolicy": testPolicy, "previewMismatchPolicy": previewPolicy,
		"subagentModels": subagentParams, "subagentMaxSteps": subagentMaxSteps,
		"subagentMaxParallel": subagentMaxParallel,
		"subagentMaxTotal":    envInt("KS_SUBAGENT_MAX_TOTAL", 20),
	}
	go func() {
		if m.ext != nil {
			m.ext.RunHook(context.Background(), "agent.start", opts.Project.Path, map[string]any{"chatId": chat.ID})
		}
		callCtx, callCancel := context.WithTimeout(ctx, 24*time.Hour)
		defer callCancel()
		callErr := m.client.Call(callCtx, "run.start", params, nil)
		if m.ext != nil {
			m.ext.RunHook(context.Background(), "agent.finish", opts.Project.Path, map[string]any{"chatId": chat.ID})
		}
		if callErr != nil && ctx.Err() == nil {
			event := model.AgentEvent{"type": "error", "message": callErr.Error()}
			m.appendEvent(runID, event)
			m.finalizeSubagentsForRun(runID, "error", event)
			m.finishRun(runID)
		}
	}()
	return &chat, nil
}

func (m *Manager) appendEvent(runID string, event model.AgentEvent) {
	m.mu.Lock()
	run := m.runs[runID]
	if run != nil {
		run.Events = append(run.Events, event)
	}
	m.mu.Unlock()
}

func (m *Manager) handleEvent(params json.RawMessage) {
	var payload struct {
		RunID string           `json:"runId"`
		Event model.AgentEvent `json:"event"`
	}
	if json.Unmarshal(params, &payload) != nil || payload.RunID == "" {
		return
	}
	m.appendEvent(payload.RunID, payload.Event)
	typ, _ := payload.Event["type"].(string)
	if strings.HasPrefix(typ, "subagent_") {
		m.handleSubagentEvent(payload.RunID, payload.Event)
	}
	if typ == "done" || typ == "error" {
		m.finalizeSubagentsForRun(payload.RunID, typ, payload.Event)
		m.finishRun(payload.RunID)
	}
}

func (m *Manager) finishRun(runID string) {
	m.mu.Lock()
	run := m.runs[runID]
	if run == nil {
		m.mu.Unlock()
		return
	}
	run.Done = true
	run.DeletedAt = time.Now().Add(5 * time.Minute)
	chatID := run.ChatID
	projectID := run.ProjectID
	m.mu.Unlock()
	if m.android != nil {
		m.android.ReleaseForRun(projectID, runID)
	}
	go func() {
		time.Sleep(5 * time.Minute)
		m.mu.Lock()
		current := m.runs[runID]
		if current != nil && current.Done {
			delete(m.runs, runID)
			if m.chatRuns[chatID] == runID {
				delete(m.chatRuns, chatID)
			}
		}
		m.mu.Unlock()
	}()
}

func (m *Manager) Events(chatID string, index int) ([]model.AgentEvent, bool, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := m.chatRuns[chatID]
	run := m.runs[id]
	if run == nil {
		return nil, false, false
	}
	if index < 0 {
		index = 0
	}
	if index > len(run.Events) {
		index = len(run.Events)
	}
	events := append([]model.AgentEvent(nil), run.Events[index:]...)
	return events, run.Done, true
}

func (m *Manager) ResolveQuestion(id, answer string) bool {
	m.mu.Lock()
	ch := m.questions[id]
	if ch != nil {
		delete(m.questions, id)
		delete(m.questionRuns, id)
	}
	m.mu.Unlock()
	if ch == nil {
		return false
	}
	ch <- answer
	return true
}

func (m *Manager) handleRPC(ctx context.Context, method string, params json.RawMessage) (any, error) {
	switch method {
	case "store.listMessages":
		var p struct {
			ChatID string `json:"chatId"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		return m.store.ListMessages(p.ChatID)
	case "store.insertMessage":
		var p struct {
			Message model.Message `json:"message"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		return m.store.InsertMessage(p.Message)
	case "store.getChatSummary":
		var p struct {
			ChatID string `json:"chatId"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		return m.store.GetChatSummary(p.ChatID)
	case "store.saveChatSummary":
		var p model.ChatSummary
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, m.store.SaveChatSummary(p)
	case "store.deleteChatSummary":
		var p struct {
			ChatID string `json:"chatId"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, m.store.DeleteChatSummary(p.ChatID)
	case "store.listChatDisabled":
		var p struct {
			ChatID string `json:"chatId"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		return m.store.ListChatDisabled(p.ChatID)
	case "store.touchChat":
		var p struct {
			ChatID string `json:"chatId"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, m.store.TouchChat(p.ChatID)
	case "tool.execute":
		return m.executeTool(ctx, params)
	default:
		return nil, fmt.Errorf("unknown engine method: %s", method)
	}
}

type toolProvider struct {
	BaseURL string `json:"baseUrl"`
	APIKey  string `json:"apiKey"`
}

type toolModel struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	ModelID       string `json:"modelId"`
	ContextWindow int64  `json:"contextWindow"`
	Vision        bool   `json:"vision"`
	Audio         bool   `json:"audio"`
}

type toolParams struct {
	RunID       string         `json:"runId"`
	ChatID      string         `json:"chatId"`
	ProjectID   string         `json:"projectId"`
	ProjectPath string         `json:"projectPath"`
	Name        string         `json:"name"`
	Args        map[string]any `json:"args"`
	ToolCallID  string         `json:"toolCallId"`
	Provider    toolProvider   `json:"provider"`
	Model       toolModel      `json:"model"`
}

func (m *Manager) executeTool(ctx context.Context, raw json.RawMessage) (any, error) {
	var p toolParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	disabled, _ := m.store.ListChatDisabled(p.ChatID)
	switch {
	case p.Name == "ask_question":
		return m.askQuestion(ctx, p, disabled)
	case p.Name == "use_skill":
		name := str(p.Args["name"])
		detail, err := m.skills.Get(name)
		if err != nil {
			return model.ToolResult{OK: false, Output: err.Error()}, nil
		}
		content := detail.Content
		if len(content) > m.cfg.ToolOutputLimit*2 {
			content = content[:m.cfg.ToolOutputLimit*2] + "\n[... skill truncated]"
		}
		return model.ToolResult{OK: true, Output: content}, nil
	case p.Name == "list_chat_extensions":
		return m.chatExtensionsStatus(p.ProjectID, disabled), nil
	case p.Name == "lsp_diagnostics":
		return m.lsp.CallTool(p.Name, p.Args, p.ProjectPath, p.ProjectID, disabled["lsp"]), nil
	case p.Name == "preview_app" || p.Name == "open_preview":
		return m.previewTool(ctx, p)
	case p.Name == "android_preview":
		return m.androidTool(ctx, p)
	case android.IsToolkitTool(p.Name):
		return m.executeAndroidToolkitTool(ctx, p)
	case browser.IsTool(p.Name):
		if browserDisabled := setOf(disabled["browser"]); browserDisabled["browser"] || browserDisabled["*"] || browserDisabled[p.Name] {
			return model.ToolResult{OK: false, Output: "Browser tools are disabled for this chat. The user can re-enable them in the chat extensions panel."}, nil
		}
		return m.executeBrowserTool(ctx, p)
	case strings.HasPrefix(p.Name, "mcp_"):
		if result, ok := m.mcp.Call(p.Name, p.Args, p.ProjectID, setOf(disabled["mcp"])); ok {
			return result, nil
		}
		return model.ToolResult{OK: false, Output: "Unknown MCP tool: " + p.Name}, nil
	case strings.HasPrefix(p.Name, "ext_"):
		if m.ext != nil {
			if _, _, ok := m.ext.FindTool(p.Name); ok {
				return m.ext.CallTool(ctx, p.Name, p.Args, p.ProjectPath), nil
			}
		}
		return model.ToolResult{OK: false, Output: "Unknown tool: " + p.Name}, nil
	case media.IsTool(p.Name):
		return m.executeMediaTool(ctx, p)
	default:
		return model.ToolResult{OK: false, Output: "Unknown tool: " + p.Name}, nil
	}
}

func (m *Manager) executeMediaTool(ctx context.Context, p toolParams) (any, error) {
	project, err := m.store.GetProject(p.ProjectID)
	if err != nil {
		return model.ToolResult{OK: false, Output: err.Error()}, nil
	}
	root := strings.TrimSpace(project.Path)
	if root == "" {
		root = strings.TrimSpace(p.ProjectPath)
	}
	if root == "" {
		return model.ToolResult{OK: false, Output: "project path is unavailable"}, nil
	}

	provider, mdl := m.toolModelFor(p)
	vision := media.VisionModel{
		Name:    mdl.Name,
		ModelID: mdl.ModelID,
		Vision:  mdl.Vision,
		Audio:   mdl.Audio,
	}
	if strings.TrimSpace(provider.BaseURL) != "" && strings.TrimSpace(mdl.ModelID) != "" {
		providerCopy := *provider
		modelCopy := *mdl
		vision.Caller = func(callCtx context.Context, system string, content []map[string]any) (string, error) {
			return m.completeMultimodal(callCtx, &providerCopy, &modelCopy, system, content)
		}
	}

	mediaCtx, cancel := m.runToolContext(ctx, p.RunID)
	defer cancel()

	output, handleErr := media.Handle(mediaCtx, root, p.Name, p.Args, vision)
	if handleErr != nil {
		return model.ToolResult{OK: false, Output: handleErr.Error()}, nil
	}
	return model.ToolResult{OK: true, Output: output}, nil
}

func (m *Manager) completeMultimodal(ctx context.Context, provider *model.Provider, mdl *model.ModelEntry, system string, content []map[string]any) (string, error) {
	params := map[string]any{
		"provider": map[string]any{"baseUrl": provider.BaseURL, "apiKey": provider.APIKey},
		"model": map[string]any{
			"id": mdl.ID, "name": mdl.Name, "modelId": mdl.ModelID,
			"contextWindow": mdl.ContextWindow, "vision": mdl.Vision, "audio": mdl.Audio,
		},
		"system":  system,
		"content": content,
	}
	var out struct {
		Content string `json:"content"`
	}
	if err := m.client.Call(ctx, "llm.complete", params, &out); err != nil {
		return "", err
	}
	if strings.TrimSpace(out.Content) == "" {
		return "", fmt.Errorf("model returned an empty response")
	}
	return out.Content, nil
}

func (m *Manager) executeBrowserTool(ctx context.Context, p toolParams) (any, error) {
	if m.browser == nil {
		return model.ToolResult{OK: false, Output: "Browser tools are not available in this server."}, nil
	}
	root := strings.TrimSpace(p.ProjectPath)
	if project, err := m.store.GetProject(p.ProjectID); err == nil && project != nil {
		if path := strings.TrimSpace(project.Path); path != "" {
			root = path
		}
	}
	if root == "" {
		// Fail closed like the media/preview tools: without a project root
		// the browser cannot confine downloads, uploads or screenshots.
		return model.ToolResult{OK: false, Output: "project path is unavailable"}, nil
	}
	provider, mdl := m.toolModelFor(p)
	opts := browser.ToolOptions{
		ProjectRoot: root,
		Confirm: func(confirmCtx context.Context, prompt browser.UserPrompt) (bool, error) {
			return m.askBrowserConfirmation(confirmCtx, p, prompt)
		},
		Vision: media.VisionModel{
			Name:    mdl.Name,
			ModelID: mdl.ModelID,
			Vision:  mdl.Vision,
			Audio:   mdl.Audio,
		},
	}
	if strings.TrimSpace(provider.BaseURL) != "" && strings.TrimSpace(mdl.ModelID) != "" {
		providerCopy := *provider
		modelCopy := *mdl
		opts.Vision.Caller = func(callCtx context.Context, system string, content []map[string]any) (string, error) {
			return m.completeMultimodal(callCtx, &providerCopy, &modelCopy, system, content)
		}
		opts.TextComplete = func(callCtx context.Context, system, user string) (string, error) {
			return m.completeText(callCtx, &providerCopy, &modelCopy, system, user)
		}
	}

	toolCtx, cancel := m.runToolContext(ctx, p.RunID)
	defer cancel()

	result, err := m.browser.ExecuteTool(toolCtx, p.Name, p.Args, opts)
	if err != nil {
		return model.ToolResult{OK: false, Output: err.Error()}, nil
	}
	var output string
	if text, ok := result.(string); ok {
		output = text
	} else if data, merr := json.Marshal(result); merr != nil {
		output = fmt.Sprintf("%v", result)
	} else {
		output = string(data)
	}
	// Bound browser payloads (page HTML/text can be large) the same way
	// other tool outputs are bounded before they enter model history.
	if limit := m.cfg.ToolOutputLimit; limit > 0 && len(output) > limit*2 {
		output = output[:limit*2] + "\n[... browser output truncated]"
	}
	return model.ToolResult{OK: true, Output: output}, nil
}

func (m *Manager) executeAndroidToolkitTool(ctx context.Context, p toolParams) (any, error) {
	project, err := m.store.GetProject(p.ProjectID)
	if err != nil {
		return model.ToolResult{OK: false, Output: err.Error()}, nil
	}
	if m.android == nil {
		return model.ToolResult{OK: false, Output: "Android tools are not available in this server."}, nil
	}
	projectID := strings.TrimSpace(project.ID)
	if projectID == "" {
		projectID = p.ProjectID
	}
	root := strings.TrimSpace(project.Path)
	if root == "" {
		root = strings.TrimSpace(p.ProjectPath)
	}
	if root == "" {
		return model.ToolResult{OK: false, Output: "project path is unavailable"}, nil
	}
	opts := android.ToolOptions{
		ProjectID:   projectID,
		ProjectPath: root,
		RunID:       p.RunID,
		Args:        p.Args,
		Confirm: func(confirmCtx context.Context, prompt android.ConfirmPrompt) (bool, error) {
			return m.askBrowserConfirmation(confirmCtx, p, browser.UserPrompt{
				Header:            prompt.Header,
				Question:          prompt.Question,
				Options:           prompt.Options,
				CustomPlaceholder: prompt.CustomPlaceholder,
			})
		},
	}
	provider, mdl := m.toolModelFor(p)
	if provider != nil && mdl != nil {
		opts.Vision = media.VisionModel{
			Name:    mdl.Name,
			ModelID: mdl.ModelID,
			Vision:  mdl.Vision,
			Audio:   mdl.Audio,
		}
		if strings.TrimSpace(provider.BaseURL) != "" && strings.TrimSpace(mdl.ModelID) != "" {
			providerCopy := *provider
			modelCopy := *mdl
			opts.Vision.Caller = func(callCtx context.Context, system string, content []map[string]any) (string, error) {
				return m.completeMultimodal(callCtx, &providerCopy, &modelCopy, system, content)
			}
		}
	}
	toolCtx, cancel := m.runToolContext(ctx, p.RunID)
	defer cancel()
	outcome := m.android.ExecuteTool(toolCtx, p.Name, opts)
	output := truncateAndroidToolOutput(outcome.Output, m.cfg.ToolOutputLimit)
	return model.ToolResult{OK: outcome.OK, Output: output}, nil
}

func truncateAndroidToolOutput(output string, limit int) string {
	if limit <= 0 || len(output) <= limit*2 {
		return output
	}
	markers := []string{}
	body := []string{}
	for _, line := range strings.Split(output, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), media.MarkerPrefix) {
			markers = append(markers, line)
		} else {
			body = append(body, line)
		}
	}
	text := strings.TrimRight(strings.Join(body, "\n"), "\n")
	if len(text) > limit*2 {
		text = text[:limit*2] + "\n[... Android tool output truncated]"
	}
	if len(markers) > 0 {
		if text != "" {
			text += "\n"
		}
		text += strings.Join(markers, "\n")
	}
	return text
}

func (m *Manager) askBrowserConfirmation(ctx context.Context, p toolParams, prompt browser.UserPrompt) (bool, error) {
	options := make([]string, 0, len(prompt.Options))
	for _, option := range prompt.Options {
		if text := strings.TrimSpace(option); text != "" {
			options = append(options, text)
		}
	}
	if len(options) < 2 {
		options = []string{"Confirm", "Cancel"}
	}
	header := strings.TrimSpace(prompt.Header)
	if header == "" {
		header = "Confirm browser action"
	}
	question := strings.TrimSpace(prompt.Question)
	if question == "" {
		question = "Allow this browser action?"
	}
	var toolCallID *string
	if strings.TrimSpace(p.ToolCallID) != "" {
		id := p.ToolCallID
		toolCallID = &id
	}
	q, err := m.store.CreateQuestion(model.Question{
		ChatID: p.ChatID, Header: header, Question: question, Options: options,
		AllowCustom: false, CustomPlaceholder: prompt.CustomPlaceholder, Status: "pending",
		ToolCallID: toolCallID,
	})
	if err != nil {
		return false, err
	}
	ch := make(chan string, 1)
	m.mu.Lock()
	m.questions[q.ID] = ch
	m.questionRuns[q.ID] = p.RunID
	m.mu.Unlock()
	m.appendEvent(p.RunID, model.AgentEvent{"type": "question", "question": q})
	select {
	case answer := <-ch:
		return strings.TrimSpace(answer) == options[0], nil
	case <-ctx.Done():
		m.mu.Lock()
		delete(m.questions, q.ID)
		delete(m.questionRuns, q.ID)
		m.mu.Unlock()
		_ = m.store.CancelQuestion(q.ID)
		return false, ctx.Err()
	}
}

func (m *Manager) completeText(ctx context.Context, provider *model.Provider, mdl *model.ModelEntry, system, user string) (string, error) {
	params := map[string]any{
		"provider": map[string]any{"baseUrl": provider.BaseURL, "apiKey": provider.APIKey},
		"model": map[string]any{
			"id": mdl.ID, "name": mdl.Name, "modelId": mdl.ModelID,
			"contextWindow": mdl.ContextWindow, "vision": mdl.Vision, "audio": mdl.Audio,
		},
		"system": system,
		"user":   user,
	}
	var out struct {
		Content string `json:"content"`
	}
	if err := m.client.Call(ctx, "llm.complete", params, &out); err != nil {
		return "", err
	}
	if strings.TrimSpace(out.Content) == "" {
		return "", fmt.Errorf("model returned an empty response")
	}
	return out.Content, nil
}

func (m *Manager) askQuestion(ctx context.Context, p toolParams, disabled map[string][]string) (any, error) {
	header := str(p.Args["header"])
	question := str(p.Args["question"])
	if question == "" {
		question = str(p.Args["prompt"])
	}
	if header == "" {
		header = "Question"
	}
	options := []string{}
	if list, ok := p.Args["options"].([]any); ok {
		for _, item := range list {
			if text, ok := item.(string); ok && strings.TrimSpace(text) != "" {
				options = append(options, text)
			}
		}
	}
	allowCustom, _ := p.Args["allowCustom"].(bool)
	custom, _ := p.Args["customPlaceholder"].(string)
	if question == "" || len(options) < 2 {
		return model.ToolResult{OK: false, Output: "ask_question requires a question and at least two options"}, nil
	}
	toolCallID := p.ToolCallID
	q, err := m.store.CreateQuestion(model.Question{
		ChatID: p.ChatID, Header: header, Question: question, Options: options,
		AllowCustom: allowCustom, CustomPlaceholder: custom, Status: "pending",
		ToolCallID: &toolCallID,
	})
	if err != nil {
		return nil, err
	}
	ch := make(chan string, 1)
	m.mu.Lock()
	m.questions[q.ID] = ch
	m.questionRuns[q.ID] = p.RunID
	m.mu.Unlock()
	m.appendEvent(p.RunID, model.AgentEvent{"type": "question", "question": q})
	select {
	case answer := <-ch:
		if answer == "" {
			return model.ToolResult{OK: false, Output: "Question was cancelled"}, nil
		}
		return model.ToolResult{OK: true, Output: "User answered: " + answer}, nil
	case <-ctx.Done():
		m.mu.Lock()
		delete(m.questions, q.ID)
		delete(m.questionRuns, q.ID)
		m.mu.Unlock()
		return model.ToolResult{OK: false, Output: "Question was cancelled"}, nil
	}
}

func (m *Manager) chatExtensionsStatus(projectID string, disabled map[string][]string) model.ToolResult {
	project, _ := m.store.GetProject(projectID)
	name := "project"
	if project != nil {
		name = project.Name
	}
	skillItems := m.skills.List()
	mcpItems := m.mcp.List()
	lspItems := m.lsp.List()
	knowledgeItems := []model.KnowledgeEntry{}
	if projectID != "" {
		knowledgeItems, _ = m.store.ListKnowledge(model.KnowledgeProject, projectID)
	}
	globalKnowledge, _ := m.store.ListKnowledge(model.KnowledgeGlobal, "")
	knowledgeItems = append(knowledgeItems, globalKnowledge...)
	skillDisabled := setOf(disabled["skill"])
	mcpDisabled := setOf(disabled["mcp"])
	lspDisabled := setOf(disabled["lsp"])
	knowledgeDisabled := setOf(disabled["knowledge"])
	lines := []string{fmt.Sprintf("Chat tool selection for project %q (authoritative for this chat):", name)}
	lines = append(lines, fmt.Sprintf("Skills (%d configured):", len(skillItems)))
	if len(skillItems) == 0 {
		lines = append(lines, "- none")
	}
	for _, item := range skillItems {
		state := extensionState(item.Projects, item.Name, projectID, skillDisabled)
		lines = append(lines, fmt.Sprintf("- %s: %s", item.Name, state))
	}
	lines = append(lines, fmt.Sprintf("Knowledge (%d configured):", len(knowledgeItems)))
	if len(knowledgeItems) == 0 {
		lines = append(lines, "- none")
	}
	for _, item := range knowledgeItems {
		state := "enabled"
		if !item.Enabled {
			state = "disabled"
		} else if knowledgeDisabled[item.ID] {
			state = "disabled in this chat"
		}
		lines = append(lines, fmt.Sprintf("- %s: %s", item.Title, state))
	}
	lines = append(lines, fmt.Sprintf("MCP servers (%d configured):", len(mcpItems)))
	if len(mcpItems) == 0 {
		lines = append(lines, "- none")
	}
	for _, item := range mcpItems {
		state := extensionState(item.Projects, item.Name, projectID, mcpDisabled)
		if state == "enabled" {
			state = fmt.Sprintf("enabled (%s, %d tools)", item.Status, len(item.Tools))
		}
		lines = append(lines, fmt.Sprintf("- %s: %s", item.Name, state))
	}
	browserDisabled := setOf(disabled["browser"])
	browserState := "enabled (Chromium via CDP; search, navigation, forms, files, tabs, sessions)"
	if m.cfg != nil && !m.cfg.BrowserEnabled {
		browserState = "disabled globally (KS_BROWSER_ENABLED=false)"
	} else if browserDisabled["browser"] || browserDisabled["*"] {
		browserState = "disabled in this chat"
	} else if len(browserDisabled) > 0 {
		browserState = fmt.Sprintf("enabled; %d specific browser tool(s) disabled in this chat", len(browserDisabled))
	}
	lines = append(lines, fmt.Sprintf("Browser: %s", browserState))
	lines = append(lines, fmt.Sprintf("Language servers (%d configured):", len(lspItems)))
	if len(lspItems) == 0 {
		lines = append(lines, "- none")
	}
	for _, item := range lspItems {
		state := extensionState(item.Projects, item.Name, projectID, lspDisabled)
		if state == "enabled" {
			state = "enabled (" + item.Status + ")"
		}
		lines = append(lines, fmt.Sprintf("- %s: %s", item.Name, state))
	}
	return model.ToolResult{OK: true, Output: strings.Join(lines, "\n")}
}

func extensionState(projects []string, name, projectID string, disabled map[string]bool) string {
	if !skills.Enabled(projects, projectID) {
		return "not enabled for this project"
	}
	if disabled[name] {
		return "disabled in this chat"
	}
	return "enabled"
}

func (m *Manager) previewTool(ctx context.Context, p toolParams) (any, error) {
	project, err := m.store.GetProject(p.ProjectID)
	if err != nil {
		return model.ToolResult{OK: false, Output: err.Error()}, nil
	}
	action := str(p.Args["action"])
	if action == "" {
		action = "start"
	}
	switch action {
	case "status":
		status := m.preview.Status(project.ID, project.Path)
		data, _ := json.MarshalIndent(status, "", "  ")
		return model.ToolResult{OK: true, Output: string(data)}, nil
	case "stop":
		m.preview.Stop(project.ID)
		return model.ToolResult{OK: true, Output: "Preview stopped."}, nil
	case "screenshot", "capture":
		return m.previewScreenshotTool(ctx, project, p)
	default:
		opts := preview.StartOptions{Command: str(p.Args["command"]), Cwd: str(p.Args["cwd"])}
		if v, ok := p.Args["port"].(float64); ok {
			opts.Port = int(v)
		}
		status, err := m.preview.Start(project.ID, project.Path, opts)
		if err != nil {
			return model.ToolResult{OK: false, Output: err.Error()}, nil
		}
		out := "Preview started."
		if status.ProxyPath != nil {
			out += " URL path: " + *status.ProxyPath + "/"
		}
		if status.URL != nil {
			out += " URL: " + *status.URL
		}
		return model.ToolResult{OK: true, Output: out}, nil
	}
}

// previewScreenshotTool captures the running project preview at a phone,
// tablet, desktop or custom viewport and renders the screenshot inline in
// chat, optionally analyzing it with the current vision model.
func (m *Manager) previewScreenshotTool(ctx context.Context, project *model.Project, p toolParams) (any, error) {
	if m.browser == nil {
		return model.ToolResult{OK: false, Output: "Browser tools are not available in this server."}, nil
	}
	if browserDisabled := setOf(m.chatDisabledBrowser(p.ChatID)); browserDisabled["browser"] || browserDisabled["*"] {
		return model.ToolResult{OK: false, Output: "Browser tools are disabled for this chat, and preview screenshots need the bundled Chromium. The user can re-enable browser tools in the chat extensions panel."}, nil
	}
	root := strings.TrimSpace(project.Path)
	if root == "" {
		root = strings.TrimSpace(p.ProjectPath)
	}
	if root == "" {
		return model.ToolResult{OK: false, Output: "project path is unavailable"}, nil
	}
	status := m.preview.Status(project.ID, project.Path)
	if status.Status == "starting" {
		deadline := time.Now().Add(30 * time.Second)
		for status.Status == "starting" && time.Now().Before(deadline) {
			select {
			case <-ctx.Done():
				return model.ToolResult{OK: false, Output: ctx.Err().Error()}, nil
			case <-time.After(400 * time.Millisecond):
			}
			status = m.preview.Status(project.ID, project.Path)
		}
	}
	if status.Status != "running" {
		state := status.Status
		if state == "" {
			state = "stopped"
		}
		detail := ""
		if status.Error != nil && strings.TrimSpace(*status.Error) != "" {
			detail = ": " + *status.Error
		}
		return model.ToolResult{OK: false, Output: fmt.Sprintf("preview is not running (status: %s%s). Start it first with preview_app action=start, then retry the screenshot.", state, detail)}, nil
	}
	target, err := previewCaptureTarget(status, str(p.Args["url"]))
	if err != nil {
		return model.ToolResult{OK: false, Output: err.Error()}, nil
	}
	capture := browser.PreviewCaptureOptions{
		URL:       target,
		Device:    str(p.Args["device"]),
		Width:     argInt(p.Args, "width"),
		Height:    argInt(p.Args, "height"),
		Scale:     argFloat(p.Args, "scale"),
		FullPage:  argBool(p.Args, "full_page") || argBool(p.Args, "fullpage"),
		Format:    str(p.Args["format"]),
		Quality:   argInt(p.Args, "quality"),
		Path:      firstNonEmptyStr(str(p.Args["path"]), str(p.Args["filename"])),
		TimeoutMS: argInt(p.Args, "timeout_ms"),
		Analyze:   argBool(p.Args, "analyze"),
		Prompt:    firstNonEmptyStr(str(p.Args["prompt"]), str(p.Args["question"])),
		Detail:    str(p.Args["detail"]),
		MaxDim:    argInt(p.Args, "max_dim"),
	}
	if capture.Scale <= 0 {
		capture.Scale = argFloat(p.Args, "device_scale_factor")
	}
	if mobile, ok := p.Args["mobile"].(bool); ok {
		capture.Mobile = &mobile
	}
	provider, mdl := m.toolModelFor(p)
	opts := browser.ToolOptions{
		ProjectRoot: root,
		Confirm: func(confirmCtx context.Context, prompt browser.UserPrompt) (bool, error) {
			return m.askBrowserConfirmation(confirmCtx, p, prompt)
		},
		Vision: media.VisionModel{
			Name:    mdl.Name,
			ModelID: mdl.ModelID,
			Vision:  mdl.Vision,
			Audio:   mdl.Audio,
		},
	}
	if strings.TrimSpace(provider.BaseURL) != "" && strings.TrimSpace(mdl.ModelID) != "" {
		providerCopy := *provider
		modelCopy := *mdl
		opts.Vision.Caller = func(callCtx context.Context, system string, content []map[string]any) (string, error) {
			return m.completeMultimodal(callCtx, &providerCopy, &modelCopy, system, content)
		}
	}
	toolCtx, cancel := m.runToolContext(ctx, p.RunID)
	defer cancel()
	result, err := m.browser.CapturePreview(toolCtx, capture, opts)
	if err != nil {
		return model.ToolResult{OK: false, Output: err.Error()}, nil
	}
	output, _ := result.(string)
	if output == "" {
		if data, merr := json.Marshal(result); merr == nil {
			output = string(data)
		} else {
			output = fmt.Sprintf("%v", result)
		}
	}
	if limit := m.cfg.ToolOutputLimit; limit > 0 && len(output) > limit*2 {
		output = output[:limit*2] + "\n[... preview screenshot output truncated]"
	}
	return model.ToolResult{OK: true, Output: output}, nil
}

// chatDisabledBrowser returns the browser tool names disabled for a chat.
func (m *Manager) chatDisabledBrowser(chatID string) []string {
	disabled, _ := m.store.ListChatDisabled(chatID)
	return disabled["browser"]
}

// previewCaptureTarget resolves the URL a preview screenshot should capture.
// The proxy URL reported by the preview manager wins; otherwise the dev
// server port is used directly. A caller-supplied url may be an absolute
// http(s) URL or a route relative to the preview base.
func previewCaptureTarget(status model.PreviewStatus, rawURL string) (string, error) {
	base := ""
	if status.URL != nil {
		base = strings.TrimSpace(*status.URL)
	}
	if base == "" && status.Port > 0 {
		base = fmt.Sprintf("http://localhost:%d/", status.Port)
	}
	if base == "" {
		return "", fmt.Errorf("the preview URL is unavailable; restart the preview with preview_app action=start")
	}
	raw := strings.TrimSpace(rawURL)
	if raw == "" {
		return base, nil
	}
	switch {
	case strings.HasPrefix(raw, "http://"), strings.HasPrefix(raw, "https://"):
		return raw, nil
	case strings.HasPrefix(raw, "/"):
		return strings.TrimRight(base, "/") + raw, nil
	default:
		return strings.TrimRight(base, "/") + "/" + raw, nil
	}
}

// toolModelFor resolves the provider and model for a delegated tool call,
// falling back to the run's active provider/model when the call does not
// carry complete credentials.
func (m *Manager) toolModelFor(p toolParams) (*model.Provider, *model.ModelEntry) {
	run := m.GetByID(p.RunID)
	provider := &model.Provider{BaseURL: p.Provider.BaseURL, APIKey: p.Provider.APIKey}
	mdl := &model.ModelEntry{
		ID: p.Model.ID, Name: p.Model.Name, ModelID: p.Model.ModelID,
		ContextWindow: p.Model.ContextWindow, Vision: p.Model.Vision, Audio: p.Model.Audio,
	}
	if strings.TrimSpace(mdl.ModelID) == "" && run != nil && run.activeModel != nil {
		copied := *run.activeModel
		mdl = &copied
	}
	if strings.TrimSpace(provider.BaseURL) == "" && run != nil && run.activeProvider != nil {
		copied := *run.activeProvider
		provider = &copied
	}
	return provider, mdl
}

// runToolContext ties a tool call's lifetime to the owning run so cancelling
// the run also cancels in-flight tool work. The returned cancel func must be
// called when the caller is done with the context.
func (m *Manager) runToolContext(ctx context.Context, runID string) (context.Context, func()) {
	run := m.GetByID(runID)
	if run == nil || run.Ctx == nil {
		return ctx, func() {}
	}
	toolCtx, cancel := context.WithCancel(ctx)
	go func(runCtx, callCtx context.Context) {
		select {
		case <-runCtx.Done():
			cancel()
		case <-callCtx.Done():
		}
	}(run.Ctx, toolCtx)
	return toolCtx, cancel
}

func argBool(args map[string]any, key string) bool {
	switch v := args[key].(type) {
	case bool:
		return v
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "1", "true", "yes", "on":
			return true
		}
	}
	return false
}

func argFloat(args map[string]any, key string) float64 {
	switch v := args[key].(type) {
	case float64:
		return v
	case float32:
		return float64(v)
	case int:
		return float64(v)
	case int64:
		return float64(v)
	case json.Number:
		n, _ := v.Float64()
		return n
	case string:
		var f float64
		if _, err := fmt.Sscanf(strings.TrimSpace(v), "%f", &f); err == nil {
			return f
		}
	}
	return 0
}

func firstNonEmptyStr(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func argInt(args map[string]any, key string) int {
	switch v := args[key].(type) {
	case float64:
		return int(v)
	case float32:
		return int(v)
	case int:
		return v
	case int64:
		return int(v)
	case json.Number:
		n, _ := v.Int64()
		return int(n)
	case string:
		var n int
		if _, err := fmt.Sscanf(strings.TrimSpace(v), "%d", &n); err == nil {
			return n
		}
	}
	return 0
}

func androidResult(prefix string, st model.AndroidStatus, err error) model.ToolResult {
	if err != nil {
		out := err.Error()
		if st.Note != "" && !strings.Contains(out, st.Note) {
			out += "\nNote: " + st.Note
		}
		return model.ToolResult{OK: false, Output: out}
	}
	lines := []string{}
	if prefix != "" {
		lines = append(lines, prefix)
	}
	lines = append(lines, fmt.Sprintf("Status: %s (%s)", st.Status, st.Stage))
	if st.AndroidProject {
		mod := st.Module
		if mod == "" {
			mod = "root"
		}
		lines = append(lines, "Project: Android Gradle module "+mod)
	} else {
		lines = append(lines, "Project: no Android Gradle project detected (emulator only)")
	}
	if st.PackageName != "" {
		lines = append(lines, "Package: "+st.PackageName)
	}
	if st.Activity != "" {
		lines = append(lines, "Activity: "+st.Activity)
	}
	if st.APKPath != "" {
		lines = append(lines, "APK: "+st.APKPath)
	}
	if st.Serial != "" {
		lines = append(lines, fmt.Sprintf("Emulator: %s (AVD %s, %dx%d)", st.Serial, st.AVD, st.Width, st.Height))
	}
	lines = append(lines, fmt.Sprintf("Acceleration: %s (RAM %d MB)", st.Acceleration, st.RAMMB))
	if st.StreamPath != "" {
		lines = append(lines, "Stream path: "+st.StreamPath)
	}
	if st.Note != "" {
		lines = append(lines, "Note: "+st.Note)
	}
	if out := strings.TrimSpace(st.Output); out != "" {
		if len(out) > 1400 {
			out = "..." + out[len(out)-1400:]
		}
		lines = append(lines, "Log tail:\n"+out)
	}
	return model.ToolResult{OK: true, Output: strings.Join(lines, "\n")}
}

func (m *Manager) androidTool(ctx context.Context, p toolParams) (any, error) {
	project, err := m.store.GetProject(p.ProjectID)
	if err != nil {
		return model.ToolResult{OK: false, Output: err.Error()}, nil
	}
	if m.android == nil {
		return model.ToolResult{OK: false, Output: "Android Preview is not available in this server."}, nil
	}
	action := strings.ToLower(strings.TrimSpace(str(p.Args["action"])))
	if action == "" {
		action = "auto"
	}
	opts := android.LaunchOptions{
		Module:   str(p.Args["module"]),
		APK:      str(p.Args["apk"]),
		Package:  str(p.Args["package"]),
		Activity: str(p.Args["activity"]),
	}
	if reuse, ok := p.Args["reuse"].(bool); ok {
		opts.Reuse = reuse
	}
	switch action {
	case "status":
		st := m.android.Status(project.ID, project.Path)
		st.Token = ""
		if len(st.Output) > 4000 {
			st.Output = "..." + st.Output[len(st.Output)-4000:]
		}
		if st.Error == nil && st.Status == "stopped" {
			return model.ToolResult{OK: true, Output: androidResult("", st, nil).Output}, nil
		}
		data, _ := json.MarshalIndent(st, "", "  ")
		return model.ToolResult{OK: true, Output: string(data)}, nil
	case "stop":
		m.android.Stop(project.ID)
		return model.ToolResult{OK: true, Output: "Android Preview stopped; emulator resources were released."}, nil
	case "start", "open":
		st, err := m.android.Start(project.ID, project.Path, p.RunID)
		return androidResult("Android emulator started.", st, err), nil
	case "build":
		st, err := m.android.Build(project.ID, project.Path, p.RunID, opts)
		prefix := "APK built."
		if st.APKPath != "" {
			prefix = "APK built: " + st.APKPath
		}
		return androidResult(prefix, st, err), nil
	case "install":
		st, err := m.android.Install(project.ID, project.Path, p.RunID, opts)
		return androidResult("Android app installed and launched.", st, err), nil
	case "restart":
		st, err := m.android.Restart(project.ID, project.Path, p.RunID, opts)
		return androidResult("Android app restarted.", st, err), nil
	case "screenshot":
		token := m.android.Token(project.ID)
		if token == "" {
			return model.ToolResult{OK: false, Output: "Android Preview is not running. Call android_preview with action launch/start first."}, nil
		}
		path, err := m.android.Screenshot(ctx, project.ID, token)
		if err != nil {
			return model.ToolResult{OK: false, Output: "Screenshot failed: " + err.Error()}, nil
		}
		return model.ToolResult{OK: true, Output: "Screenshot saved: " + path}, nil
	case "auto", "launch", "run":
		st, err := m.android.Launch(project.ID, project.Path, p.RunID, opts)
		prefix := "Android app built, installed and launched on the emulator."
		if err == nil && st.PackageName == "" && !st.AndroidProject {
			prefix = "No Android Gradle project detected; started the Android emulator home screen."
		}
		return androidResult(prefix, st, err), nil
	case "input", "tap", "swipe", "text", "key", "back", "home", "recents", "recent", "rotate":
		token := m.android.Token(project.ID)
		if token == "" {
			return model.ToolResult{OK: false, Output: "Android Preview is not running. Call android_preview with action launch/start before sending input."}, nil
		}
		inputArgs := p.Args
		in := android.Input{Type: action}
		if action == "input" {
			if nested, ok := p.Args["input"].(map[string]any); ok {
				inputArgs = nested
			}
			in.Type = strings.ToLower(strings.TrimSpace(str(p.Args["type"])))
			if in.Type == "" || in.Type == "input" {
				if nestedType, ok := p.Args["input"].(string); ok {
					in.Type = nestedType
				}
			}
			if in.Type == "" {
				in.Type = strings.ToLower(strings.TrimSpace(str(p.Args["kind"])))
			}
		}
		in.Type = strings.ToLower(strings.TrimSpace(in.Type))
		if in.Type == "recent" {
			in.Type = "recents"
		}
		in.X = argInt(inputArgs, "x")
		in.Y = argInt(inputArgs, "y")
		in.X2 = argInt(inputArgs, "x2")
		in.Y2 = argInt(inputArgs, "y2")
		in.DurationMS = argInt(inputArgs, "durationMs")
		if in.DurationMS == 0 {
			in.DurationMS = argInt(inputArgs, "duration_ms")
		}
		in.Text = str(inputArgs["text"])
		in.Key = str(inputArgs["key"])
		if _, ok := inputArgs["rotation"]; ok {
			rot := argInt(inputArgs, "rotation")
			in.Rotation = &rot
		}
		if err := m.android.Input(project.ID, token, in); err != nil {
			return model.ToolResult{OK: false, Output: err.Error()}, nil
		}
		if in.Type == "rotate" {
			st := m.android.Status(project.ID, project.Path)
			return androidResult("Rotated Android display.", st, nil), nil
		}
		return model.ToolResult{OK: true, Output: "Android input sent: " + in.Type}, nil
	default:
		return model.ToolResult{OK: false, Output: fmt.Sprintf("Unknown android_preview action %q. Use launch, start, build, install, restart, status, stop, screenshot, tap, swipe, text, key, back, home, recents or rotate.", action)}, nil
	}
}

func (m *Manager) systemPrompt(project model.Project, disabled map[string][]string, mode string) string {
	delegator := basePromptForMode(mode) == delegatorPrompt
	knowledgeItems := []model.KnowledgeEntry{}
	if items, err := m.store.ListKnowledge(model.KnowledgeProject, project.ID); err == nil {
		knowledgeItems = append(knowledgeItems, items...)
	}
	if items, err := m.store.ListKnowledge(model.KnowledgeGlobal, ""); err == nil {
		knowledgeItems = append(knowledgeItems, items...)
	}
	knDisabled := setOf(disabled["knowledge"])
	sections := []string{}
	if len(knowledgeItems) > 0 {
		lines := []string{"## Knowledge"}
		sorted := append([]model.KnowledgeEntry(nil), knowledgeItems...)
		sort.Slice(sorted, func(i, j int) bool { return sorted[i].Title < sorted[j].Title })
		for _, item := range sorted {
			if !item.Enabled || knDisabled[item.ID] {
				continue
			}
			lines = append(lines, "### "+item.Title+"\n"+item.Content)
		}
		if len(lines) > 1 {
			sections = append(sections, strings.Join(lines, "\n"))
		}
	}
	skillItems := m.skills.ListForProject(project.ID)
	if len(skillItems) > 0 {
		header := "## Skills\nCall use_skill with the skill name before matching work."
		if delegator {
			header = "## Skills available to subagents\nMention relevant skill names in delegate_task tasks when useful; you cannot call them directly."
		}
		lines := []string{header}
		for _, item := range skillItems {
			lines = append(lines, fmt.Sprintf("- %s: %s", item.Name, item.Description))
		}
		sections = append(sections, strings.Join(lines, "\n"))
	}
	if mcpItems := m.mcp.ListForProject(project.ID); len(mcpItems) > 0 {
		header := "## MCP servers\nTools from configured MCP servers are available as mcp_<server>_<tool>."
		if delegator {
			header = "## MCP servers available to subagents\nSubagents can use these MCP tools when the delegated task requires them; you cannot call them directly."
		}
		lines := []string{header}
		for _, item := range mcpItems {
			lines = append(lines, fmt.Sprintf("- %s (%s): %d tool(s)", item.Name, item.Transport, len(item.Tools)))
		}
		sections = append(sections, strings.Join(lines, "\n"))
	}
	selection := m.chatExtensionsStatus(project.ID, disabled).Output
	env := fmt.Sprintf("## Environment\n- Project: %s\n- Root: %s\n- Platform: %s %s\n- Date: %s\n- Shell: %s",
		project.Name, project.Path, runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339), shell())
	return basePromptForMode(mode) + "\n\n" + env + "\n\n" + strings.Join(sections, "\n\n") + "\n\n" + selection
}

func shell() string {
	if s := os.Getenv("SHELL"); s != "" {
		return s
	}
	return "/bin/bash"
}

func (m *Manager) retrySettings() model.RetrySettings {
	defaults := model.RetrySettings{
		Enabled: true, Unlimited: false, MaxRetries: envInt("KS_PROVIDER_RETRIES", 2),
		BaseDelayMS: envInt("KS_PROVIDER_RETRY_DELAY_MS", 1000), MaxDelayMS: envInt("KS_PROVIDER_RETRY_DELAY_MS", 1000) * 10,
		Multiplier: 2, Jitter: true, RetryOnNetwork: true, RetryOnServerErrors: true,
		RetryOnStatusCodes: []int{408, 409, 425, 429}, HonorRetryAfter: true,
	}
	raw, ok, _ := m.store.GetSetting("retrySettings")
	if !ok {
		return defaults
	}
	if err := json.Unmarshal([]byte(raw), &defaults); err != nil {
		return model.RetrySettings{Enabled: true, MaxRetries: 2, BaseDelayMS: 1000, MaxDelayMS: 10000, Multiplier: 2, Jitter: true, RetryOnNetwork: true, RetryOnServerErrors: true, RetryOnStatusCodes: []int{408, 409, 425, 429}, HonorRetryAfter: true}
	}
	return defaults
}

var (
	fencedCodeRE  = regexp.MustCompile(`(?s)` + "```" + `.*?` + "```")
	inlineCodeRE  = regexp.MustCompile("`([^`]+)`")
	markdownLink  = regexp.MustCompile(`\[([^\]]+)\]\([^)]*\)`)
	markdownMarks = regexp.MustCompile(`[#>*_~]+`)
	politenessRE  = regexp.MustCompile(`(?i)^(?:(?:please|pls|kindly|can you|could you|would you|will you|i want you to|i need you to|help me|i want to|i need to)\s+)+`)
	titleTailRE   = regexp.MustCompile(`[\s,;:!.?\-–—]+$`)
)

func titleFromPrompt(content string) string {
	text := fencedCodeRE.ReplaceAllString(content, " ")
	text = inlineCodeRE.ReplaceAllString(text, "$1")
	text = markdownLink.ReplaceAllString(text, "$1")
	text = markdownMarks.ReplaceAllString(text, " ")
	text = strings.Join(strings.Fields(text), " ")
	if text == "" {
		return "New chat"
	}
	stripped := politenessRE.ReplaceAllString(text, "")
	firstSentence := stripped
	runes := []rune(stripped)
	for i := 0; i+1 < len(runes); i++ {
		if runes[i] == '.' || runes[i] == '!' || runes[i] == '?' {
			if unicode.IsSpace(runes[i+1]) {
				firstSentence = string(runes[:i+1])
				break
			}
		}
	}
	words := strings.Split(firstSentence, " ")
	title := firstSentence
	if len(words) > 8 {
		title = strings.Join(words[:8], " ")
	}
	title = titleTailRE.ReplaceAllString(title, "")
	if utf8.RuneCountInString(title) > 60 {
		cut := []rune(title)[:60]
		at := -1
		for i := len(cut) - 1; i >= 0; i-- {
			if cut[i] == ' ' {
				at = i
				break
			}
		}
		if at > 40 {
			title = strings.TrimRightFunc(string(cut[:at]), unicode.IsSpace)
		} else {
			title = strings.TrimRightFunc(string(cut), unicode.IsSpace)
		}
	}
	if title == "" {
		return "New chat"
	}
	first, size := utf8.DecodeRuneInString(title)
	return string(unicode.ToUpper(first)) + title[size:]
}

func setOf(items []string) map[string]bool {
	out := map[string]bool{}
	for _, item := range items {
		out[item] = true
	}
	return out
}

func str(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func envInt(key string, fallback int) int {
	text := strings.TrimSpace(os.Getenv(key))
	if text == "" {
		return fallback
	}
	var v int
	if _, err := fmt.Sscanf(text, "%d", &v); err != nil || v <= 0 {
		return fallback
	}
	return v
}

func (m *Manager) Complete(ctx context.Context, project model.Project, modelID, system, user string) (string, error) {
	return m.complete(ctx, project, modelID, system, user, nil, nil)
}

func (m *Manager) CompleteWithOverride(ctx context.Context, project model.Project, modelID, system, user string, provider *model.Provider, mdl *model.ModelEntry) (string, error) {
	if provider != nil && mdl != nil {
		return m.complete(ctx, project, modelID, system, user, provider, mdl)
	}
	return m.complete(ctx, project, modelID, system, user, nil, nil)
}

func (m *Manager) complete(ctx context.Context, project model.Project, modelID, system, user string, providerOverride *model.Provider, modelOverride *model.ModelEntry) (string, error) {
	var mdl *model.ModelEntry
	var provider *model.Provider
	if providerOverride != nil && modelOverride != nil {
		mdl = modelOverride
		provider = providerOverride
	} else {
		var err error
		mdl, err = m.store.GetModel(modelID)
		if err != nil {
			return "", err
		}
		provider, err = m.store.GetProvider(mdl.ProviderID)
		if err != nil {
			return "", err
		}
	}
	params := map[string]any{
		"provider": map[string]any{"baseUrl": provider.BaseURL, "apiKey": provider.APIKey},
		"model": map[string]any{
			"modelId": mdl.ModelID, "contextWindow": mdl.ContextWindow,
			"vision": mdl.Vision, "audio": mdl.Audio,
		},
		"system": system,
		"user":   user,
	}
	var out struct {
		Content string `json:"content"`
	}
	if err := m.client.Call(ctx, "llm.complete", params, &out); err != nil {
		return "", err
	}
	return out.Content, nil
}

func (m *Manager) AppendQuestionEvent(runID string, question *model.Question) {
	m.appendEvent(runID, model.AgentEvent{"type": "question", "question": question})
}
