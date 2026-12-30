use crate::util;
use serde::{Deserialize, Serialize};
use serde_json::{json, Value};

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct ToolCallFunction {
    pub name: String,
    #[serde(default)]
    pub arguments: String,
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct ToolCall {
    #[serde(default)]
    pub id: String,
    #[serde(rename = "type", default = "default_type")]
    pub kind: String,
    #[serde(default)]
    pub function: ToolCallFunction,
}

fn default_type() -> String {
    "function".to_string()
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct Message {
    #[serde(default)]
    pub id: String,
    #[serde(rename = "chatId", default)]
    pub chat_id: String,
    pub role: String,
    #[serde(default)]
    pub content: String,
    #[serde(default)]
    pub reasoning: String,
    #[serde(rename = "toolCalls", default)]
    pub tool_calls: Option<Vec<ToolCall>>,
    #[serde(rename = "toolCallId", default)]
    pub tool_call_id: Option<String>,
    #[serde(rename = "modelId", default)]
    pub model_id: Option<String>,
    #[serde(rename = "durationMs", default)]
    pub duration_ms: Option<i64>,
    #[serde(rename = "completionTokens", default)]
    pub completion_tokens: Option<i64>,
    #[serde(rename = "generationMs", default)]
    pub generation_ms: Option<i64>,
    #[serde(rename = "createdAt", default)]
    pub created_at: i64,
}

impl Message {
    pub fn new(role: &str, content: impl Into<String>) -> Self {
        Self {
            id: String::new(),
            chat_id: String::new(),
            role: role.to_string(),
            content: content.into(),
            reasoning: String::new(),
            tool_calls: None,
            tool_call_id: None,
            model_id: None,
            duration_ms: None,
            completion_tokens: None,
            generation_ms: None,
            created_at: 0,
        }
    }
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct ChatSummary {
    #[serde(rename = "chatId", default)]
    pub chat_id: String,
    #[serde(default)]
    pub summary: String,
    #[serde(rename = "coveredMessageId", default)]
    pub covered_message_id: String,
    #[serde(rename = "updatedAt", default)]
    pub updated_at: i64,
}

pub const MEDIA_MARKER_PREFIX: &str = "@@KS_MEDIA@@";

/// Removes inline media marker lines from tool output before it is sent to a
/// model. Markers are UI-only metadata and stay in the stored conversation.
pub fn strip_media_markers(text: &str) -> String {
    if !text.contains(MEDIA_MARKER_PREFIX) {
        return text.to_string();
    }
    let mut kept: Vec<&str> = Vec::new();
    let mut stripped = false;
    for line in text.split('\n') {
        let without_cr = line.strip_suffix('\r').unwrap_or(line);
        if without_cr.trim_start().starts_with(MEDIA_MARKER_PREFIX) {
            stripped = true;
            continue;
        }
        kept.push(line);
    }
    if !stripped {
        return text.to_string();
    }
    let mut joined = kept.join("\n");
    while joined.ends_with('\n') {
        joined.pop();
    }
    joined
}

pub fn message_to_llm(message: &Message) -> Value {
    let content = if message.role == "tool" {
        strip_media_markers(&util::strip_ansi(&message.content))
    } else {
        message.content.clone()
    };
    let mut out = json!({"role": message.role, "content": content});
    if message.role == "assistant" {
        if let Some(calls) = &message.tool_calls {
            if !calls.is_empty() {
                out["tool_calls"] = json!(calls
                    .iter()
                    .map(|call| json!({
                        "id": call.id,
                        "type": "function",
                        "function": {"name": call.function.name, "arguments": call.function.arguments}
                    }))
                    .collect::<Vec<_>>());
            }
        }
    }
    if message.role == "tool" {
        if let Some(id) = &message.tool_call_id {
            out["tool_call_id"] = json!(id);
        }
    }
    out
}

pub fn llm_message_chars(message: &Message) -> usize {
    let calls = message
        .tool_calls
        .as_ref()
        .map(|calls| serde_json::to_string(calls).map(|s| s.len()).unwrap_or(0))
        .unwrap_or(0);
    let content_len = if message.role == "tool" {
        strip_media_markers(&message.content).len()
    } else {
        message.content.len()
    };
    content_len + calls + message.tool_call_id.as_ref().map(String::len).unwrap_or(0) + 16
}

pub fn group_history(history: &[Message]) -> Vec<Vec<Message>> {
    let mut groups: Vec<Vec<Message>> = Vec::new();
    let mut index = 0;
    while index < history.len() {
        let message = &history[index];
        if message.role == "assistant"
            && message
                .tool_calls
                .as_ref()
                .map(|calls| !calls.is_empty())
                .unwrap_or(false)
        {
            let mut group = vec![message.clone()];
            let mut next = index + 1;
            while next < history.len() && history[next].role == "tool" {
                group.push(history[next].clone());
                next += 1;
            }
            groups.push(group);
            index = next;
            continue;
        }
        if message.role == "tool" {
            if let Some(last) = groups.last_mut() {
                last.push(message.clone());
                index += 1;
                continue;
            }
        }
        groups.push(vec![message.clone()]);
        index += 1;
    }
    groups
}

pub fn group_chars(group: &[Message]) -> usize {
    group.iter().map(llm_message_chars).sum()
}

pub fn summary_applies(history: &[Message], summary: Option<&ChatSummary>) -> bool {
    match summary {
        None => false,
        Some(value) => {
            value.covered_message_id.is_empty()
                || history.iter().any(|m| m.id == value.covered_message_id)
        }
    }
}

pub fn history_after_summary<'a>(
    history: &'a [Message],
    summary: Option<&ChatSummary>,
) -> Vec<Message> {
    let Some(summary) = summary else {
        return history.to_vec();
    };
    if summary.covered_message_id.is_empty() {
        return history.to_vec();
    }
    match history
        .iter()
        .position(|m| m.id == summary.covered_message_id)
    {
        Some(index) => history[index + 1..].to_vec(),
        None => history.to_vec(),
    }
}

pub fn with_tool_results(history: &[Message]) -> Vec<Message> {
    use std::collections::HashSet;
    let result_ids: HashSet<String> = history
        .iter()
        .filter(|m| m.role == "tool")
        .filter_map(|m| m.tool_call_id.clone())
        .collect();
    let mut repaired = Vec::with_capacity(history.len());
    for message in history {
        repaired.push(message.clone());
        if message.role != "assistant" {
            continue;
        }
        let Some(calls) = &message.tool_calls else {
            continue;
        };
        for call in calls {
            if result_ids.contains(&call.id) {
                continue;
            }
            let mut interrupted = Message::new(
                "tool",
                "Interrupted before this tool call produced a result.",
            );
            interrupted.id = format!("{}:interrupted:{}", message.id, call.id);
            interrupted.tool_call_id = Some(call.id.clone());
            repaired.push(interrupted);
        }
    }
    repaired
}

pub fn system_with_summary(system: &Value, summary: Option<&ChatSummary>) -> Value {
    let Some(summary) = summary else {
        return system.clone();
    };
    let base = system.get("content").and_then(Value::as_str).unwrap_or("");
    json!({
        "role": "system",
        "content": format!(
            "{base}\n\n## Conversation summary (older messages; authoritative handoff)\n{}",
            summary.summary
        )
    })
}

pub fn context_chars(system: &Value, groups: &[Vec<Message>]) -> usize {
    let system_chars = system
        .get("content")
        .and_then(Value::as_str)
        .map(str::len)
        .unwrap_or(0);
    groups.iter().map(|group| group_chars(group)).sum::<usize>() + system_chars + 16
}

pub fn trim_history(
    system: &Value,
    history: &[Message],
    max_chars: usize,
    max_history_messages: usize,
) -> Vec<Value> {
    let groups = group_history(history);
    // Keep the leading user request pinned so trimming older tool traffic never
    // silently drops the task itself when no summary covers it yet. Only pin
    // when the leading user groups fit comfortably in half the budget.
    let mut pinned = 0usize;
    if groups
        .first()
        .is_some_and(|group| group.iter().all(|message| message.role == "user"))
    {
        pinned = 1;
    }
    let pinned_chars: usize = groups[..pinned].iter().map(|g| group_chars(g)).sum();
    if pinned_chars > max_chars / 2 {
        pinned = 0;
    }
    let mut start = pinned;
    let mut chars = context_chars(system, &groups);
    let mut count = history.len();
    while start < groups.len().saturating_sub(1)
        && (count > max_history_messages || chars > max_chars)
    {
        chars = chars.saturating_sub(group_chars(&groups[start]));
        count = count.saturating_sub(groups[start].len());
        start += 1;
    }
    let mut out = vec![system.clone()];
    for group in groups[..pinned].iter().chain(groups[start..].iter()) {
        for message in group {
            out.push(message_to_llm(message));
        }
    }
    out
}

pub fn summarize_transcript(
    group: &[Message],
    max_chars: usize,
    max_message_chars: usize,
) -> String {
    let mut lines: Vec<String> = Vec::new();
    let mut used = 0usize;
    for message in group {
        let mut parts: Vec<String> = Vec::new();
        if message.role == "assistant" {
            if !message.content.is_empty() {
                parts.push(message.content.clone());
            }
            if let Some(calls) = &message.tool_calls {
                for call in calls {
                    parts.push(format!(
                        "tool call {}: {}",
                        call.function.name, call.function.arguments
                    ));
                }
            }
        } else if message.role == "tool" {
            parts.push(format!(
                "tool result{}: {}",
                message
                    .tool_call_id
                    .as_ref()
                    .map(|id| format!(" ({id})"))
                    .unwrap_or_default(),
                strip_media_markers(&message.content)
            ));
        } else {
            parts.push(message.content.clone());
        }
        let joined = parts
            .into_iter()
            .filter(|part| !part.is_empty())
            .collect::<Vec<_>>()
            .join("\n");
        let mut text = if joined.is_empty() {
            "(empty)".to_string()
        } else {
            joined
        };
        if text.chars().count() > max_message_chars {
            text = format!(
                "{}\n[...truncated]",
                text.chars().take(max_message_chars).collect::<String>()
            );
        }
        let line = format!("{}: {}", message.role.to_uppercase(), text);
        if used + line.len() > max_chars {
            let remaining = max_chars.saturating_sub(used);
            if remaining > 200 {
                lines.push(format!(
                    "{}\n[...truncated]",
                    line.chars().take(remaining).collect::<String>()
                ));
            }
            break;
        }
        lines.push(line.clone());
        used += line.len() + 2;
    }
    lines.join("\n\n")
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn strips_media_markers_from_tool_context_but_preserves_plain_text() {
        let raw = "Image: demo.png\n@@KS_MEDIA@@{\"type\":\"image\",\"path\":\"demo.png\"}\n";
        assert_eq!(strip_media_markers(raw), "Image: demo.png");

        let plain = "normal output\nwith two lines";
        assert_eq!(strip_media_markers(plain), plain);

        let marker_only = "@@KS_MEDIA@@{\"type\":\"video\",\"path\":\"clip.mp4\"}";
        assert_eq!(strip_media_markers(marker_only), "");

        let mut message = Message::new(
            "tool",
            "Displayed image\n@@KS_MEDIA@@{\"type\":\"image\",\"path\":\"a.png\"}",
        );
        message.tool_call_id = Some("call_1".to_string());
        let converted = message_to_llm(&message);
        assert_eq!(converted["content"], "Displayed image");
    }

    #[test]
    fn summary_transcript_omits_media_markers_but_keeps_text() {
        let message = Message::new(
            "tool",
            "Video metadata\n@@KS_MEDIA@@{\"type\":\"video\",\"path\":\"v.mp4\"}",
        );
        let transcript = summarize_transcript(&[message], 10_000, 10_000);
        assert!(transcript.contains("Video metadata"));
        assert!(!transcript.contains(MEDIA_MARKER_PREFIX));
    }

    #[test]
    fn trim_history_pins_leading_user_request_when_old_groups_are_dropped() {
        let system = json!({"role": "system", "content": "sys"});
        let mut request = Message::new("user", "keep this original task");
        request.id = "u1".into();
        let mut assistant = Message::new("assistant", "calling tool");
        assistant.id = "a1".into();
        assistant.tool_calls = Some(vec![ToolCall {
            id: "c1".into(),
            kind: "function".into(),
            function: ToolCallFunction {
                name: "read_file".into(),
                arguments: "{}".into(),
            },
        }]);
        let mut tool = Message::new("tool", "x".repeat(2000));
        tool.id = "t1".into();
        tool.tool_call_id = Some("c1".into());
        let mut final_msg = Message::new("assistant", "latest answer");
        final_msg.id = "a2".into();

        let trimmed = trim_history(&system, &[request, assistant, tool, final_msg], 500, 2);
        let rendered = trimmed
            .iter()
            .map(|message| message["content"].as_str().unwrap_or(""))
            .collect::<Vec<_>>();
        assert_eq!(rendered[0], "sys");
        assert_eq!(rendered[1], "keep this original task");
        assert!(rendered.contains(&"latest answer"));
        assert_eq!(trimmed.len(), 3);
    }

    #[test]
    fn trim_history_does_not_duplicate_when_only_user_messages_exist() {
        let system = json!({"role": "system", "content": "sys"});
        let first = Message::new("user", "task one");
        let second = Message::new("user", "task two");
        let trimmed = trim_history(&system, &[first, second], 100, 1);
        assert_eq!(trimmed.len(), 3);
        assert_eq!(trimmed[1]["content"], "task one");
        assert_eq!(trimmed[2]["content"], "task two");
    }
}
