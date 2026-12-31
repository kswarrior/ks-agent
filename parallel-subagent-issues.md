# Issues Facing Parallel Subagents

> Research summary compiled from public engineering reports, papers, and benchmarks on
> LLM multi-agent systems that run parallel subagents under an orchestrator.
> Last updated: 2026-12-30

## Executive Summary

Parallel subagents are effective for broad, independent, mostly read-only work (for
example, researching separate facets of a question). They are **not** a free win:
they multiply token cost, require careful orchestration, can stall on the slowest
worker, and fail badly when subtasks share mutable state or depend on each other.
Reported gains often come from spending more tokens rather than from the architecture
itself.

Key reported numbers:

- Anthropic's multi-agent research system used roughly **15x the tokens** of a chat
  interaction, while its lead agent + subagents setup beat a single agent by **90.2%**
  on an internal research evaluation.
- On BrowseComp, token usage alone explained **80%** of performance variance;
  token usage, tool calls, and model choice together explained **95%**.
- A 2026 study of parallel subagents for repository construction found hidden-test
  pass-rate gains of only a few points at roughly **8x the cost** of a single agent.
- Under equal thinking-token budgets, single-agent systems matched or outperformed
  multi-agent systems on multi-hop reasoning.
- In a 2026 financial-analysis study, a central coordinator helped on parallel parts
  by about **81%**, but every multi-agent design did **worse** than one agent by
  **39%–70%** on sequential planning.

## 1. Cost and Token Explosion — Complete

- Every subagent gets its own system prompt, task framing, tool definitions, and
  context, so each one re-pays setup cost.
- Anthropic reports ~4x chat tokens for a single agent and ~15x for multi-agent;
  other sources report 3x–10x, and one repository-construction study measured ~8x.
- A misbehaving subagent that recursively spawns more subagents, or a tool returning
  oversized output, can multiply a single query's cost dramatically.
- Early Anthropic versions spawned up to **50 subagents** for simple queries,
  searched endlessly for nonexistent sources, and wasted updates talking past each
  other.
- Prompt caching helps only when subagents share an identical prefix; heterogeneous
  subagent prompts reduce the savings.

**Mitigations:** hard limits in code on subagent count, nesting depth, token/time
budget per subagent, and critic-loop rounds; route to cheaper/smaller models for
read-only workers; require a cost justification before fan-out.

## 2. Latency and Synchronization — Complete

- Anthropic's lead agent executes subagent **waves synchronously**; one slow
  subagent stalls the whole batch. Asynchronous execution was listed as future work.
- Parallelism only lowers wall-clock time when subtasks are genuinely independent;
  otherwise the system waits for the slowest branch.
- Coarse fan-out introduces cold-start latency per subagent (new context, tool
  initialization, repeated file reads or searches).
- A single agent doing sequential work can actually be faster for small tasks because
  it avoids orchestration and handoff overhead.

**Mitigations:** stream partial results, use timeouts and cancellation, split work
into small batches, and only parallelize tasks above a break-even size.

## 3. Context Loss and Handoff Errors — Complete

- Subagents do not see the lead agent's conversation history, prior tool output, or
  sibling subagent discoveries unless explicitly passed.
- Passing full traces to every worker copies the coordinator's context and inflates
  tokens; passing only short summaries can drop details needed downstream.
- Workspace/state sharing is hard: there is no shared transactional store for
  fast-changing in-flight state across parallel agents.
- Implicit decisions made by one agent (naming, conventions, data formats) are
  invisible to peers, producing inconsistent outputs.
- "Telephone game" degradation: each handoff compresses or paraphrases information,
  and errors accumulate. Research on multi-agent pipelines documents cascade failures
  and hallucination snowballs at inter-agent handoffs.
- Parallel subagents studying sibling threads may **duplicate work** because they do
  not know what the others are doing. Anthropic cited a case where two subagents
  investigated the same automotive chip shortage independently.

**Mitigations:** pass structured references to external storage instead of copies;
define explicit subtask boundaries, output schemas, and shared contracts before
fan-out; add a merge/verification step at every fan-in point.

## 4. Error Propagation and False Consensus — Complete

- Errors introduced by one worker propagate through the orchestrator's synthesis and
  can become confident, system-level failures.
- Multi-agent traces analyzed by Cemri et al. (2025) across 7 frameworks and 1,642
  traces identified 14 failure modes in three groups: system design, inter-agent
  misalignment, and task verification/termination. About a third of failures were
  attributed to inter-agent misalignment.
- Agents can converge on a shared false premise ("false consensus") or accept an
  upstream error without verification.
- Failure attribution is hard: when the final answer is wrong, identifying which
  agent/step caused it is an active research problem (Who&When, EMFA, REPA, etc.).
- Parallel branches that merge can hide the origin of a bad fact or decision.

**Mitigations:** add verifier/critic gates at merge points; keep source citations and
provenance; require independent verification before accepting any worker's claim;
model error propagation when debugging failures.

## 5. Coordination and Decomposition Failures — Complete

- Parallel subagents help only when subtasks are truly independent. If subagent B
  needs subagent A's findings, parallelism degenerates into sequential waiting plus
  coordination overhead.
- LLMs are still "not great at coordinating and delegating to other agents in real
  time" (Anthropic).
- Weak delegation prompts, ambiguous instructions, and missing completion criteria
  are recurring root causes of failure.
- Adding agents adds coordination messages, summarization, and potential
  miscommunication at every edge.
- Multi-agent topologies generated automatically by frameworks consistently
  underperformed simple single-agent baselines in at least one study.

**Mitigations:** keep orchestration simple (orchestrator-worker for independent
reads); encode clear objectives, output formats, tool lists, and done criteria in
each subagent prompt; start with one agent and add agents only when measurable
benefit exists.

## 6. Parallel Writes and Shared-State Conflicts — Complete

- Concurrent writes to shared files, databases, or state cause conflicting decisions
  and merge conflicts. Cognition's "Don't Build Multi-Agents" argues agents must
  share full context and implicit decisions; parallel agents cannot see each other's
  decisions.
- Anthropic notes most production multi-agent setups use read-only subagents (web
  search, code search) and that parallel writes are risky.
- Coding-specific failures include overlapping edits, inconsistent interfaces across
  files, and one branch overwriting another's changes.
- Even with git worktrees, reconciliation and testing of merged parallel changes is
  non-trivial and can hide integration bugs.

**Mitigations:** keep writes single-threaded—parallelize reads/research, then let
one agent or a serialized merge step make changes. If write parallelism is required,
isolate branches/worktrees and require contract-first design plus integration tests.

## 7. Evaluation, Observability, and Debugging — Complete

- Debugging spans many async traces; correlating failures across agents requires a
  shared trace ID and per-subagent spans.
- Standard outcome-based evals hide where in the pipeline an error started.
- Multi-agent performance is confounded by higher test-time compute; comparisons
  must normalize thinking-token budget to be fair.
- LLM-judge evaluation works for factual/verifiable rubrics but poorly for creative
  tasks.
- Anthropic started with only ~20 queries for its initial evaluation, illustrating
  how expensive and small multi-agent evals can be.

**Mitigations:** log full agent trajectories with shared trace IDs; compare against a
strong single-agent baseline at equal token/time/cost budgets; include
failure-attribution tooling and regression evals on real traces.

## 8. Security, Prompt Injection, and Attack Surface — Complete

- Every subagent, inter-agent message, and tool interface is an additional attack
  surface.
- A malicious or compromised worker can inject instructions into messages consumed
  by the orchestrator or other workers.
- Shared tools and context can leak sensitive data between agents that should have
  different permissions.
- Error-propagation research highlights false consensus as both a reliability and a
  security risk (e.g., security breaches or operational outages).

**Mitigations:** least-privilege tools per subagent, sanitize/validate inter-agent
messages, isolate untrusted browsing/retrieval workers, and add policy checks at
handoffs and merge points.

## 9. Unpredictable Emergent Behavior and Control — Complete

- Multi-agent interactions produce emergent behaviors that are hard to predict from
  individual agent prompts.
- Early systems lacked hard scaling limits, relying on prompt-level rules that could
  be ignored.
- Agents may debate endlessly, reach premature consensus, or get stuck in
  verification loops.
- Nested subagents can recurse unexpectedly without depth limits.

**Mitigations:** enforce limits in code (max agents, max depth, max rounds, token and
time budgets), use deterministic routing where possible, and monitor for loops and
runaway spawning.

## 10. When Parallel Subagents Are a Poor Fit — Complete

According to the collected sources, avoid parallel subagents when:

- The task is sequential, with each step depending on the previous one.
- Subtasks share mutable state or require many coordinated writes.
- All needed evidence fits in one context window and a single agent can reason over
  it effectively.
- The task is small enough that orchestration overhead exceeds the benefit.
- The task is creative or lacks clear verification criteria.
- Cost, latency budget, or compliance constraints prohibit 3x–15x token spend.

## Complete Per Part — Fixes and Verification

All parts were addressed one by one in the KS Agent codebase. Verification used
`cargo test --manifest-path engine/Cargo.toml` (14 passed), `go test ./...`, and
the full `bash scripts/test.sh` (gofmt, go vet, go test, cargo check, frontend
typecheck — all passed). 8 new Rust unit tests and 1 new Go prompt test were added.

| Part | Issue | Status | What was changed | Test evidence |
| --- | --- | --- | --- | --- |
| 1 | Cost and token explosion / runaway spawning | Fixed + tested | `engine/src/agent.rs`: added hard total subagent budget `subagentMaxTotal` (default 20) with atomic `reserve_subagent_slot`; `internal/agentrunner/runner.go` passes `KS_SUBAGENT_MAX_TOTAL` (documented in `README.md`). Existing `subagentMaxParallel`, `subagentMaxSteps`, output truncation and non-nestable subagent rule remain active. | `subagent_total_cap_enforced_atomically` |
| 2 | Latency and synchronization | Improved + tested | Only read-only `explore` subagents are launched concurrently through `FuturesUnordered` bounded by `subagent_max_parallel`; write-capable subagents run to completion one at a time so the slowest branch cannot force conflicting work. | `only_read_only_explore_roles_run_in_parallel` |
| 3 | Context loss and handoff errors | Fixed + tested | `engine/src/tools.rs`: `delegate_task` schema now accepts optional `context`; `engine/src/agent.rs` `delegate_prompt` injects concise parent context above the task, reducing repeated discovery and lossy handoffs. Context trimming also pins the leading user request. | `delegate_prompt_includes_optional_parent_context`, context trim tests |
| 4 | Error propagation and false consensus | Improved + tested | `engine/src/agent.rs`: subagent streaming retries now honor the configured retry settings (`enabled`, `maxRetries`, `unlimited`, retryable status/network rules) instead of a hardcoded 1 retry; retries are skipped after partial output (`output_started`) to avoid duplicate streams; `subagent_retry` events are emitted. | `subagent_retries_honor_configured_limits_and_stream_guard` |
| 5 | Coordination and decomposition failures | Improved + tested | `internal/agentrunner/runner.go`: parallel and delegator-parallel prompts now require self-contained tasks, use of the `context` field, disjoint workstreams, dependency-ordered writes, and dependency handling; engine enforces read-only-only concurrency. | `TestPromptsIncludeSelfCheckAndSerializedWriteGuidance`, all existing prompt tests |
| 6 | Parallel writes and shared-state conflicts | Fixed + tested | `engine/src/agent.rs`: `role_is_parallel_safe` returns true only for `explore`; `execute`, `debug`, `test`, `preview`, `general` delegates are executed sequentially by the main loop, preventing conflicting concurrent edits. Prompts updated to match. | `only_read_only_explore_roles_run_in_parallel`, prompt tests |
| 7 | Evaluation, observability and debugging | Improved + tested | Existing per-subagent events/records remain; added `subagent_retry` retry event with attempt/maxAttempts/delay and preserved shared run IDs. Go event handler safely ignores new event type. | `subagent_retries_honor_configured_limits_and_stream_guard` + `internal/agentrunner/subagents_test.go` |
| 8 | Security, prompt injection and attack surface | Mitigated + verified | Existing role-based tool allowlists, report-only write blocking, browser write classification and path-jail policy retained; regression test asserts explore cannot write, shell or click and execute cannot ask questions. | `role_tool_policy_blocks_writes_for_explore_and_allows_for_execute` |
| 9 | Emergent behavior and control | Fixed + tested | Hard total subagent cap, bounded parallel concurrency, step limits, no nested subagents (`delegate_task` denied to subagents) and serialized writes together provide deterministic control. | `subagent_total_cap_enforced_atomically`, `only_read_only_explore_roles_run_in_parallel` |
| 10 | Poor fit for parallel subagents | Documented + tested | Prompt guidance explicitly tells the main agent to handle small/sequential tasks itself or delegate a single task, and only fan out independent read-only exploration. | `TestPromptsIncludeSelfCheckAndSerializedWriteGuidance`, existing prompt tests |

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

- Anthropic Engineering, "How we built our multi-agent research system" (June 2025)
  — https://www.anthropic.com/engineering/multi-agent-research-system
- Anthropic / Claude, "Building multi-agent systems: When and how to use them"
  — https://claude.com/resources/articles/building-multi-agent-systems-when-and-how-to-use-them
- Cognition, "Don't Build Multi-Agents" (June 2025)
- Cemri et al., "Why Do Multi-Agent LLM Systems Fail?" NeurIPS 2025
  — https://arxiv.org/abs/2503.13657
- Tran and Kiela, "Single-Agent LLMs Outperform Multi-Agent Systems on Multi-Hop
  Reasoning Under Equal Thinking Token Budgets" (April 2026)
  — https://arxiv.org/abs/2604.02460
- Lyu et al., "When Are Parallel Subagents Effective for Coding? An Empirical Study
  on Repository Construction" (Nov 2026) — https://arxiv.org/abs/2611.33893
- "Single-agent or Multi-agent Systems? Why Not Both?" (2025)
  — https://arxiv.org/html/2505.18286v1
- "The Multi-Agent Tax", ACM CACM blog — https://cacm.acm.org/blogcacm/the-multi-agent-tax
- "Parallel Subagent Orchestration: When Fan-Out Helps, and Exactly Where It Breaks"
  — https://agentropic.ai/blog/parallel-subagent-orchestration
- "Multi-Agent Systems: When Subagents Help and When They Hurt"
  — https://antm.ai/articles/multi-agent-systems-when-subagents-help-and-when-they-hurt
- "Error-Propagation Modeling for Failure Attribution in LLM-Based Multi-Agent
  Systems" (2026) — https://arxiv.org/abs/2610.11600
- "From Local Errors to System Failures: Modeling and Benchmarking Error Propagation
  in Multi-Agent LLM Systems" (2026) — https://arxiv.org/abs/2611.31063
- "Multi-Agent Systems Need to Ask" (2025) — https://arxiv.org/html/2510.07593
- "The Hallucination Snowball: Modeling Error Propagation as State Transitions in
  Multi-Agent LLM Pipelines" (2026) — https://arxiv.org/html/2608.14588
- "A Stylised Model of When Multi-Agent LLM Systems Help" (2026)
  — https://arxiv.org/html/2610.06069v1
- "When Are Parallel Subagents Effective for Coding?" arXiv listing
  — https://arxiv.org/abs/2611.33893
