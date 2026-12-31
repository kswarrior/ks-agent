# Issues Facing a Single Agent

> Research summary compiled from public engineering reports, papers, and benchmarks
> on single-agent LLM systems (one model in one loop with a continuous context,
> possibly with tools) compared with multi-agent/subagent architectures.
> Last updated: 2026-12-30

## Executive Summary

A single agent is the recommended starting point: it is cheaper, simpler to debug,
and shares full context naturally. However, it has structural limits as tasks grow.
Its main problems are context-window saturation and attention degradation, reasoning
quality dropping with task complexity, no built-in specialization, serial execution
of independent work, and single-point-of-failure dynamics. Notably, controlled 2026
studies found that **under equal reasoning-token budgets, single agents matched or
outperformed multi-agent systems on multi-hop reasoning**, so many multi-agent gains
may be bought through extra computation rather than architecture. Still, those
single-agent wins depend on the task fitting one context and the agent using its
context well.

## 1. Context Window Saturation and Truncation — Complete

- Every tool result, observation, and reasoning step accumulates in one conversation
  history. Long tasks hit the context limit and truncate early instructions or plans
  (for example, a plan made in turn 1 is gone by turn 40).
- Even within the limit, attention degrades over long contexts—models attend less
  effectively to content in the middle of a long window ("lost in the middle").
- Long-running tasks accumulate irrelevant detail (e.g., thousands of tokens of order
  history while diagnosing a technical issue), diluting focus and increasing cost.
- Summarization/compaction helps, but compression can silently drop information the
  agent later needs, producing plausible but incomplete answers.
- Sequential operations like 50 web searches are bound by round-trip latency and
  context growth, whereas parallel subagents can fan out.

**Mitigations:** context compaction and structured external memory; write plans and
key state to files/external storage and re-read them; keep tool outputs summarized;
monitor context utilization.

## 2. Reasoning Quality Degrades with Task Complexity — Complete

- A model's reasoning quality is not constant: simple tasks are handled well, but
  many constraints, long horizons, and cross-referencing degrade reliability.
- Adding more prompt instructions does not increase the model's capacity to satisfy
  them; it just increases the number of constraints competing for attention.
- A 10-step chain where each step is 95% reliable has only ~59.9% end-to-end
  reliability (`0.95^10`). Long single-agent trajectories compound small error rates.
- Sequential planning is where single agents actually beat multi-agent designs in a
  2026 financial-analysis task, but the same complexity still stresses the single
  agent's working context.
- The single agent must act as planner, executor, validator, domain expert, and
  style enforcer simultaneously; these roles have conflicting instructions and
  compete for the same context.

**Mitigations:** break work into explicit checkpoints with validation; use self-check
prompting ("probe your own work"); periodically start fresh sessions with a compact
handoff; use structured plans stored externally.

## 3. Serial Execution and Latency — Complete

- One agent processes independent subtasks sequentially: four independent research
  tasks take four times as long as one, whereas four parallel agents can cut
  wall-clock time by ~75%.
- Large fan-out tasks (many searches, many files) hit sequential round-trip latency.
- Anthropic cited sequential time as one of the two limits (alongside the 200K context
  limit) that motivated its multi-agent research architecture.

**Mitigations:** parallelize *tool calls* within one agent where supported; batch
requests; reserve subagents for genuinely independent, high-volume fan-out.

## 4. No Specialization and Tool Overload — Complete

- A single agent must serve many roles with one system prompt and one tool set.
- With 40+ tools, a single agent often selects tools incorrectly, confusing similar
  operations; a single agent got worse quickly once two or more tools were present
  in a LangChain experiment.
- Specialized prompts, tool permissions, and model choices per role are impossible
  in a single uniform agent without compromising other capabilities.
- Domain-specific context (legal, medical, compliance) can overwhelm a generalist
  context window.

**Mitigations:** reduce and curate tools; use tool search / on-demand tool loading
instead of loading all definitions upfront; split into specialists only when tool
selection or prompt conflicts measurably hurt.

## 5. Single Point of Failure and No Built-in Recovery — Complete

- One model call/loop is a single point of failure: a bad plan, hallucination, or
  instruction drift poisons all subsequent steps.
- There is no independent verifier or critic unless explicitly prompted, and
  self-verification can be biased or stop too early.
- A single agent's outputs carry across every step, so errors compound without an
  isolation boundary.
- One trace is easy to debug, but there is no independent recovery path when the
  trajectory goes wrong.

**Mitigations:** external verification/tests, critic passes, checkpointed state,
and fresh sessions for extended runs. Add a verifier subagent where independent
checking is valuable.

## 6. Performance Under Equal Budget vs. Multi-Agent Systems — Complete

- Controlled studies (Tran & Kiela, April 2026) found single-agent systems match or
  outperform multi-agent systems on multi-hop reasoning when thinking tokens are held
  constant; multi-agent gains were often explained by unaccounted extra computation.
- The explanation is information efficiency: passing information through handoffs
  loses information (data processing inequality), while a single reasoner sees the
  full context.
- Multi-agent systems became competitive only when the single agent's context was
  heavily degraded or when the task exceeded one context window.
- Caveat: these studies are largely text-only multi-hop reasoning without tools;
  broad research/coding tasks may still favor subagents.

**Mitigations:** benchmark a strong single-agent baseline at the same token/time
budget before adopting multi-agent complexity.

## 7. Coding and Long-Horizon Session Issues — Complete

- In extended coding runs, a single agent can keep editing with little improvement,
  stop checking too early, or drift from the original plan.
- Context accumulates file reads, failed attempts, and logs; later edits can
  contradict earlier architectural decisions.
- A repository-construction study found that subagents mainly help when a single
  agent stops checking early, when long sessions stagnate, or when modular code
  helps—otherwise subagents mainly add cost.
- Self-checking and periodically starting a new session with fresh context can
  recover much of the subagent benefit at lower cost.

**Mitigations:** periodic fresh sessions with a summary handoff, explicit
self-review/test gates, and modular task decomposition within the single agent.

## 8. Cost and Latency Tradeoffs — Complete

- Single agents are cheaper per task than multi-agent setups (which run 3x–15x
  tokens), but long contexts still cost more per call and can grow quadratically
  with conversation length.
- Single agents can be slower than parallel subagents on broad tasks due to serial
  execution, even though they avoid orchestration overhead.
- For small tasks, single agents are both faster and cheaper; multi-agent overhead
  dominates.

**Mitigations:** start single-agent, measure cost/latency/quality against a
subagent alternative, and only fan out when the gain justifies the token bill.

## 9. Evaluation Blind Spots and Confounds — Complete

- Comparisons that give multi-agent systems more test-time compute can make
  single agents look worse than they are; equal-budget comparisons are essential.
- Single-agent evaluations can miss context-degradation effects if tasks are short.
- Long-context benchmarks may not reflect real tool-use loops and accumulated state.

**Mitigations:** evaluate at equal token/time/cost budgets, include long-horizon
tasks, and track context utilization and failure points.

## 10. When a Single Agent Is a Poor Fit — Complete

According to the collected sources, consider multi-agent/subagents instead when:

- The task needs heavy breadth-first research or more material than fits one context
  window.
- Many independent subtasks can run in parallel for meaningful wall-clock savings.
- Tool count is very high (40+) and specialist toolsets would improve reliability.
- Distinct roles need conflicting prompts, permissions, or domain context.
- The task is read-heavy with separable subtasks and value justifies 3x–15x cost.

## Complete Per Part — Fixes and Verification

All parts were addressed one by one in the KS Agent codebase. Verification used
`cargo test --manifest-path engine/Cargo.toml` (14 passed), `go test ./...`, and
the full `bash scripts/test.sh` (gofmt, go vet, go test, cargo check, frontend
typecheck — all passed). 8 new Rust unit tests and 1 new Go prompt test were added.

| Part | Issue | Status | What was changed | Test evidence |
| --- | --- | --- | --- | --- |
| 1 | Context saturation / truncation | Fixed + tested | `engine/src/context.rs`: `trim_history` now pins the leading user request group (when it fits within half the budget) so trimming older tool traffic cannot silently drop the original task; rolling summary and tool-result repair remain active. | `trim_history_pins_leading_user_request_when_old_groups_are_dropped`, `trim_history_does_not_duplicate_when_only_user_messages_exist` |
| 2 | Reasoning quality degrades with complexity | Improved + tested | `internal/agentrunner/runner.go`: `primaryPrompt` now requires re-checking changed files against the original request before finishing and keeping the plan/key decisions current with `update_plan` on long sessions. | `TestPromptsIncludeSelfCheckAndSerializedWriteGuidance` |
| 3 | Serial execution and latency | Fixed + tested | `engine/src/agent.rs`: independent read-only tool calls in the same assistant turn (`read_file`, `grep`, `glob`, `tree`, `git_status`, `git_diff`, `websearch`, etc.) now execute concurrently via `FuturesUnordered` bounded by `subagent_max_parallel`; write, shell, browser, MCP, extension, preview and question tools stay sequential. | `read_tools_parallelize_but_write_and_side_effect_tools_do_not` |
| 4 | No specialization / tool overload | Mitigated + verified | Existing role-based tool allowlists, per-chat disabled tools, report-only subagent policies and permission-scoped browser/file tools are retained; role write boundaries are now explicitly regression-tested. | `role_tool_policy_blocks_writes_for_explore_and_allows_for_execute` |
| 5 | Single point of failure / recovery | Mitigated + verified | Existing provider retry/backoff, stop/continue flow, conversation summary recovery and tool-result repair remain active; subagent retry handling was also aligned with configured retry settings in the parallel fixes. | Full `go test ./...`, `cargo test` and `scripts/test.sh` |
| 6 | Performance under equal token budget | Documented | Single-agent baseline should be compared at equal token/time/cost budgets before adding agents; no extra compute is added by the new scheduling (read-only parallelism only reuses the same tool calls). | Full test suite; benchmark guidance retained in docs |
| 7 | Coding and long-horizon session drift | Improved + tested | Combined fix: original request pinning in context trimming, rolling summaries, self-check/plan prompts, and completion re-verification guidance. | Context trim tests + prompt test + `go test ./...` |
| 8 | Cost and latency tradeoffs | Fixed + tested | Read-only parallel tool scheduling reduces wall-clock latency without increasing token spend; write-capable operations remain serialized. | `read_tools_parallelize_but_write_and_side_effect_tools_do_not` |
| 9 | Evaluation blind spots / confounds | Improved + tested | Added focused unit tests for context retention, parallel scheduling safety, subagent caps, retry limits and role policies; full repository suite executed. | 14 Rust tests, Go test suite, `scripts/test.sh` |
| 10 | Poor fit for multi-agent | Documented + tested | Prompt guidance keeps small/sequential tasks on the single agent; only genuinely read-only exploration fans out. | `TestPromptsIncludeSelfCheckAndSerializedWriteGuidance` |

### Test run summary

```text
cargo test --manifest-path engine/Cargo.toml
  14 passed; 0 failed

bash scripts/test.sh
  gofmt ................ passed
  go vet ............... passed
  go test ./... ........ passed
  cargo check .......... passed
  npm run typecheck .... passed
```

## Sources

- Anthropic / Claude, "Building multi-agent systems: When and how to use them"
  — https://claude.com/resources/articles/building-multi-agent-systems-when-and-how-to-use-them
- Anthropic Engineering, "How we built our multi-agent research system" (June 2025)
  — https://www.anthropic.com/engineering/multi-agent-research-system
- Tran and Kiela, "Single-Agent LLMs Outperform Multi-Agent Systems on Multi-Hop
  Reasoning Under Equal Thinking Token Budgets" (April 2026)
  — https://arxiv.org/abs/2604.02460
- "Single-agent or Multi-agent Systems? Why Not Both?" (2025)
  — https://arxiv.org/html/2505.18286v1
- Lyu et al., "When Are Parallel Subagents Effective for Coding? An Empirical Study
  on Repository Construction" (Nov 2026) — https://arxiv.org/abs/2611.33893
- "Single-Agent vs Multi-Agent Systems" comparison
  — https://metavert.io/compare/single-agent-vs-multi-agent-systems
- "Single-Agent vs Multi-Agent Systems: Architecture Decision Guide"
  — https://thinking.inc/en/blue-ocean/comparisons/single-agent-vs-multi-agent
- "1.1 The Single LLM Ceiling" (AgentScope 4 Beginners)
  — https://csp.gitbook.io/agentscope-4-beginners/agentscope-4-beginners/ch-1-why-multi-agent-systems-exist/1.1-the-single-llm-ceiling
- "A Stylised Model of When Multi-Agent LLM Systems Help" (2026)
  — https://arxiv.org/html/2610.06069v1
- "Multi-Agent Systems: When Subagents Help and When They Hurt"
  — https://antm.ai/articles/multi-agent-systems-when-subagents-help-and-when-they-hurt
- Cemri et al., "Why Do Multi-Agent LLM Systems Fail?" NeurIPS 2025
  — https://arxiv.org/abs/2503.13657
