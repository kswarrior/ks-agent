use crate::context::{self, ChatSummary, Message, ToolCall, ToolCallFunction};
use crate::llm::{self, ProviderError};
use crate::tools::{self, RunContext, ToolModelContext, ToolResult};
use crate::util;
use crate::Engine;
use futures_util::StreamExt;
use serde::Deserialize;
use serde_json::{json, Value};
use std::collections::{HashMap, HashSet};
use std::sync::atomic::{AtomicBool, AtomicU64, Ordering};
use std::sync::{Arc, Mutex};
use tokio::sync::watch;

static SUBAGENT_SEQ: AtomicU64 = AtomicU64::new(1);

const CONTEXT_CHARS_PER_TOKEN: usize = 4;
const SUMMARY_TRIGGER_RATIO: f64 = 0.8;
const SUMMARY_TARGET_RATIO: f64 = 0.35;
const SUMMARY_MAX_TOKENS: i64 = 2000;
const MIN_CONTEXT_CHARS: usize = 4000;

const SUMMARY_SYSTEM_PROMPT: &str = r#"You maintain a rolling handoff summary for a coding agent conversation.

Merge the previous summary with the new transcript. Keep facts that are still true, update anything that changed, and drop details that are no longer useful.

Return the summary in exactly this format:

## Objective
One or two sentences describing the current goal.

## Important Details
- Constraints, decisions, commands, paths, versions, credentials names, errors and user preferences that matter.

## Work State
### Completed
- Finished work, with verification that was run.

### Active
- Work currently in progress and the exact point reached.

### Blocked
- Current blockers, or "- None".

## Next Move
1. The immediate next concrete actions.

## Relevant Files
- Exact file paths and what they contain or need.

Rules:
- Preserve exact file paths, commands, identifiers and error messages.
- Do not invent facts. If something is unknown, say so.
- Do not include code blocks or long logs.
- Keep the summary concise: aim for 300-800 words."#;

#[derive(Deserialize, Default)]
#[serde(rename_all = "camelCase")]
struct ProviderConfig {
    #[serde(default)]
    base_url: String,
    #[serde(default)]
    api_key: String,
}

#[derive(Deserialize, Default)]
#[serde(rename_all = "camelCase")]
struct ModelConfig {
    #[serde(default)]
    id: String,
    #[serde(default)]
    name: String,
    #[serde(default)]
    model_id: String,
    #[serde(default)]
    context_window: i64,
    #[serde(default)]
    vision: bool,
    #[serde(default)]
    audio: bool,
}

#[derive(Deserialize, Default)]
#[serde(rename_all = "camelCase")]
struct SubagentModelConfig {
    #[serde(default)]
    provider: ProviderConfig,
    #[serde(default)]
    model: ModelConfig,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct RunParams {
    run_id: String,
    chat_id: String,
    project_id: String,
    project_path: String,
    provider: ProviderConfig,
    model: ModelConfig,
    #[serde(default)]
    retry: Value,
    #[serde(default)]
    max_steps: i64,
    #[serde(default)]
    subagent_max_steps: i64,
    #[serde(default = "default_subagent_max_parallel")]
    subagent_max_parallel: i64,
    #[serde(default = "default_subagent_max_total")]
    subagent_max_total: i64,
    #[serde(default = "default_context_chars")]
    max_context_chars: usize,
    #[serde(default = "default_history_messages")]
    max_history_messages: usize,
    #[serde(default)]
    system: String,
    #[serde(default)]
    messages: Vec<Message>,
    #[serde(default)]
    summary: Option<ChatSummary>,
    #[serde(default)]
    mcp_tools: Vec<Value>,
    #[serde(default)]
    agent_mode: String,
    #[serde(default)]
    test_failure_policy: String,
    #[serde(default)]
    preview_mismatch_policy: String,
    #[serde(default)]
    subagent_models: HashMap<String, SubagentModelConfig>,
    #[serde(default)]
    disabled_tools: HashSet<String>,
}

fn default_subagent_max_parallel() -> i64 {
    5
}

fn default_subagent_max_total() -> i64 {
    20
}

fn default_context_chars() -> usize {
    240_000
}

fn default_history_messages() -> usize {
    120
}

fn generation_tokens(result: &llm::StreamResult) -> i64 {
    if let Some(tokens) = result.completion_tokens {
        if tokens > 0 {
            return tokens;
        }
    }
    let mut chars = result.content.chars().count() + result.reasoning.chars().count();
    for call in &result.tool_calls {
        chars += call.name.chars().count() + call.arguments.chars().count();
    }
    if chars == 0 {
        0
    } else {
        ((chars + CONTEXT_CHARS_PER_TOKEN - 1) / CONTEXT_CHARS_PER_TOKEN) as i64
    }
}

enum Failure {
    Abort,
    Provider(ProviderError),
    Rpc(String),
}

impl From<ProviderError> for Failure {
    fn from(error: ProviderError) -> Self {
        if error.aborted {
            Failure::Abort
        } else {
            Failure::Provider(error)
        }
    }
}

async fn insert_message(engine: &Engine, message: Value) -> Result<Message, Failure> {
    let result = engine
        .rpc("store.insertMessage", json!({"message": message}))
        .await
        .map_err(Failure::Rpc)?;
    serde_json::from_value(result).map_err(|error| Failure::Rpc(error.to_string()))
}

async fn list_messages(engine: &Engine, chat_id: &str) -> Result<Vec<Message>, Failure> {
    let result = engine
        .rpc("store.listMessages", json!({"chatId": chat_id}))
        .await
        .map_err(Failure::Rpc)?;
    serde_json::from_value(result).map_err(|error| Failure::Rpc(error.to_string()))
}

async fn save_summary(
    engine: &Engine,
    chat_id: &str,
    text: &str,
    covered_message_id: &str,
) -> Result<ChatSummary, Failure> {
    let summary = ChatSummary {
        chat_id: chat_id.to_string(),
        summary: text.to_string(),
        covered_message_id: covered_message_id.to_string(),
        updated_at: util::now_millis(),
    };
    engine
        .rpc(
            "store.saveChatSummary",
            serde_json::to_value(&summary).unwrap_or_else(|_| json!({})),
        )
        .await
        .map_err(Failure::Rpc)?;
    Ok(summary)
}

fn aborted(cancel: &watch::Receiver<bool>) -> bool {
    *cancel.borrow()
}

async fn prepare_context(
    engine: &Engine,
    params: &RunParams,
    history: &[Message],
    summary: &mut Option<ChatSummary>,
    system: &Value,
    budget: usize,
    cancel: &mut watch::Receiver<bool>,
) -> Result<Vec<Value>, Failure> {
    let applied = if context::summary_applies(history, summary.as_ref()) {
        summary.clone()
    } else {
        None
    };
    let remaining =
        context::with_tool_results(&context::history_after_summary(history, applied.as_ref()));
    let groups = context::group_history(&remaining);
    let active_system = context::system_with_summary(system, applied.as_ref());
    let current_chars = context::context_chars(&active_system, &groups);
    let trigger_chars = (budget as f64 * SUMMARY_TRIGGER_RATIO) as usize;
    if groups.len() < 2 || current_chars <= trigger_chars {
        return Ok(context::trim_history(
            &active_system,
            &remaining,
            budget,
            params.max_history_messages,
        ));
    }

    let target_chars = (budget as f64 * SUMMARY_TARGET_RATIO) as usize;
    let mut selected: Vec<Vec<Message>> = Vec::new();
    let mut remaining_chars = current_chars.saturating_sub(
        active_system
            .get("content")
            .and_then(Value::as_str)
            .map(str::len)
            .unwrap_or(0),
    );
    for group in &groups {
        if selected.len() >= groups.len() - 1 || remaining_chars <= target_chars {
            break;
        }
        selected.push(group.clone());
        remaining_chars = remaining_chars.saturating_sub(context::group_chars(group));
    }
    if selected.is_empty() {
        return Ok(context::trim_history(
            &active_system,
            &remaining,
            budget,
            params.max_history_messages,
        ));
    }

    let selected_messages: Vec<Message> = selected.into_iter().flatten().collect();
    let covered_message_id = selected_messages
        .last()
        .map(|message| message.id.clone())
        .unwrap_or_default();
    let estimated_tokens = current_chars.div_ceil(CONTEXT_CHARS_PER_TOKEN);
    engine.emit(
        &params.run_id,
        json!({
            "type": "summary_start",
            "estimatedTokens": estimated_tokens,
            "contextWindow": params.model.context_window
        }),
    );
    let transcript_budget = (budget as f64 * 0.6) as usize;
    let transcript_budget = transcript_budget.clamp(20_000, 120_000);
    let transcript = context::summarize_transcript(&selected_messages, transcript_budget, 8000);
    let previous = summary
        .as_ref()
        .map(|value| value.summary.trim().to_string())
        .unwrap_or_else(|| "(none)".to_string());
    let user = format!(
        "## Previous summary\n{previous}\n\n## New transcript to merge\n{}\n\nUpdate the summary using the required format. Keep facts from the previous summary that remain relevant, update the work state, and add facts from the new transcript.",
        if transcript.is_empty() { "(empty)" } else { &transcript }
    );
    let messages = vec![
        json!({"role": "system", "content": SUMMARY_SYSTEM_PROMPT}),
        json!({"role": "user", "content": user}),
    ];
    match llm::stream_completion(llm::StreamOptions {
        base_url: &params.provider.base_url,
        api_key: &params.provider.api_key,
        model: &params.model.model_id,
        messages,
        tools: None,
        temperature: Some(0.2),
        max_tokens: Some(SUMMARY_MAX_TOKENS),
        idle_timeout_ms: 600_000,
        cancel,
        on_content: None,
        on_reasoning: None,
        output_started: None,
    })
    .await
    {
        Ok(result) => {
            let text = result.content.trim().to_string();
            if text.is_empty() {
                engine.emit(
                    &params.run_id,
                    json!({"type": "summary_error", "message": "Summary response was empty"}),
                );
            } else {
                match save_summary(engine, &params.chat_id, &text, &covered_message_id).await {
                    Ok(saved) => {
                        *summary = Some(saved.clone());
                        engine.emit(&params.run_id, json!({"type": "summary", "summary": saved}));
                    }
                    Err(Failure::Abort) => return Err(Failure::Abort),
                    Err(Failure::Rpc(error)) => {
                        engine.emit(
                            &params.run_id,
                            json!({"type": "summary_error", "message": error}),
                        );
                    }
                    Err(Failure::Provider(error)) => {
                        engine.emit(
                            &params.run_id,
                            json!({"type": "summary_error", "message": error.message}),
                        );
                    }
                }
            }
        }
        Err(error) => {
            if error.aborted || aborted(cancel) {
                return Err(Failure::Abort);
            }
            engine.emit(
                &params.run_id,
                json!({"type": "summary_error", "message": error.message}),
            );
        }
    }
    Ok(context::trim_history(
        &active_system,
        &remaining,
        budget,
        params.max_history_messages,
    ))
}

pub async fn run(
    engine: Engine,
    params_value: Value,
    mut cancel: watch::Receiver<bool>,
) -> Result<(), String> {
    let params: RunParams = match serde_json::from_value(params_value.clone()) {
        Ok(params) => params,
        Err(error) => {
            let run_id = params_value
                .get("runId")
                .and_then(Value::as_str)
                .unwrap_or("");
            engine.emit(
                run_id,
                json!({
                    "type": "error",
                    "error": format!("Invalid run request: {error}"),
                    "message": format!("Invalid run request: {error}"),
                    "title": "Request failed"
                }),
            );
            return Ok(());
        }
    };
    let run_started = util::now_millis();
    let context_window = if params.model.context_window > 0 {
        params.model.context_window as usize
    } else {
        params.max_context_chars / CONTEXT_CHARS_PER_TOKEN
    };
    let budget = MIN_CONTEXT_CHARS.max(context_window.saturating_mul(CONTEXT_CHARS_PER_TOKEN));
    let system = json!({"role": "system", "content": params.system});
    let mut summary = params.summary.clone();
    let mut history = params.messages.clone();
    let partial = Arc::new(Mutex::new(String::new()));
    let tool_ctx = RunContext {
        run_id: params.run_id.clone(),
        chat_id: params.chat_id.clone(),
        project_id: params.project_id.clone(),
        project_path: params.project_path.clone(),
        model: tool_model_context(&params.provider, &params.model),
    };
    let mode = params
        .agent_mode
        .trim()
        .to_ascii_lowercase()
        .replace('_', "-")
        .replace(' ', "-");
    let multi_agent = mode == "multi";
    let combined_mode = matches!(
        mode.as_str(),
        "delegate-parallel"
            | "parallel-delegate"
            | "delegator-parallel"
            | "parallel-delegator"
            | "delegate-parallel-subagents"
            | "parallel-subagents-delegate"
            | "delegator-parallel-subagents"
            | "parallel-subagents-delegator"
    );
    let parallel_mode = combined_mode
        || matches!(
            mode.as_str(),
            "parallel" | "parallel-subagent" | "parallel-subagents" | "swarm"
        );
    let delegate_mode =
        combined_mode || matches!(mode.as_str(), "delegate" | "delegator" | "relay");
    let team_mode = multi_agent || parallel_mode || delegate_mode;
    let mut tool_defs = if delegate_mode {
        tools::defs()
            .into_iter()
            .filter(|def| tool_def_name(def) == "ask_question")
            .collect()
    } else {
        tools::defs()
    };
    tool_defs.retain(|def| !tool_disabled(&params, tool_def_name(def)));
    if team_mode && !tool_disabled(&params, "delegate_task") {
        tool_defs.push(tools::delegate_def());
    }
    if !delegate_mode {
        let mut dynamic = params.mcp_tools.clone();
        dynamic.retain(|def| !tool_disabled(&params, tool_def_name(def)));
        tool_defs.extend(dynamic);
    }

    let mut messages = match prepare_context(
        &engine,
        &params,
        &history,
        &mut summary,
        &system,
        budget,
        &mut cancel,
    )
    .await
    {
        Ok(messages) => messages,
        Err(Failure::Abort) => {
            emit_aborted(&engine, &params, &partial, run_started).await?;
            return Ok(());
        }
        Err(Failure::Provider(error)) => {
            emit_failure(&engine, &params, &error, None, None);
            return Ok(());
        }
        Err(Failure::Rpc(error)) => {
            emit_rpc_failure(&engine, &params, &error);
            return Ok(());
        }
    };

    let max_steps = params.max_steps.max(0);
    let subagent_max_total = normalize_subagent_max_total(params.subagent_max_total);
    let subagent_total = Arc::new(AtomicU64::new(0));
    let mut step = 0i64;
    loop {
        if max_steps > 0 && step >= max_steps {
            break;
        }
        step += 1;
        if aborted(&cancel) {
            emit_aborted(&engine, &params, &partial, run_started).await?;
            return Ok(());
        }
        engine.emit(
            &params.run_id,
            json!({"type": "step", "step": step, "maxSteps": max_steps}),
        );
        engine.emit(
            &params.run_id,
            json!({"type": "assistant_start", "step": step}),
        );
        let step_started = util::now_millis();
        if let Ok(mut value) = partial.lock() {
            value.clear();
        }
        let output_started = Arc::new(AtomicBool::new(false));
        #[allow(unused_assignments)]
        let mut arrived: Option<(llm::StreamResult, i64)> = None;
        let mut attempt = 0i64;
        #[allow(unused_assignments)]
        let mut provider_attempts = 0i64;

        loop {
            provider_attempts = attempt + 1;
            if let Ok(mut value) = partial.lock() {
                value.clear();
            }
            output_started.store(false, Ordering::SeqCst);
            let attempt_started = util::now_millis();
            let partial_ref = partial.clone();
            let started_ref = output_started.clone();
            let content_engine = engine.clone();
            let reasoning_engine = engine.clone();
            let content_run_id = params.run_id.clone();
            let reasoning_run_id = params.run_id.clone();
            let started_for_stream = started_ref.clone();
            let result = llm::stream_completion(llm::StreamOptions {
                base_url: &params.provider.base_url,
                api_key: &params.provider.api_key,
                model: &params.model.model_id,
                messages: messages.clone(),
                tools: Some(tool_defs.clone()),
                temperature: None,
                max_tokens: None,
                idle_timeout_ms: 600_000,
                cancel: &mut cancel,
                on_content: Some(Box::new(move |text: &str| {
                    if let Ok(mut value) = partial_ref.lock() {
                        value.push_str(text);
                    }
                    started_ref.store(true, Ordering::SeqCst);
                    content_engine.emit(&content_run_id, json!({"type": "token", "text": text}));
                })),
                on_reasoning: Some(Box::new(move |text: &str| {
                    reasoning_engine.emit(
                        &reasoning_run_id,
                        json!({"type": "reasoning", "text": text}),
                    );
                })),
                output_started: Some(started_for_stream),
            })
            .await;

            match result {
                Ok(result) => {
                    let generation_ms = (util::now_millis() - attempt_started).max(1);
                    arrived = Some((result, generation_ms));
                    break;
                }
                Err(error) => {
                    if error.aborted || aborted(&cancel) {
                        emit_aborted(&engine, &params, &partial, run_started).await?;
                        return Ok(());
                    }
                    let settings = if params.retry.is_null() {
                        json!({"enabled": true, "unlimited": false, "maxRetries": 2,
                            "baseDelayMs": 1000, "maxDelayMs": 10000, "multiplier": 2.0,
                            "jitter": true, "retryOnNetwork": true, "retryOnServerErrors": true,
                            "retryOnStatusCodes": [408, 409, 425, 429], "honorRetryAfter": true})
                    } else {
                        params.retry.clone()
                    };
                    let retry_enabled = settings
                        .get("enabled")
                        .and_then(Value::as_bool)
                        .unwrap_or(true);
                    let unlimited = settings
                        .get("unlimited")
                        .and_then(Value::as_bool)
                        .unwrap_or(false);
                    let max_retries = settings
                        .get("maxRetries")
                        .and_then(Value::as_i64)
                        .unwrap_or(2);
                    let allowed = retry_enabled
                        && !output_started.load(Ordering::SeqCst)
                        && llm::retryable(&error, &settings)
                        && (unlimited || attempt < max_retries);
                    if !allowed {
                        emit_failure(
                            &engine,
                            &params,
                            &error,
                            Some(provider_attempts),
                            Some(llm::retryable(&error, &settings)),
                        );
                        return Ok(());
                    }
                    let delay = llm::retry_delay(&error, attempt, &settings);
                    let mut event = llm::describe(&error, Some(provider_attempts), Some(true));
                    if let Some(object) = event.as_object_mut() {
                        object.insert("type".into(), json!("retry"));
                        object.insert("attempt".into(), json!(provider_attempts));
                        object.insert(
                            "maxAttempts".into(),
                            if unlimited {
                                Value::Null
                            } else {
                                json!(max_retries)
                            },
                        );
                        object.insert("unlimited".into(), json!(unlimited));
                        object.insert("delayMs".into(), json!(delay));
                        object.insert("nextAt".into(), json!(util::now_millis() + delay));
                    }
                    engine.emit(&params.run_id, event);
                    tokio::select! {
                        _ = cancel.changed() => {
                            emit_aborted(&engine, &params, &partial, run_started).await?;
                            return Ok(());
                        }
                        _ = tokio::time::sleep(std::time::Duration::from_millis(delay as u64)) => {}
                    }
                    attempt += 1;
                }
            }
        }

        let Some((result, generation_ms)) = arrived else {
            emit_rpc_failure(&engine, &params, "Provider returned no result");
            return Ok(());
        };
        let _ = provider_attempts;
        let completion_tokens = generation_tokens(&result);
        let generation_ms = generation_ms.max(1);

        if !result.tool_calls.is_empty() {
            let calls: Vec<ToolCall> = result
                .tool_calls
                .iter()
                .enumerate()
                .map(|(index, call)| {
                    let id = if call.id.is_empty() {
                        format!("call_{step}_{index}")
                    } else {
                        call.id.clone()
                    };
                    let arguments = if call.arguments.is_empty() {
                        "{}".to_string()
                    } else {
                        call.arguments.clone()
                    };
                    ToolCall {
                        id,
                        kind: "function".to_string(),
                        function: ToolCallFunction {
                            name: call.name.clone(),
                            arguments,
                        },
                    }
                })
                .collect();
            let assistant = insert_message(
                &engine,
                json!({
                    "chatId": params.chat_id,
                    "role": "assistant",
                    "content": result.content,
                    "reasoning": result.reasoning,
                    "toolCalls": calls,
                    "modelId": params.model.id,
                    "durationMs": util::now_millis() - step_started,
                    "completionTokens": completion_tokens,
                    "generationMs": generation_ms
                }),
            )
            .await;
            let assistant = match assistant {
                Ok(message) => message,
                Err(Failure::Abort) => {
                    emit_aborted(&engine, &params, &partial, run_started).await?;
                    return Ok(());
                }
                Err(Failure::Rpc(error)) => {
                    emit_rpc_failure(&engine, &params, &error);
                    return Ok(());
                }
                Err(Failure::Provider(_)) => {
                    emit_rpc_failure(&engine, &params, "could not save assistant message");
                    return Ok(());
                }
            };
            let _ = assistant;

            let mut parallel_results: HashMap<String, (ToolResult, i64)> = HashMap::new();
            if parallel_mode {
                let delegate_calls: Vec<&ToolCall> = calls
                    .iter()
                    .filter(|call| {
                        call.function.name == "delegate_task"
                            && !tool_disabled(&params, &call.function.name)
                            && role_is_parallel_safe(&delegate_role(&call.function.arguments))
                    })
                    .collect();
                if delegate_calls.len() > 1 {
                    for call in &delegate_calls {
                        engine.emit(
                            &params.run_id,
                            json!({
                                "type": "tool_start",
                                "call": {"id": call.id, "name": call.function.name, "arguments": call.function.arguments}
                            }),
                        );
                    }
                    let max_parallel = params.subagent_max_parallel.max(1) as usize;
                    let mut remaining = delegate_calls.into_iter();
                    let mut running = futures_util::stream::FuturesUnordered::new();
                    loop {
                        while running.len() < max_parallel {
                            let Some(call) = remaining.next() else {
                                break;
                            };
                            let args = tools::parse_arguments(&call.function.arguments);
                            let call_id = call.id.clone();
                            let engine_ref = &engine;
                            let params_ref = &params;
                            let mut child_cancel = cancel.clone();
                            let counter = subagent_total.clone();
                            running.push(async move {
                                let started = util::now_millis();
                                let result = run_delegate(
                                    engine_ref,
                                    params_ref,
                                    &mut child_cancel,
                                    &args,
                                    &call_id,
                                    counter.as_ref(),
                                    subagent_max_total,
                                )
                                .await;
                                (call_id, result, util::now_millis().saturating_sub(started))
                            });
                        }
                        let Some((call_id, result, duration)) = running.next().await else {
                            break;
                        };
                        parallel_results.insert(call_id, (result, duration));
                    }
                }
            }

            // Single-agent turns that batch independent read-only calls (for
            // example several read_file/grep/glob calls) execute them
            // concurrently instead of serially. Write, shell, browser, MCP,
            // extension, preview and question tools stay sequential.
            let read_calls: Vec<&ToolCall> = calls
                .iter()
                .filter(|call| {
                    !delegate_mode
                        && is_parallel_read_tool(&call.function.name)
                        && !tool_disabled(&params, &call.function.name)
                        && !parallel_results.contains_key(&call.id)
                })
                .collect();
            if read_calls.len() > 1 {
                for call in &read_calls {
                    engine.emit(
                        &params.run_id,
                        json!({
                            "type": "tool_start",
                            "call": {"id": call.id, "name": call.function.name, "arguments": call.function.arguments}
                        }),
                    );
                }
                let max_parallel = params.subagent_max_parallel.max(1) as usize;
                let mut remaining = read_calls.into_iter();
                let mut running = futures_util::stream::FuturesUnordered::new();
                loop {
                    while running.len() < max_parallel {
                        let Some(call) = remaining.next() else {
                            break;
                        };
                        let args = tools::parse_arguments(&call.function.arguments);
                        let call_id = call.id.clone();
                        let name = call.function.name.clone();
                        let engine_ref = &engine;
                        let ctx_ref = &tool_ctx;
                        let mut child_cancel = cancel.clone();
                        running.push(async move {
                            let started = util::now_millis();
                            let result =
                                tools::execute(engine_ref, ctx_ref, &name, &args, &mut child_cancel)
                                    .await;
                            (
                                call_id,
                                result,
                                util::now_millis().saturating_sub(started),
                            )
                        });
                    }
                    let Some((call_id, result, duration)) = running.next().await else {
                        break;
                    };
                    parallel_results.insert(call_id, (result, duration));
                }
            }

            for call in &calls {
                if aborted(&cancel) {
                    emit_aborted(&engine, &params, &partial, run_started).await?;
                    return Ok(());
                }
                let precomputed = parallel_results.remove(&call.id);
                if precomputed.is_none() {
                    engine.emit(
                        &params.run_id,
                        json!({
                            "type": "tool_start",
                            "call": {"id": call.id, "name": call.function.name, "arguments": call.function.arguments}
                        }),
                    );
                }
                let started = util::now_millis();
                let args = tools::parse_arguments(&call.function.arguments);
                let (tool_result, duration_ms) = if let Some((result, duration)) = precomputed {
                    (result, duration)
                } else {
                    let tool_result = if tool_disabled(&params, &call.function.name) {
                        ToolResult::fail(format!(
                            "Tool {} is disabled in Settings → Tools.",
                            call.function.name
                        ))
                    } else if call.function.name == "delegate_task" {
                        if team_mode {
                            run_delegate(
                                &engine,
                                &params,
                                &mut cancel,
                                &args,
                                &call.id,
                                subagent_total.as_ref(),
                                subagent_max_total,
                            )
                            .await
                        } else {
                            ToolResult::fail(
                                "delegate_task is only available in Multi-Agent, Parallel, or Delegator mode",
                            )
                        }
                    } else if delegate_mode && call.function.name != "ask_question" {
                        ToolResult::fail(format!(
                            "Delegator mode: the main agent cannot use {} itself. Hand the work to a subagent with delegate_task instead.",
                            call.function.name
                        ))
                    } else {
                        tools::execute(&engine, &tool_ctx, &call.function.name, &args, &mut cancel)
                            .await
                    };
                    (tool_result, util::now_millis().saturating_sub(started))
                };
                if aborted(&cancel) {
                    emit_aborted(&engine, &params, &partial, run_started).await?;
                    return Ok(());
                }
                let inserted = insert_message(
                    &engine,
                    json!({
                        "chatId": params.chat_id,
                        "role": "tool",
                        "content": tool_result.output,
                        "toolCallId": call.id
                    }),
                )
                .await;
                if let Err(Failure::Rpc(error)) = inserted {
                    emit_rpc_failure(&engine, &params, &error);
                    return Ok(());
                }
                engine.emit(
                    &params.run_id,
                    json!({
                        "type": "tool_end",
                        "call": {"id": call.id, "name": call.function.name, "arguments": call.function.arguments},
                        "result": {"ok": tool_result.ok, "output": tool_result.output},
                        "durationMs": duration_ms
                    }),
                );
            }

            history = match list_messages(&engine, &params.chat_id).await {
                Ok(history) => history,
                Err(Failure::Abort) => {
                    emit_aborted(&engine, &params, &partial, run_started).await?;
                    return Ok(());
                }
                Err(Failure::Rpc(error)) => {
                    emit_rpc_failure(&engine, &params, &error);
                    return Ok(());
                }
                Err(Failure::Provider(_)) => {
                    emit_rpc_failure(&engine, &params, "could not reload messages");
                    return Ok(());
                }
            };
            messages = match prepare_context(
                &engine,
                &params,
                &history,
                &mut summary,
                &system,
                budget,
                &mut cancel,
            )
            .await
            {
                Ok(messages) => messages,
                Err(Failure::Abort) => {
                    emit_aborted(&engine, &params, &partial, run_started).await?;
                    return Ok(());
                }
                Err(Failure::Provider(error)) => {
                    emit_failure(&engine, &params, &error, None, None);
                    return Ok(());
                }
                Err(Failure::Rpc(error)) => {
                    emit_rpc_failure(&engine, &params, &error);
                    return Ok(());
                }
            };
            continue;
        }

        let final_message = insert_message(
            &engine,
            json!({
                "chatId": params.chat_id,
                "role": "assistant",
                "content": result.content,
                "reasoning": result.reasoning,
                "modelId": params.model.id,
                "durationMs": util::now_millis() - run_started,
                "completionTokens": completion_tokens,
                "generationMs": generation_ms
            }),
        )
        .await;
        match final_message {
            Ok(message) => {
                engine.emit(&params.run_id, json!({"type": "done", "message": message}));
            }
            Err(Failure::Abort) => {
                emit_aborted(&engine, &params, &partial, run_started).await?;
                return Ok(());
            }
            Err(Failure::Rpc(error)) => emit_rpc_failure(&engine, &params, &error),
            Err(Failure::Provider(_)) => {
                emit_rpc_failure(&engine, &params, "could not save assistant message")
            }
        }
        return Ok(());
    }

    let notice = format!(
        "Stopped after {max_steps} steps without finishing. The task may be incomplete; continue with a narrower instruction."
    );
    match insert_message(
        &engine,
        json!({
            "chatId": params.chat_id,
            "role": "assistant",
            "content": notice,
            "modelId": params.model.id,
            "durationMs": util::now_millis() - run_started
        }),
    )
    .await
    {
        Ok(message) => {
            engine.emit(
                &params.run_id,
                json!({"type": "done", "message": message, "maxStepsReached": true}),
            );
        }
        Err(Failure::Rpc(error)) => emit_rpc_failure(&engine, &params, &error),
        Err(_) => emit_rpc_failure(&engine, &params, "could not save final message"),
    }
    Ok(())
}

fn normalized_policy(value: &str) -> &'static str {
    let lowered = value.trim().to_ascii_lowercase();
    if matches!(lowered.as_str(), "autofix" | "auto-fix" | "self" | "fix") {
        "autofix"
    } else {
        "report"
    }
}

fn retry_settings(params: &RunParams) -> Value {
    if params.retry.is_null() {
        json!({"enabled": true, "unlimited": false, "maxRetries": 2,
            "baseDelayMs": 1000, "maxDelayMs": 10000, "multiplier": 2.0,
            "jitter": true, "retryOnNetwork": true, "retryOnServerErrors": true,
            "retryOnStatusCodes": [408, 409, 425, 429], "honorRetryAfter": true})
    } else {
        params.retry.clone()
    }
}

fn normalize_subagent_max_total(value: i64) -> usize {
    if value <= 0 {
        20
    } else {
        value as usize
    }
}

fn reserve_subagent_slot(counter: &AtomicU64, max_total: usize) -> bool {
    counter
        .try_update(Ordering::SeqCst, Ordering::SeqCst, |current| {
            if current >= max_total as u64 {
                None
            } else {
                Some(current + 1)
            }
        })
        .is_ok()
}

struct RetryConfig {
    enabled: bool,
    unlimited: bool,
    max_retries: i64,
}

fn parse_retry_config(settings: &Value) -> RetryConfig {
    RetryConfig {
        enabled: settings
            .get("enabled")
            .and_then(Value::as_bool)
            .unwrap_or(true),
        unlimited: settings
            .get("unlimited")
            .and_then(Value::as_bool)
            .unwrap_or(false),
        max_retries: settings
            .get("maxRetries")
            .and_then(Value::as_i64)
            .unwrap_or(2)
            .max(0),
    }
}

fn retry_allowed(config: &RetryConfig, attempt: i64, output_started: bool, error: &ProviderError, settings: &Value) -> bool {
    config.enabled
        && !output_started
        && llm::retryable(error, settings)
        && (config.unlimited || attempt < config.max_retries)
}

fn delegate_role(arguments: &str) -> String {
    let args = tools::parse_arguments(arguments);
    let role = args
        .get("role")
        .and_then(Value::as_str)
        .unwrap_or("general")
        .trim()
        .to_ascii_lowercase();
    if role.is_empty() {
        "general".to_string()
    } else {
        role
    }
}

/// Only genuinely read-only workers run concurrently. Write-capable roles are
/// executed one at a time by the main loop so parallel agents cannot make
/// conflicting edits in the shared project workspace.
fn role_is_parallel_safe(role: &str) -> bool {
    role == "explore"
}

fn delegate_prompt(task: &str, context: &str) -> String {
    let context = context.trim();
    if context.is_empty() {
        task.trim().to_string()
    } else {
        format!(
            "## Parent context\n{context}\n\n## Task\n{}",
            task.trim()
        )
    }
}

fn is_parallel_read_tool(name: &str) -> bool {
    matches!(
        name,
        "list_chat_extensions"
            | "read_file"
            | "read_multiple_files"
            | "list_dir"
            | "glob"
            | "find_files"
            | "tree"
            | "grep"
            | "get_file_info"
            | "lsp_diagnostics"
            | "use_skill"
            | "open_image"
            | "display_image"
            | "analyze_image"
            | "describe_image"
            | "gif_info"
            | "display_gif"
            | "analyze_gif"
            | "video_info"
            | "display_video"
            | "video_analyze"
            | "git_status"
            | "git_diff"
            | "git_log"
            | "git_branch"
            | "webfetch"
            | "websearch"
    )
}

fn browser_is_write_tool(name: &str) -> bool {
    matches!(
        name,
        "browser_close"
            | "browser_install"
            | "browser_click"
            | "browser_double_click"
            | "browser_right_click"
            | "browser_hover"
            | "browser_mouse_move"
            | "browser_drag"
            | "browser_type"
            | "browser_press_key"
            | "browser_select_option"
            | "browser_fill_form"
            | "browser_submit_form"
            | "browser_upload_file"
            | "browser_download"
            | "browser_evaluate"
            | "browser_tab_new"
            | "browser_tab_switch"
            | "browser_tab_close"
            | "browser_window_new"
            | "browser_window_resize"
            | "browser_cookies_set"
            | "browser_cookies_clear"
            | "browser_storage_set"
            | "browser_session_save"
            | "browser_session_restore"
            | "browser_clear_data"
            | "browser_handle_dialog"
            | "browser_verification_resume"
            | "browser_set_viewport"
            | "browser_set_user_agent"
            | "browser_emulate_media"
            // Extended browser surface (state-changing tools).
            | "browser_restart"
            | "browser_set_zoom"
            | "browser_move_mouse"
            | "browser_drag_and_drop"
            | "browser_key_combination"
            | "browser_clear_input"
            | "browser_focus"
            | "browser_blur"
            | "browser_check_checkbox"
            | "browser_uncheck_checkbox"
            | "browser_select_radio"
            | "browser_download_file"
            | "browser_new_tab"
            | "browser_close_tab"
            | "browser_switch_tab"
            | "browser_duplicate_tab"
            | "browser_new_window"
            | "browser_close_window"
            | "browser_save_session"
            | "browser_restore_session"
            | "browser_clear_session"
            | "browser_set_cookie"
            | "browser_clear_cookies"
            | "browser_accept_dialog"
            | "browser_dismiss_dialog"
            // File-writing browser tools: screenshots/print/save persist
            // files into the project, so read-only and report-only
            // subagents must not run them.
            | "browser_screenshot"
            | "browser_screenshot_full_page"
            | "browser_screenshot_element"
            | "browser_analyze_screenshot"
            | "browser_print_page"
            | "browser_save_page"
    )
}

fn browser_read_tool(name: &str) -> bool {
    name.starts_with("browser_") && !browser_is_write_tool(name)
}

fn is_write_tool(name: &str) -> bool {
    if browser_is_write_tool(name) {
        return true;
    }
    matches!(
        name,
        "write_file"
            | "edit_file"
            | "apply_patch"
            | "append_file"
            | "delete_file"
            | "move_file"
            | "create_dir"
            | "copy_file"
            | "git_init"
            | "git_commit"
            | "git_push"
            | "git_pull"
            | "preview_image"
            | "gif_extract_frames"
            | "gif_preview"
            | "video_extract_frames"
            | "video_extract_audio"
            | "video_preview"
            | "android_apps"
            | "android_screen"
            | "android_input"
            | "android_ui"
            | "android_logs"
            | "android_device"
            | "android_test"
    )
}

fn allows_media_generation(name: &str) -> bool {
    matches!(
        name,
        "preview_image"
            | "gif_extract_frames"
            | "gif_preview"
            | "video_extract_frames"
            | "video_extract_audio"
            | "video_preview"
    )
}

fn tool_def_name(def: &Value) -> &str {
    def.get("function")
        .and_then(|function| function.get("name"))
        .and_then(Value::as_str)
        .unwrap_or("")
}

fn tool_disabled(params: &RunParams, name: &str) -> bool {
    params.disabled_tools.contains(name)
}

fn role_allows_tool(role: &str, name: &str) -> bool {
    if name == "delegate_task" || name == "ask_question" {
        return false;
    }
    let common_read = matches!(
        name,
        "read_file"
            | "read_multiple_files"
            | "list_dir"
            | "glob"
            | "find_files"
            | "tree"
            | "grep"
            | "get_file_info"
            | "use_skill"
            | "list_chat_extensions"
            | "lsp_diagnostics"
            | "open_image"
            | "display_image"
            | "analyze_image"
            | "describe_image"
            | "gif_info"
            | "display_gif"
            | "analyze_gif"
            | "video_info"
            | "display_video"
            | "video_analyze"
    );
    if common_read || browser_read_tool(name) {
        return true;
    }
    match role {
        "explore" => matches!(name, "webfetch" | "websearch"),
        "execute" => {
            allows_media_generation(name)
                || matches!(
                    name,
                    "write_file"
                        | "edit_file"
                        | "apply_patch"
                        | "append_file"
                        | "delete_file"
                        | "move_file"
                        | "create_dir"
                        | "copy_file"
                        | "run_shell"
                        | "update_plan"
                        | "set_task_report"
                        | "git_init"
                        | "git_status"
                        | "git_diff"
                        | "git_log"
                        | "git_branch"
                        | "git_commit"
                        | "git_push"
                        | "git_pull"
                        | "webfetch"
                        | "websearch"
                        | "android_preview"
                        | "android_apps"
                        | "android_screen"
                        | "android_input"
                        | "android_ui"
                        | "android_logs"
                        | "android_device"
                        | "android_test"
                )
                || name.starts_with("browser_")
                || name.starts_with("mcp_")
                || name.starts_with("ext_")
        }
        "debug" => {
            allows_media_generation(name)
                || matches!(
                    name,
                    "write_file"
                        | "edit_file"
                        | "apply_patch"
                        | "append_file"
                        | "delete_file"
                        | "move_file"
                        | "create_dir"
                        | "copy_file"
                        | "run_shell"
                        | "update_plan"
                        | "set_task_report"
                        | "git_status"
                        | "git_diff"
                        | "git_log"
                        | "git_branch"
                        | "preview_app"
                        | "open_preview"
                        | "webfetch"
                        | "websearch"
                        | "android_preview"
                        | "android_apps"
                        | "android_screen"
                        | "android_input"
                        | "android_ui"
                        | "android_logs"
                        | "android_device"
                        | "android_test"
                )
                || name.starts_with("browser_")
                || name.starts_with("mcp_")
                || name.starts_with("ext_")
        }
        "test" => {
            allows_media_generation(name)
                || matches!(
                    name,
                    "write_file"
                        | "edit_file"
                        | "apply_patch"
                        | "append_file"
                        | "run_shell"
                        | "update_plan"
                        | "set_task_report"
                        | "preview_app"
                        | "webfetch"
                        | "websearch"
                        | "android_preview"
                        | "android_apps"
                        | "android_screen"
                        | "android_input"
                        | "android_ui"
                        | "android_logs"
                        | "android_device"
                        | "android_test"
                )
                || name.starts_with("browser_")
                || name.starts_with("mcp_")
                || name.starts_with("ext_")
        }
        "preview" => {
            allows_media_generation(name)
                || matches!(
                    name,
                    "write_file"
                        | "edit_file"
                        | "apply_patch"
                        | "append_file"
                        | "run_shell"
                        | "update_plan"
                        | "preview_app"
                        | "open_preview"
                        | "webfetch"
                        | "websearch"
                        | "android_preview"
                        | "android_apps"
                        | "android_screen"
                        | "android_input"
                        | "android_ui"
                        | "android_logs"
                        | "android_device"
                        | "android_test"
                )
                || name.starts_with("browser_")
                || name.starts_with("mcp_")
                || name.starts_with("ext_")
        }
        "general" => {
            allows_media_generation(name)
                || matches!(
                    name,
                    "write_file"
                        | "edit_file"
                        | "apply_patch"
                        | "append_file"
                        | "delete_file"
                        | "move_file"
                        | "create_dir"
                        | "copy_file"
                        | "run_shell"
                        | "update_plan"
                        | "set_task_report"
                        | "git_init"
                        | "git_status"
                        | "git_diff"
                        | "git_log"
                        | "git_branch"
                        | "git_commit"
                        | "git_push"
                        | "git_pull"
                        | "webfetch"
                        | "websearch"
                        | "preview_app"
                        | "open_preview"
                        | "android_preview"
                        | "android_apps"
                        | "android_screen"
                        | "android_input"
                        | "android_ui"
                        | "android_logs"
                        | "android_device"
                        | "android_test"
                )
                || name.starts_with("browser_")
                || name.starts_with("mcp_")
                || name.starts_with("ext_")
        }
        _ => false,
    }
}

fn tool_model_context(provider: &ProviderConfig, model: &ModelConfig) -> ToolModelContext {
    ToolModelContext {
        provider_base_url: provider.base_url.clone(),
        provider_api_key: provider.api_key.clone(),
        id: model.id.clone(),
        name: model.name.clone(),
        model_id: model.model_id.clone(),
        context_window: model.context_window,
        vision: model.vision,
        audio: model.audio,
    }
}

fn subagent_model_config<'a>(
    params: &'a RunParams,
    role: &str,
) -> (&'a ProviderConfig, &'a ModelConfig) {
    if let Some(config) = params.subagent_models.get(role) {
        if !config.provider.base_url.trim().is_empty() && !config.model.model_id.trim().is_empty() {
            return (&config.provider, &config.model);
        }
    }
    (&params.provider, &params.model)
}

fn subagent_tool_allowed(role: &str, params: &RunParams, name: &str) -> bool {
    let report_only = match role {
        "test" => normalized_policy(&params.test_failure_policy) == "report",
        "preview" => normalized_policy(&params.preview_mismatch_policy) == "report",
        _ => false,
    };
    role_allows_tool(role, name) && !(report_only && is_write_tool(name))
}

fn subagent_tool_defs(role: &str, params: &RunParams) -> Vec<Value> {
    let mut all = tools::defs();
    all.extend(params.mcp_tools.clone());
    all.into_iter()
        .filter(|def| {
            let name = tool_def_name(def);
            !tool_disabled(params, name) && subagent_tool_allowed(role, params, name)
        })
        .collect()
}

fn subagent_prompt(role: &str, params: &RunParams) -> String {
    let label = match role {
        "explore" => "EXPLORE",
        "execute" => "EXECUTE",
        "debug" => "DEBUG & FIX",
        "test" => "TEST & FIX",
        "preview" => "PREVIEW & MATCH",
        _ => "GENERAL",
    };
    let common = format!(
        "You are the {label} subagent managed by the main KS Agent orchestrator.\n\
         Project root (the only writable workspace): {}\n\n\
         Rules:\n\
         - Complete the delegated task and return a compact, evidence-based report to the main agent.\n\
         - Never read or write outside the project. Never invent file contents, paths or command output.\n\
         - You cannot ask the user questions or create more subagents; make reasonable decisions and report assumptions.\n\
         - Batch related reads or independent tool calls into the same assistant turn whenever safe to conserve steps.\n\
         - For project images, GIFs and videos use the media tools (open_image, preview_image, analyze_image, describe_image, gif_*, video_*). Analyzed media is displayed inline in chat alongside the analysis (unsupported formats get an automatic preview). Vision/audio analysis requires the current model capability; never guess media content when a tool reports a capability error.\n\
         - For Android apps, use android_preview to build the debug APK, start/reuse the real emulator, install/launch the app, inspect the live screen and interact (tap/swipe/text/key/back/home/recents/rotate); stop it when done to release emulator RAM. Use the Android toolkit tools for deeper testing: android_apps (apps/lifecycle/deep links), android_screen (screenshots/vision/state/rotation), android_input (gestures/text/keys), android_ui (UI hierarchy selectors/tap/fill/wait/assert), android_logs (logcat/crashes/errors/network), android_device (permissions/notifications/dialogs/lifecycle/info) and android_test (multi-step flows with assertions, bug detection, screenshots and JSON/Markdown reports). The emulator starts lazily and stops when idle; consequential actions require confirmation.\n\
         - For web browsing and online research, use the browser_* tools. Search with browser_search, browser_search_bing or browser_search_duckduckgo (no API keys; Bing/DuckDuckGo preferred because Google often CAPTCHA-blocks server IPs — if Google returns verificationRequired, switch engine instead of retrying Google), open pages with browser_open_result or browser_navigate, inspect before acting with browser_snapshot, read with browser_read_page/browser_summarize_page, and interact with browser_click/browser_type/browser_fill_form/browser_scroll. Verify actions with snapshot or screenshots.\n\
         - Never solve or bypass CAPTCHAs, Cloudflare challenges, OTPs or logins. If a page requires human verification, stop and report exactly which page/challenge is pending so the user can complete it in the real browser window (browser_launch with headless=false, then browser_verification_resume); resume the task only after the user confirms completion. Consequential actions (purchases, payments, deletions, important form submissions, downloads/uploads outside approved paths, sensitive inputs) require explicit user confirmation; if confirmation is unavailable, do not perform them and report the blocker. Never echo passwords, tokens, cookie values or session secrets.\n\
         - Keep the final report focused: status, findings or files changed, commands run, and exact errors if any.",
        params.project_path
    );
    let role_block = match role {
        "explore" => "ROLE: EXPLORE (read-only reconnaissance).\n\
            Inspect the project to locate relevant files, understand architecture and conventions, and report exact paths, symbols and constraints that matter for the task. Do not modify files.\n\
            Finish with a concise map of the code relevant to the task and recommended next steps."
            .to_string(),
        "execute" => "ROLE: EXECUTE (implementation).\n\
            Implement the requested change in the project. Read files before editing, preserve existing style and keep changes scoped. Prefer apply_patch for multi-hunk edits. Run relevant builds/checks when practical.\n\
            Finish with the files changed, approach taken, and verification you ran."
            .to_string(),
        "debug" => "ROLE: DEBUG & FIX (bug reproduction and repair).\n\
            Reproduce the reported bug first with the most direct test, command or scenario and capture the exact failure. Trace the root cause through logs, errors and the relevant code instead of guessing. Apply the smallest safe fix, preserve existing behavior outside the bug, and rerun the reproduction plus relevant tests, builds or checks to prove the fix. If the bug cannot be reproduced or fixed safely, report the exact evidence and blocker.\n\
            Finish with: root cause, files changed, verification commands and results, and any remaining risk."
            .to_string(),
        "test" => {
            let policy = normalized_policy(&params.test_failure_policy);
            let policy_text = if policy == "autofix" {
                "Testing failure policy: AUTO-FIX.\nWhen a test, build, typecheck or lint run fails because of the project code, diagnose the failure and fix the code yourself, then re-run the failing check. Repeat up to 3 fix attempts. If it still fails after that, stop, keep safe fixes, and report the exact command, error summary and what you tried to the main agent."
            } else {
                "Testing failure policy: REPORT TO MAIN AGENT.\nDo not modify source files. Run the relevant checks, diagnose the failures from logs and code, and report the exact failing command, error summary, relevant file/line and recommended fix to the main agent."
            };
            format!(
                "ROLE: TEST & FIX (verification).\n\
                 Run the most relevant tests, build, typecheck or lint commands for the delegated scope. Inspect failures carefully and follow the policy below.\n\
                 {policy_text}\n\
                 Finish with: status (passed / fixed / failed), commands run, and remaining failures or what you changed."
            )
        }
        "preview" => {
            let policy = normalized_policy(&params.preview_mismatch_policy);
            let policy_text = if policy == "autofix" {
                "Preview mismatch policy: AUTO-FIX.\nIf the preview has errors or does not match the requested behavior/requirements, inspect the preview URL, logs and code, fix the code yourself, restart or refresh the preview as needed and re-verify. Repeat up to 3 fix attempts. If it still does not match, stop and report the exact mismatch with evidence to the main agent."
            } else {
                "Preview mismatch policy: REPORT TO MAIN AGENT.\nDo not modify source files. Inspect the preview and report the exact mismatch with evidence (URL, route, expected vs actual, logs/errors, relevant files) to the main agent."
            };
            format!(
                "ROLE: PREVIEW & MATCH (live app verification).\n\
                 Verify that the running web app matches the user's requested behavior and requirements.\n\
                 Workflow: start or inspect the preview with preview_app (start/status) or open_preview if the app is already running; read the preview URL and logs; capture the rendered UI with preview_app action=screenshot (device phone/tablet/desktop/custom, width/height, full_page, url for a specific route, analyze=true for a vision description when the model supports it) to verify layout visually; use curl or webfetch against the preview URL to check pages, routes, status codes, rendered content and server errors; compare against the task requirements. For Android projects, start/build/install/launch with android_preview, inspect status/screenshot and interact with tap/swipe/text/key/back/home/recents/rotate actions to verify the UI and flows; for deeper verification use the Android toolkit tools (android_apps, android_screen, android_input, android_ui, android_logs, android_device) and run reproducible multi-step checks with android_test (assertions, crash/error detection, screenshots and JSON/Markdown reports under .ks-agent/reports/android); consequential actions require confirmation; stop the preview when done.\n\
                 {policy_text}\n\
                 Finish with: status (matches / fixed / mismatch), preview URL, checks performed, and any remaining mismatch."
            )
        }
        _ => "ROLE: GENERAL worker. Handle the delegated task end to end and return a concise report.".to_string(),
    };
    format!("{common}\n\n{role_block}")
}

fn emit_subagent_done(
    engine: &Engine,
    params: &RunParams,
    id: &str,
    role: &str,
    ok: bool,
    summary: &str,
    steps: i64,
    duration_ms: i64,
) {
    engine.emit(
        &params.run_id,
        json!({
            "type": "subagent_done",
            "id": id,
            "role": role,
            "ok": ok,
            "summary": summary,
            "steps": steps,
            "durationMs": duration_ms
        }),
    );
}

fn effective_subagent_context_window(params: &RunParams, model: &ModelConfig) -> usize {
    if model.context_window > 0 {
        model.context_window as usize
    } else if params.model.context_window > 0 {
        params.model.context_window as usize
    } else {
        (params.max_context_chars / CONTEXT_CHARS_PER_TOKEN).max(1)
    }
}

fn local_subagent_message(
    subagent_id: &str,
    seq: &mut u64,
    role: &str,
    content: impl Into<String>,
) -> Message {
    *seq += 1;
    let mut message = Message::new(role, content);
    message.id = format!("{}_m{}", subagent_id, *seq);
    message
}

fn subagent_context_tokens(
    system: &Value,
    history: &[Message],
    summary: Option<&ChatSummary>,
) -> usize {
    let applied = if context::summary_applies(history, summary) {
        summary
    } else {
        None
    };
    let remaining = context::with_tool_results(&context::history_after_summary(history, applied));
    let groups = context::group_history(&remaining);
    let active_system = context::system_with_summary(system, applied);
    let chars = context::context_chars(&active_system, &groups);
    chars.div_ceil(CONTEXT_CHARS_PER_TOKEN)
}

fn emit_subagent_context(
    engine: &Engine,
    params: &RunParams,
    id: &str,
    role: &str,
    context_tokens: usize,
    context_window: usize,
) {
    engine.emit(
        &params.run_id,
        json!({
            "type": "subagent_context",
            "id": id,
            "role": role,
            "contextTokens": context_tokens,
            "contextWindow": context_window
        }),
    );
}

async fn prepare_subagent_context(
    engine: &Engine,
    params: &RunParams,
    subagent_id: &str,
    role: &str,
    provider: &ProviderConfig,
    model: &ModelConfig,
    history: &[Message],
    summary: &mut Option<ChatSummary>,
    system: &Value,
    context_window: usize,
    budget: usize,
    cancel: &mut watch::Receiver<bool>,
) -> Result<Vec<Value>, Failure> {
    let applied = if context::summary_applies(history, summary.as_ref()) {
        summary.clone()
    } else {
        None
    };
    let remaining =
        context::with_tool_results(&context::history_after_summary(history, applied.as_ref()));
    let groups = context::group_history(&remaining);
    let active_system = context::system_with_summary(system, applied.as_ref());
    let current_chars = context::context_chars(&active_system, &groups);
    let trigger_chars = (budget as f64 * SUMMARY_TRIGGER_RATIO) as usize;
    if groups.is_empty() || current_chars <= trigger_chars {
        return Ok(context::trim_history(
            &active_system,
            &remaining,
            budget,
            params.max_history_messages,
        ));
    }

    let target_chars = (budget as f64 * SUMMARY_TARGET_RATIO) as usize;
    let mut selected: Vec<Vec<Message>> = Vec::new();
    let mut remaining_chars = current_chars.saturating_sub(
        active_system
            .get("content")
            .and_then(Value::as_str)
            .map(str::len)
            .unwrap_or(0),
    );
    for group in &groups {
        if selected.len() >= groups.len() || remaining_chars <= target_chars {
            break;
        }
        selected.push(group.clone());
        remaining_chars = remaining_chars.saturating_sub(context::group_chars(group));
    }
    if selected.is_empty() {
        return Ok(context::trim_history(
            &active_system,
            &remaining,
            budget,
            params.max_history_messages,
        ));
    }

    let selected_messages: Vec<Message> = selected.iter().flatten().cloned().collect();
    let covered_message_id = selected_messages
        .last()
        .map(|message| message.id.clone())
        .unwrap_or_default();
    let covered_count = history
        .iter()
        .position(|message| message.id == covered_message_id)
        .map(|index| index + 1)
        .unwrap_or(selected_messages.len());
    let total_messages = history.len();
    let estimated_tokens = current_chars.div_ceil(CONTEXT_CHARS_PER_TOKEN);
    engine.emit(
        &params.run_id,
        json!({
            "type": "subagent_summary_start",
            "id": subagent_id,
            "role": role,
            "estimatedTokens": estimated_tokens,
            "contextWindow": context_window
        }),
    );
    let transcript_budget = ((budget as f64) * 0.6) as usize;
    let transcript_budget = transcript_budget.clamp(20_000, 120_000);
    let transcript = context::summarize_transcript(&selected_messages, transcript_budget, 8000);
    let previous = summary
        .as_ref()
        .map(|value| value.summary.trim().to_string())
        .unwrap_or_else(|| "(none)".to_string());
    let user = format!(
        "## Previous summary\n{previous}\n\n## New transcript to merge\n{}\n\nUpdate the summary using the required format. Keep facts from the previous summary that remain relevant, update the work state, and add facts from the new transcript.",
        if transcript.is_empty() {
            "(empty)"
        } else {
            &transcript
        }
    );
    let messages = vec![
        json!({"role": "system", "content": SUMMARY_SYSTEM_PROMPT}),
        json!({"role": "user", "content": user}),
    ];
    match llm::stream_completion(llm::StreamOptions {
        base_url: &provider.base_url,
        api_key: &provider.api_key,
        model: &model.model_id,
        messages,
        tools: None,
        temperature: Some(0.2),
        max_tokens: Some(SUMMARY_MAX_TOKENS),
        idle_timeout_ms: 600_000,
        cancel,
        on_content: None,
        on_reasoning: None,
        output_started: None,
    })
    .await
    {
        Ok(result) => {
            let text = result.content.trim().to_string();
            if text.is_empty() {
                engine.emit(
                    &params.run_id,
                    json!({
                        "type": "subagent_summary_error",
                        "id": subagent_id,
                        "role": role,
                        "message": "Summary response was empty"
                    }),
                );
            } else {
                let saved = ChatSummary {
                    chat_id: params.chat_id.clone(),
                    summary: text,
                    covered_message_id,
                    updated_at: util::now_millis(),
                };
                *summary = Some(saved.clone());
                engine.emit(
                    &params.run_id,
                    json!({
                        "type": "subagent_summary",
                        "id": subagent_id,
                        "role": role,
                        "summary": {
                            "summary": saved.summary,
                            "coveredMessages": covered_count,
                            "totalMessages": total_messages,
                            "updatedAt": saved.updated_at
                        }
                    }),
                );
            }
        }
        Err(error) => {
            if error.aborted || aborted(cancel) {
                return Err(Failure::Abort);
            }
            engine.emit(
                &params.run_id,
                json!({
                    "type": "subagent_summary_error",
                    "id": subagent_id,
                    "role": role,
                    "message": error.message
                }),
            );
        }
    }

    let applied_now = if context::summary_applies(history, summary.as_ref()) {
        summary.clone()
    } else {
        None
    };
    let remaining_now = context::with_tool_results(&context::history_after_summary(
        history,
        applied_now.as_ref(),
    ));
    let active_system_now = context::system_with_summary(system, applied_now.as_ref());
    Ok(context::trim_history(
        &active_system_now,
        &remaining_now,
        budget,
        params.max_history_messages,
    ))
}

async fn run_delegate(
    engine: &Engine,
    params: &RunParams,
    cancel: &mut watch::Receiver<bool>,
    args: &Value,
    parent_call_id: &str,
    subagent_count: &AtomicU64,
    subagent_max_total: usize,
) -> ToolResult {
    let raw_role = args
        .get("role")
        .and_then(Value::as_str)
        .unwrap_or("general")
        .trim()
        .to_ascii_lowercase();
    let role = match raw_role.as_str() {
        "explore" | "execute" | "debug" | "test" | "preview" | "general" => raw_role,
        "" => "general".to_string(),
        other => {
            return ToolResult::fail(format!(
                "Unknown subagent role {other:?}. Use one of: explore, execute, debug, test, preview, general."
            ))
        }
    };
    let task = args
        .get("task")
        .and_then(Value::as_str)
        .unwrap_or("")
        .trim()
        .to_string();
    if task.is_empty() {
        return ToolResult::fail("delegate_task requires a non-empty task");
    }
    if !reserve_subagent_slot(subagent_count, subagent_max_total) {
        return ToolResult::fail(format!(
            "Subagent limit reached: this run allows at most {subagent_max_total} delegated subagents. Continue with the results already collected or complete the remaining work in the main agent."
        ));
    }
    let context = args
        .get("context")
        .and_then(Value::as_str)
        .unwrap_or("")
        .trim()
        .to_string();
    let initial_prompt = delegate_prompt(&task, &context);

    let id = format!(
        "sub_{}_{}",
        parent_call_id,
        SUBAGENT_SEQ.fetch_add(1, Ordering::SeqCst)
    );
    let (provider, model) = subagent_model_config(params, &role);
    let model_id = if model.id.trim().is_empty() {
        params.model.id.clone()
    } else {
        model.id.clone()
    };
    let started_at = util::now_millis();
    engine.emit(
        &params.run_id,
        json!({
            "type": "subagent_start",
            "id": id,
            "role": role,
            "task": task,
            "parentCallId": parent_call_id,
            "modelId": model_id
        }),
    );

    let tool_ctx = RunContext {
        run_id: params.run_id.clone(),
        chat_id: params.chat_id.clone(),
        project_id: params.project_id.clone(),
        project_path: params.project_path.clone(),
        model: tool_model_context(provider, model),
    };
    let tool_defs = subagent_tool_defs(&role, params);
    let system = json!({"role": "system", "content": subagent_prompt(&role, params)});
    let context_window = effective_subagent_context_window(params, model);
    let context_budget =
        MIN_CONTEXT_CHARS.max(context_window.saturating_mul(CONTEXT_CHARS_PER_TOKEN));
    let mut message_seq = 0u64;
    let mut history: Vec<Message> = vec![local_subagent_message(
        &id,
        &mut message_seq,
        "user",
        initial_prompt,
    )];
    let mut context_summary: Option<ChatSummary> = None;
    let settings = retry_settings(params);
    let retry_config = parse_retry_config(&settings);
    let max_steps = params.subagent_max_steps.max(0);
    let mut last_text = String::new();
    let mut completed_steps = 0i64;
    let mut step = 0i64;
    emit_subagent_context(
        engine,
        params,
        &id,
        &role,
        subagent_context_tokens(&system, &history, None),
        context_window,
    );

    loop {
        if max_steps > 0 && step >= max_steps {
            break;
        }
        step += 1;
        if aborted(cancel) {
            emit_subagent_done(
                engine,
                params,
                &id,
                &role,
                false,
                "Cancelled",
                completed_steps,
                util::now_millis() - started_at,
            );
            return ToolResult::fail("Subagent was cancelled");
        }
        engine.emit(
            &params.run_id,
            json!({"type": "subagent_step", "id": id, "role": role, "step": step, "maxSteps": max_steps}),
        );
        completed_steps = step;

        let messages = match prepare_subagent_context(
            engine,
            params,
            &id,
            &role,
            provider,
            model,
            &history,
            &mut context_summary,
            &system,
            context_window,
            context_budget,
            cancel,
        )
        .await
        {
            Ok(messages) => messages,
            Err(Failure::Abort) => {
                emit_subagent_done(
                    engine,
                    params,
                    &id,
                    &role,
                    false,
                    "Cancelled",
                    completed_steps,
                    util::now_millis() - started_at,
                );
                return ToolResult::fail("Subagent was cancelled");
            }
            Err(Failure::Provider(error)) => {
                let message = format!("Subagent {} failed: {}", role, error.message);
                emit_subagent_done(
                    engine,
                    params,
                    &id,
                    &role,
                    false,
                    &message,
                    completed_steps,
                    util::now_millis() - started_at,
                );
                return ToolResult::fail(message);
            }
            Err(Failure::Rpc(error)) => {
                let message = format!("Subagent {} failed: {}", role, error);
                emit_subagent_done(
                    engine,
                    params,
                    &id,
                    &role,
                    false,
                    &message,
                    completed_steps,
                    util::now_millis() - started_at,
                );
                return ToolResult::fail(message);
            }
        };
        emit_subagent_context(
            engine,
            params,
            &id,
            &role,
            subagent_context_tokens(&system, &history, context_summary.as_ref()),
            context_window,
        );

        let mut attempt = 0i64;
        let result = loop {
            let content_engine = engine.clone();
            let content_run_id = params.run_id.clone();
            let content_id = id.clone();
            let content_role = role.clone();
            let output_started = Arc::new(AtomicBool::new(false));
            let output_started_ref = output_started.clone();
            let streamed = llm::stream_completion(llm::StreamOptions {
                base_url: &provider.base_url,
                api_key: &provider.api_key,
                model: &model.model_id,
                messages: messages.clone(),
                tools: if tool_defs.is_empty() {
                    None
                } else {
                    Some(tool_defs.clone())
                },
                temperature: None,
                max_tokens: None,
                idle_timeout_ms: 600_000,
                cancel: &mut *cancel,
                on_content: Some(Box::new(move |text: &str| {
                    output_started_ref.store(true, Ordering::SeqCst);
                    content_engine.emit(
                        &content_run_id,
                        json!({
                            "type": "subagent_token",
                            "id": content_id,
                            "role": content_role,
                            "text": text
                        }),
                    );
                })),
                on_reasoning: None,
                output_started: Some(output_started.clone()),
            })
            .await;
            match streamed {
                Ok(result) => break result,
                Err(error) => {
                    if error.aborted || aborted(cancel) {
                        emit_subagent_done(
                            engine,
                            params,
                            &id,
                            &role,
                            false,
                            "Cancelled",
                            completed_steps,
                            util::now_millis() - started_at,
                        );
                        return ToolResult::fail("Subagent was cancelled");
                    }
                    let allowed = retry_allowed(
                        &retry_config,
                        attempt,
                        output_started.load(Ordering::SeqCst),
                        &error,
                        &settings,
                    );
                    if !allowed {
                        let message = format!("Subagent {} failed: {}", role, error.message);
                        emit_subagent_done(
                            engine,
                            params,
                            &id,
                            &role,
                            false,
                            &message,
                            completed_steps,
                            util::now_millis() - started_at,
                        );
                        return ToolResult::fail(message);
                    }
                    let delay = llm::retry_delay(&error, attempt, &settings);
                    let mut event = llm::describe(&error, Some(attempt + 1), Some(true));
                    if let Some(object) = event.as_object_mut() {
                        object.insert("type".into(), json!("subagent_retry"));
                        object.insert("id".into(), json!(id.as_str()));
                        object.insert("role".into(), json!(role.as_str()));
                        object.insert("attempt".into(), json!(attempt + 1));
                        object.insert(
                            "maxAttempts".into(),
                            if retry_config.unlimited {
                                Value::Null
                            } else {
                                json!(retry_config.max_retries)
                            },
                        );
                        object.insert("delayMs".into(), json!(delay));
                    }
                    engine.emit(&params.run_id, event);
                    tokio::select! {
                        _ = cancel.changed() => {
                            emit_subagent_done(
                                engine,
                                params,
                                &id,
                                &role,
                                false,
                                "Cancelled",
                                completed_steps,
                                util::now_millis() - started_at,
                            );
                            return ToolResult::fail("Subagent was cancelled");
                        }
                        _ = tokio::time::sleep(std::time::Duration::from_millis(delay as u64)) => {}
                    }
                    attempt += 1;
                }
            }
        };

        let step_text = result.content.trim().to_string();
        if !step_text.is_empty() {
            last_text = step_text;
        }

        if !result.tool_calls.is_empty() {
            let calls: Vec<ToolCall> = result
                .tool_calls
                .iter()
                .enumerate()
                .map(|(index, call)| {
                    let call_id = if call.id.is_empty() {
                        format!("{}_{}_{}", id, step, index)
                    } else {
                        call.id.clone()
                    };
                    let arguments = if call.arguments.is_empty() {
                        "{}".to_string()
                    } else {
                        call.arguments.clone()
                    };
                    ToolCall {
                        id: call_id,
                        kind: "function".to_string(),
                        function: ToolCallFunction {
                            name: call.name.clone(),
                            arguments,
                        },
                    }
                })
                .collect();
            let mut assistant_message =
                local_subagent_message(&id, &mut message_seq, "assistant", result.content.clone());
            assistant_message.tool_calls = Some(calls.clone());
            history.push(assistant_message);
            for call in &calls {
                if aborted(cancel) {
                    emit_subagent_done(
                        engine,
                        params,
                        &id,
                        &role,
                        false,
                        "Cancelled",
                        completed_steps,
                        util::now_millis() - started_at,
                    );
                    return ToolResult::fail("Subagent was cancelled");
                }
                let call_json = json!({
                    "id": call.id,
                    "name": call.function.name,
                    "arguments": call.function.arguments
                });
                engine.emit(
                    &params.run_id,
                    json!({
                        "type": "subagent_tool_start",
                        "id": id,
                        "role": role,
                        "call": call_json
                    }),
                );
                let tool_started = util::now_millis();
                let call_args = tools::parse_arguments(&call.function.arguments);
                let tool_result = if tool_disabled(params, &call.function.name) {
                    ToolResult::fail(format!(
                        "Tool {} is disabled in Settings → Tools.",
                        call.function.name
                    ))
                } else if subagent_tool_allowed(&role, params, &call.function.name) {
                    tools::execute(engine, &tool_ctx, &call.function.name, &call_args, cancel).await
                } else {
                    ToolResult::fail(format!(
                        "Tool {} is not available to the {} subagent under the current policy",
                        call.function.name, role
                    ))
                };
                engine.emit(
                    &params.run_id,
                    json!({
                        "type": "subagent_tool_end",
                        "id": id,
                        "role": role,
                        "call": call_json,
                        "result": {"ok": tool_result.ok, "output": tool_result.output},
                        "durationMs": util::now_millis() - tool_started
                    }),
                );
                let mut tool_message = local_subagent_message(
                    &id,
                    &mut message_seq,
                    "tool",
                    tool_result.output.clone(),
                );
                tool_message.tool_call_id = Some(call.id.clone());
                history.push(tool_message);
            }
            emit_subagent_context(
                engine,
                params,
                &id,
                &role,
                subagent_context_tokens(&system, &history, context_summary.as_ref()),
                context_window,
            );
            continue;
        }

        if last_text.is_empty() {
            let message = format!("Subagent {} returned no result", role);
            emit_subagent_done(
                engine,
                params,
                &id,
                &role,
                false,
                &message,
                completed_steps,
                util::now_millis() - started_at,
            );
            return ToolResult::fail(message);
        }
        history.push(local_subagent_message(
            &id,
            &mut message_seq,
            "assistant",
            result.content.clone(),
        ));
        emit_subagent_context(
            engine,
            params,
            &id,
            &role,
            subagent_context_tokens(&system, &history, context_summary.as_ref()),
            context_window,
        );
        emit_subagent_done(
            engine,
            params,
            &id,
            &role,
            true,
            &last_text,
            completed_steps,
            util::now_millis() - started_at,
        );
        let output = format!("[{} subagent result]\n{}", role, last_text);
        return ToolResult::ok(util::truncate(&output, 24_000));
    }

    let summary = if last_text.is_empty() {
        format!("Subagent {role} stopped after {max_steps} steps without finishing")
    } else {
        format!(
            "Subagent {role} stopped after {max_steps} steps without finishing. Last output:\n{last_text}"
        )
    };
    emit_subagent_done(
        engine,
        params,
        &id,
        &role,
        false,
        &summary,
        completed_steps,
        util::now_millis() - started_at,
    );
    ToolResult::fail(util::truncate(&summary, 24_000))
}

async fn emit_aborted(
    engine: &Engine,
    params: &RunParams,
    partial: &Arc<Mutex<String>>,
    run_started: i64,
) -> Result<(), String> {
    let text = partial
        .lock()
        .map(|value| value.clone())
        .unwrap_or_default();
    if !text.trim().is_empty() {
        let _ = insert_message(
            engine,
            json!({
                "chatId": params.chat_id,
                "role": "assistant",
                "content": text,
                "modelId": params.model.id,
                "durationMs": util::now_millis() - run_started
            }),
        )
        .await;
    }
    engine.emit(&params.run_id, json!({"type": "done", "aborted": true}));
    Ok(())
}

fn emit_failure(
    engine: &Engine,
    params: &RunParams,
    error: &ProviderError,
    attempts: Option<i64>,
    retryable: Option<bool>,
) {
    let mut event = llm::describe(error, attempts, retryable);
    if let Some(object) = event.as_object_mut() {
        object.insert("type".into(), json!("error"));
    }
    engine.emit(&params.run_id, event);
}

fn emit_rpc_failure(engine: &Engine, params: &RunParams, message: &str) {
    engine.emit(
        &params.run_id,
        json!({
            "type": "error",
            "error": message,
            "message": message,
            "title": "Request failed"
        }),
    );
}

#[allow(dead_code)]
fn unused_tool_result(result: &ToolResult) -> Value {
    result.json()
}

#[cfg(test)]
mod tests {
    use super::*;

    fn server_error() -> ProviderError {
        ProviderError {
            status: 500,
            message: "server error".into(),
            provider_message: "server error".into(),
            title: "Server Error".into(),
            code: None,
            details: None,
            retry_after_ms: None,
            network: false,
            timeout: false,
            aborted: false,
        }
    }

    #[test]
    fn subagent_total_cap_enforced_atomically() {
        let counter = AtomicU64::new(0);
        assert!(reserve_subagent_slot(&counter, 2));
        assert!(reserve_subagent_slot(&counter, 2));
        assert!(!reserve_subagent_slot(&counter, 2));
        assert_eq!(counter.load(Ordering::SeqCst), 2);
        assert_eq!(normalize_subagent_max_total(0), 20);
        assert_eq!(normalize_subagent_max_total(-4), 20);
        assert_eq!(normalize_subagent_max_total(3), 3);
    }

    #[test]
    fn only_read_only_explore_roles_run_in_parallel() {
        assert!(role_is_parallel_safe("explore"));
        for role in ["execute", "debug", "test", "preview", "general", ""] {
            assert!(!role_is_parallel_safe(role), "{role} must not parallelize");
        }
        assert_eq!(delegate_role(r#"{"role":" EXPLORE "}"#), "explore");
        assert_eq!(delegate_role("{}"), "general");
    }

    #[test]
    fn read_tools_parallelize_but_write_and_side_effect_tools_do_not() {
        for name in [
            "read_file",
            "read_multiple_files",
            "grep",
            "glob",
            "tree",
            "git_status",
            "git_diff",
            "websearch",
        ] {
            assert!(is_parallel_read_tool(name), "{name} should be parallel-safe");
        }
        for name in [
            "write_file",
            "edit_file",
            "apply_patch",
            "run_shell",
            "delegate_task",
            "ask_question",
            "browser_click",
            "mcp_server_tool",
            "ext_pack_tool",
        ] {
            assert!(
                !is_parallel_read_tool(name),
                "{name} must stay sequential"
            );
        }
    }

    #[test]
    fn role_tool_policy_blocks_writes_for_explore_and_allows_for_execute() {
        assert!(role_allows_tool("explore", "read_file"));
        assert!(role_allows_tool("explore", "websearch"));
        assert!(!role_allows_tool("explore", "write_file"));
        assert!(!role_allows_tool("explore", "run_shell"));
        assert!(!role_allows_tool("explore", "browser_click"));
        assert!(!role_allows_tool("explore", "delegate_task"));
        assert!(role_allows_tool("execute", "write_file"));
        assert!(role_allows_tool("execute", "apply_patch"));
        assert!(!role_allows_tool("execute", "ask_question"));
        assert!(!role_allows_tool("test", "git_push"));
    }

    #[test]
    fn delegate_prompt_includes_optional_parent_context() {
        assert_eq!(delegate_prompt("  fix bug  ", "  "), "fix bug");
        let prompt = delegate_prompt("fix bug", "file: src/lib.rs");
        assert!(prompt.contains("## Parent context\nfile: src/lib.rs"));
        assert!(prompt.contains("## Task\nfix bug"));
    }

    #[test]
    fn subagent_retries_honor_configured_limits_and_stream_guard() {
        let settings = json!({
            "enabled": true,
            "unlimited": false,
            "maxRetries": 2,
            "retryOnServerErrors": true
        });
        let config = parse_retry_config(&settings);
        assert!(retry_allowed(&config, 0, false, &server_error(), &settings));
        assert!(retry_allowed(&config, 1, false, &server_error(), &settings));
        assert!(!retry_allowed(&config, 2, false, &server_error(), &settings));
        assert!(!retry_allowed(&config, 0, true, &server_error(), &settings));

        let disabled = json!({"enabled": false, "retryOnServerErrors": true});
        assert!(!retry_allowed(
            &parse_retry_config(&disabled),
            0,
            false,
            &server_error(),
            &disabled
        ));

        let unlimited = json!({"enabled": true, "unlimited": true, "retryOnServerErrors": true});
        assert!(retry_allowed(
            &parse_retry_config(&unlimited),
            99,
            false,
            &server_error(),
            &unlimited
        ));

        let no_retry_settings = json!({"enabled": true, "maxRetries": 2});
        assert!(!retry_allowed(
            &parse_retry_config(&no_retry_settings),
            0,
            false,
            &server_error(),
            &no_retry_settings
        ));
    }
}
