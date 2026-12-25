mod agent;
mod context;
mod llm;
mod tools;
mod util;

use serde_json::{json, Value};
use std::collections::HashMap;
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::{Arc, Mutex};
use tokio::io::{AsyncBufReadExt, AsyncWriteExt, BufReader};
use tokio::sync::{mpsc, oneshot, watch};

#[derive(Clone)]
pub struct Engine {
    tx: mpsc::UnboundedSender<Value>,
    pending: Arc<Mutex<HashMap<String, oneshot::Sender<Value>>>>,
    seq: Arc<AtomicU64>,
    runs: Arc<Mutex<HashMap<String, watch::Sender<bool>>>>,
}

impl Engine {
    pub fn emit(&self, run_id: &str, event: Value) {
        let _ = self.tx.send(json!({
            "method": "agent.event",
            "params": {"runId": run_id, "event": event}
        }));
    }

    pub async fn rpc(&self, method: &str, params: Value) -> Result<Value, String> {
        let id = format!("r{}", self.seq.fetch_add(1, Ordering::SeqCst) + 1);
        let (tx, rx) = oneshot::channel();
        self.pending.lock().unwrap().insert(id.clone(), tx);
        if self
            .tx
            .send(json!({"id": id, "method": method, "params": params}))
            .is_err()
        {
            self.pending.lock().unwrap().remove(&id);
            return Err("agent engine is not running".to_string());
        }
        match tokio::time::timeout(std::time::Duration::from_secs(86_400), rx).await {
            Err(_) => {
                self.pending.lock().unwrap().remove(&id);
                Err(format!("{method} timed out"))
            }
            Ok(Err(_)) => Err("agent engine stopped".to_string()),
            Ok(Ok(value)) => {
                if let Some(error) = value.get("error") {
                    let message = error
                        .get("message")
                        .and_then(Value::as_str)
                        .unwrap_or("engine request failed");
                    return Err(message.to_string());
                }
                Ok(value.get("result").cloned().unwrap_or(Value::Null))
            }
        }
    }

    pub fn cancel_run(&self, run_id: &str) -> bool {
        if let Some(sender) = self.runs.lock().unwrap().get(run_id) {
            let _ = sender.send(true);
            true
        } else {
            false
        }
    }

    pub fn register_run(&self, run_id: &str) -> watch::Receiver<bool> {
        let (tx, rx) = watch::channel(false);
        self.runs.lock().unwrap().insert(run_id.to_string(), tx);
        rx
    }

    pub fn unregister_run(&self, run_id: &str) {
        self.runs.lock().unwrap().remove(run_id);
    }
}

fn error_message(value: &Value) -> String {
    value
        .get("message")
        .and_then(Value::as_str)
        .unwrap_or("engine request failed")
        .to_string()
}

#[tokio::main]
async fn main() {
    let (tx, mut rx) = mpsc::unbounded_channel::<Value>();
    let engine = Engine {
        tx: tx.clone(),
        pending: Arc::new(Mutex::new(HashMap::new())),
        seq: Arc::new(AtomicU64::new(0)),
        runs: Arc::new(Mutex::new(HashMap::new())),
    };

    let writer = tokio::spawn(async move {
        let mut out = tokio::io::BufWriter::new(tokio::io::stdout());
        while let Some(message) = rx.recv().await {
            if let Ok(mut line) = serde_json::to_vec(&message) {
                line.push(b'\n');
                if out.write_all(&line).await.is_err() {
                    break;
                }
                let _ = out.flush().await;
            }
        }
    });

    let stdin = tokio::io::stdin();
    let mut lines = BufReader::new(stdin).lines();
    while let Ok(Some(line)) = lines.next_line().await {
        let line = line.trim();
        if line.is_empty() {
            continue;
        }
        let value: Value = match serde_json::from_str(line) {
            Ok(value) => value,
            Err(error) => {
                eprintln!("[engine] invalid JSON: {error}");
                continue;
            }
        };
        let id = value.get("id").cloned();
        let method = value
            .get("method")
            .and_then(Value::as_str)
            .map(str::to_string);
        let params = value.get("params").cloned().unwrap_or_else(|| json!({}));

        let Some(method) = method else {
            if let Some(id) = id {
                let key = match &id {
                    Value::String(text) => text.clone(),
                    other => other.to_string(),
                };
                if let Some(sender) = engine.pending.lock().unwrap().remove(&key) {
                    let _ = sender.send(value);
                }
            }
            continue;
        };

        let reply_id = id.clone();
        let respond = |result: Result<Value, String>| {
            let Some(id) = reply_id.clone() else { return };
            let message = match result {
                Ok(result) => json!({"id": id, "result": result}),
                Err(error) => json!({"id": id, "error": {"message": error}}),
            };
            let _ = tx.send(message);
        };

        match method.as_str() {
            "run.start" => {
                let run_id = params
                    .get("runId")
                    .and_then(Value::as_str)
                    .unwrap_or("")
                    .to_string();
                if run_id.is_empty() {
                    respond(Err("runId is required".to_string()));
                    continue;
                }
                respond(Ok(json!({"ok": true})));
                let engine = engine.clone();
                let cancel = engine.register_run(&run_id);
                tokio::spawn(async move {
                    if let Err(error) = agent::run(engine.clone(), params, cancel).await {
                        engine.emit(
                            &run_id,
                            json!({
                                "type": "error",
                                "error": error,
                                "message": error,
                                "title": "Request failed"
                            }),
                        );
                    }
                    engine.unregister_run(&run_id);
                });
            }
            "run.cancel" => {
                let run_id = params
                    .get("runId")
                    .and_then(Value::as_str)
                    .unwrap_or("")
                    .to_string();
                let canceled = engine.cancel_run(&run_id);
                respond(Ok(json!({"ok": canceled})));
            }
            "llm.complete" => {
                let engine = engine.clone();
                tokio::spawn(async move {
                    let result = llm_complete(params).await;
                    let message = match result {
                        Ok(content) => json!({"id": reply_id, "result": {"content": content}}),
                        Err(error) => json!({"id": reply_id, "error": {"message": error}}),
                    };
                    let _ = engine.tx.send(message);
                });
            }
            "tools.list" => {
                respond(Ok(json!({"tools": tools::catalog()})));
            }
            "shutdown" => {
                respond(Ok(json!({"ok": true})));
                break;
            }
            _ => {
                respond(Err(format!("unknown engine method: {method}")));
            }
        }
    }

    drop(engine);
    let _ = writer.await;
}

async fn llm_complete(params: Value) -> Result<String, String> {
    let provider = params.get("provider").cloned().unwrap_or_else(|| json!({}));
    let model = params.get("model").cloned().unwrap_or_else(|| json!({}));
    let base_url = util::s(&provider, "baseUrl");
    let api_key = util::s(&provider, "apiKey");
    let model_id = util::s(&model, "modelId");
    let system = util::s(&params, "system");
    let user = util::s(&params, "user");
    let content = params.get("content").and_then(Value::as_array);
    let vision = model
        .get("vision")
        .and_then(Value::as_bool)
        .or_else(|| params.get("vision").and_then(Value::as_bool))
        .unwrap_or(false);
    let audio = model
        .get("audio")
        .and_then(Value::as_bool)
        .or_else(|| params.get("audio").and_then(Value::as_bool))
        .unwrap_or(false);
    llm::complete(
        &base_url,
        &api_key,
        &model_id,
        &system,
        &user,
        content.map(Vec::as_slice),
        vision,
        audio,
    )
    .await
}

#[allow(dead_code)]
fn unused_error(value: &Value) -> String {
    error_message(value)
}
