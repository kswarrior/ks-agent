use crate::util;
use futures_util::StreamExt;
use serde_json::{json, Value};
use std::collections::BTreeMap;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::Arc;
use tokio::sync::watch;

#[derive(Debug, Clone)]
pub struct ProviderError {
    pub status: i64,
    pub message: String,
    pub provider_message: String,
    pub title: String,
    pub code: Option<String>,
    pub details: Option<String>,
    pub retry_after_ms: Option<i64>,
    pub network: bool,
    pub timeout: bool,
    pub aborted: bool,
}

impl ProviderError {
    pub fn aborted() -> Self {
        Self {
            status: 0,
            message: "Aborted".into(),
            provider_message: "Aborted".into(),
            title: "Request failed".into(),
            code: None,
            details: None,
            retry_after_ms: None,
            network: false,
            timeout: false,
            aborted: true,
        }
    }

    pub fn timeout(ms: u64) -> Self {
        Self {
            status: 0,
            message: format!("Provider stream timeout ({}s without data)", ms / 1000),
            provider_message: format!("Provider stream timeout ({}s without data)", ms / 1000),
            title: "Provider timeout".into(),
            code: None,
            details: None,
            retry_after_ms: None,
            network: true,
            timeout: true,
            aborted: false,
        }
    }

    pub fn network(message: impl Into<String>) -> Self {
        let message = message.into();
        Self {
            status: 0,
            message: message.clone(),
            provider_message: message,
            title: "Request failed".into(),
            code: None,
            details: None,
            retry_after_ms: None,
            network: true,
            timeout: false,
            aborted: false,
        }
    }
}

pub fn status_title(status: i64) -> &'static str {
    match status {
        400 => "Bad Request",
        401 => "Unauthorized",
        402 => "Payment Required",
        403 => "Forbidden",
        404 => "Not Found",
        405 => "Method Not Allowed",
        408 => "Request Timeout",
        409 => "Conflict",
        413 => "Payload Too Large",
        415 => "Unsupported Media Type",
        422 => "Unprocessable Entity",
        425 => "Too Early",
        429 => "Too Many Requests",
        500 => "Internal Server Error",
        501 => "Not Implemented",
        502 => "Bad Gateway",
        503 => "Service Unavailable",
        504 => "Gateway Timeout",
        529 => "Service Overloaded",
        _ => "Provider error",
    }
}

fn parse_retry_after(headers: &reqwest::header::HeaderMap) -> Option<i64> {
    if let Some(value) = headers.get("retry-after-ms").and_then(|v| v.to_str().ok()) {
        if let Ok(number) = value.trim().parse::<f64>() {
            return Some(number.max(0.0).round() as i64);
        }
    }
    let value = headers
        .get("retry-after")?
        .to_str()
        .ok()?
        .trim()
        .to_string();
    if let Ok(number) = value.parse::<f64>() {
        return Some((number * 1000.0).max(0.0).round() as i64);
    }
    None
}

fn provider_error(status: i64, body: &str, retry_after: Option<i64>) -> ProviderError {
    let raw = body.trim();
    let mut message = status_title(status).to_string();
    let mut code = None;
    if let Ok(parsed) = serde_json::from_str::<Value>(raw) {
        let candidate = parsed.get("error").unwrap_or(&parsed);
        if let Some(text) = candidate.as_str() {
            if !text.trim().is_empty() {
                message = text.trim().to_string();
            }
        } else if let Some(object) = candidate.as_object() {
            for key in ["message", "detail", "description"] {
                if let Some(text) = object.get(key).and_then(Value::as_str) {
                    if !text.trim().is_empty() {
                        message = text.trim().to_string();
                        break;
                    }
                }
            }
            for key in ["code", "type"] {
                if let Some(text) = object.get(key).and_then(Value::as_str) {
                    if !text.trim().is_empty() {
                        code = Some(text.trim().to_string());
                        break;
                    }
                }
            }
        }
    } else if !raw.is_empty() {
        message = raw.chars().take(1000).collect();
    }
    let details = if !raw.is_empty() && raw != message {
        Some(raw.chars().take(4000).collect())
    } else {
        None
    };
    ProviderError {
        status,
        message: if status > 0 {
            format!("Provider error {status}: {message}")
        } else {
            message.clone()
        },
        provider_message: message,
        title: status_title(status).to_string(),
        code,
        details,
        retry_after_ms: retry_after,
        network: false,
        timeout: false,
        aborted: false,
    }
}

pub fn describe(error: &ProviderError, attempts: Option<i64>, retryable: Option<bool>) -> Value {
    let mut out = serde_json::Map::new();
    out.insert("error".into(), json!(error.message));
    out.insert("message".into(), json!(error.provider_message));
    if error.status > 0 {
        out.insert("status".into(), json!(error.status));
    }
    if let Some(code) = &error.code {
        out.insert("code".into(), json!(code));
    }
    out.insert("title".into(), json!(error.title));
    if let Some(details) = &error.details {
        out.insert("details".into(), json!(details));
    }
    if let Some(ms) = error.retry_after_ms {
        out.insert("retryAfterMs".into(), json!(ms));
    }
    if let Some(attempts) = attempts {
        out.insert("attempts".into(), json!(attempts));
    }
    if let Some(retryable) = retryable {
        out.insert("retryable".into(), json!(retryable));
    }
    Value::Object(out)
}

pub fn retryable(error: &ProviderError, settings: &Value) -> bool {
    if error.aborted {
        return false;
    }
    let enabled = |key: &str| settings.get(key).and_then(Value::as_bool).unwrap_or(false);
    if error.timeout {
        return enabled("retryOnNetwork");
    }
    let codes: Vec<i64> = settings
        .get("retryOnStatusCodes")
        .and_then(Value::as_array)
        .map(|list| list.iter().filter_map(Value::as_i64).collect())
        .unwrap_or_default();
    if error.status >= 500 {
        return enabled("retryOnServerErrors") || codes.contains(&error.status);
    }
    if error.status > 0 {
        return codes.contains(&error.status);
    }
    error.network && enabled("retryOnNetwork")
}

pub fn retry_delay(error: &ProviderError, attempt: i64, settings: &Value) -> i64 {
    let base = settings
        .get("baseDelayMs")
        .and_then(Value::as_i64)
        .unwrap_or(1000) as f64;
    let max = settings
        .get("maxDelayMs")
        .and_then(Value::as_i64)
        .unwrap_or(10000) as f64;
    let multiplier = settings
        .get("multiplier")
        .and_then(Value::as_f64)
        .unwrap_or(2.0);
    let mut delay = (base * multiplier.powi(attempt as i32)).min(max);
    if settings
        .get("jitter")
        .and_then(Value::as_bool)
        .unwrap_or(false)
    {
        let factor = 0.75 + (random_f64() * 0.25);
        delay = (delay * factor).min(max);
    }
    if settings
        .get("honorRetryAfter")
        .and_then(Value::as_bool)
        .unwrap_or(false)
    {
        if let Some(retry_after) = error.retry_after_ms {
            delay = delay.max((retry_after.min(max as i64)) as f64);
        }
    }
    (delay.round() as i64).max(100)
}

fn random_f64() -> f64 {
    let mut buf = [0u8; 8];
    if let Ok(mut file) = std::fs::File::open("/dev/urandom") {
        use std::io::Read;
        if file.read_exact(&mut buf).is_ok() {
            return u64::from_le_bytes(buf) as f64 / u64::MAX as f64;
        }
    }
    let nanos = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map(|d| d.subsec_nanos())
        .unwrap_or(0);
    nanos as f64 / 1_000_000_000.0
}

fn completion_url(base_url: &str) -> String {
    let base = if base_url.trim().is_empty() {
        "https://api.openai.com/v1"
    } else {
        base_url.trim()
    };
    let trimmed = base.trim_end_matches('/');
    if trimmed.ends_with("/chat/completions") {
        trimmed.to_string()
    } else {
        format!("{trimmed}/chat/completions")
    }
}

pub struct StreamOptions<'a> {
    pub base_url: &'a str,
    pub api_key: &'a str,
    pub model: &'a str,
    pub messages: Vec<Value>,
    pub tools: Option<Vec<Value>>,
    pub temperature: Option<f64>,
    pub max_tokens: Option<i64>,
    pub idle_timeout_ms: u64,
    pub cancel: &'a mut watch::Receiver<bool>,
    pub on_content: Option<Box<dyn Fn(&str) + Send + Sync>>,
    pub on_reasoning: Option<Box<dyn Fn(&str) + Send + Sync>>,
    pub output_started: Option<Arc<AtomicBool>>,
}

#[derive(Default, Clone)]
pub struct ToolCallAccumulator {
    pub id: String,
    pub name: String,
    pub arguments: String,
}

#[derive(Default)]
pub struct StreamResult {
    pub content: String,
    pub reasoning: String,
    pub tool_calls: Vec<ToolCallAccumulator>,
    pub finish_reason: Option<String>,
    pub completion_tokens: Option<i64>,
}

fn usage_completion_tokens(value: &Value) -> Option<i64> {
    let usage = value.get("usage")?;
    for key in ["completion_tokens", "output_tokens"] {
        if let Some(tokens) = usage.get(key).and_then(Value::as_i64) {
            if tokens >= 0 {
                return Some(tokens);
            }
        }
    }
    None
}

pub async fn stream_completion(options: StreamOptions<'_>) -> Result<StreamResult, ProviderError> {
    if *options.cancel.borrow() {
        return Err(ProviderError::aborted());
    }
    let mut body = json!({
        "model": options.model,
        "messages": options.messages,
        "stream": true
    });
    if let Some(tools) = &options.tools {
        if !tools.is_empty() {
            body["tools"] = json!(tools);
            body["tool_choice"] = json!("auto");
        }
    }
    if let Some(temperature) = options.temperature {
        body["temperature"] = json!(temperature);
    }
    if let Some(max_tokens) = options.max_tokens {
        body["max_tokens"] = json!(max_tokens);
    }

    let client = reqwest::Client::builder()
        .build()
        .map_err(|e| ProviderError::network(e.to_string()))?;
    let url = completion_url(options.base_url);
    let mut include_usage = true;
    let response = loop {
        let mut request_body = body.clone();
        if include_usage {
            request_body["stream_options"] = json!({"include_usage": true});
        }
        let mut request = client
            .post(&url)
            .header("content-type", "application/json")
            .json(&request_body);
        if !options.api_key.is_empty() {
            request = request.header("authorization", format!("Bearer {}", options.api_key));
        }

        let response = tokio::select! {
            _ = options.cancel.changed() => return Err(ProviderError::aborted()),
            result = request.send() => match result {
                Ok(response) => response,
                Err(error) => {
                    if error.is_timeout() {
                        return Err(ProviderError::network(format!("Provider request timed out: {error}")));
                    }
                    return Err(ProviderError::network(error.to_string()));
                }
            }
        };

        if response.status().is_success() {
            break response;
        }
        let status = response.status().as_u16() as i64;
        let retry_after = parse_retry_after(response.headers());
        let text = response.text().await.unwrap_or_default();
        let lower = text.to_lowercase();
        if include_usage
            && (status == 400 || status == 422)
            && (lower.contains("stream_options") || lower.contains("include_usage"))
        {
            include_usage = false;
            continue;
        }
        return Err(provider_error(status, &text, retry_after));
    };

    let content_type = response
        .headers()
        .get("content-type")
        .and_then(|v| v.to_str().ok())
        .unwrap_or("")
        .to_lowercase();
    if !content_type.contains("text/event-stream") {
        let text = response
            .text()
            .await
            .map_err(|e| ProviderError::network(e.to_string()))?;
        let parsed: Value = serde_json::from_str(&text).map_err(|_| {
            provider_error(0, &format!("Provider returned invalid JSON: {text}"), None)
        })?;
        if let Some(error) = parsed.get("error") {
            return Err(provider_error(
                0,
                &serde_json::to_string(error).unwrap_or_default(),
                None,
            ));
        }
        let choice = parsed
            .get("choices")
            .and_then(Value::as_array)
            .and_then(|list| list.first())
            .cloned()
            .unwrap_or_else(|| json!({}));
        let delta = choice.get("delta").or_else(|| choice.get("message"));
        let mut result = StreamResult::default();
        apply_delta(delta, &mut result, &mut BTreeMap::new(), &options);
        result.finish_reason = choice
            .get("finish_reason")
            .and_then(Value::as_str)
            .map(str::to_string);
        result.completion_tokens = usage_completion_tokens(&parsed);
        return Ok(result);
    }

    let mut result = StreamResult::default();
    let mut calls: BTreeMap<usize, ToolCallAccumulator> = BTreeMap::new();
    let mut stream = response.bytes_stream();
    let mut buffer = String::new();
    let idle = options.idle_timeout_ms.max(1);
    let mut done = false;

    while !done {
        let chunk = tokio::select! {
            _ = options.cancel.changed() => return Err(ProviderError::aborted()),
            result = tokio::time::timeout(std::time::Duration::from_millis(idle), stream.next()) => match result {
                Err(_) => return Err(ProviderError::timeout(idle)),
                Ok(None) => break,
                Ok(Some(Err(error))) => return Err(ProviderError::network(error.to_string())),
                Ok(Some(Ok(chunk))) => chunk,
            }
        };
        buffer.push_str(&String::from_utf8_lossy(&chunk));
        while let Some(index) = buffer.find('\n') {
            let line = buffer[..index].trim_end_matches('\r').to_string();
            buffer = buffer[index + 1..].to_string();
            if !line.starts_with("data:") {
                continue;
            }
            let data = line[5..].trim();
            if data.is_empty() {
                continue;
            }
            if data == "[DONE]" {
                done = true;
                break;
            }
            let Ok(parsed) = serde_json::from_str::<Value>(data) else {
                continue;
            };
            if let Some(error) = parsed.get("error") {
                return Err(provider_error(
                    0,
                    &serde_json::to_string(error).unwrap_or_default(),
                    None,
                ));
            }
            if let Some(tokens) = usage_completion_tokens(&parsed) {
                result.completion_tokens = Some(tokens);
            }
            if let Some(choice) = parsed
                .get("choices")
                .and_then(Value::as_array)
                .and_then(|list| list.first())
            {
                apply_delta(choice.get("delta"), &mut result, &mut calls, &options);
                if let Some(reason) = choice.get("finish_reason").and_then(Value::as_str) {
                    result.finish_reason = Some(reason.to_string());
                }
            }
        }
    }

    if !buffer.trim().is_empty() {
        let text = buffer.trim();
        if let Some(data) = text.strip_prefix("data:") {
            let data = data.trim();
            if !data.is_empty() && data != "[DONE]" {
                if let Ok(parsed) = serde_json::from_str::<Value>(data) {
                    if let Some(tokens) = usage_completion_tokens(&parsed) {
                        result.completion_tokens = Some(tokens);
                    }
                    if let Some(choice) = parsed
                        .get("choices")
                        .and_then(Value::as_array)
                        .and_then(|list| list.first())
                    {
                        apply_delta(choice.get("delta"), &mut result, &mut calls, &options);
                    }
                }
            }
        }
    }

    result.tool_calls = calls.into_values().collect();
    Ok(result)
}

fn apply_delta(
    delta: Option<&Value>,
    result: &mut StreamResult,
    calls: &mut BTreeMap<usize, ToolCallAccumulator>,
    options: &StreamOptions<'_>,
) {
    let Some(delta) = delta else { return };
    if let Some(text) = delta.get("content").and_then(Value::as_str) {
        if !text.is_empty() {
            result.content.push_str(text);
            if let Some(started) = &options.output_started {
                started.store(true, Ordering::SeqCst);
            }
            if let Some(callback) = &options.on_content {
                callback(text);
            }
        }
    }
    let reasoning = delta
        .get("reasoning_content")
        .and_then(Value::as_str)
        .or_else(|| delta.get("reasoning").and_then(Value::as_str));
    if let Some(text) = reasoning {
        if !text.is_empty() {
            result.reasoning.push_str(text);
            if let Some(started) = &options.output_started {
                started.store(true, Ordering::SeqCst);
            }
            if let Some(callback) = &options.on_reasoning {
                callback(text);
            }
        }
    }
    if let Some(parts) = delta.get("tool_calls").and_then(Value::as_array) {
        for part in parts {
            let index = part.get("index").and_then(Value::as_u64).unwrap_or(0) as usize;
            let entry = calls.entry(index).or_default();
            if let Some(id) = part.get("id").and_then(Value::as_str) {
                entry.id.push_str(id);
            }
            if let Some(name) = part
                .get("function")
                .and_then(|f| f.get("name"))
                .and_then(Value::as_str)
            {
                entry.name.push_str(name);
            }
            if let Some(args) = part
                .get("function")
                .and_then(|f| f.get("arguments"))
                .and_then(Value::as_str)
            {
                entry.arguments.push_str(args);
            }
        }
    }
}

/// Validates OpenAI-style multimodal content parts and enforces the explicit
/// vision/audio capability flags of the selected model.
pub fn validate_multimodal_content(
    content: &[Value],
    model: &str,
    vision: bool,
    audio: bool,
) -> Result<(), String> {
    if content.is_empty() {
        return Err("multimodal content must include at least one part".to_string());
    }
    let mut has_payload = false;
    for (index, part) in content.iter().enumerate() {
        let part_type = part.get("type").and_then(Value::as_str).unwrap_or("");
        match part_type {
            "text" => {
                let Some(text) = part.get("text").and_then(Value::as_str) else {
                    return Err(format!(
                        "content[{index}] text part requires a string text field"
                    ));
                };
                if !text.trim().is_empty() {
                    has_payload = true;
                }
            }
            "image_url" => {
                if !vision {
                    return Err(format!(
                        "the current model {model} does not have vision (image input) enabled. Switch to a vision-capable model, or edit the model in Settings → Providers and enable Vision, then retry. No visual details were guessed."
                    ));
                }
                let url = part
                    .get("image_url")
                    .and_then(|value| value.get("url"))
                    .and_then(Value::as_str)
                    .unwrap_or("");
                if url.is_empty()
                    || !(url.starts_with("data:image/")
                        || url.starts_with("http://")
                        || url.starts_with("https://"))
                {
                    return Err(format!(
                        "content[{index}] image_url must contain a data:image/... or http(s) URL"
                    ));
                }
                has_payload = true;
            }
            "input_audio" => {
                if !audio {
                    return Err(format!(
                        "the current model {model} does not have audio input enabled. Switch to an audio-capable model, or edit the model in Settings → Providers and enable Audio, or retry without audio. No audio content was guessed."
                    ));
                }
                let data = part
                    .get("input_audio")
                    .and_then(|value| value.get("data"))
                    .and_then(Value::as_str)
                    .unwrap_or("");
                if data.is_empty() {
                    return Err(format!(
                        "content[{index}] input_audio requires non-empty base64 data"
                    ));
                }
                has_payload = true;
            }
            other => {
                return Err(format!(
                    "unsupported content part type at content[{index}]: {other:?}"
                ));
            }
        }
    }
    if !has_payload {
        return Err(
            "multimodal content must include a non-empty text, image_url or input_audio part"
                .to_string(),
        );
    }
    Ok(())
}

fn response_text(content: Option<&Value>) -> String {
    match content {
        Some(Value::String(text)) => text.clone(),
        Some(Value::Array(parts)) => parts
            .iter()
            .filter_map(|part| {
                if part.get("type").and_then(Value::as_str) == Some("text") {
                    part.get("text").and_then(Value::as_str)
                } else {
                    part.as_str()
                }
            })
            .collect::<Vec<_>>()
            .join(""),
        _ => String::new(),
    }
}

pub async fn complete(
    base_url: &str,
    api_key: &str,
    model: &str,
    system: &str,
    user: &str,
    content: Option<&[Value]>,
    vision: bool,
    audio: bool,
) -> Result<String, String> {
    let user_content = if let Some(parts) = content {
        validate_multimodal_content(parts, model, vision, audio)?;
        Value::Array(parts.to_vec())
    } else {
        Value::String(user.to_string())
    };
    let client = reqwest::Client::new();
    let body = json!({
        "model": model,
        "messages": [
            {"role": "system", "content": system},
            {"role": "user", "content": user_content}
        ],
        "stream": false,
        "temperature": 0.2
    });
    let mut request = client
        .post(completion_url(base_url))
        .header("content-type", "application/json")
        .json(&body);
    if !api_key.is_empty() {
        request = request.header("authorization", format!("Bearer {api_key}"));
    }
    let response = request
        .send()
        .await
        .map_err(|error| format!("provider request failed: {error}"))?;
    let status = response.status();
    let text = response
        .text()
        .await
        .map_err(|error| format!("provider response failed: {error}"))?;
    if !status.is_success() {
        let error = provider_error(status.as_u16() as i64, &text, None);
        return Err(error.message);
    }
    let parsed: Value =
        serde_json::from_str(&text).map_err(|_| "provider returned invalid JSON".to_string())?;
    if let Some(error) = parsed.get("error") {
        return Err(serde_json::to_string(error).unwrap_or_default());
    }
    let is_multimodal = content.is_some();
    let reply = response_text(
        parsed
            .get("choices")
            .and_then(Value::as_array)
            .and_then(|list| list.first())
            .and_then(|choice| choice.get("message"))
            .and_then(|message| message.get("content")),
    );
    if reply.trim().is_empty() {
        if is_multimodal {
            return Err("Model returned an empty response".to_string());
        }
        return Err("Summary response was empty".to_string());
    }
    Ok(reply)
}

#[allow(dead_code)]
pub fn truncate_stdout(text: &str, limit: usize) -> String {
    util::truncate(text, limit)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn validates_multimodal_parts_and_capabilities() {
        let text = json!({"type": "text", "text": "Hello"});
        assert!(validate_multimodal_content(&[text.clone()], "m", false, false).is_ok());

        let image = json!({
            "type": "image_url",
            "image_url": {"url": "data:image/png;base64,AAAA"}
        });
        let err =
            validate_multimodal_content(&[text.clone(), image.clone()], "text-only", false, false)
                .unwrap_err();
        assert!(err.contains("vision (image input)"), "{err}");
        assert!(
            validate_multimodal_content(&[text.clone(), image], "vision-model", true, false)
                .is_ok()
        );

        let audio = json!({
            "type": "input_audio",
            "input_audio": {"data": "AAAA", "format": "wav"}
        });
        let err =
            validate_multimodal_content(&[text.clone(), audio.clone()], "no-audio", true, false)
                .unwrap_err();
        assert!(err.contains("audio input"), "{err}");
        assert!(validate_multimodal_content(&[text, audio], "audio-model", true, true).is_ok());

        assert!(validate_multimodal_content(
            &[json!({"type": "text", "text": "  "})],
            "m",
            false,
            false
        )
        .is_err());
        assert!(validate_multimodal_content(&[], "m", true, true).is_err());
        assert!(
            validate_multimodal_content(&[json!({"type": "unknown"})], "m", true, true).is_err()
        );
    }

    #[test]
    fn extracts_text_from_structured_response_content() {
        let parts = json!([
            {"type": "text", "text": "hello "},
            {"type": "text", "text": "world"}
        ]);
        assert_eq!(response_text(Some(&parts)), "hello world");
        assert_eq!(response_text(Some(&json!("plain"))), "plain");
    }
}
