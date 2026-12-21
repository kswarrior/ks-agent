use crate::context::{Message, ToolCall, ToolCallFunction};
use crate::util;
use regex::Regex;
use serde_json::{json, Value};
use std::path::{Path, PathBuf};
use std::sync::OnceLock;
use tokio::sync::watch;

#[derive(Clone, Default)]
pub struct ToolModelContext {
    pub provider_base_url: String,
    pub provider_api_key: String,
    pub id: String,
    pub name: String,
    pub model_id: String,
    pub context_window: i64,
    pub vision: bool,
    pub audio: bool,
}

#[derive(Clone)]
pub struct RunContext {
    pub run_id: String,
    pub chat_id: String,
    pub project_id: String,
    pub project_path: String,
    pub model: ToolModelContext,
}

#[derive(Clone)]
pub struct ToolResult {
    pub ok: bool,
    pub output: String,
}

impl ToolResult {
    pub fn ok(output: impl Into<String>) -> Self {
        Self {
            ok: true,
            output: output.into(),
        }
    }

    pub fn fail(output: impl Into<String>) -> Self {
        Self {
            ok: false,
            output: output.into(),
        }
    }

    pub fn json(&self) -> Value {
        json!({"ok": self.ok, "output": self.output})
    }
}

fn cap() -> usize {
    std::env::var("KS_TOOL_OUTPUT_LIMIT_CHARS")
        .ok()
        .and_then(|v| v.parse::<usize>().ok())
        .filter(|v| *v > 0)
        .unwrap_or(30_000)
}

fn shell_timeout() -> u64 {
    std::env::var("KS_SHELL_TIMEOUT_MS")
        .ok()
        .and_then(|v| v.parse::<u64>().ok())
        .filter(|v| *v > 0)
        .unwrap_or(120_000)
}

pub fn builtin_names() -> Vec<&'static str> {
    vec![
        "read_file",
        "read_multiple_files",
        "write_file",
        "edit_file",
        "apply_patch",
        "list_dir",
        "glob",
        "find_files",
        "tree",
        "grep",
        "get_file_info",
        "delete_file",
        "move_file",
        "create_dir",
        "copy_file",
        "append_file",
        "run_shell",
        "update_plan",
        "set_task_report",
        "git_init",
        "git_status",
        "git_diff",
        "git_log",
        "git_branch",
        "git_commit",
        "git_push",
        "git_pull",
        "webfetch",
        "websearch",
    ]
}

pub fn delegate_def() -> Value {
    tool(
        "delegate_task",
        "Delegate a focused sub-task to a specialist subagent and wait for its result. Roles: explore (read-only codebase reconnaissance), execute (implement changes), debug (reproduce and fix bugs), test (run relevant tests/builds/lint and handle failures according to the configured policy), preview (start/inspect the live preview and check it matches the requirements), general (flexible worker). Give a self-contained task with relevant paths, context and acceptance criteria.",
        json!({
            "role":{"type":"string","enum":["explore","execute","debug","test","preview","general"]},
            "task":{"type":"string"}
        }),
        &["role", "task"],
    )
}

pub fn defs() -> Vec<Value> {
    let mut out = Vec::new();
    out.push(json!({"type":"function","function":{
        "name":"list_chat_extensions",
        "description":"List configured skills, MCP servers and language servers with their project scope and whether they are enabled in this chat.",
        "parameters":{"type":"object","properties":{}}
    }}));
    out.push(tool("read_file", "Read a UTF-8 text file inside the project. Returns numbered lines. Use offset/limit for large files.", json!({
        "path":{"type":"string"},"offset":{"type":"integer"},"limit":{"type":"integer"}
    }), &["path"]));
    out.push(tool("read_multiple_files", "Read several UTF-8 text files inside the project in one call.", json!({
        "paths":{"type":"array","items":{"type":"string"}},"offset":{"type":"integer"},"limit":{"type":"integer"}
    }), &["paths"]));
    out.push(tool(
        "write_file",
        "Create or overwrite a text file inside the project (max 2 MB).",
        json!({
            "path":{"type":"string"},"content":{"type":"string"}
        }),
        &["path", "content"],
    ));
    out.push(tool("edit_file", "Replace an exact snippet in a file.", json!({
        "path":{"type":"string"},"old_string":{"type":"string"},"new_string":{"type":"string"},"replace_all":{"type":"boolean"}
    }), &["path","old_string","new_string"]));
    out.push(tool(
        "apply_patch",
        "Apply a unified diff patch to a file inside the project.",
        json!({
            "path":{"type":"string"},"patch":{"type":"string"}
        }),
        &["path", "patch"],
    ));
    out.push(tool(
        "list_dir",
        "List files and directories inside the project.",
        json!({
            "path":{"type":"string"}
        }),
        &[],
    ));
    out.push(tool(
        "glob",
        "Find files by glob pattern inside the project.",
        json!({
            "pattern":{"type":"string"},"path":{"type":"string"},"limit":{"type":"integer"}
        }),
        &["pattern"],
    ));
    out.push(tool("find_files", "Find files or directories by name/path using contains, glob or regex matching.", json!({
        "query":{"type":"string"},"path":{"type":"string"},"type":{"type":"string","enum":["file","dir","any"]},
        "match":{"type":"string","enum":["contains","glob","regex"]},"ignore_case":{"type":"boolean"},
        "limit":{"type":"integer"},"offset":{"type":"integer"}
    }), &["query"]));
    out.push(tool(
        "tree",
        "Show a directory tree inside the project.",
        json!({
            "path":{"type":"string"},"depth":{"type":"integer"},"limit":{"type":"integer"}
        }),
        &[],
    ));
    out.push(tool(
        "grep",
        "Search file contents in the project with a regex.",
        json!({
            "pattern":{"type":"string"},"path":{"type":"string"},"include":{"type":"string"},
            "ignore_case":{"type":"boolean"},"max_results":{"type":"integer"}
        }),
        &["pattern"],
    ));
    out.push(tool(
        "get_file_info",
        "Show metadata for a file or directory inside the project.",
        json!({
            "path":{"type":"string"}
        }),
        &["path"],
    ));
    out.push(tool(
        "delete_file",
        "Delete a file or directory inside the project.",
        json!({
            "path":{"type":"string"},"recursive":{"type":"boolean"}
        }),
        &["path"],
    ));
    out.push(tool(
        "move_file",
        "Move or rename a file/directory inside the project.",
        json!({
            "from":{"type":"string"},"to":{"type":"string"}
        }),
        &["from", "to"],
    ));
    out.push(tool(
        "create_dir",
        "Create a directory inside the project.",
        json!({
            "path":{"type":"string"}
        }),
        &["path"],
    ));
    out.push(tool(
        "copy_file",
        "Copy a file or directory inside the project.",
        json!({
            "from":{"type":"string"},"to":{"type":"string"},"overwrite":{"type":"boolean"}
        }),
        &["from", "to"],
    ));
    out.push(tool(
        "append_file",
        "Append text to a file inside the project.",
        json!({
            "path":{"type":"string"},"content":{"type":"string"}
        }),
        &["path", "content"],
    ));
    out.push(tool("run_shell", "Run a shell command inside the project directory. Commands that escape the project or attack the host are rejected.", json!({
        "command":{"type":"string"},"timeout_ms":{"type":"integer"}
    }), &["command"]));
    out.push(tool(
        "preview_app",
        "Start, stop or inspect the project web app in the live preview window.",
        json!({
            "action":{"type":"string","enum":["start","stop","status"]},"command":{"type":"string"},
            "port":{"type":"integer"},"cwd":{"type":"string"}
        }),
        &["action"],
    ));
    out.push(tool(
        "open_preview",
        "Open the live preview window for a web server already running on a port.",
        json!({
            "port":{"type":"integer"}
        }),
        &["port"],
    ));
    out.push(tool(
        "android_preview",
        "Build the project's Android app with Gradle (assembleDebug), start or reuse the real Android emulator, install and launch the APK, and stream the live device screen into the Android Preview window. Default action auto launches an Android Gradle project or starts the emulator home screen when no Android project is detected. Use start/open (emulator only), build (APK only), install, restart, status, stop (releases emulator RAM), screenshot, or input actions tap/swipe/text/key/back/home/recents/rotate. Coordinates are screen pixels.",
        json!({
            "action":{"type":"string","enum":["auto","launch","run","start","open","build","install","restart","status","stop","screenshot","input","tap","swipe","text","key","back","home","recents","rotate"]},
            "module":{"type":"string"},
            "apk":{"type":"string"},
            "package":{"type":"string"},
            "activity":{"type":"string"},
            "reuse":{"type":"boolean"},
            "type":{"type":"string"},
            "x":{"type":"integer"},
            "y":{"type":"integer"},
            "x2":{"type":"integer"},
            "y2":{"type":"integer"},
            "durationMs":{"type":"integer"},
            "text":{"type":"string"},
            "key":{"type":"string"},
            "rotation":{"type":"integer"}
        }),
        &[],
    ));
    out.push(tool("update_plan", "Create or replace plan.md with a short checklist of high-level phases.", json!({
        "title":{"type":"string"},"steps":{"type":"array","items":{"type":"object","properties":{
            "text":{"type":"string"},"done":{"type":"boolean"}},"required":["text"]}}
    }), &["title","steps"]));
    out.push(tool(
        "set_task_report",
        "Control which actions the task report offers to the user.",
        json!({
            "recheck":{"type":"boolean"},"preview":{"type":"boolean"}
        }),
        &[],
    ));
    out.push(tool(
        "git_init",
        "Initialize a git repository in the project and set the initial branch.",
        json!({
            "branch":{"type":"string"}
        }),
        &[],
    ));
    out.push(tool(
        "git_status",
        "Show native git status for the project.",
        json!({}),
        &[],
    ));
    out.push(tool("git_diff", "Show native git diff for the project.", json!({
        "staged":{"type":"boolean"},"ref":{"type":"string"},"file":{"type":"string"},"stat_only":{"type":"boolean"}
    }), &[]));
    out.push(tool(
        "git_log",
        "Show recent native git commits.",
        json!({
            "limit":{"type":"integer"}
        }),
        &[],
    ));
    out.push(tool(
        "git_branch",
        "List, create or checkout git branches in the project.",
        json!({
            "action":{"type":"string","enum":["list","create","checkout"]},"name":{"type":"string"}
        }),
        &[],
    ));
    out.push(tool(
        "git_commit",
        "Stage files and create a git commit in the project.",
        json!({
            "message":{"type":"string"},"files":{"type":"array","items":{"type":"string"}}
        }),
        &["message"],
    ));
    out.push(tool(
        "git_push",
        "Push the current branch to a git remote (never force-pushes).",
        json!({
            "remote":{"type":"string"},"branch":{"type":"string"}
        }),
        &[],
    ));
    out.push(tool(
        "git_pull",
        "Pull from a git remote with --ff-only.",
        json!({
            "remote":{"type":"string"},"branch":{"type":"string"}
        }),
        &[],
    ));
    out.push(tool(
        "webfetch",
        "Fetch a public http/https URL and return its content as readable text.",
        json!({
            "url":{"type":"string"},"timeout_ms":{"type":"integer"}
        }),
        &["url"],
    ));
    out.push(tool("websearch", "Search the web and return ranked results (title, URL, snippet).", json!({
        "query":{"type":"string"},"engine":{"type":"string"},"limit":{"type":"integer"},"timeout_ms":{"type":"integer"}
    }), &["query"]));
    out.push(tool(
        "use_skill",
        "Load the full instructions of an installed skill before work that matches it.",
        json!({
            "name":{"type":"string"}
        }),
        &["name"],
    ));
    out.push(tool(
        "lsp_diagnostics",
        "Return language server diagnostics for a file or the project.",
        json!({
            "path":{"type":"string"}
        }),
        &[],
    ));
    out.push(tool(
        "open_image",
        "Open a project image file (PNG, JPEG, GIF, WebP, BMP, TIFF) to read its metadata (format, dimensions, file size, color/alpha/animation details) and display browser-supported formats inline in chat. This does NOT understand or describe the image content; use analyze_image or describe_image with a vision-capable model for that. TIFF and other non-browser formats are metadata-only here; use preview_image to convert them for inline display. Paths are relative to the project root.",
        json!({
            "path":{"type":"string","description":"Project-relative path to the image file."},
            "display":{"type":"boolean","description":"Display the image inline in chat. Default true."}
        }),
        &["path"],
    ));
    out.push(tool(
        "preview_image",
        "Create a resized browser-friendly preview (PNG or JPEG) of a project image and display it inline in chat. Useful for large images, unsupported formats or animated GIF first frames. The preview is saved under the project .ks-agent/media directory.",
        json!({
            "path":{"type":"string","description":"Project-relative path to the image file."},
            "max_width":{"type":"integer","minimum":64,"maximum":4096,"description":"Maximum preview width in pixels. Default 1024."},
            "max_height":{"type":"integer","minimum":64,"maximum":4096,"description":"Maximum preview height in pixels. Default 1024."},
            "quality":{"type":"integer","minimum":40,"maximum":95,"description":"JPEG quality for non-alpha previews. Default 85."}
        }),
        &["path"],
    ));
    out.push(tool(
        "display_image",
        "Display an existing project image (PNG, JPEG, GIF, WebP, BMP) inline in the chat UI with optional title, alt text and caption. Does not read or understand the image content.",
        json!({
            "path":{"type":"string","description":"Project-relative path to the image file."},
            "title":{"type":"string"},
            "alt":{"type":"string"},
            "caption":{"type":"string"}
        }),
        &["path"],
    ));
    out.push(tool(
        "analyze_image",
        "Analyze a project image with the current model using your prompt (what to look for, OCR, comparison, etc.). Requires the current model to have Vision enabled; if not, the tool returns an explicit capability error and never guesses image details. Animated GIF inputs are sampled and analyzed as animation frames.",
        json!({
            "path":{"type":"string","description":"Project-relative path to the image file."},
            "prompt":{"type":"string","description":"Specific question or analysis instruction for the image. Required."},
            "detail":{"type":"string","enum":["low","high","auto"],"description":"Vision detail level."},
            "max_dim":{"type":"integer","minimum":256,"maximum":4096,"description":"Maximum image dimension sent to the model. Default 1600."}
        }),
        &["path", "prompt"],
    ));
    out.push(tool(
        "describe_image",
        "Describe a project image in detail using the current vision-capable model: subject, setting, composition, colors, visible text and notable details. Requires the current model to have Vision enabled; returns a clear capability error instead of guessing for text-only models.",
        json!({
            "path":{"type":"string","description":"Project-relative path to the image file."},
            "prompt":{"type":"string","description":"Optional focus or custom description instruction."},
            "detail":{"type":"string","enum":["low","high","auto"],"description":"Vision detail level."},
            "max_dim":{"type":"integer","minimum":256,"maximum":4096,"description":"Maximum image dimension sent to the model. Default 1600."}
        }),
        &["path"],
    ));
    out.push(tool(
        "gif_info",
        "Inspect a project GIF: dimensions, frame count, duration, loop count and animation metadata. Displays the GIF inline in chat by default. Use analyze_gif for understanding what happens over time.",
        json!({
            "path":{"type":"string","description":"Project-relative path to the GIF file."},
            "display":{"type":"boolean","description":"Display the GIF inline in chat. Default true."}
        }),
        &["path"],
    ));
    out.push(tool(
        "gif_extract_frames",
        "Extract sampled or specific composited frames from a project GIF as PNG files inside the project (default under .ks-agent/media). Frames are 0-based indices; when frames is omitted, count frames are sampled evenly. Returns the output file paths.",
        json!({
            "path":{"type":"string","description":"Project-relative path to the GIF file."},
            "count":{"type":"integer","minimum":1,"maximum":24,"description":"Number of evenly sampled frames when frames is omitted. Default 6."},
            "frames":{"type":"array","items":{"type":"integer"},"description":"Specific 0-based frame indices to extract (up to 24)."},
            "max_width":{"type":"integer","minimum":64,"maximum":4096,"description":"Maximum output frame width in pixels. Default 1024."},
            "output_dir":{"type":"string","description":"Project-relative output directory. Defaults to a unique .ks-agent/media/gif-frames-* folder."}
        }),
        &["path"],
    ));
    out.push(tool(
        "gif_preview",
        "Create a PNG contact sheet of evenly sampled GIF frames and display it inline in chat by default. Useful for seeing animation layout without decoding the animation.",
        json!({
            "path":{"type":"string","description":"Project-relative path to the GIF file."},
            "count":{"type":"integer","minimum":1,"maximum":24,"description":"Number of frames to sample. Default 8."},
            "columns":{"type":"integer","minimum":0,"maximum":12,"description":"Contact sheet columns; 0 chooses automatically."},
            "cell_width":{"type":"integer","minimum":64,"maximum":640,"description":"Width of each frame cell in pixels. Default 256."},
            "display":{"type":"boolean","description":"Display the contact sheet inline in chat. Default true."}
        }),
        &["path"],
    ));
    out.push(tool(
        "display_gif",
        "Display an existing project GIF inline in the chat UI with optional title, alt text and caption.",
        json!({
            "path":{"type":"string","description":"Project-relative path to the GIF file."},
            "title":{"type":"string"},
            "alt":{"type":"string"},
            "caption":{"type":"string"}
        }),
        &["path"],
    ));
    out.push(tool(
        "analyze_gif",
        "Analyze what happens in an animated GIF over time by sampling frames and asking the current vision-capable model. Requires the current model to have Vision enabled; returns an explicit capability error instead of guessing. Use gif_info/gif_preview for deterministic metadata or contact sheets.",
        json!({
            "path":{"type":"string","description":"Project-relative path to the GIF file."},
            "prompt":{"type":"string","description":"What to analyze in the animation. A detailed default prompt is used when omitted."},
            "detail":{"type":"string","enum":["low","high","auto"],"description":"Vision detail level."},
            "count":{"type":"integer","minimum":1,"maximum":12,"description":"Number of frames to sample for analysis. Default 8."},
            "max_dim":{"type":"integer","minimum":256,"maximum":2048,"description":"Maximum frame dimension sent to the model. Default 768."}
        }),
        &["path"],
    ));
    out.push(tool(
        "video_info",
        "Probe a project video with ffprobe and return container, duration, dimensions, rotation, codec, fps, frame count, audio stream and size metadata. Displays the video inline in chat by default when its container is browser-compatible. Requires ffmpeg/ffprobe on PATH.",
        json!({
            "path":{"type":"string","description":"Project-relative path to the video file."},
            "display":{"type":"boolean","description":"Display the video inline in chat when supported. Default true."}
        }),
        &["path"],
    ));
    out.push(tool(
        "video_extract_frames",
        "Extract frames from a project video at evenly spaced times or explicit timestamps as PNG files inside the project (default under .ks-agent/media). Requires ffmpeg/ffprobe.",
        json!({
            "path":{"type":"string","description":"Project-relative path to the video file."},
            "count":{"type":"integer","minimum":1,"maximum":24,"description":"Number of frames to sample across start..end. Default 6."},
            "start":{"type":"number","description":"Range start in seconds. Default 0."},
            "end":{"type":"number","description":"Range end in seconds. Default video duration."},
            "timestamps":{"type":"array","items":{"type":"number"},"description":"Explicit timestamps in seconds (up to 24); overrides count/start/end."},
            "max_width":{"type":"integer","minimum":64,"maximum":4096,"description":"Maximum output frame width in pixels. Default 1024."},
            "output_dir":{"type":"string","description":"Project-relative output directory. Defaults to a unique .ks-agent/media/video-frames-* folder."}
        }),
        &["path"],
    ));
    out.push(tool(
        "video_extract_audio",
        "Extract the audio track from a project video to an MP3 or WAV file inside the project and display an audio player inline in chat. Supports optional start/end range. Requires ffmpeg/ffprobe.",
        json!({
            "path":{"type":"string","description":"Project-relative path to the video file."},
            "format":{"type":"string","enum":["mp3","wav"],"description":"Output audio format. Defaults to mp3, or inferred from output_path when it ends in .mp3 or .wav."},
            "start":{"type":"number","description":"Range start in seconds. Default 0."},
            "end":{"type":"number","description":"Range end in seconds. Default end of media."},
            "output_path":{"type":"string","description":"Project-relative output file path ending in .mp3 or .wav; its extension must match format. Defaults to a unique file under .ks-agent/media."}
        }),
        &["path"],
    ));
    out.push(tool(
        "video_preview",
        "Create a PNG contact sheet of frames sampled from a project video and display it inline in chat by default. Useful for quickly inspecting video content without a video player. Requires ffmpeg/ffprobe.",
        json!({
            "path":{"type":"string","description":"Project-relative path to the video file."},
            "count":{"type":"integer","minimum":1,"maximum":24,"description":"Number of frames to sample. Default 8."},
            "start":{"type":"number","description":"Range start in seconds. Default 0."},
            "end":{"type":"number","description":"Range end in seconds. Default video duration."},
            "columns":{"type":"integer","minimum":0,"maximum":12,"description":"Contact sheet columns; 0 chooses automatically."},
            "cell_width":{"type":"integer","minimum":64,"maximum":640,"description":"Width of each cell in pixels. Default 256."},
            "max_width":{"type":"integer","minimum":64,"maximum":4096,"description":"Maximum extracted frame width in pixels. Default 1024."},
            "display":{"type":"boolean","description":"Display the contact sheet inline in chat. Default true."}
        }),
        &["path"],
    ));
    out.push(tool(
        "display_video",
        "Display an existing project video inline in the chat UI with optional title, alt text and caption. Supports browser-compatible .mp4, .m4v, .webm, .mov and .ogv files up to 4 GB.",
        json!({
            "path":{"type":"string","description":"Project-relative path to the video file."},
            "title":{"type":"string"},
            "alt":{"type":"string"},
            "caption":{"type":"string"}
        }),
        &["path"],
    ));
    out.push(tool(
        "video_analyze",
        "Analyze a project video with the current multimodal model using sampled frames plus optional audio. Requires the current model to have Vision enabled; audio=true additionally requires Audio enabled. Returns explicit capability errors and never guesses visual or audio content for unsupported models. Requires ffmpeg/ffprobe.",
        json!({
            "path":{"type":"string","description":"Project-relative path to the video file."},
            "prompt":{"type":"string","description":"What to analyze in the video. A detailed default prompt is used when omitted."},
            "detail":{"type":"string","enum":["low","high","auto"],"description":"Vision detail level."},
            "count":{"type":"integer","minimum":1,"maximum":24,"description":"Number of frames to sample. Default 6."},
            "start":{"type":"number","description":"Range start in seconds. Default 0."},
            "end":{"type":"number","description":"Range end in seconds. Default video duration."},
            "timestamps":{"type":"array","items":{"type":"number"},"description":"Explicit timestamps in seconds (up to 24); overrides count/start/end."},
            "audio":{"type":"boolean","description":"Also analyze the audio track (mono 16 kHz WAV, up to 120s). Requires Audio enabled on the model. Default false."},
            "max_dim":{"type":"integer","minimum":256,"maximum":2048,"description":"Maximum frame dimension sent to the model. Default 768."}
        }),
        &["path"],
    ));
    out.push(tool("ask_question", "Ask the user a question during execution. Renders an interactive card and pauses until answered.", json!({
        "header":{"type":"string"},"question":{"type":"string"},
        "options":{"type":"array","items":{"type":"string"}},"allow_custom":{"type":"boolean"},
        "custom_placeholder":{"type":"string"}
    }), &["question"]));
    out
}

fn tool(name: &str, description: &str, properties: Value, required: &[&str]) -> Value {
    json!({"type":"function","function":{
        "name":name,
        "description":description,
        "parameters":{"type":"object","properties":properties,"required":required}
    }})
}

pub async fn execute(
    engine: &crate::Engine,
    ctx: &RunContext,
    name: &str,
    args: &Value,
    cancel: &mut watch::Receiver<bool>,
) -> ToolResult {
    if args.get("__parse_error").is_some() {
        let raw = args
            .get("__parse_error")
            .and_then(Value::as_str)
            .unwrap_or("");
        return ToolResult::fail(format!(
            "Could not parse tool arguments as JSON: {}",
            raw.chars().take(500).collect::<String>()
        ));
    }
    let delegated = matches!(
        name,
        "list_chat_extensions"
            | "ask_question"
            | "use_skill"
            | "lsp_diagnostics"
            | "preview_app"
            | "open_preview"
            | "android_preview"
    ) || name.starts_with("mcp_");
    if delegated {
        return remote_tool(engine, ctx, name, args, cancel).await;
    }
    if !builtin_names().contains(&name) {
        return remote_tool(engine, ctx, name, args, cancel).await;
    }
    let result = match name {
        "read_file" => read_file(ctx, args),
        "read_multiple_files" => read_multiple(ctx, args),
        "write_file" => write_file(ctx, args),
        "edit_file" => edit_file(ctx, args),
        "apply_patch" => apply_patch(ctx, args),
        "list_dir" => list_dir(ctx, args),
        "glob" => glob_tool(ctx, args),
        "find_files" => find_files(ctx, args),
        "tree" => tree_tool(ctx, args),
        "grep" => grep_tool(ctx, args),
        "get_file_info" => file_info(ctx, args),
        "delete_file" => delete_file(ctx, args),
        "move_file" => move_file(ctx, args),
        "create_dir" => create_dir(ctx, args),
        "copy_file" => copy_file(ctx, args),
        "append_file" => append_file(ctx, args),
        "run_shell" => run_shell(ctx, args, cancel).await,
        "update_plan" => update_plan(ctx, args),
        "set_task_report" => set_task_report(args),
        "git_init" => git_tool(ctx, "git_init", git_init(ctx, args)),
        "git_status" => git_tool(ctx, "git_status", git_status(ctx)),
        "git_diff" => git_tool(ctx, "git_diff", git_diff(ctx, args)),
        "git_log" => git_tool(ctx, "git_log", git_log(ctx, args)),
        "git_branch" => git_tool(ctx, "git_branch", git_branch(ctx, args)),
        "git_commit" => git_tool(ctx, "git_commit", git_commit(ctx, args)),
        "git_push" => git_tool(ctx, "git_push", git_push(ctx, args)),
        "git_pull" => git_tool(ctx, "git_pull", git_pull(ctx, args)),
        "webfetch" => web_fetch(args, cancel).await,
        "websearch" => web_search(args, cancel).await,
        _ => ToolResult::fail(format!("Unknown tool: {name}")),
    };
    ToolResult {
        ok: result.ok,
        output: util::truncate(&result.output, cap()),
    }
}

async fn remote_tool(
    engine: &crate::Engine,
    ctx: &RunContext,
    name: &str,
    args: &Value,
    cancel: &mut watch::Receiver<bool>,
) -> ToolResult {
    let params = json!({
        "runId": ctx.run_id,
        "chatId": ctx.chat_id,
        "projectId": ctx.project_id,
        "projectPath": ctx.project_path,
        "name": name,
        "args": args,
        "toolCallId": "",
        "provider": {
            "baseUrl": ctx.model.provider_base_url,
            "apiKey": ctx.model.provider_api_key
        },
        "model": {
            "id": ctx.model.id,
            "name": ctx.model.name,
            "modelId": ctx.model.model_id,
            "contextWindow": ctx.model.context_window,
            "vision": ctx.model.vision,
            "audio": ctx.model.audio
        }
    });
    let call = engine.rpc("tool.execute", params);
    tokio::pin!(call);
    let value = tokio::select! {
        result = &mut call => result,
        _ = cancel.changed() => return ToolResult::fail("Tool call was cancelled"),
    };
    match value {
        Ok(value) => {
            let ok = value.get("ok").and_then(Value::as_bool).unwrap_or(false);
            let output = value
                .get("output")
                .and_then(Value::as_str)
                .unwrap_or("")
                .to_string();
            ToolResult { ok, output }
        }
        Err(error) => ToolResult::fail(error),
    }
}

fn resolve(ctx: &RunContext, rel: &str) -> Option<PathBuf> {
    util::resolve_in_project(&ctx.project_path, rel)
}

fn numbered_file(text: &str, offset: usize, limit: usize) -> String {
    let lines: Vec<&str> = text.split('\n').collect();
    let total = lines.len();
    let start = offset.saturating_sub(1).min(total.saturating_sub(1));
    let end = (start + limit).min(total);
    let mut out = Vec::new();
    for index in start..end {
        out.push(format!("{}: {}", index + 1, lines[index]));
    }
    let mut result = out.join("\n");
    if end < total {
        result.push_str(&format!("\n[... {total} lines total]"));
    }
    result
}

fn read_file(ctx: &RunContext, args: &Value) -> ToolResult {
    let rel = util::s(args, "path");
    if rel.is_empty() {
        return ToolResult::fail("path is required");
    }
    let Some(abs) = resolve(ctx, &rel) else {
        return ToolResult::fail(format!("Refusing path outside project: {rel}"));
    };
    let Ok(meta) = std::fs::metadata(&abs) else {
        return ToolResult::fail(format!("Cannot read {rel}"));
    };
    if meta.is_dir() {
        return ToolResult::fail(format!("{rel} is a directory; use list_dir"));
    }
    let Ok(data) = std::fs::read(&abs) else {
        return ToolResult::fail(format!("Cannot read {rel}"));
    };
    if util::is_binary(&data) {
        return ToolResult::fail(format!("{rel} looks binary"));
    }
    let text = String::from_utf8_lossy(&data);
    let lines = text.split('\n').count() as i64;
    let offset = util::int(args, "offset", 1, 1, lines.max(1)) as usize;
    let limit = util::int(args, "limit", 400, 1, 2000) as usize;
    ToolResult::ok(numbered_file(&text, offset, limit))
}

fn read_multiple(ctx: &RunContext, args: &Value) -> ToolResult {
    let raw: Vec<String> = args
        .get("paths")
        .and_then(Value::as_array)
        .map(|list| {
            list.iter()
                .filter_map(Value::as_str)
                .filter(|value| !value.trim().is_empty())
                .map(str::to_string)
                .collect()
        })
        .unwrap_or_default();
    if raw.is_empty() {
        return ToolResult::fail("paths must contain at least one file path");
    }
    if raw.len() > 30 {
        return ToolResult::fail("too many paths (max 30)");
    }
    let offset = util::int(args, "offset", 1, 1, 1_000_000) as usize;
    let limit = util::int(args, "limit", 200, 1, 1000) as usize;
    let mut sections = Vec::new();
    let mut failures = 0;
    for rel in raw {
        let Some(abs) = resolve(ctx, &rel) else {
            failures += 1;
            sections.push(format!("=== {rel} ===\n[error: path outside project]"));
            continue;
        };
        match std::fs::read(&abs) {
            Ok(data) if util::is_binary(&data) => {
                failures += 1;
                sections.push(format!("=== {rel} ===\n[error: looks binary]"));
            }
            Ok(data) => {
                let text = String::from_utf8_lossy(&data).to_string();
                sections.push(format!(
                    "=== {rel} ===\n{}",
                    numbered_file(&text, offset, limit)
                ));
            }
            Err(error) => {
                failures += 1;
                sections.push(format!("=== {rel} ===\n[error: {error}]"));
            }
        }
    }
    ToolResult {
        ok: failures == 0,
        output: sections.join("\n\n"),
    }
}

fn write_file(ctx: &RunContext, args: &Value) -> ToolResult {
    let rel = util::s(args, "path");
    let content = args.get("content").and_then(Value::as_str).unwrap_or("");
    if rel.is_empty() {
        return ToolResult::fail("path is required");
    }
    if content.len() > 2 * 1024 * 1024 {
        return ToolResult::fail("content is larger than 2 MB");
    }
    let Some(abs) = resolve(ctx, &rel) else {
        return ToolResult::fail(format!("Refusing path outside project: {rel}"));
    };
    if let Some(parent) = abs.parent() {
        let _ = std::fs::create_dir_all(parent);
    }
    match std::fs::write(&abs, content) {
        Ok(_) => ToolResult::ok(format!("Wrote {} bytes to {rel}", content.len())),
        Err(error) => ToolResult::fail(format!("write_file failed: {error}")),
    }
}

fn edit_file(ctx: &RunContext, args: &Value) -> ToolResult {
    let rel = util::s(args, "path");
    let old_string = args.get("old_string").and_then(Value::as_str).unwrap_or("");
    let new_string = args.get("new_string").and_then(Value::as_str).unwrap_or("");
    if rel.is_empty() || old_string.is_empty() {
        return ToolResult::fail("path and old_string are required");
    }
    let Some(abs) = resolve(ctx, &rel) else {
        return ToolResult::fail(format!("Refusing path outside project: {rel}"));
    };
    let Ok(data) = std::fs::read(&abs) else {
        return ToolResult::fail(format!("Cannot read {rel}"));
    };
    let text = String::from_utf8_lossy(&data).to_string();
    let count = text.matches(old_string).count();
    if count == 0 {
        return ToolResult::fail(format!("old_string not found in {rel}"));
    }
    if count > 1 && !util::bool_v(args, "replace_all", false) {
        return ToolResult::fail(format!(
            "old_string occurs {count} times in {rel}; provide more context or set replace_all"
        ));
    }
    let next = if util::bool_v(args, "replace_all", false) {
        text.replace(old_string, new_string)
    } else {
        text.replacen(old_string, new_string, 1)
    };
    if std::fs::write(&abs, next).is_err() {
        return ToolResult::fail(format!("Cannot write {rel}"));
    }
    let first_line = text[..text.find(old_string).unwrap_or(0)]
        .matches('\n')
        .count()
        + 1;
    let where_text = if count == 1 {
        format!(" at line {first_line}")
    } else {
        format!(", first at line {first_line}")
    };
    ToolResult::ok(format!(
        "Updated {rel} ({count} occurrence{} replaced{where_text})",
        if count == 1 { "" } else { "s" }
    ))
}

struct Hunk {
    old_start: usize,
    lines: Vec<String>,
}

fn parse_patch_hunks(patch: &str) -> Vec<Hunk> {
    let normalized = patch.replace("\r\n", "\n");
    let lines: Vec<&str> = normalized.split('\n').collect();
    let header = Regex::new(r"^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@").unwrap();
    let mut hunks = Vec::new();
    let mut index = 0;
    while index < lines.len() {
        let Some(captures) = header.captures(lines[index]) else {
            index += 1;
            continue;
        };
        let old_start = captures[1].parse::<usize>().unwrap_or(0);
        let mut body = Vec::new();
        index += 1;
        while index < lines.len() {
            let line = lines[index];
            if line.starts_with("@@ ") || line.starts_with("diff --git ") {
                break;
            }
            if line.is_empty() || line == "\\ No newline at end of file" {
                index += 1;
                continue;
            }
            if !line.starts_with(' ') && !line.starts_with('+') && !line.starts_with('-') {
                break;
            }
            body.push(line.to_string());
            index += 1;
        }
        hunks.push(Hunk {
            old_start,
            lines: body,
        });
    }
    hunks
}

fn apply_patch(ctx: &RunContext, args: &Value) -> ToolResult {
    let rel = util::s(args, "path");
    let patch = args.get("patch").and_then(Value::as_str).unwrap_or("");
    if rel.is_empty() {
        return ToolResult::fail("path is required");
    }
    if patch.trim().is_empty() {
        return ToolResult::fail("patch is required");
    }
    let Some(abs) = resolve(ctx, &rel) else {
        return ToolResult::fail(format!("Refusing path outside project: {rel}"));
    };
    let hunks = parse_patch_hunks(patch);
    if hunks.is_empty() {
        return ToolResult::fail(
            "no valid hunks found; patch must contain @@ -old,count +new,count @@ headers",
        );
    }
    let original = std::fs::read_to_string(&abs).unwrap_or_default();
    let mut result_lines: Vec<String> = original.split('\n').map(str::to_string).collect();
    let mut line_offset: i64 = 0;
    let mut insertions = 0;
    let mut deletions = 0;
    for hunk in &hunks {
        let mut expected = Vec::new();
        let mut replacement = Vec::new();
        for raw in &hunk.lines {
            let marker = raw.as_bytes()[0] as char;
            let text = raw[1..].to_string();
            if marker == ' ' {
                expected.push(text.clone());
                replacement.push(text);
            } else if marker == '-' {
                expected.push(text);
                deletions += 1;
            } else {
                replacement.push(text);
                insertions += 1;
            }
        }
        let base = if hunk.old_start == 0 {
            0
        } else {
            hunk.old_start - 1
        } as i64;
        let start = (base + line_offset).max(0) as usize;
        let actual: Vec<String> = result_lines
            .iter()
            .skip(start)
            .take(expected.len())
            .cloned()
            .collect();
        if actual != expected {
            let mismatch = expected
                .iter()
                .zip(actual.iter())
                .position(|(a, b)| a != b)
                .unwrap_or(actual.len().min(expected.len()));
            let wanted = expected
                .get(mismatch)
                .cloned()
                .unwrap_or_else(|| "(missing line)".into());
            let got = actual
                .get(mismatch)
                .cloned()
                .unwrap_or_else(|| "(missing line)".into());
            return ToolResult::fail(format!(
                "Patch context mismatch in {rel} at line {}: expected {:?} but found {:?}",
                start + mismatch + 1,
                wanted,
                got
            ));
        }
        result_lines.splice(start..start + expected.len(), replacement.clone());
        line_offset += replacement.len() as i64 - expected.len() as i64;
    }
    let next = result_lines.join("\n");
    if next.len() > 2 * 1024 * 1024 {
        return ToolResult::fail("patched content would exceed 2 MB");
    }
    if let Some(parent) = abs.parent() {
        let _ = std::fs::create_dir_all(parent);
    }
    if std::fs::write(&abs, next).is_err() {
        return ToolResult::fail(format!("Cannot write {rel}"));
    }
    ToolResult::ok(format!(
        "Patched {rel}: {} hunk(s), {insertions} insertion(s), {deletions} deletion(s), {} lines",
        hunks.len(),
        result_lines.len()
    ))
}

fn list_dir(ctx: &RunContext, args: &Value) -> ToolResult {
    let rel = {
        let value = util::s(args, "path");
        if value.is_empty() {
            ".".to_string()
        } else {
            value
        }
    };
    let Some(abs) = resolve(ctx, &rel) else {
        return ToolResult::fail(format!("Refusing path outside project: {rel}"));
    };
    let Ok(entries) = std::fs::read_dir(&abs) else {
        return ToolResult::fail(format!("Cannot list {rel}"));
    };
    let mut items: Vec<(bool, String, String)> = Vec::new();
    for entry in entries.flatten() {
        let name = entry.file_name().to_string_lossy().to_string();
        let Ok(ft) = entry.file_type() else { continue };
        if ft.is_symlink() {
            items.push((false, name.clone(), format!("{name} -> symlink")));
        } else if ft.is_dir() {
            items.push((true, name.clone(), format!("{name}/")));
        } else {
            let size = entry.metadata().map(|m| m.len()).unwrap_or(0);
            items.push((false, name.clone(), format!("{name} ({size} B)")));
        }
    }
    items.sort_by(|a, b| {
        b.0.cmp(&a.0)
            .then(a.1.to_lowercase().cmp(&b.1.to_lowercase()))
    });
    let lines: Vec<String> = items.into_iter().take(1000).map(|item| item.2).collect();
    ToolResult::ok(if lines.is_empty() {
        "(empty directory)".to_string()
    } else {
        lines.join("\n")
    })
}

fn glob_tool(ctx: &RunContext, args: &Value) -> ToolResult {
    let pattern = util::s(args, "pattern");
    if pattern.is_empty() {
        return ToolResult::fail("pattern is required");
    }
    let base = {
        let value = util::s(args, "path");
        if value.is_empty() {
            ".".to_string()
        } else {
            value
        }
    };
    let limit = util::int(args, "limit", 200, 1, 2000) as usize;
    let files = util::walk_files(&ctx.project_path, &base, 20_000);
    let matches: Vec<String> = files
        .into_iter()
        .filter(|file| util::glob_match(file, &pattern))
        .take(limit)
        .collect();
    ToolResult::ok(if matches.is_empty() {
        format!("No files match {pattern}")
    } else {
        matches.join("\n")
    })
}

fn find_files(ctx: &RunContext, args: &Value) -> ToolResult {
    let query = util::s(args, "query").trim().to_string();
    if query.is_empty() {
        return ToolResult::fail("query is required");
    }
    if query.chars().count() > 300 {
        return ToolResult::fail("query is too long (max 300 chars)");
    }
    let base = {
        let value = util::s(args, "path");
        if value.is_empty() {
            ".".to_string()
        } else {
            value
        }
    };
    let kind = util::s(args, "type").to_lowercase();
    let kind = if kind.is_empty() {
        "file".to_string()
    } else {
        kind
    };
    if !["file", "dir", "any"].contains(&kind.as_str()) {
        return ToolResult::fail("type must be \"file\", \"dir\" or \"any\"");
    }
    let mode = util::s(args, "match").to_lowercase();
    let mode = if mode.is_empty() {
        "contains".to_string()
    } else {
        mode
    };
    if !["contains", "glob", "regex"].contains(&mode.as_str()) {
        return ToolResult::fail("match must be \"contains\", \"glob\" or \"regex\"");
    }
    let ignore_case = util::bool_v(args, "ignore_case", true);
    let limit = util::int(args, "limit", 100, 1, 1000) as usize;
    let offset = util::int(args, "offset", 0, 0, 100_000) as usize;
    let regex = if mode == "regex" {
        let text = if ignore_case {
            format!("(?i){query}")
        } else {
            query.clone()
        };
        match Regex::new(&text) {
            Ok(regex) => Some(regex),
            Err(error) => return ToolResult::fail(format!("Invalid regex: {error}")),
        }
    } else {
        None
    };
    let needle = query.replace('\\', "/");
    let lowered = needle.to_lowercase();
    let entries = util::walk_entries(&ctx.project_path, &base, 50_000);
    let mut scored: Vec<(i32, String, bool)> = Vec::new();
    for (path, dir) in entries {
        if kind == "file" && dir {
            continue;
        }
        if kind == "dir" && !dir {
            continue;
        }
        let name = path.rsplit('/').next().unwrap_or(&path).to_string();
        let mut score = -1;
        if mode == "glob" {
            let glob_path = if ignore_case {
                path.to_lowercase()
            } else {
                path.clone()
            };
            let glob_name = if ignore_case {
                name.to_lowercase()
            } else {
                name.clone()
            };
            let glob_query = if ignore_case {
                needle.to_lowercase()
            } else {
                needle.clone()
            };
            if util::glob_match(&glob_path, &glob_query)
                || util::glob_match(&glob_name, &glob_query)
            {
                score = 0;
            }
        } else if mode == "regex" {
            if let Some(regex) = &regex {
                if regex.is_match(&name) || regex.is_match(&path) {
                    score = 0;
                }
            }
        } else {
            let haystack = if ignore_case {
                name.to_lowercase()
            } else {
                name.clone()
            };
            let target = if ignore_case {
                lowered.clone()
            } else {
                needle.clone()
            };
            if haystack == target {
                score = 0;
            } else if haystack.starts_with(&target) {
                score = 1;
            } else if haystack.contains(&target) {
                score = 2;
            } else {
                let full = if ignore_case {
                    path.to_lowercase()
                } else {
                    path.clone()
                };
                if full.contains(&target) {
                    score = 3;
                }
            }
        }
        if score >= 0 {
            scored.push((score, path, dir));
        }
    }
    scored.sort_by(|a, b| a.0.cmp(&b.0).then(a.1.cmp(&b.1)));
    let total = scored.len();
    let page: Vec<_> = scored.into_iter().skip(offset).take(limit).collect();
    if page.is_empty() {
        let output = if total > 0 {
            format!("No more results at offset {offset} ({total} total matches for \"{query}\")")
        } else {
            format!("No files or directories matching \"{query}\" in {base}")
        };
        return ToolResult::ok(output);
    }
    let body = page
        .iter()
        .map(|(_, path, dir)| format!("{path}{}", if *dir { "/" } else { "" }))
        .collect::<Vec<_>>()
        .join("\n");
    let shown = page.len();
    let suffix = if total > offset + shown {
        format!(
            "\n[... {} more; use offset={}]",
            total - offset - shown,
            offset + shown
        )
    } else {
        String::new()
    };
    ToolResult::ok(format!(
        "Found {shown} of {total} match(es) for \"{query}\" in {base}\n{body}{suffix}"
    ))
}

fn tree_tool(ctx: &RunContext, args: &Value) -> ToolResult {
    let rel = {
        let value = util::s(args, "path");
        if value.is_empty() {
            ".".to_string()
        } else {
            value
        }
    };
    let Some(abs) = resolve(ctx, &rel) else {
        return ToolResult::fail(format!("Refusing path outside project: {rel}"));
    };
    if !abs.is_dir() {
        return ToolResult::fail(format!("{rel} is not a directory"));
    }
    let max_depth = util::int(args, "depth", 3, 1, 10) as usize;
    let max_entries = util::int(args, "limit", 500, 1, 5000) as usize;
    let mut lines = vec![if rel == "." {
        ".".to_string()
    } else {
        format!("{}/", rel.trim_end_matches('/'))
    }];
    let mut truncated = false;
    fn walk(
        dir: &Path,
        prefix: &str,
        depth_left: usize,
        lines: &mut Vec<String>,
        max_entries: usize,
        truncated: &mut bool,
    ) {
        if *truncated {
            return;
        }
        let Ok(entries) = std::fs::read_dir(dir) else {
            return;
        };
        let mut items: Vec<(bool, String, PathBuf)> = entries
            .flatten()
            .filter_map(|entry| {
                let ft = entry.file_type().ok()?;
                if ft.is_symlink() {
                    return None;
                }
                let name = entry.file_name().to_string_lossy().to_string();
                if ft.is_dir() && util::SKIP_DIRS.contains(&name.as_str()) {
                    return None;
                }
                Some((ft.is_dir(), name, entry.path()))
            })
            .collect();
        items.sort_by(|a, b| {
            b.0.cmp(&a.0)
                .then(a.1.to_lowercase().cmp(&b.1.to_lowercase()))
        });
        for (index, (is_dir, name, path)) in items.iter().enumerate() {
            if lines.len() >= max_entries {
                *truncated = true;
                return;
            }
            let last = index == items.len() - 1;
            lines.push(format!(
                "{prefix}{}{name}{}",
                if last { "└── " } else { "├── " },
                if *is_dir { "/" } else { "" }
            ));
            if *is_dir && depth_left > 1 {
                walk(
                    path,
                    &format!("{prefix}{}", if last { "    " } else { "│   " }),
                    depth_left - 1,
                    lines,
                    max_entries,
                    truncated,
                );
            }
        }
    }
    walk(&abs, "", max_depth, &mut lines, max_entries, &mut truncated);
    let mut output = lines.join("\n");
    if truncated {
        output.push_str(&format!("\n[... truncated at {max_entries} entries]"));
    }
    ToolResult::ok(output)
}

fn grep_tool(ctx: &RunContext, args: &Value) -> ToolResult {
    let pattern = util::s(args, "pattern");
    if pattern.is_empty() {
        return ToolResult::fail("pattern is required");
    }
    let text = if util::bool_v(args, "ignore_case", false) {
        format!("(?i){pattern}")
    } else {
        pattern.clone()
    };
    let Ok(regex) = Regex::new(&text) else {
        return ToolResult::fail("Invalid regex");
    };
    let base = {
        let value = util::s(args, "path");
        if value.is_empty() {
            ".".to_string()
        } else {
            value
        }
    };
    let include = util::s(args, "include");
    let max_results = util::int(args, "max_results", 100, 1, 1000) as usize;
    let mut results = Vec::new();
    for rel in util::walk_files(&ctx.project_path, &base, 20_000) {
        if !include.is_empty() && !util::glob_match(&rel, &include) {
            continue;
        }
        let abs = Path::new(&ctx.project_path).join(&rel);
        let Ok(meta) = std::fs::metadata(&abs) else {
            continue;
        };
        if meta.len() > 512 * 1024 {
            continue;
        }
        let Ok(data) = std::fs::read(&abs) else {
            continue;
        };
        if util::is_binary(&data) {
            continue;
        }
        let content = String::from_utf8_lossy(&data);
        for (index, line) in content.split('\n').enumerate() {
            if regex.is_match(line) {
                results.push(format!(
                    "{rel}:{}: {}",
                    index + 1,
                    line.chars().take(300).collect::<String>()
                ));
                if results.len() >= max_results {
                    break;
                }
            }
        }
        if results.len() >= max_results {
            break;
        }
    }
    ToolResult::ok(if results.is_empty() {
        format!("No matches for {pattern}")
    } else {
        results.join("\n")
    })
}

fn file_info(ctx: &RunContext, args: &Value) -> ToolResult {
    let rel = util::s(args, "path");
    if rel.is_empty() {
        return ToolResult::fail("path is required");
    }
    let Some(abs) = resolve(ctx, &rel) else {
        return ToolResult::fail(format!("Refusing path outside project: {rel}"));
    };
    let Ok(meta) = std::fs::metadata(&abs) else {
        return ToolResult::fail(format!("Cannot stat {rel}"));
    };
    let modified = meta
        .modified()
        .ok()
        .and_then(|time| time.duration_since(std::time::UNIX_EPOCH).ok())
        .map(|d| d.as_secs())
        .unwrap_or(0);
    let mut lines = vec![
        format!("path: {rel}"),
        format!("type: {}", if meta.is_dir() { "directory" } else { "file" }),
        format!("size: {} bytes", meta.len()),
        format!("modified: {modified}"),
    ];
    if meta.is_file() && meta.len() <= 2 * 1024 * 1024 {
        if let Ok(data) = std::fs::read(&abs) {
            if !util::is_binary(&data) {
                lines.push(format!(
                    "lines: {}",
                    String::from_utf8_lossy(&data).split('\n').count()
                ));
            }
        }
    }
    ToolResult::ok(lines.join("\n"))
}

fn delete_file(ctx: &RunContext, args: &Value) -> ToolResult {
    let rel = util::s(args, "path");
    if rel.is_empty() {
        return ToolResult::fail("path is required");
    }
    let Some(abs) = resolve(ctx, &rel) else {
        return ToolResult::fail(format!("Refusing path outside project: {rel}"));
    };
    if abs
        == Path::new(&ctx.project_path)
            .canonicalize()
            .unwrap_or_default()
    {
        return ToolResult::fail("Refusing to delete the project root");
    }
    let recursive = util::bool_v(args, "recursive", false);
    let Ok(meta) = std::fs::symlink_metadata(&abs) else {
        return ToolResult::fail(format!("Cannot stat {rel}"));
    };
    let result = if meta.is_dir() {
        if recursive {
            std::fs::remove_dir_all(&abs)
        } else {
            std::fs::remove_dir(&abs)
        }
    } else {
        std::fs::remove_file(&abs)
    };
    match result {
        Ok(_) => ToolResult::ok(format!("Deleted {rel}")),
        Err(error) => ToolResult::fail(format!("delete_file failed: {error}")),
    }
}

fn move_file(ctx: &RunContext, args: &Value) -> ToolResult {
    let from = util::s(args, "from");
    let to = util::s(args, "to");
    if from.is_empty() || to.is_empty() {
        return ToolResult::fail("from and to are required");
    }
    let (Some(abs_from), Some(abs_to)) = (resolve(ctx, &from), resolve(ctx, &to)) else {
        return ToolResult::fail("Refusing path outside project");
    };
    if let Some(parent) = abs_to.parent() {
        let _ = std::fs::create_dir_all(parent);
    }
    match std::fs::rename(&abs_from, &abs_to) {
        Ok(_) => ToolResult::ok(format!("Moved {from} -> {to}")),
        Err(error) => ToolResult::fail(format!("move_file failed: {error}")),
    }
}

fn create_dir(ctx: &RunContext, args: &Value) -> ToolResult {
    let rel = util::s(args, "path");
    if rel.is_empty() {
        return ToolResult::fail("path is required");
    }
    let Some(abs) = resolve(ctx, &rel) else {
        return ToolResult::fail(format!("Refusing path outside project: {rel}"));
    };
    if abs.exists() {
        if abs.is_dir() {
            return ToolResult::ok(format!("Directory already exists: {rel}"));
        }
        return ToolResult::fail(format!("{rel} exists and is not a directory"));
    }
    match std::fs::create_dir_all(&abs) {
        Ok(_) => ToolResult::ok(format!("Created directory {rel}")),
        Err(error) => ToolResult::fail(format!("create_dir failed: {error}")),
    }
}

fn copy_path(from: &Path, to: &Path) -> std::io::Result<()> {
    if from.is_dir() {
        std::fs::create_dir_all(to)?;
        for entry in std::fs::read_dir(from)? {
            let entry = entry?;
            if entry.file_type()?.is_symlink() {
                continue;
            }
            copy_path(&entry.path(), &to.join(entry.file_name()))?;
        }
        Ok(())
    } else {
        std::fs::copy(from, to).map(|_| ())
    }
}

fn copy_file(ctx: &RunContext, args: &Value) -> ToolResult {
    let from = util::s(args, "from");
    let to = util::s(args, "to");
    if from.is_empty() || to.is_empty() {
        return ToolResult::fail("from and to are required");
    }
    let (Some(abs_from), Some(abs_to)) = (resolve(ctx, &from), resolve(ctx, &to)) else {
        return ToolResult::fail("Refusing path outside project");
    };
    if abs_from == abs_to {
        return ToolResult::fail("from and to are the same path");
    }
    if abs_from.is_dir() && abs_to.starts_with(&abs_from) {
        return ToolResult::fail("Cannot copy a directory into itself");
    }
    if abs_to.exists() {
        if !util::bool_v(args, "overwrite", false) {
            return ToolResult::fail(format!(
                "Destination already exists: {to} (use overwrite:true)"
            ));
        }
        let _ = if abs_to.is_dir() {
            std::fs::remove_dir_all(&abs_to)
        } else {
            std::fs::remove_file(&abs_to)
        };
    }
    if let Some(parent) = abs_to.parent() {
        let _ = std::fs::create_dir_all(parent);
    }
    let is_dir = abs_from.is_dir();
    match copy_path(&abs_from, &abs_to) {
        Ok(_) if is_dir => ToolResult::ok(format!("Copied directory {from} -> {to}")),
        Ok(_) => ToolResult::ok(format!("Copied {from} -> {to}")),
        Err(error) => ToolResult::fail(format!("copy_file failed: {error}")),
    }
}

fn append_file(ctx: &RunContext, args: &Value) -> ToolResult {
    let rel = util::s(args, "path");
    let content = args.get("content").and_then(Value::as_str).unwrap_or("");
    if rel.is_empty() {
        return ToolResult::fail("path is required");
    }
    if content.is_empty() {
        return ToolResult::fail("content is required");
    }
    let Some(abs) = resolve(ctx, &rel) else {
        return ToolResult::fail(format!("Refusing path outside project: {rel}"));
    };
    let existing = std::fs::metadata(&abs)
        .map(|m| m.len() as usize)
        .unwrap_or(0);
    if existing + content.len() > 2 * 1024 * 1024 {
        return ToolResult::fail("resulting file would exceed 2 MB");
    }
    if let Some(parent) = abs.parent() {
        let _ = std::fs::create_dir_all(parent);
    }
    use std::io::Write;
    let opened = std::fs::OpenOptions::new()
        .create(true)
        .append(true)
        .open(&abs);
    match opened.and_then(|mut file| file.write_all(content.as_bytes())) {
        Ok(_) => ToolResult::ok(format!(
            "Appended {} bytes to {rel} (now {} bytes)",
            content.len(),
            existing + content.len()
        )),
        Err(error) => ToolResult::fail(format!("append_file failed: {error}")),
    }
}

async fn run_shell(
    ctx: &RunContext,
    args: &Value,
    cancel: &mut watch::Receiver<bool>,
) -> ToolResult {
    let command = args.get("command").and_then(Value::as_str).unwrap_or("");
    if command.trim().is_empty() {
        return ToolResult::fail("command is required");
    }
    if let Some(reason) = util::blocked_command(command, &ctx.project_path) {
        return ToolResult::fail(format!("Command blocked ({reason})"));
    }
    let timeout = util::int(args, "timeout_ms", shell_timeout() as i64, 1000, 1_800_000) as u64;
    let shell = std::env::var("SHELL").unwrap_or_else(|_| "/bin/bash".to_string());
    let mut cmd = tokio::process::Command::new(shell);
    cmd.arg("-lc")
        .arg(command)
        .current_dir(&ctx.project_path)
        .env("KS_PROJECT_DIR", &ctx.project_path)
        .env("FORCE_COLOR", "3")
        .env("COLORTERM", "truecolor")
        .env("TERM", "xterm-256color")
        .env("CLICOLOR_FORCE", "1")
        .stdin(std::process::Stdio::null())
        .stdout(std::process::Stdio::piped())
        .stderr(std::process::Stdio::piped());
    #[cfg(unix)]
    {
        use std::os::unix::process::CommandExt;
        cmd.as_std_mut().process_group(0);
    }
    let mut child = match cmd.spawn() {
        Ok(child) => child,
        Err(error) => return ToolResult::fail(format!("run_shell failed: {error}")),
    };
    let pid = child.id().unwrap_or(0) as i32;
    let stdout = child.stdout.take();
    let stderr = child.stderr.take();
    let limit = cap() * 2;
    let stdout_buf = std::sync::Arc::new(tokio::sync::Mutex::new(Vec::<u8>::new()));
    let stderr_buf = std::sync::Arc::new(tokio::sync::Mutex::new(Vec::<u8>::new()));
    let mut stdout_task = tokio::spawn(read_capped(stdout, limit, stdout_buf.clone()));
    let mut stderr_task = tokio::spawn(read_capped(stderr, limit, stderr_buf.clone()));
    let mut timed_out = false;
    let mut aborted = false;

    let status = tokio::select! {
        result = tokio::time::timeout(std::time::Duration::from_millis(timeout), child.wait()) => {
            match result {
                Ok(Ok(status)) => Some(status),
                Ok(Err(_)) => None,
                Err(_) => {
                    timed_out = true;
                    kill_tree(pid);
                    let _ = child.wait().await;
                    None
                }
            }
        }
        _ = cancel.changed() => {
            aborted = true;
            kill_tree(pid);
            let _ = child.wait().await;
            None
        }
    };
    // The shell has exited, but background jobs it launched (for example
    // `server &`) may still hold the stdout/stderr pipes open. Give the
    // readers a short grace period to drain buffered output, then abort them
    // instead of waiting forever for EOF.
    let _ = tokio::time::timeout(std::time::Duration::from_millis(200), async {
        let _ = (&mut stdout_task).await;
        let _ = (&mut stderr_task).await;
    })
    .await;
    stdout_task.abort();
    stderr_task.abort();
    let stdout = String::from_utf8_lossy(&stdout_buf.lock().await).to_string();
    let stderr = String::from_utf8_lossy(&stderr_buf.lock().await).to_string();
    let code = status.and_then(|status| status.code());
    let mut parts = Vec::new();
    if !stdout.trim().is_empty() {
        parts.push(format!("stdout:\n{}", stdout.trim_end()));
    }
    if !stderr.trim().is_empty() {
        parts.push(format!("stderr:\n{}", stderr.trim_end()));
    }
    parts.push(format!(
        "exit code: {}{}{}",
        code.map(|c| c.to_string())
            .unwrap_or_else(|| "null".to_string()),
        if timed_out { " (timed out)" } else { "" },
        if aborted { " (aborted)" } else { "" }
    ));
    ToolResult {
        ok: code == Some(0) && !timed_out && !aborted,
        output: util::truncate(&parts.join("\n\n"), cap()),
    }
}

async fn read_capped<R>(
    reader: Option<R>,
    limit: usize,
    out: std::sync::Arc<tokio::sync::Mutex<Vec<u8>>>,
) where
    R: tokio::io::AsyncRead + Unpin,
{
    use tokio::io::AsyncReadExt;
    let Some(mut reader) = reader else {
        return;
    };
    let mut buf = [0u8; 8192];
    loop {
        match reader.read(&mut buf).await {
            Ok(0) => break,
            Ok(n) => {
                let mut guard = out.lock().await;
                if guard.len() < limit {
                    let take = n.min(limit - guard.len());
                    guard.extend_from_slice(&buf[..take]);
                }
            }
            Err(_) => break,
        }
    }
}

fn kill_tree(pid: i32) {
    #[cfg(unix)]
    unsafe {
        libc::kill(-pid, libc::SIGKILL);
        libc::kill(pid, libc::SIGKILL);
    }
}

fn update_plan(ctx: &RunContext, args: &Value) -> ToolResult {
    let title = {
        let value = util::s(args, "title");
        if value.is_empty() {
            "Plan".to_string()
        } else {
            value
        }
    };
    let raw_steps = args.get("steps").and_then(Value::as_array);
    let mut steps = Vec::new();
    if let Some(items) = raw_steps {
        for item in items {
            if let Some(text) = item.as_str() {
                steps.push(format!("- [ ] {text}"));
            } else if let Some(object) = item.as_object() {
                if let Some(text) = object.get("text").and_then(Value::as_str) {
                    if !text.is_empty() {
                        let done = object.get("done").and_then(Value::as_bool).unwrap_or(false);
                        steps.push(format!("- [{}] {text}", if done { "x" } else { " " }));
                    }
                }
            }
        }
    }
    if steps.is_empty() {
        return ToolResult::fail("steps must contain at least one item");
    }
    let content = format!("# {title}\n\n{}\n", steps.join("\n"));
    let Some(abs) = resolve(ctx, "plan.md") else {
        return ToolResult::fail("Unable to write plan.md");
    };
    if std::fs::write(&abs, &content).is_err() {
        return ToolResult::fail("Unable to write plan.md");
    }
    ToolResult::ok(format!("Updated plan.md\n\n{content}"))
}

fn set_task_report(args: &Value) -> ToolResult {
    let recheck = util::bool_v(args, "recheck", false);
    let preview = util::bool_v(args, "preview", false);
    ToolResult::ok(format!(
        "Task report actions: recheck={}, preview={}.",
        if recheck { "on" } else { "off" },
        if preview { "on" } else { "off" }
    ))
}

fn git_command(ctx: &RunContext, args: &[&str]) -> Result<String, String> {
    let output = std::process::Command::new("git")
        .args(args)
        .current_dir(&ctx.project_path)
        .output()
        .map_err(|error| error.to_string())?;
    let mut text = String::from_utf8_lossy(&output.stdout).to_string();
    text.push_str(&String::from_utf8_lossy(&output.stderr));
    if text.len() > 32 * 1024 {
        text = format!(
            "{}\n[... truncated]",
            text.chars().take(32 * 1024).collect::<String>()
        );
    }
    if output.status.success() {
        Ok(text.trim().to_string())
    } else {
        Err(text.trim().chars().take(600).collect())
    }
}

fn git_tool(_ctx: &RunContext, label: &str, result: Result<String, String>) -> ToolResult {
    match result {
        Ok(output) => ToolResult::ok(output),
        Err(error) => ToolResult::fail(format!("{label} failed: {error}")),
    }
}

fn is_git_repo(ctx: &RunContext) -> bool {
    Path::new(&ctx.project_path).join(".git").exists()
}

fn require_repo(ctx: &RunContext) -> Result<(), String> {
    if is_git_repo(ctx) {
        Ok(())
    } else {
        Err("Not a git repo (run git_init first)".to_string())
    }
}

fn valid_branch(name: &str) -> bool {
    let name = name.trim();
    if name.is_empty()
        || name.len() > 100
        || name.starts_with('-')
        || name.starts_with('/')
        || name.starts_with('.')
    {
        return false;
    }
    if name.ends_with('/') || name.ends_with('.') || name.ends_with(".lock") || name.contains("..")
    {
        return false;
    }
    !name
        .chars()
        .any(|c| c.is_whitespace() || "~^:?*[\\\0".contains(c))
}

fn git_init(ctx: &RunContext, args: &Value) -> Result<String, String> {
    let branch = {
        let value = util::s(args, "branch");
        if value.is_empty() {
            "main".to_string()
        } else {
            value
        }
    };
    if !valid_branch(&branch) {
        return Err("invalid branch name".to_string());
    }
    if is_git_repo(ctx) {
        return Ok("already a git repository".to_string());
    }
    git_command(ctx, &["init"])?;
    git_command(
        ctx,
        &["symbolic-ref", "HEAD", &format!("refs/heads/{branch}")],
    )?;
    Ok(format!("initialized git repository on branch {branch}"))
}

fn git_status(ctx: &RunContext) -> Result<String, String> {
    require_repo(ctx)?;
    let branch = git_command(ctx, &["rev-parse", "--abbrev-ref", "HEAD"]).unwrap_or_default();
    let porcelain = git_command(ctx, &["status", "--porcelain=v1", "--branch"]).unwrap_or_default();
    let shortstat = git_command(ctx, &["diff", "--shortstat"]).unwrap_or_default();
    let head = {
        let text = branch.trim();
        if text.is_empty() {
            "(no commits)".to_string()
        } else {
            text.to_string()
        }
    };
    let lines: Vec<&str> = porcelain.lines().collect();
    let shown: Vec<&str> = lines.iter().take(100).copied().collect();
    let more = if lines.len() > 100 {
        format!("\n[... +{} more]", lines.len() - 100)
    } else {
        String::new()
    };
    let files = if shown.is_empty() {
        "(clean)".to_string()
    } else {
        format!("{}{}", shown.join("\n"), more)
    };
    Ok(format!(
        "branch: {head}\n{files}{}",
        if shortstat.trim().is_empty() {
            String::new()
        } else {
            format!("\n{}", shortstat.trim())
        }
    ))
}

fn git_diff(ctx: &RunContext, args: &Value) -> Result<String, String> {
    require_repo(ctx)?;
    let mut base: Vec<String> = vec!["diff".into(), "--no-color".into(), "--no-ext-diff".into()];
    if util::bool_v(args, "staged", false) {
        base.push("--staged".into());
    }
    let reference = util::s(args, "ref");
    if !reference.is_empty() {
        if !valid_branch(&reference) && reference.len() > 100 {
            return Err("invalid ref".to_string());
        }
        base.push(reference);
    }
    let file = util::s(args, "file");
    if !file.is_empty() {
        if resolve(ctx, &file).is_none() {
            return Err("file escapes project root".to_string());
        }
        base.push("--".into());
        base.push(file);
    }
    let mut stat_args = base.clone();
    stat_args.push("--stat".into());
    let stat_refs: Vec<&str> = stat_args.iter().map(String::as_str).collect();
    let stat = git_command(ctx, &stat_refs)?;
    let stat = if stat.is_empty() {
        "(no diff)".to_string()
    } else {
        stat
    };
    if util::bool_v(args, "stat_only", false) {
        return Ok(stat);
    }
    let refs: Vec<&str> = base.iter().map(String::as_str).collect();
    let full = git_command(ctx, &refs)?;
    if full.is_empty() {
        return Ok(stat);
    }
    Ok(format!("{stat}\n\n{full}"))
}

fn git_log(ctx: &RunContext, args: &Value) -> Result<String, String> {
    require_repo(ctx)?;
    let count = util::int(args, "limit", 20, 1, 100);
    let result = git_command(
        ctx,
        &[
            "log",
            &format!("--max-count={count}"),
            "--pretty=format:%h %ad %an %s",
            "--date=short",
            "--no-decorate",
        ],
    )?;
    Ok(if result.is_empty() {
        "(no commits)".to_string()
    } else {
        result
    })
}

fn git_branch(ctx: &RunContext, args: &Value) -> Result<String, String> {
    require_repo(ctx)?;
    let action = {
        let value = util::s(args, "action").to_lowercase();
        if value.is_empty() {
            "list".to_string()
        } else {
            value
        }
    };
    if action == "list" {
        let result = git_command(ctx, &["branch", "--list", "-vv"])?;
        return Ok(if result.is_empty() {
            "(no branches)".to_string()
        } else {
            result
        });
    }
    let name = util::s(args, "name");
    if name.is_empty() {
        return Err("name is required for create/checkout".to_string());
    }
    if !valid_branch(&name) {
        return Err("invalid branch name".to_string());
    }
    if action == "checkout" {
        git_command(ctx, &["checkout", &name])?;
        return Ok(format!("checked out {name}"));
    }
    if action == "create" {
        let exists = git_command(
            ctx,
            &["rev-parse", "--verify", &format!("refs/heads/{name}")],
        );
        if exists.is_ok() {
            git_command(ctx, &["checkout", &name])?;
            return Ok(format!("checked out existing branch {name}"));
        }
        git_command(ctx, &["checkout", "-b", &name])?;
        return Ok(format!("created and checked out {name}"));
    }
    Err("action must be list, create or checkout".to_string())
}

fn git_commit(ctx: &RunContext, args: &Value) -> Result<String, String> {
    require_repo(ctx)?;
    let message = util::s(args, "message");
    if message.trim().is_empty() || message.len() > 2000 {
        return Err("message is required (1-2000 chars, no NUL)".to_string());
    }
    let files: Vec<String> = args
        .get("files")
        .and_then(Value::as_array)
        .map(|list| {
            list.iter()
                .filter_map(Value::as_str)
                .map(str::to_string)
                .collect()
        })
        .unwrap_or_default();
    if !files.is_empty() {
        let mut add_args: Vec<&str> = vec!["add", "--"];
        let mut checked = Vec::new();
        for file in &files {
            if resolve(ctx, file).is_none() {
                return Err(format!("file escapes project root: {file}"));
            }
            checked.push(file.clone());
        }
        for file in &checked {
            add_args.push(file);
        }
        git_command(ctx, &add_args)?;
    } else {
        git_command(ctx, &["add", "-A"])?;
    }
    if git_command(ctx, &["diff", "--cached", "--quiet"]).is_ok() {
        return Ok("nothing to commit (working tree clean)".to_string());
    }
    git_command(
        ctx,
        &[
            "-c",
            "user.name=KS Agent",
            "-c",
            "user.email=ks-agent@localhost",
            "commit",
            "-m",
            message.trim(),
        ],
    )?;
    let show = git_command(ctx, &["log", "-1", "--pretty=format:%h %s"])?;
    Ok(format!(
        "committed: {}",
        show.chars().take(400).collect::<String>()
    ))
}

fn git_push(ctx: &RunContext, args: &Value) -> Result<String, String> {
    require_repo(ctx)?;
    let remote = {
        let value = util::s(args, "remote");
        if value.is_empty() {
            "origin".to_string()
        } else {
            value
        }
    };
    if remote.starts_with('-') || remote.is_empty() {
        return Err("invalid remote".to_string());
    }
    let branch = util::s(args, "branch");
    let mut call: Vec<&str> = vec!["push", &remote];
    if !branch.is_empty() {
        if !valid_branch(&branch) {
            return Err("invalid branch name".to_string());
        }
        call.push(&branch);
    }
    let result = git_command(ctx, &call)?;
    Ok(if result.is_empty() {
        "pushed".to_string()
    } else {
        result.chars().take(4000).collect()
    })
}

fn git_pull(ctx: &RunContext, args: &Value) -> Result<String, String> {
    require_repo(ctx)?;
    let remote = {
        let value = util::s(args, "remote");
        if value.is_empty() {
            "origin".to_string()
        } else {
            value
        }
    };
    let branch = util::s(args, "branch");
    let mut call: Vec<&str> = vec!["pull", "--ff-only", &remote];
    if !branch.is_empty() {
        if !valid_branch(&branch) {
            return Err("invalid branch name".to_string());
        }
        call.push(&branch);
    }
    let result = git_command(ctx, &call)?;
    Ok(if result.is_empty() {
        "pulled".to_string()
    } else {
        result.chars().take(4000).collect()
    })
}

fn private_host(host: &str) -> bool {
    let host = host.to_lowercase();
    let host = host.trim_start_matches('[').trim_end_matches(']');
    host == "localhost"
        || host == "0.0.0.0"
        || host == "::1"
        || host.starts_with("127.")
        || host.starts_with("10.")
        || host.starts_with("192.168.")
        || host.starts_with("169.254.")
        || host == "metadata.google.internal"
        || Regex::new(r"^172\.(1[6-9]|2\d|3[01])\.")
            .map(|re| re.is_match(host))
            .unwrap_or(false)
}

fn decode_entities(text: &str) -> String {
    static NUM: OnceLock<Regex> = OnceLock::new();
    static HEX: OnceLock<Regex> = OnceLock::new();
    let num = NUM.get_or_init(|| Regex::new(r"&#(\d+);").unwrap());
    let hex = HEX.get_or_init(|| Regex::new(r"(?i)&#x([0-9a-f]+);").unwrap());
    let mut out = text.to_string();
    out = hex
        .replace_all(&out, |caps: &regex::Captures| {
            u32::from_str_radix(&caps[1], 16)
                .ok()
                .and_then(char::from_u32)
                .map(|c| c.to_string())
                .unwrap_or_default()
        })
        .to_string();
    out = num
        .replace_all(&out, |caps: &regex::Captures| {
            caps[1]
                .parse::<u32>()
                .ok()
                .and_then(char::from_u32)
                .map(|c| c.to_string())
                .unwrap_or_default()
        })
        .to_string();
    out.replace("&nbsp;", " ")
        .replace("&amp;", "&")
        .replace("&lt;", "<")
        .replace("&gt;", ">")
        .replace("&quot;", "\"")
        .replace("&#39;", "'")
        .replace("&apos;", "'")
}

fn strip_tags(html: &str) -> String {
    let re = Regex::new(r"<[^>]+>").unwrap();
    decode_entities(&re.replace_all(html, ""))
        .split_whitespace()
        .collect::<Vec<_>>()
        .join(" ")
}

fn html_to_text(html: &str) -> String {
    let mut text = html.to_string();
    for pattern in [
        r"(?s)<!--.*?-->",
        r"(?is)<script.*?</script>",
        r"(?is)<style.*?</style>",
        r"(?is)<noscript.*?</noscript>",
        r"(?is)<svg.*?</svg>",
    ] {
        if let Ok(re) = Regex::new(pattern) {
            text = re.replace_all(&text, "").to_string();
        }
    }
    let heading = Regex::new(r"(?is)<h([1-6])[^>]*>").unwrap();
    text = heading
        .replace_all(&text, |caps: &regex::Captures| {
            let level = caps[1].parse::<usize>().unwrap_or(1);
            format!("\n\n{} ", "#".repeat(level))
        })
        .to_string();
    for (pattern, replacement) in [
        (r"(?is)</h[1-6]>", "\n\n"),
        (r"(?is)<li[^>]*>", "\n- "),
        (r"(?is)<br\s*/?>", "\n"),
        (
            r"(?is)</(?:p|div|section|article|header|footer|tr|ul|ol|blockquote|pre|table)>",
            "\n\n",
        ),
    ] {
        if let Ok(re) = Regex::new(pattern) {
            text = re.replace_all(&text, replacement).to_string();
        }
    }
    let link = Regex::new(r#"(?is)<a[^>]*href="([^"]*)"[^>]*>(.*?)</a>"#).unwrap();
    text = link
        .replace_all(&text, |caps: &regex::Captures| {
            let href = caps[1].trim();
            let label = strip_tags(&caps[2]);
            if !href.is_empty() && !label.is_empty() && href != label {
                format!("{label} ({href})")
            } else if !label.is_empty() {
                label
            } else {
                href.to_string()
            }
        })
        .to_string();
    let tags = Regex::new(r"<[^>]+>").unwrap();
    let decoded = decode_entities(&tags.replace_all(&text, ""));
    let blank = Regex::new(r"[ \t]+\n").unwrap();
    let triple = Regex::new(r"\n{3,}").unwrap();
    triple
        .replace_all(&blank.replace_all(decoded.trim(), "\n"), "\n\n")
        .trim()
        .to_string()
}

async fn web_fetch(args: &Value, cancel: &mut watch::Receiver<bool>) -> ToolResult {
    let raw = util::s(args, "url").trim().to_string();
    if raw.is_empty() {
        return ToolResult::fail("url is required");
    }
    let Ok(parsed) = reqwest::Url::parse(&raw) else {
        return ToolResult::fail(format!("Invalid URL: {raw}"));
    };
    if parsed.scheme() != "http" && parsed.scheme() != "https" {
        return ToolResult::fail("Only http/https URLs are allowed");
    }
    let host = parsed.host_str().unwrap_or("");
    if private_host(host) {
        return ToolResult::fail(format!("Refusing to fetch local/private host: {host}"));
    }
    let timeout = util::int(args, "timeout_ms", 30_000, 1_000, 120_000) as u64;
    let client = reqwest::Client::builder()
        .timeout(std::time::Duration::from_millis(timeout))
        .build()
        .unwrap_or_else(|_| reqwest::Client::new());
    let request = client
        .get(parsed)
        .header("user-agent", "ks-agent (webfetch)")
        .header(
            "accept",
            "text/html,application/xhtml+xml,application/json,text/plain,*/*",
        );
    let response = tokio::select! {
        _ = cancel.changed() => return ToolResult::fail("webfetch aborted"),
        result = request.send() => match result {
            Ok(response) => response,
            Err(error) => return ToolResult::fail(format!("Fetch failed for {raw}: {error}")),
        }
    };
    let final_url = response.url().to_string();
    let status = response.status();
    if !status.is_success() {
        return ToolResult::fail(format!("HTTP {} for {final_url}", status.as_u16()));
    }
    let content_type = response
        .headers()
        .get("content-type")
        .and_then(|v| v.to_str().ok())
        .unwrap_or("")
        .to_lowercase();
    let bytes = match response.bytes().await {
        Ok(bytes) => bytes,
        Err(error) => return ToolResult::fail(format!("Fetch failed for {raw}: {error}")),
    };
    if bytes.len() > 2 * 1024 * 1024 {
        return ToolResult::fail(format!(
            "Response too large ({} bytes, max 2097152): {final_url}",
            bytes.len()
        ));
    }
    let body = if content_type.contains("html") {
        html_to_text(&String::from_utf8_lossy(&bytes))
    } else if util::is_binary(&bytes) {
        return ToolResult::fail(format!(
            "Refusing binary content ({}): {final_url}",
            if content_type.is_empty() {
                "unknown content-type"
            } else {
                &content_type
            }
        ));
    } else {
        String::from_utf8_lossy(&bytes).to_string()
    };
    if body.trim().is_empty() {
        return ToolResult::fail(format!("Empty response body from {final_url}"));
    }
    let header = format!(
        "URL: {final_url}\nStatus: {}\nContent-Type: {}\nBytes: {}",
        status.as_u16(),
        if content_type.is_empty() {
            "unknown"
        } else {
            &content_type
        },
        bytes.len()
    );
    ToolResult::ok(format!("{header}\n\n{body}"))
}

async fn web_search(args: &Value, cancel: &mut watch::Receiver<bool>) -> ToolResult {
    let query = util::s(args, "query").trim().to_string();
    if query.is_empty() {
        return ToolResult::fail("query is required");
    }
    if query.chars().count() > 500 {
        return ToolResult::fail("query is too long (max 500 chars)");
    }
    let engine = util::s(args, "engine");
    if !engine.is_empty() && engine.to_lowercase() != "duckduckgo" {
        return ToolResult::fail(format!(
            "Unknown search engine: {engine} (available: duckduckgo)"
        ));
    }
    let limit = util::int(args, "limit", 8, 1, 20) as usize;
    let timeout = util::int(args, "timeout_ms", 30_000, 1_000, 120_000) as u64;
    let client = reqwest::Client::builder()
        .timeout(std::time::Duration::from_millis(timeout))
        .build()
        .unwrap_or_else(|_| reqwest::Client::new());
    let request = client
        .post("https://html.duckduckgo.com/html/")
        .header(
            "user-agent",
            "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0 Safari/537.36",
        )
        .header("content-type", "application/x-www-form-urlencoded")
        .form(&[("q", query.as_str())]);
    let response = tokio::select! {
        _ = cancel.changed() => return ToolResult::fail("websearch aborted"),
        result = request.send() => match result {
            Ok(response) => response,
            Err(error) => return ToolResult::fail(format!("websearch failed: {error}")),
        }
    };
    if !response.status().is_success() {
        return ToolResult::fail(format!(
            "websearch failed: DuckDuckGo responded with {}",
            response.status().as_u16()
        ));
    }
    let html = response.text().await.unwrap_or_default();
    let snippet_re =
        Regex::new(r#"(?is)<a[^>]*class="[^"]*result__snippet[^"]*"[^>]*>(.*?)</a>"#).unwrap();
    let snippets: Vec<String> = snippet_re
        .captures_iter(&html)
        .map(|caps| strip_tags(&caps[1]))
        .filter(|text| !text.is_empty())
        .collect();
    let link_re =
        Regex::new(r#"(?is)<a[^>]*class="[^"]*result__a[^"]*"[^>]*href="([^"]*)"[^>]*>(.*?)</a>"#)
            .unwrap();
    let mut results = Vec::new();
    for caps in link_re.captures_iter(&html) {
        let href = decode_entities(caps[1].trim());
        let url = match reqwest::Url::parse(&href) {
            Ok(mut parsed) => match parsed.query_pairs().find(|(key, _)| key == "uddg") {
                Some((_, target)) => target.to_string(),
                None => {
                    if href.starts_with("//") {
                        format!("https:{href}")
                    } else {
                        parsed.set_fragment(None);
                        parsed.to_string()
                    }
                }
            },
            Err(_) => {
                if href.starts_with("//") {
                    format!("https:{href}")
                } else {
                    href.clone()
                }
            }
        };
        let title = strip_tags(&caps[2]);
        if url.is_empty() || title.is_empty() {
            continue;
        }
        let snippet = snippets.get(results.len()).cloned();
        results.push((title, url, snippet));
        if results.len() >= limit {
            break;
        }
    }
    if results.is_empty() {
        return ToolResult::ok(format!("No results for \"{query}\" (engine: DuckDuckGo)"));
    }
    let lines: Vec<String> = results
        .iter()
        .enumerate()
        .map(|(index, (title, url, snippet))| {
            let mut line = format!("{}. {title}\n   {url}", index + 1);
            if let Some(snippet) = snippet {
                line.push_str(&format!("\n   {snippet}"));
            }
            line
        })
        .collect();
    ToolResult::ok(format!(
        "Engine: DuckDuckGo (duckduckgo)\nQuery: {query}\n\n{}",
        lines.join("\n\n")
    ))
}

pub fn parse_arguments(raw: &str) -> Value {
    if raw.trim().is_empty() {
        return json!({});
    }
    match serde_json::from_str::<Value>(raw) {
        Ok(value @ Value::Object(_)) => value,
        Ok(value) => json!({"value": value}),
        Err(_) => json!({"__parse_error": raw}),
    }
}

#[allow(dead_code)]
pub fn tool_call_to_message(call: &ToolCall) -> Value {
    json!({
        "id": call.id,
        "type": "function",
        "function": ToolCallFunction {
            name: call.function.name.clone(),
            arguments: call.function.arguments.clone()
        }
    })
}

#[allow(dead_code)]
pub fn assistant_message(content: &str, calls: &[ToolCall]) -> Message {
    let mut message = Message::new("assistant", content);
    message.tool_calls = Some(calls.to_vec());
    message
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn media_tools_are_exposed_and_delegated() {
        let defs = defs();
        let names: Vec<&str> = defs
            .iter()
            .filter_map(|def| def.get("function"))
            .filter_map(|function| function.get("name"))
            .filter_map(Value::as_str)
            .collect();
        let builtins = builtin_names();
        for name in [
            "open_image",
            "preview_image",
            "display_image",
            "analyze_image",
            "describe_image",
            "gif_info",
            "gif_extract_frames",
            "gif_preview",
            "display_gif",
            "analyze_gif",
            "video_info",
            "video_extract_frames",
            "video_extract_audio",
            "video_preview",
            "display_video",
            "video_analyze",
        ] {
            assert!(
                names.contains(&name),
                "missing media tool definition: {name}"
            );
            assert!(
                !builtins.contains(&name),
                "media tool must be delegated: {name}"
            );
        }
    }
}
