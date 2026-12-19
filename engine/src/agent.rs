use crate::context::{self, ChatSummary, Message, ToolCall, ToolCallFunction};
use crate::llm::{self, ProviderError};
use crate::tools::{self, RunContext, ToolResult};
use crate::util;
use crate::Engine;
use serde::Deserialize;
use serde_json::{json, Value};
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

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct ProviderConfig {
    #[serde(default)]
    base_url: String,
    #[serde(default)]
    api_key: String,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct ModelConfig {
    #[serde(default)]
    id: String,
    #[serde(default)]
    model_id: String,
    #[serde(default)]
    context_window: i64,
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
    #[serde(default = "default_max_steps")]
    max_steps: i64,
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
}

fn default_max_steps() -> i64 {
    30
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
    };
    let multi_agent = params.agent_mode.eq_ignore_ascii_case("multi");
    let mut tool_defs = tools::defs();
    if multi_agent {
        tool_defs.push(tools::delegate_def());
    }
    tool_defs.extend(params.mcp_tools.clone());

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

    let max_steps = params.max_steps.max(1);
    for step in 1..=max_steps {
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

            for call in &calls {
                if aborted(&cancel) {
                    emit_aborted(&engine, &params, &partial, run_started).await?;
                    return Ok(());
                }
                engine.emit(
                    &params.run_id,
                    json!({
                        "type": "tool_start",
                        "call": {"id": call.id, "name": call.function.name, "arguments": call.function.arguments}
                    }),
                );
                let started = util::now_millis();
                let args = tools::parse_arguments(&call.function.arguments);
                let tool_result = if call.function.name == "delegate_task" {
                    if multi_agent {
                        run_delegate(&engine, &params, &mut cancel, &args, &call.id).await
                    } else {
                        ToolResult::fail("delegate_task is only available in Multi-Agent mode")
                    }
                } else {
                    tools::execute(&engine, &tool_ctx, &call.function.name, &args, &mut cancel)
                        .await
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
                        "durationMs": util::now_millis() - started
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
