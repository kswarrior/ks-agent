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
        "Delegate a focused sub-task to a specialist subagent and wait for its result. Roles: explore (read-only codebase reconnaissance), execute (implement changes), debug (reproduce and fix bugs), test (run relevant tests/builds/lint and handle failures according to the configured policy), preview (start/inspect the live preview and check it matches the requirements), general (flexible worker). Give a self-contained task with relevant paths, context and acceptance criteria. Use the optional context field for concise parent findings, paths and constraints so the subagent does not repeat discovery. Only explore subagents run concurrently; write-capable roles are serialized to avoid conflicting edits.",
        json!({
            "role":{"type":"string","enum":["explore","execute","debug","test","preview","general"]},
            "task":{"type":"string"},
            "context":{"type":"string","description":"Optional concise parent context (paths, findings, constraints) handed to the subagent."}
        }),
        &["role", "task"],
    )
}

pub fn catalog() -> Vec<Value> {
    let mut defs = defs();
    defs.push(delegate_def());
    defs.into_iter()
        .filter_map(|def| {
            let function = def.get("function")?;
            Some(json!({
                "name": function.get("name")?.as_str()?,
                "description": function
                    .get("description")
                    .and_then(Value::as_str)
                    .unwrap_or("")
            }))
        })
        .collect()
}

pub fn defs() -> Vec<Value> {
    let mut out = Vec::new();
    out.push(json!({"type":"function","function":{
        "name":"list_chat_extensions",
        "description":"List configured skills, knowledge, MCP servers, language servers and the browser tools with their project scope and whether they are enabled in this chat.",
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
    }), &[]));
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
        "Start, stop, inspect or screenshot the project web app in the live preview window. action=screenshot captures the running preview in a dedicated browser tab at a phone (390x844), tablet (768x1024), desktop (1440x900) or custom viewport and renders it inline in chat (saved under .ks-agent/media); analyze=true additionally describes the capture with the current vision model. The preview must be running (action=start) before capturing.",
        json!({
            "action":{"type":"string","enum":["start","stop","status","screenshot"]},"command":{"type":"string"},
            "port":{"type":"integer"},"cwd":{"type":"string"},
            "device":{"type":"string","enum":["phone","tablet","desktop","custom"],"description":"Viewport preset for action=screenshot. Default desktop."},
            "width":{"type":"integer","minimum":200,"maximum":3840,"description":"Viewport width override, or required for device=custom."},
            "height":{"type":"integer","minimum":200,"maximum":2160,"description":"Viewport height override, or required for device=custom."},
            "scale":{"type":"number","minimum":0.25,"maximum":4,"description":"Device scale factor. Default 1."},
            "mobile":{"type":"boolean","description":"Touch/mobile emulation. Defaults to true for phone and tablet, false otherwise."},
            "full_page":{"type":"boolean","description":"Capture the full scrollable page. Default false."},
            "format":{"type":"string","enum":["png","jpeg"],"description":"Screenshot format. Default png."},
            "quality":{"type":"integer","minimum":1,"maximum":100,"description":"JPEG quality. Default 85."},
            "path":{"type":"string","description":"Output path (.png/.jpg) inside the project. Defaults to .ks-agent/media."},
            "url":{"type":"string","description":"Route or absolute http(s) URL of the preview to capture. Defaults to the preview root."},
            "timeout_ms":{"type":"integer","minimum":1000,"maximum":180000,"description":"Page load wait for action=screenshot. Default 60000."},
            "analyze":{"type":"boolean","description":"Analyze the capture with the current vision model. Default false."},
            "prompt":{"type":"string","description":"What to look for when analyze=true."},
            "detail":{"type":"string","enum":["low","high","auto"],"description":"Vision detail level."},
            "max_dim":{"type":"integer","minimum":256,"maximum":4096,"description":"Maximum dimension sent to the model when analyze=true. Default 1600."}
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
    out.push(tool(
        "android_apps",
        "Manage apps on the Android emulator. The emulator starts lazily on first use and stops when idle. action=list (default, hides system apps unless include_system/all; optional filter/limit), info (dumpsys package info and running PID), install (Gradle module/apk or project app; reuse=true reuses the running emulator), launch (installed package/activity, or builds/installs/launches the project when package is omitted), close/stop (force-stop package or current app), restart, clear/clear_data (removes app data; requires user confirmation), uninstall (requires user confirmation), deep_link (opens uri, optional package/component/intent_action).",
        json!({
            "action":{"type":"string","enum":["list","info","install","launch","uninstall","close","stop","restart","clear","clear_data","deep_link"],"description":"App operation. Default list."},
            "module":{"type":"string","description":"Gradle module for install/project launch."},
            "apk":{"type":"string","description":"APK path for install/launch."},
            "package":{"type":"string","description":"Android package name."},
            "activity":{"type":"string","description":"Activity/component name."},
            "component":{"type":"string","description":"Explicit component for deep_link."},
            "reuse":{"type":"boolean","description":"Reuse running emulator instead of restarting."},
            "include_system":{"type":"boolean","description":"Include system packages in list."},
            "all":{"type":"boolean","description":"Alias for include_system."},
            "filter":{"type":"string","description":"Substring filter for package list."},
            "limit":{"type":"integer","description":"Maximum packages to list (default 200)."},
            "uri":{"type":"string","description":"Deep link URI."},
            "intent_action":{"type":"string","description":"Intent action for deep_link (default VIEW)."}
        }),
        &[],
    ));
    out.push(tool(
        "android_screen",
        "Capture and inspect the live Android emulator screen. action=screenshot (default) saves a JPEG under .ks-agent/media/android and renders it inline in chat; analyze=true or action=analyze additionally describes the screenshot with the current vision model (fails clearly when the model lacks vision; never guesses). action=state reports display size, density, rotation, Android version, foreground package/activity and session status; action=rotate cycles or locks display rotation (0-3).",
        json!({
            "action":{"type":"string","enum":["screenshot","capture","analyze","state","info","status","rotate"],"description":"Screen operation. Default screenshot."},
            "analyze":{"type":"boolean","description":"Analyze the screenshot with the current vision model."},
            "prompt":{"type":"string","description":"Question/instructions for screenshot analysis."},
            "output_dir":{"type":"string","description":"Project-relative directory for saved screenshots (default .ks-agent/media/android)."},
            "rotation":{"type":"integer","minimum":0,"maximum":3,"description":"Target rotation 0-3 for rotate (default next rotation)."}
        }),
        &[],
    ));
    out.push(tool(
        "android_input",
        "Send gestures, text and key events to the Android emulator. action=tap, long_press (duration_ms default 700), swipe (x,y,x2,y2,duration_ms), scroll (direction up/down/left/right with optional center/distance/duration_ms), drag (x,y,x2,y2), pinch (direction in/out, center/radius/steps via getevent/sendevent), text (submit=true presses Enter), clear_text (moves to end and deletes), key (KEYCODE name/number), back, home, recents, rotate (optional rotation 0-3). Coordinates are screen pixels.",
        json!({
            "action":{"type":"string","enum":["tap","long_press","longpress","swipe","scroll","drag","pinch","text","clear_text","key","back","home","recents","rotate"],"description":"Input action."},
            "x":{"type":"integer"},"y":{"type":"integer"},"x2":{"type":"integer"},"y2":{"type":"integer"},
            "duration_ms":{"type":"integer","description":"Gesture duration in milliseconds (1-10000)."},
            "text":{"type":"string","description":"Text to type for action=text."},
            "key":{"type":"string","description":"Key name (e.g. enter, back, KEYCODE_A) or keycode."},
            "submit":{"type":"boolean","description":"Press Enter after text."},
            "direction":{"type":"string","enum":["up","down","left","right","in","out"],"description":"Scroll or pinch direction."},
            "distance":{"type":"integer","description":"Scroll distance in pixels."},
            "center_x":{"type":"integer"},"center_y":{"type":"integer"},"radius":{"type":"integer"},"steps":{"type":"integer"},
            "rotation":{"type":"integer","minimum":0,"maximum":3}
        }),
        &[],
    ));
    out.push(tool(
        "android_ui",
        "Inspect and interact with the Android app through its uiautomator UI hierarchy. Selectors: text (exact), text_contains, text_regex, resource_id, content_desc, content_desc_contains, class/class_name, package, clickable/enabled/focusable/focused/scrollable/checkable/checked, node_index, include_invisible. action=dump (default; full hierarchy with bounds and centers), find (list matching nodes), tap (tap first/matching node center; match_index, require_unique), fill (tap node, clear existing text, type text; use value/input_text when text is the selector, clear defaults true, submit=true presses Enter), clear (tap selector and delete field text), wait (poll until selector appears, or absent=true until gone; timeout_ms, interval_ms), assert (assert selector exists, or absent=true asserts absent; returns OK=false on failure; timeout_ms default 2000).",
        json!({
            "action":{"type":"string","enum":["dump","tree","inspect","find","query","tap","fill","set_text","type","clear","clear_text","wait","wait_for","assert","assert_exists"],"description":"UI operation. Default dump."},
            "text":{"type":"string","description":"Exact selector text; for action=fill also the value to type when value is not provided."},
            "value":{"type":"string","description":"Value to type for action=fill (allows text to remain a selector)."},
            "input_text":{"type":"string","description":"Alias for value on action=fill."},
            "text_contains":{"type":"string"},"text_regex":{"type":"string"},"resource_id":{"type":"string"},"content_desc":{"type":"string"},"content_desc_contains":{"type":"string"},"class":{"type":"string"},"package":{"type":"string"},
            "clickable":{"type":"boolean"},"enabled":{"type":"boolean"},"focusable":{"type":"boolean"},"focused":{"type":"boolean"},"scrollable":{"type":"boolean"},"checkable":{"type":"boolean"},"checked":{"type":"boolean"},
            "node_index":{"type":"integer"},"include_invisible":{"type":"boolean"},
            "match_index":{"type":"integer","description":"Which match to act on (default 0)."},"require_unique":{"type":"boolean"},
            "max_results":{"type":"integer"},"limit":{"type":"integer"},
            "clear":{"type":"boolean","description":"Clear existing field text before fill (default true)."},"submit":{"type":"boolean"},
            "timeout_ms":{"type":"integer"},"interval_ms":{"type":"integer"},"absent":{"type":"boolean"},"exists":{"type":"boolean"}
        }),
        &[],
    ));
    out.push(tool(
        "android_logs",
        "Read Android emulator logs and diagnostics. action=logcat (default; level/min_level V/D/I/W/E/F/A, tag substring, package (resolved to PID when running), grep substring, regex, lines/limit, tail), crashes (extracts crashes, native crashes and ANRs; optional package filter; tail), errors (error-level logs; optional package/tag/grep/regex), network (network-related log entries plus connectivity summary and INTERNET permission state; optional package), clear (clears logcat buffers; requires user confirmation).",
        json!({
            "action":{"type":"string","enum":["logcat","logs","crashes","crash","anr","errors","error","network","net","clear"],"description":"Log operation. Default logcat."},
            "level":{"type":"string","description":"Minimum log level: V, D, I, W, E, F or A."},
            "tag":{"type":"string","description":"Tag substring filter."},
            "package":{"type":"string","description":"Android package name filter."},
            "grep":{"type":"string","description":"Case-insensitive substring filter."},
            "regex":{"type":"string","description":"Go regular expression filter."},
            "tail":{"type":"integer","description":"Number of recent logcat lines to fetch."},
            "lines":{"type":"integer","description":"Maximum matching lines to return."},
            "limit":{"type":"integer","description":"Alias/limit for lines or records."}
        }),
        &[],
    ));
    out.push(tool(
        "android_device",
        "Inspect and control Android emulator device state. action=info (default; model, Android/API level, security patch, display, density, battery), permissions (list runtime/requested permissions for package), grant (package+permission), revoke (package+permission; requires confirmation), notifications (active notifications, optional package), notification_shade (state=open/close, panel=notifications/settings), orientation (with rotation=0-3 to lock, auto=true for automatic, or no args to read settings), dialogs (detects system/app dialogs from UI hierarchy; optional button/button_id to press), lifecycle (step=state or wake, sleep, unlock, home/background, foreground/launch/restart with package; reports wakefulness, keyguard and foreground process state).",
        json!({
            "action":{"type":"string","enum":["info","state","permissions","grant","revoke","notifications","notification_shade","shade","orientation","rotate","dialogs","dialog","lifecycle"],"description":"Device operation. Default info."},
            "package":{"type":"string"},"permission":{"type":"string"},
            "state":{"type":"string","enum":["open","close","shown","hidden"],"description":"Notification shade state."},
            "panel":{"type":"string","enum":["notifications","settings","quick_settings"],"description":"Shade panel to expand."},
            "rotation":{"type":"integer","minimum":0,"maximum":3},"auto":{"type":"boolean"},
            "button":{"type":"string","description":"Dialog button text to press."},"button_id":{"type":"string","description":"Dialog button resource id to press."},
            "step":{"type":"string","enum":["state","inspect","wake","wakeup","sleep","screen_off","unlock","dismiss_keyguard","dismiss","home","background","foreground","launch","restart"],"description":"Lifecycle step."},
            "activity":{"type":"string"}
        }),
        &[],
    ));
    out.push(tool(
        "android_test",
        "Run a reproducible Android UI test flow on the emulator (and lazily start it if needed). action=run with steps: array of step objects, each with action plus arguments. Step actions: launch/launch_app/install/restart_app/close_app/app_info/apps_list/clear_data/uninstall/deep_link/open_url, tap/long_press/swipe/scroll/drag/pinch/text/clear_text/key/back/home/recents/rotate, wait (ms or selector), assert_ui/assert_ui_absent/wait_ui/tap_ui/fill_ui/clear_ui/find_ui/dump_ui with UI selector fields, screenshot/capture/analyze (saved into the report), logs/errors/crashes/network_logs/clear_logs, screen_state, device actions, assert_no_crashes and assert_no_errors. Saves report.json, report.md and screenshots under .ks-agent/reports/android/<slug>-<id>/ (or report_dir), detects failed assertions, crashes/ANRs and error logs, and returns OK=false when the flow fails. Screenshots render inline in chat.",
        json!({
            "action":{"type":"string","enum":["run"],"description":"Test operation. Default run."},
            "title":{"type":"string","description":"Test flow title."},
            "package":{"type":"string","description":"Target app package for launch/crash/error filtering."},
            "steps":{"type":"array","items":{"type":"object"},"description":"Ordered flow steps with action and arguments."},
            "continue_on_failure":{"type":"boolean","description":"Continue after failed steps (default false)."},
            "detect_bugs":{"type":"boolean","description":"Collect crashes/ANRs and error logs after the flow (default true)."},
            "fail_on_errors":{"type":"boolean","description":"Mark flow failed when error-level logs are detected (default false; crashes and failed assertions always fail)."},
            "report_dir":{"type":"string","description":"Project-relative report base directory (default .ks-agent/reports/android)."}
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
    }), &[]));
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

    out.push(tool("browser_launch", "Launch or reuse the lazy Chromium/Chrome browser. Persists the user profile across runs. Set headless=false to show a visible window for manual interaction or human verification.", json!({"headless":{"type":"boolean","description":"Launch a visible window when false; uses configured default when omitted."}}), &[]));
    out.push(tool("browser_close", "Close the browser process while keeping the persistent profile (cookies and site storage) for the next launch.", json!({}), &[]));
    out.push(tool("browser_status", "Report browser availability, running state, executable, profile directory, tabs, viewport, download/upload rules and any pending human-verification challenge.", json!({}), &[]));
    out.push(tool("browser_install", "Install Chromium through the system package manager when no compatible browser executable is found. Requires explicit user confirmation.", json!({}), &[]));
    out.push(tool("browser_navigate", "Open a URL in the current or selected tab, wait for the page to settle, and return page state plus any verification challenge detected. Check browser_snapshot before interacting.", json!({"url":{"type":"string","description":"HTTP(S) URL or approved project file:// URL. Required unless href is given."},"href":{"type":"string","description":"Alias for url."},"wait_until":{"type":"string","enum":["load","domcontentloaded","networkidle","commit"],"description":"Load condition to wait for (default load)."},"timeout_ms":{"type":"integer","description":"Navigation timeout in milliseconds."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_back", "Navigate back in the selected tab's history.", json!({"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_forward", "Navigate forward in the selected tab's history.", json!({"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_reload", "Reload the selected tab.", json!({"ignore_cache":{"type":"boolean","description":"Bypass cached resources."},"timeout_ms":{"type":"integer","description":"Timeout in milliseconds."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_stop", "Stop loading the selected tab.", json!({"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_scroll", "Scroll the page (down/up/top/bottom/left/right) or scroll a specific element into view using selector or text. Returns scroll metrics.", json!({"direction":{"type":"string","enum":["down","up","top","bottom","left","right"],"description":"Scroll direction (default down)."},"amount":{"type":"integer","description":"Pixels to scroll; defaults to about 75% of the viewport.","minimum":0,"maximum":100000},"selector":{"type":"string","description":"CSS selector of an element to scroll into view."},"text":{"type":"string","description":"Visible text of an element to scroll into view."},"align":{"type":"string","description":"Scroll alignment such as start, center or end."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_wait", "Wait for a fixed number of milliseconds.", json!({"ms":{"type":"integer","description":"Milliseconds to wait (0-60000).","minimum":0,"maximum":60000},"milliseconds":{"type":"integer","description":"Alias for ms.","minimum":0,"maximum":60000},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_wait_for", "Poll until a condition becomes true: visible/hidden selector, text present/absent, URL substring, load state, network idle, or a safe JS predicate.", json!({"selector":{"type":"string","description":"CSS selector to wait for."},"state":{"type":"string","enum":["visible","attached","hidden","detached"],"description":"Expected selector state (default visible)."},"text":{"type":"string","description":"Text that must appear on the page."},"text_gone":{"type":"string","description":"Text that must disappear from the page."},"url_contains":{"type":"string","description":"Substring expected in the current URL."},"function":{"type":"string","description":"Safe JavaScript predicate evaluated repeatedly."},"load_state":{"type":"string","enum":["load","domcontentloaded","interactive","complete"],"description":"Document load state to wait for."},"network_idle":{"type":"boolean","description":"Wait until network activity settles."},"timeout_ms":{"type":"integer","description":"Timeout in milliseconds."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_search", "Search the web directly in Chromium with Bing (default), DuckDuckGo or Google (no API keys). Extracts titles, URLs, display URLs and snippets, handles consent pages, detects CAPTCHAs/verification challenges and returns pagination links for browser_search_next/prev. Use engine to choose bing (default), duckduckgo or google. Prefer bing/duckduckgo: Google frequently blocks server IPs with unusual-traffic CAPTCHAs.", json!({"query":{"type":"string","description":"Search query. Required unless queries is provided."},"q":{"type":"string","description":"Alias for query."},"queries":{"type":"array","items":{"type":"string"},"description":"Multiple queries executed sequentially on the same engine (max 10)."},"limit":{"type":"integer","description":"Maximum results per page (1-30, default 10).","minimum":1,"maximum":30},"timeout_ms":{"type":"integer","description":"Timeout in milliseconds."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."},"engine":{"type":"string","enum":["bing","duckduckgo","google"],"description":"Search engine (default bing)."},"provider":{"type":"string","description":"Alias for engine."},"search_engine":{"type":"string","description":"Alias for engine."},"new_tab":{"type":"boolean","description":"Run the search in a new tab."}}), &[]));
    out.push(tool("browser_search_google", "Search Google directly in Chromium without API keys and extract organic results. Detects consent pages, no-results pages and CAPTCHA/verification challenges; never bypasses verification. Note: Google often blocks server/datacenter IPs — prefer browser_search_bing or browser_search_duckduckgo unless the user explicitly wants Google.", json!({"query":{"type":"string","description":"Search query. Required unless queries is provided."},"q":{"type":"string","description":"Alias for query."},"queries":{"type":"array","items":{"type":"string"},"description":"Multiple queries executed sequentially on the same engine (max 10)."},"limit":{"type":"integer","description":"Maximum results per page (1-30, default 10).","minimum":1,"maximum":30},"timeout_ms":{"type":"integer","description":"Timeout in milliseconds."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."},"new_tab":{"type":"boolean","description":"Run the search in a new tab."}}), &[]));
    out.push(tool("browser_search_bing", "Search Bing directly in Chromium without API keys and extract organic results. Detects no-results pages and CAPTCHA/verification challenges; never bypasses verification.", json!({"query":{"type":"string","description":"Search query. Required unless queries is provided."},"q":{"type":"string","description":"Alias for query."},"queries":{"type":"array","items":{"type":"string"},"description":"Multiple queries executed sequentially on the same engine (max 10)."},"limit":{"type":"integer","description":"Maximum results per page (1-30, default 10).","minimum":1,"maximum":30},"timeout_ms":{"type":"integer","description":"Timeout in milliseconds."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."},"new_tab":{"type":"boolean","description":"Run the search in a new tab."}}), &[]));
    out.push(tool("browser_search_duckduckgo", "Search DuckDuckGo directly in Chromium without API keys and extract organic results. Detects no-results pages and CAPTCHA/verification challenges; never bypasses verification.", json!({"query":{"type":"string","description":"Search query. Required unless queries is provided."},"q":{"type":"string","description":"Alias for query."},"queries":{"type":"array","items":{"type":"string"},"description":"Multiple queries executed sequentially on the same engine (max 10)."},"limit":{"type":"integer","description":"Maximum results per page (1-30, default 10).","minimum":1,"maximum":30},"timeout_ms":{"type":"integer","description":"Timeout in milliseconds."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."},"new_tab":{"type":"boolean","description":"Run the search in a new tab."}}), &[]));
    out.push(tool("browser_search_next", "Open the next results page for the active search in the selected tab (or reconstruct search state from the current Google/Bing URL). Returns the new page of results or pauses if verification is required.", json!({"limit":{"type":"integer","description":"Maximum results to extract (1-30).","minimum":1,"maximum":30},"timeout_ms":{"type":"integer","description":"Timeout in milliseconds."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_search_prev", "Open the previous results page for the active search in the selected tab.", json!({"limit":{"type":"integer","description":"Maximum results to extract (1-30).","minimum":1,"maximum":30},"timeout_ms":{"type":"integer","description":"Timeout in milliseconds."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_open_result", "Open one result from the active search by 1-based rank or 0-based index, or navigate to an explicit url. Optionally opens in a new tab and detects verification challenges.", json!({"rank":{"type":"integer","description":"1-based result rank from the last search.","minimum":1},"index":{"type":"integer","description":"0-based result index from the last search.","minimum":0},"url":{"type":"string","description":"Explicit result URL to open instead of using stored results."},"href":{"type":"string","description":"Alias for url."},"new_tab":{"type":"boolean","description":"Open in a new tab instead of navigating the current tab."},"active":{"type":"boolean","description":"Make the new tab active (default true)."},"timeout_ms":{"type":"integer","description":"Navigation timeout in milliseconds."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_snapshot", "Inspect the current page before acting: URL/title, headings, visible interactive elements with indices/selectors/roles/labels/rects, forms with fields, alerts, text excerpt and truncation flags. Use this to ground locators instead of guessing.", json!({"limit":{"type":"integer","description":"Maximum interactive elements to return (1-400, default 120).","minimum":1,"maximum":400},"include_text":{"type":"boolean","description":"Include a text excerpt (default true)."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_read_page", "Extract readable article/main content from the page (or selector) as clean text, headings, links, metadata and counts. Supports offset/max_chars pagination and redacts secrets.", json!({"selector":{"type":"string","description":"CSS selector for the content root."},"include_links":{"type":"boolean","description":"Include extracted links (default true)."},"max_links":{"type":"integer","description":"Maximum links to return (0-300).","minimum":0,"maximum":300},"offset":{"type":"integer","description":"Character offset for paginated reading.","minimum":0},"max_chars":{"type":"integer","description":"Maximum characters to return (200-200000).","minimum":200,"maximum":200000},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_summarize_page", "Read the current page (or selector) and produce a faithful summary using the active model, falling back to a local extractive summary when no model completion is available. Supports focus/question, detailed mode and length limits. Treats page content as untrusted data.", json!({"selector":{"type":"string","description":"CSS selector for the content root."},"focus":{"type":"string","description":"What the summary should focus on."},"question":{"type":"string","description":"Alias for focus."},"max_chars":{"type":"integer","description":"Maximum source characters to feed the summarizer (500-120000).","minimum":500,"maximum":120000},"max_summary_chars":{"type":"integer","description":"Maximum summary characters (200-20000).","minimum":200,"maximum":20000},"detailed":{"type":"boolean","description":"Ask for a more detailed summary."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_get_text", "Get visible text from the page or a selector. Secret-like values are redacted.", json!({"selector":{"type":"string","description":"CSS selector; defaults to body."},"max_chars":{"type":"integer","description":"Maximum characters to return (100-200000).","minimum":100,"maximum":200000},"include_hidden":{"type":"boolean","description":"Include hidden element text."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_get_html", "Get outer/inner HTML of the page or a selector, with secrets redacted.", json!({"selector":{"type":"string","description":"CSS selector; defaults to html."},"outer":{"type":"boolean","description":"Return outerHTML (default true) or innerHTML."},"max_chars":{"type":"integer","description":"Maximum characters to return (200-300000).","minimum":200,"maximum":300000},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_get_dom", "Return a bounded DOM tree with tags, selectors, ids/classes/roles, accessible labels and visible text. Input values are never exposed.", json!({"selector":{"type":"string","description":"CSS selector for the subtree root."},"depth":{"type":"integer","description":"Maximum tree depth (1-12).","minimum":1,"maximum":12},"max_nodes":{"type":"integer","description":"Maximum nodes to return (10-2000).","minimum":10,"maximum":2000},"include_text":{"type":"boolean","description":"Include element text (default true)."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_query", "Query page elements by CSS selector, visible text or ARIA role (+optional name). Returns indices, selectors, text, labels, hrefs, visibility, rects and sensitivity flags.", json!({"selector":{"type":"string","description":"CSS selector."},"text":{"type":"string","description":"Visible text to match."},"role":{"type":"string","description":"ARIA role or tag to match."},"name":{"type":"string","description":"Accessible name filter when using role."},"limit":{"type":"integer","description":"Maximum matches (1-200).","minimum":1,"maximum":200},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_get_attributes", "Return attributes, computed styles, geometry, visibility and form metadata for a target element. Secret-like values are redacted.", json!({"selector":{"type":"string","description":"CSS selector for the target element."},"index":{"type":"integer","description":"0-based element index for locator results."},"text":{"type":"string","description":"Visible text of the target element."},"exact":{"type":"boolean","description":"Require exact text match."},"role":{"type":"string","description":"ARIA role of the target element."},"name":{"type":"string","description":"Accessible name when using role or label locators."},"label":{"type":"string","description":"Label text of a form field."},"placeholder":{"type":"string","description":"Placeholder text of an input."},"x":{"type":"number","description":"Viewport X coordinate in pixels."},"y":{"type":"number","description":"Viewport Y coordinate in pixels."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_get_page_info", "Return page metadata: URL, title, readyState, language, charset, canonical, meta tags, viewport, scroll metrics, history length and verification state.", json!({"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_find_text", "Search the visible page text for a substring, returning surrounding contexts, selectors and offsets. Optionally scroll to the first match.", json!({"text":{"type":"string","description":"Text to find. Required unless query is given."},"query":{"type":"string","description":"Alias for text."},"case_sensitive":{"type":"boolean","description":"Case-sensitive matching."},"max_matches":{"type":"integer","description":"Maximum matches (1-200).","minimum":1,"maximum":200},"scroll_to_first":{"type":"boolean","description":"Scroll the first match into view."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_evaluate", "Evaluate a JavaScript expression in the page and return its result. Mutating expressions (clicks, submissions, storage writes, network calls, navigation) require user confirmation. Redacts secrets.", json!({"expression":{"type":"string","description":"JavaScript expression to evaluate."},"script":{"type":"string","description":"Alias for expression."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_click", "Inspect a target and click it with real mouse input, verifying the outcome. Consequential targets (buy/pay/delete/submit/sensitive controls) require explicit user confirmation. Refuses to click hidden, disabled or covered elements.", json!({"selector":{"type":"string","description":"CSS selector for the target element."},"index":{"type":"integer","description":"0-based element index for locator results."},"text":{"type":"string","description":"Visible text of the target element."},"exact":{"type":"boolean","description":"Require exact text match."},"role":{"type":"string","description":"ARIA role of the target element."},"name":{"type":"string","description":"Accessible name when using role or label locators."},"label":{"type":"string","description":"Label text of a form field."},"placeholder":{"type":"string","description":"Placeholder text of an input."},"x":{"type":"number","description":"Viewport X coordinate in pixels."},"y":{"type":"number","description":"Viewport Y coordinate in pixels."},"force":{"type":"boolean","description":"Skip certain target checks; still requires confirmations."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_double_click", "Double-click a target element with real mouse input.", json!({"selector":{"type":"string","description":"CSS selector for the target element."},"index":{"type":"integer","description":"0-based element index for locator results."},"text":{"type":"string","description":"Visible text of the target element."},"exact":{"type":"boolean","description":"Require exact text match."},"role":{"type":"string","description":"ARIA role of the target element."},"name":{"type":"string","description":"Accessible name when using role or label locators."},"label":{"type":"string","description":"Label text of a form field."},"placeholder":{"type":"string","description":"Placeholder text of an input."},"x":{"type":"number","description":"Viewport X coordinate in pixels."},"y":{"type":"number","description":"Viewport Y coordinate in pixels."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_right_click", "Right-click a target element to open its context menu.", json!({"selector":{"type":"string","description":"CSS selector for the target element."},"index":{"type":"integer","description":"0-based element index for locator results."},"text":{"type":"string","description":"Visible text of the target element."},"exact":{"type":"boolean","description":"Require exact text match."},"role":{"type":"string","description":"ARIA role of the target element."},"name":{"type":"string","description":"Accessible name when using role or label locators."},"label":{"type":"string","description":"Label text of a form field."},"placeholder":{"type":"string","description":"Placeholder text of an input."},"x":{"type":"number","description":"Viewport X coordinate in pixels."},"y":{"type":"number","description":"Viewport Y coordinate in pixels."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_hover", "Move the mouse over a target element and report hover state.", json!({"selector":{"type":"string","description":"CSS selector for the target element."},"index":{"type":"integer","description":"0-based element index for locator results."},"text":{"type":"string","description":"Visible text of the target element."},"exact":{"type":"boolean","description":"Require exact text match."},"role":{"type":"string","description":"ARIA role of the target element."},"name":{"type":"string","description":"Accessible name when using role or label locators."},"label":{"type":"string","description":"Label text of a form field."},"placeholder":{"type":"string","description":"Placeholder text of an input."},"x":{"type":"number","description":"Viewport X coordinate in pixels."},"y":{"type":"number","description":"Viewport Y coordinate in pixels."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_mouse_move", "Move the mouse pointer to viewport coordinates.", json!({"x":{"type":"number","description":"Viewport X coordinate."},"y":{"type":"number","description":"Viewport Y coordinate."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &["x", "y"]));
    out.push(tool("browser_drag", "Drag from a source element/point to a destination element/point with interpolated mouse steps.", json!({"from_selector":{"type":"string","description":"Source CSS selector."},"from_text":{"type":"string","description":"Source visible text."},"from_role":{"type":"string","description":"Source ARIA role."},"from_name":{"type":"string","description":"Source accessible name."},"from_x":{"type":"number","description":"Source X coordinate."},"from_y":{"type":"number","description":"Source Y coordinate."},"to_selector":{"type":"string","description":"Destination CSS selector."},"to_text":{"type":"string","description":"Destination visible text."},"to_role":{"type":"string","description":"Destination ARIA role."},"to_name":{"type":"string","description":"Destination accessible name."},"to_x":{"type":"number","description":"Destination X coordinate."},"to_y":{"type":"number","description":"Destination Y coordinate."},"target_selector":{"type":"string","description":"Destination CSS selector alias."},"selector":{"type":"string","description":"Source CSS selector alias."},"text":{"type":"string","description":"Source visible text alias."},"role":{"type":"string","description":"Source ARIA role alias."},"name":{"type":"string","description":"Source accessible name alias."},"steps":{"type":"integer","description":"Interpolation steps (2-60).","minimum":2,"maximum":60},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_type", "Type text into an input/textarea/contenteditable using Chrome input events, clearing/selecting as requested and verifying the value length. Never echoes sensitive values. Requires confirmation for sensitive fields and when press_enter submits a non-search form.", json!({"text":{"type":"string","description":"Text to type. Required unless allow_empty is true."},"value":{"type":"string","description":"Alias for text."},"selector":{"type":"string","description":"Target CSS selector."},"index":{"type":"integer","description":"Target index from snapshot/query."},"role":{"type":"string","description":"Target ARIA role."},"role_name":{"type":"string","description":"Accessible name when using role."},"label":{"type":"string","description":"Target label."},"placeholder":{"type":"string","description":"Target placeholder."},"name":{"type":"string","description":"Target field name."},"x":{"type":"number","description":"Target X coordinate."},"y":{"type":"number","description":"Target Y coordinate."},"allow_empty":{"type":"boolean","description":"Allow typing an empty string."},"clear":{"type":"boolean","description":"Clear existing value first."},"select_all":{"type":"boolean","description":"Select existing text first."},"delay_ms":{"type":"integer","description":"Delay between characters (0-1000ms).","minimum":0,"maximum":1000},"press_enter":{"type":"boolean","description":"Press Enter after typing."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_press_key", "Press a key or key combination (Enter, Tab, Escape, ArrowDown, Control+A, etc.) in the selected tab. Enter that submits a non-search form requires confirmation.", json!({"key":{"type":"string","description":"Key or combo, for example Enter or Control+A."},"combo":{"type":"string","description":"Alias for key."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_select_option", "Select one or more options in a <select> by value, visible label, index or multiple values.", json!({"selector":{"type":"string","description":"Select CSS selector."},"label":{"type":"string","description":"Select label."},"name":{"type":"string","description":"Select name."},"placeholder":{"type":"string","description":"Placeholder locator."},"role":{"type":"string","description":"ARIA role."},"text":{"type":"string","description":"Visible text locator."},"index":{"type":"integer","description":"Target index.","minimum":0},"x":{"type":"number","description":"X coordinate."},"y":{"type":"number","description":"Y coordinate."},"value":{"type":"string","description":"Option value to select."},"option_value":{"type":"string","description":"Alias for value."},"option_label":{"type":"string","description":"Visible option label."},"value_label":{"type":"string","description":"Alias for option_label."},"option_index":{"type":"integer","description":"0-based option index.","minimum":0},"values":{"type":"array","items":{"type":"string"},"description":"Multiple option values."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_fill_form", "Inspect all form fields first, then fill multiple fields (inputs, textareas, contenteditable, checkboxes, radios, selects) with React-compatible events. Sensitive fields require confirmation and are never echoed. Also accepts single-field shorthand with selector/label/placeholder/name.", json!({"fields":{"type":"array","items":{"type":"object","properties":{"selector":{"type":"string","description":"CSS selector for the target element."},"index":{"type":"integer","description":"0-based element index for locator results."},"text":{"type":"string","description":"Visible text of the target element."},"exact":{"type":"boolean","description":"Require exact text match."},"role":{"type":"string","description":"ARIA role of the target element."},"name":{"type":"string","description":"Accessible name when using role or label locators."},"label":{"type":"string","description":"Label text of a form field."},"placeholder":{"type":"string","description":"Placeholder text of an input."},"x":{"type":"number","description":"Viewport X coordinate in pixels."},"y":{"type":"number","description":"Viewport Y coordinate in pixels."},"value":{"type":"string","description":"Value to fill."},"checked":{"type":"boolean","description":"Checked state for checkbox/radio."},"option_label":{"type":"string","description":"Select option label."},"option_value":{"type":"string","description":"Select option value."},"option_index":{"type":"integer","description":"Select option index."},"values":{"type":"array","items":{"type":"string"},"description":"Multiple select values."}},"description":"Fields to fill; each entry has a locator plus value/checked/select option."},"description":"Array of field specs."},"selector":{"type":"string","description":"Single-field shorthand selector."},"label":{"type":"string","description":"Single-field shorthand label."},"placeholder":{"type":"string","description":"Single-field shorthand placeholder."},"name":{"type":"string","description":"Single-field shorthand field name."},"value":{"type":"string","description":"Value to fill (single-field shorthand)."},"checked":{"type":"boolean","description":"Checked state for checkbox/radio (single-field shorthand)."},"option_label":{"type":"string","description":"Select option label (single-field shorthand)."},"option_value":{"type":"string","description":"Select option value (single-field shorthand)."},"option_index":{"type":"integer","description":"Select option index (single-field shorthand)."},"values":{"type":"array","items":{"type":"string"},"description":"Multiple select values (single-field shorthand)."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_submit_form", "Submit a form by clicking its submit button or calling requestSubmit. Non-search forms require explicit user confirmation; reports missing required fields first.", json!({"form_selector":{"type":"string","description":"CSS selector for the form."},"selector":{"type":"string","description":"Form CSS selector alias."},"button":{"type":"string","description":"Submit button text or selector hint."},"button_text":{"type":"string","description":"Alias for button."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_upload_file", "Set files on an <input type=file> via CDP. Paths must be inside the project, configured upload directories, or the download root; outside paths require explicit confirmation.", json!({"path":{"type":"string","description":"Single file path to upload."},"file":{"type":"string","description":"Alias for path."},"paths":{"type":"array","items":{"type":"string"},"description":"Multiple file paths to upload."},"files":{"type":"array","items":{"type":"string"},"description":"Alias for paths."},"selector":{"type":"string","description":"CSS selector for the file input or its container."},"label":{"type":"string","description":"Label matching the file input."},"name":{"type":"string","description":"Name/id substring matching the file input."},"text":{"type":"string","description":"Visible text matching the upload control."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_download", "Download a URL or click a download link/button into an approved directory (project, configured download root). Outside paths require confirmation; waits for completion and reports the saved path/size.", json!({"url":{"type":"string","description":"Direct URL to download."},"href":{"type":"string","description":"Alias for url."},"selector":{"type":"string","description":"Download link/button CSS selector."},"text":{"type":"string","description":"Download link/button visible text."},"role":{"type":"string","description":"Download control ARIA role."},"name":{"type":"string","description":"Download control accessible name."},"label":{"type":"string","description":"Download control label."},"placeholder":{"type":"string","description":"Download control placeholder."},"index":{"type":"integer","description":"Target index.","minimum":0},"x":{"type":"number","description":"Target X coordinate."},"y":{"type":"number","description":"Target Y coordinate."},"path":{"type":"string","description":"Destination file or directory path inside approved roots."},"filename":{"type":"string","description":"Optional output filename."},"timeout_ms":{"type":"integer","description":"Download timeout in milliseconds."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_downloads", "List downloads tracked by the current browser session with state, size and saved path.", json!({"limit":{"type":"integer","description":"Maximum downloads to return (1-200).","minimum":1,"maximum":200}}), &[]));
    out.push(tool("browser_screenshot", "Capture a PNG/JPEG screenshot of the viewport (or full page) and save it under the project media folder by default. Inline media marker is included so the screenshot renders in chat. Outside paths require confirmation.", json!({"full_page":{"type":"boolean","description":"Capture the full scrollable page."},"fullpage":{"type":"boolean","description":"Alias for full_page."},"format":{"type":"string","enum":["png","jpeg"],"description":"Image format (default png)."},"quality":{"type":"integer","description":"JPEG quality (1-100).","minimum":1,"maximum":100},"path":{"type":"string","description":"Output path (.png/.jpg) inside the project or approved location."},"filename":{"type":"string","description":"Alias for path."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_screenshot_element", "Capture a screenshot clipped to a target element (selector/text/role/coordinates) and return an inline media marker.", json!({"selector":{"type":"string","description":"CSS selector for the target element."},"index":{"type":"integer","description":"0-based element index for locator results."},"text":{"type":"string","description":"Visible text of the target element."},"exact":{"type":"boolean","description":"Require exact text match."},"role":{"type":"string","description":"ARIA role of the target element."},"name":{"type":"string","description":"Accessible name when using role or label locators."},"label":{"type":"string","description":"Label text of a form field."},"placeholder":{"type":"string","description":"Placeholder text of an input."},"x":{"type":"number","description":"Viewport X coordinate in pixels."},"y":{"type":"number","description":"Viewport Y coordinate in pixels."},"format":{"type":"string","enum":["png","jpeg"],"description":"Image format (default png)."},"quality":{"type":"integer","description":"JPEG quality (1-100).","minimum":1,"maximum":100},"path":{"type":"string","description":"Output path inside the project or approved location."},"filename":{"type":"string","description":"Alias for path."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_analyze_screenshot", "Capture the page or a target element and analyze the screenshot with the current vision-capable model. Requires Vision enabled on the active model; never guesses visual content. Saves the image and includes an inline marker.", json!({"selector":{"type":"string","description":"CSS selector for the target element."},"index":{"type":"integer","description":"0-based element index for locator results."},"text":{"type":"string","description":"Visible text of the target element."},"exact":{"type":"boolean","description":"Require exact text match."},"role":{"type":"string","description":"ARIA role of the target element."},"name":{"type":"string","description":"Accessible name when using role or label locators."},"label":{"type":"string","description":"Label text of a form field."},"placeholder":{"type":"string","description":"Placeholder text of an input."},"x":{"type":"number","description":"Viewport X coordinate in pixels."},"y":{"type":"number","description":"Viewport Y coordinate in pixels."},"prompt":{"type":"string","description":"What to analyze in the screenshot."},"question":{"type":"string","description":"Alias for prompt."},"focus":{"type":"string","description":"Alias for prompt."},"detail":{"type":"string","enum":["low","high","auto"],"description":"Vision detail level."},"max_dim":{"type":"integer","description":"Maximum image dimension sent to the model (256-4096).","minimum":256,"maximum":4096},"full_page":{"type":"boolean","description":"Capture the full page."},"format":{"type":"string","enum":["png","jpeg"],"description":"Image format (default png)."},"quality":{"type":"integer","description":"JPEG quality (1-100).","minimum":1,"maximum":100},"path":{"type":"string","description":"Output path inside the project or approved location."},"filename":{"type":"string","description":"Alias for path."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool(
        "browser_tabs",
        "List open tabs with ids, titles, URLs, active state and count.",
        json!({}),
        &[],
    ));
    out.push(tool("browser_tab_new", "Open a new tab, optionally at a URL, and make it active when requested.", json!({"url":{"type":"string","description":"Initial URL (default about:blank)."},"active":{"type":"boolean","description":"Make the new tab active (default true)."}}), &[]));
    out.push(tool("browser_tab_switch", "Switch the active tab by tab_id or 1-based index.", json!({"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."},"index":{"type":"integer","description":"1-based tab index.","minimum":1}}), &[]));
    out.push(tool("browser_tab_close", "Close a tab by tab_id or 1-based index and return the remaining active tab.", json!({"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."},"index":{"type":"integer","description":"1-based tab index.","minimum":1}}), &[]));
    out.push(tool(
        "browser_window_new",
        "Open a new browser window containing a tab at an optional URL.",
        json!({"url":{"type":"string","description":"Initial URL (default about:blank)."},"active":{"type":"boolean","description":"Make the new window/tab active (default true)."}}),
        &[],
    ));
    out.push(tool("browser_window_resize", "Resize or change the state of the window containing a tab (headed browsers).", json!({"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."},"index":{"type":"integer","description":"1-based tab index.","minimum":1},"width":{"type":"integer","description":"Window width in pixels (200-3840).","minimum":200,"maximum":3840},"height":{"type":"integer","description":"Window height in pixels (200-2160).","minimum":200,"maximum":2160},"state":{"type":"string","enum":["normal","minimized","maximized","fullscreen"],"description":"Window state."}}), &[]));
    out.push(tool("browser_cookies_get", "List cookies for specific URLs/domains or the whole profile. Cookie values are always masked and never returned.", json!({"url":{"type":"string","description":"Single URL or site to read cookies for."},"urls":{"type":"array","items":{"type":"string"},"description":"URLs to read cookies for."},"site":{"type":"string","description":"Alias for url."},"domain":{"type":"string","description":"Domain filter."},"host":{"type":"string","description":"Alias for domain."},"name":{"type":"string","description":"Cookie name filter."},"names":{"type":"array","items":{"type":"string"},"description":"Cookie name filters."},"limit":{"type":"integer","description":"Maximum cookies to return (1-1000).","minimum":1,"maximum":1000},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_cookies_set", "Set one or more cookies in the browser profile. Cookie values are never echoed in output.", json!({"cookies":{"type":"array","items":{"type":"object","properties":{"name":{"type":"string"},"value":{"type":"string"},"url":{"type":"string"},"site":{"type":"string"},"domain":{"type":"string"},"path":{"type":"string"},"secure":{"type":"boolean"},"http_only":{"type":"boolean"},"httpOnly":{"type":"boolean"},"same_site":{"type":"string"},"sameSite":{"type":"string"},"expires":{"type":"number","description":""},"days":{"type":"number","description":""},"max_age":{"type":"number","description":""}},"required":["name","value"]},"description":"Cookies to set."},"name":{"type":"string","description":"Cookie name (single-cookie shorthand)."},"value":{"type":"string","description":"Cookie value (single-cookie shorthand)."},"url":{"type":"string","description":"Cookie URL/origin."},"site":{"type":"string","description":"Alias for url."},"domain":{"type":"string","description":"Cookie domain."},"path":{"type":"string","description":"Cookie path."},"secure":{"type":"boolean","description":"Secure flag."},"http_only":{"type":"boolean","description":"HttpOnly flag."},"httpOnly":{"type":"boolean","description":"Alias for http_only."},"same_site":{"type":"string","description":"SameSite: Strict, Lax or None."},"sameSite":{"type":"string","description":"Alias for same_site."},"expires":{"type":"number","description":"Expiry Unix timestamp."},"days":{"type":"number","description":"Expiry in days from now."},"max_age":{"type":"number","description":"Max age in seconds."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_cookies_clear", "Delete cookies for a site/domain/name or all cookies in the profile. Always requires explicit user confirmation.", json!({"name":{"type":"string","description":"Cookie name to delete."},"url":{"type":"string","description":"URL/site filter."},"site":{"type":"string","description":"Alias for url."},"domain":{"type":"string","description":"Domain filter."},"path":{"type":"string","description":"Path filter."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_storage_get", "Read localStorage/sessionStorage for the current page. Sensitive keys (tokens, passwords, etc.) are masked.", json!({"type":{"type":"string","enum":["local","session","both"],"description":"Storage type (default both)."},"session":{"type":"boolean","description":"Include sessionStorage only."},"local":{"type":"boolean","description":"Include localStorage only."},"prefix":{"type":"string","description":"Key prefix filter."},"keys":{"type":"array","items":{"type":"string"},"description":"Specific keys to return."},"key":{"type":"string","description":"Single key filter."},"limit":{"type":"integer","description":"Maximum entries (1-2000).","minimum":1,"maximum":2000},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_storage_set", "Write or remove localStorage/sessionStorage items. Clearing keys or removing values requires explicit user confirmation.", json!({"type":{"type":"string","enum":["local","session"],"description":"Storage type (default local)."},"session":{"type":"boolean","description":"Use sessionStorage."},"local":{"type":"boolean","description":"Use localStorage."},"key":{"type":"string","description":"Single key to set."},"value":{"type":"string","description":"Value for single key."},"items":{"type":"object","description":"Map of key/value pairs to set."},"clear":{"type":"boolean","description":"Clear the selected storage (requires confirmation)."},"remove":{"type":"array","items":{"type":"string"},"description":"Keys to remove (requires confirmation)."},"remove_key":{"type":"string","description":"Single key to remove."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_session_save", "Save cookies, tabs/URLs and site storage to a restricted 0600 session file for later restoration. Secret values stay inside the session file and are never returned. Defaults to the browser sessions directory.", json!({"name":{"type":"string","description":"Session name."},"path":{"type":"string","description":"Optional explicit path inside the profile/project (outside needs confirmation)."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_session_restore", "Restore cookies, tabs and site storage from a saved session file. Cookie values are never returned.", json!({"name":{"type":"string","description":"Session name."},"path":{"type":"string","description":"Optional explicit path to a session file."},"cookies":{"type":"boolean","description":"Restore cookies (default true)."},"tabs":{"type":"boolean","description":"Restore tabs (default true)."},"storage":{"type":"boolean","description":"Restore site storage (default true)."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_clear_data", "Delete cookies, cache, local/session storage, IndexedDB, service workers or history for an origin or the whole profile. Always requires explicit user confirmation.", json!({"types":{"type":"array","items":{"type":"string"},"description":"Data types: cookies, cache, local_storage, session_storage, indexeddb, service_workers, history, all."},"type":{"type":"string","description":"Single data type alias."},"origin":{"type":"string","description":"Origin/URL scope; omit for all sites."},"url":{"type":"string","description":"Alias for origin."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_console", "Read console messages captured for the selected tab, with optional type filter and clear.", json!({"type":{"type":"string","description":"Console type filter such as error, warning, log."},"limit":{"type":"integer","description":"Maximum entries (1-500).","minimum":1,"maximum":500},"clear":{"type":"boolean","description":"Clear captured messages after reading."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_errors", "Read uncaught page/script errors and crash state for the selected tab.", json!({"limit":{"type":"integer","description":"Maximum errors (1-300).","minimum":1,"maximum":300},"clear":{"type":"boolean","description":"Clear captured errors after reading."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_network", "Read tracked network requests for the selected tab (URLs are redacted) with filters for URL substring, method, resource type, status range and failures.", json!({"url_contains":{"type":"string","description":"Substring match on request URL."},"method":{"type":"string","description":"HTTP method filter."},"resource_type":{"type":"string","description":"Resource type filter."},"status_min":{"type":"integer","description":"Minimum status code.","minimum":0,"maximum":999},"status_max":{"type":"integer","description":"Maximum status code.","minimum":0,"maximum":999},"failed_only":{"type":"boolean","description":"Only failed requests or status >= 400."},"limit":{"type":"integer","description":"Maximum requests (1-300).","minimum":1,"maximum":300},"clear":{"type":"boolean","description":"Clear captured requests after reading."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_dialogs", "Show whether a JavaScript dialog (alert/confirm/prompt/beforeunload) is pending on the tab.", json!({"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_handle_dialog", "Accept or dismiss a pending JavaScript dialog, optionally supplying prompt text.", json!({"accept":{"type":"boolean","description":"Accept the dialog (default true); false dismisses it."},"prompt_text":{"type":"string","description":"Text for a prompt dialog."},"text":{"type":"string","description":"Alias for prompt_text."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_verification_status", "Report whether a CAPTCHA, Cloudflare/access challenge, OTP or login verification is pending and how the user can complete it manually.", json!({"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_verification_resume", "Resume automation only after the user completes a human-verification challenge in the real browser window. Shows a confirmation card and re-checks the page; never solves or bypasses CAPTCHAs. Set headed=true to restart a headless browser with a visible window first.", json!({"headed":{"type":"boolean","description":"Restart in headed mode so the user can complete verification."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_set_viewport", "Set the viewport dimensions, device scale factor and mobile/touch emulation for existing and new tabs.", json!({"width":{"type":"integer","description":"Viewport width (200-3840).","minimum":200,"maximum":3840},"height":{"type":"integer","description":"Viewport height (200-2160).","minimum":200,"maximum":2160},"device_scale_factor":{"type":"number","description":"Device scale factor (0.25-4)."},"mobile":{"type":"boolean","description":"Enable mobile/touch emulation."}}), &[]));
    out.push(tool("browser_set_user_agent", "Override the user agent for all tabs or reset it to the browser default.", json!({"user_agent":{"type":"string","description":"User agent string."},"userAgent":{"type":"string","description":"Alias for user_agent."},"ua":{"type":"string","description":"Alias for user_agent."},"reset":{"type":"boolean","description":"Reset to the default user agent."}}), &[]));
    out.push(tool("browser_emulate_media", "Emulate print/screen media and CSS media features (color scheme, reduced motion, forced colors, contrast, color gamut).", json!({"media":{"type":"string","enum":["screen","print"],"description":"Media type (default screen)."},"color_scheme":{"type":"string","enum":["light","dark"],"description":"prefers-color-scheme."},"reduced_motion":{"type":"string","enum":["reduce","no-preference"],"description":"prefers-reduced-motion."},"forced_colors":{"type":"string","enum":["active","none"],"description":"forced-colors."},"contrast":{"type":"string","enum":["more","less","no-preference","custom"],"description":"prefers-contrast."},"color_gamut":{"type":"string","enum":["srgb","p3","rec2020"],"description":"color-gamut."}}), &[]));
    out.push(tool("browser_performance", "Return navigation timing and performance metrics for the selected tab.", json!({"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    // Extended browser surface.
    out.push(tool("browser_restart", "Restart the Chromium process while preserving open tabs and the persistent profile. Optionally switch headless mode.", json!({"headless":{"type":"boolean","description":"Launch a visible window when false; keeps the current mode when omitted."}}), &[]));
    out.push(tool("browser_get_info", "Alias of browser_status: report browser availability, running state, executable, profile, tabs, viewport, zoom, download/upload rules and any pending human-verification challenge.", json!({}), &[]));
    out.push(tool("browser_set_zoom", "Set the page zoom factor (0.25-5) applied to all tabs and new tabs.", json!({"zoom":{"type":"number","description":"Zoom factor between 0.25 and 5.","minimum":0.25,"maximum":5},"level":{"type":"number","description":"Alias for zoom."},"factor":{"type":"number","description":"Alias for zoom."}}), &[]));
    out.push(tool("browser_wait_for_load", "Wait until the page reaches a load state (default complete).", json!({"load_state":{"type":"string","enum":["load","domcontentloaded","interactive","complete","networkidle"],"description":"Load state to wait for (default complete)."},"network_idle":{"type":"boolean","description":"Also wait for network activity to settle."},"timeout_ms":{"type":"integer","description":"Timeout in milliseconds."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_open", "Alias of browser_navigate: open a URL in the current or selected tab and report page state.", json!({"url":{"type":"string","description":"HTTP(S) URL or approved project file:// URL."},"href":{"type":"string","description":"Alias for url."},"wait_until":{"type":"string","enum":["load","domcontentloaded","networkidle","commit"],"description":"Load condition to wait for (default load)."},"timeout_ms":{"type":"integer","description":"Navigation timeout in milliseconds."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_go_to_url", "Alias of browser_navigate: navigate the current or selected tab to a URL.", json!({"url":{"type":"string","description":"HTTP(S) URL or approved project file:// URL."},"href":{"type":"string","description":"Alias for url."},"wait_until":{"type":"string","enum":["load","domcontentloaded","networkidle","commit"],"description":"Load condition to wait for (default load)."},"timeout_ms":{"type":"integer","description":"Navigation timeout in milliseconds."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_get_url", "Return the current URL and title of the selected tab.", json!({"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_get_title", "Return the current page title and URL of the selected tab.", json!({"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_get_history", "Return the navigation history of the selected tab (CDP history plus recorded tool navigations).", json!({"limit":{"type":"integer","description":"Maximum history entries to return (1-300).","minimum":1,"maximum":300},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_move_mouse", "Alias of browser_mouse_move: move the mouse pointer to viewport coordinates.", json!({"x":{"type":"number","description":"Viewport X coordinate."},"y":{"type":"number","description":"Viewport Y coordinate."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &["x", "y"]));
    out.push(tool("browser_drag_and_drop", "Alias of browser_drag: drag from a source element/point to a destination element/point.", json!({"from_selector":{"type":"string","description":"Source CSS selector."},"from_text":{"type":"string","description":"Source visible text."},"from_x":{"type":"number","description":"Source X coordinate."},"from_y":{"type":"number","description":"Source Y coordinate."},"to_selector":{"type":"string","description":"Destination CSS selector."},"to_text":{"type":"string","description":"Destination visible text."},"to_x":{"type":"number","description":"Destination X coordinate."},"to_y":{"type":"number","description":"Destination Y coordinate."},"steps":{"type":"integer","description":"Interpolation steps (2-60).","minimum":2,"maximum":60},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_scroll_to_element", "Scroll a target element into view and report its rect and the resulting scroll metrics.", json!({"selector":{"type":"string","description":"CSS selector for the target element."},"index":{"type":"integer","description":"0-based element index for locator results."},"text":{"type":"string","description":"Visible text of the target element."},"exact":{"type":"boolean","description":"Require exact text match."},"role":{"type":"string","description":"ARIA role of the target element."},"name":{"type":"string","description":"Accessible name when using role or label locators."},"label":{"type":"string","description":"Label text of a form field."},"placeholder":{"type":"string","description":"Placeholder text of an input."},"x":{"type":"number","description":"Viewport X coordinate in pixels."},"y":{"type":"number","description":"Viewport Y coordinate in pixels."},"align":{"type":"string","description":"Scroll alignment: start, center or end (default center)."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_key_combination", "Press a key or key combination (Enter, Tab, Escape, ArrowDown, Control+A, etc.). Enter that submits a non-search form requires confirmation.", json!({"key":{"type":"string","description":"Key or combo, for example Enter or Control+A."},"combo":{"type":"string","description":"Alias for key."},"combination":{"type":"string","description":"Alias for key."},"keys":{"type":"string","description":"Alias for key."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_clear_input", "Clear the current value of a text input, textarea or contenteditable field without exposing its value.", json!({"selector":{"type":"string","description":"Target CSS selector."},"index":{"type":"integer","description":"Target index from snapshot/query."},"role":{"type":"string","description":"Target ARIA role."},"role_name":{"type":"string","description":"Accessible name when using role."},"label":{"type":"string","description":"Target label."},"placeholder":{"type":"string","description":"Target placeholder."},"name":{"type":"string","description":"Target field name."},"x":{"type":"number","description":"Target X coordinate."},"y":{"type":"number","description":"Target Y coordinate."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_focus", "Focus a target element and dispatch focus events.", json!({"selector":{"type":"string","description":"CSS selector for the target element."},"index":{"type":"integer","description":"0-based element index for locator results."},"text":{"type":"string","description":"Visible text of the target element."},"exact":{"type":"boolean","description":"Require exact text match."},"role":{"type":"string","description":"ARIA role of the target element."},"name":{"type":"string","description":"Accessible name when using role or label locators."},"label":{"type":"string","description":"Label text of a form field."},"placeholder":{"type":"string","description":"Placeholder text of an input."},"x":{"type":"number","description":"Viewport X coordinate in pixels."},"y":{"type":"number","description":"Viewport Y coordinate in pixels."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_blur", "Remove focus from a target element and dispatch blur events.", json!({"selector":{"type":"string","description":"CSS selector for the target element."},"index":{"type":"integer","description":"0-based element index for locator results."},"text":{"type":"string","description":"Visible text of the target element."},"exact":{"type":"boolean","description":"Require exact text match."},"role":{"type":"string","description":"ARIA role of the target element."},"name":{"type":"string","description":"Accessible name when using role or label locators."},"label":{"type":"string","description":"Label text of a form field."},"placeholder":{"type":"string","description":"Placeholder text of an input."},"x":{"type":"number","description":"Viewport X coordinate in pixels."},"y":{"type":"number","description":"Viewport Y coordinate in pixels."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_get_page_text", "Alias of browser_get_text: get visible text from the page or a selector with secrets redacted.", json!({"selector":{"type":"string","description":"CSS selector; defaults to body."},"max_chars":{"type":"integer","description":"Maximum characters to return (100-200000).","minimum":100,"maximum":200000},"include_hidden":{"type":"boolean","description":"Include hidden element text."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_get_page_html", "Alias of browser_get_html: get outer/inner HTML of the page or a selector with secrets redacted.", json!({"selector":{"type":"string","description":"CSS selector; defaults to html."},"outer":{"type":"boolean","description":"Return outerHTML (default true) or innerHTML."},"max_chars":{"type":"integer","description":"Maximum characters to return (200-300000).","minimum":200,"maximum":300000},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_get_accessibility_tree", "Return the page accessibility tree (roles, names, descriptions) via CDP. Sensitive field values are masked.", json!({"limit":{"type":"integer","description":"Maximum nodes to return (1-2000).","minimum":1,"maximum":2000},"include_ignored":{"type":"boolean","description":"Include ignored nodes (default false)."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_find_element", "Find the first (or best) matching element by selector, visible text or ARIA role and return its full metadata.", json!({"selector":{"type":"string","description":"CSS selector."},"text":{"type":"string","description":"Visible text to match."},"exact":{"type":"boolean","description":"Require exact text match (default true)."},"role":{"type":"string","description":"ARIA role or tag to match."},"name":{"type":"string","description":"Accessible name filter when using role."},"limit":{"type":"integer","description":"Maximum matches (1-200).","minimum":1,"maximum":200},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_get_element_info", "Return combined metadata, field info, attributes, computed styles and geometry for a target element. Secret-like values are redacted.", json!({"selector":{"type":"string","description":"CSS selector for the target element."},"index":{"type":"integer","description":"0-based element index for locator results."},"text":{"type":"string","description":"Visible text of the target element."},"exact":{"type":"boolean","description":"Require exact text match."},"role":{"type":"string","description":"ARIA role of the target element."},"name":{"type":"string","description":"Accessible name when using role or label locators."},"label":{"type":"string","description":"Label text of a form field."},"placeholder":{"type":"string","description":"Placeholder text of an input."},"x":{"type":"number","description":"Viewport X coordinate in pixels."},"y":{"type":"number","description":"Viewport Y coordinate in pixels."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_get_element_attributes", "Alias of browser_get_attributes: return attributes, computed styles, geometry, visibility and form metadata for a target element.", json!({"selector":{"type":"string","description":"CSS selector for the target element."},"index":{"type":"integer","description":"0-based element index for locator results."},"text":{"type":"string","description":"Visible text of the target element."},"exact":{"type":"boolean","description":"Require exact text match."},"role":{"type":"string","description":"ARIA role of the target element."},"name":{"type":"string","description":"Accessible name when using role or label locators."},"label":{"type":"string","description":"Label text of a form field."},"placeholder":{"type":"string","description":"Placeholder text of an input."},"x":{"type":"number","description":"Viewport X coordinate in pixels."},"y":{"type":"number","description":"Viewport Y coordinate in pixels."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_get_links", "List links on the page with text, href, target, rel and geometry.", json!({"limit":{"type":"integer","description":"Maximum links to return (1-500).","minimum":1,"maximum":500},"visible_only":{"type":"boolean","description":"Only return visible links (default true)."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_get_images", "List images on the page with src, alt, dimensions and load state.", json!({"limit":{"type":"integer","description":"Maximum images to return (1-500).","minimum":1,"maximum":500},"visible_only":{"type":"boolean","description":"Only return visible images (default true)."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_get_tables", "List tables on the page with headers, row/column counts and a sample of rows.", json!({"limit":{"type":"integer","description":"Maximum tables to return (1-100).","minimum":1,"maximum":100},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_get_metadata", "Return page metadata: title, description, canonical, robots, viewport, meta tags, icons and JSON-LD.", json!({"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_extract_data", "Extract structured content (headings, paragraphs, lists, tables, links, images, meta, JSON-LD) from the page or a selector.", json!({"selector":{"type":"string","description":"CSS selector for the content root; defaults to the whole page."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_extract_structured_data", "Extract JSON-LD, microdata, OpenGraph and Twitter metadata from the page.", json!({"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_get_search_results", "Alias of browser_search: search Bing (default), DuckDuckGo or Google in Chromium and extract results.", json!({"query":{"type":"string","description":"Search query."},"q":{"type":"string","description":"Alias for query."},"queries":{"type":"array","items":{"type":"string"},"description":"Multiple queries executed sequentially (max 10)."},"limit":{"type":"integer","description":"Maximum results per page (1-30).","minimum":1,"maximum":30},"engine":{"type":"string","enum":["bing","duckduckgo","google"],"description":"Search engine (default bing)."},"timeout_ms":{"type":"integer","description":"Timeout in milliseconds."},"new_tab":{"type":"boolean","description":"Run the search in a new tab."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_extract_search_links", "Run a search (or reuse the active one) and return the result links with titles, URLs and snippets.", json!({"query":{"type":"string","description":"Search query; when omitted the current search results page is reused."},"limit":{"type":"integer","description":"Maximum links to return (1-100).","minimum":1,"maximum":100},"engine":{"type":"string","enum":["bing","duckduckgo","google"],"description":"Search engine (default bing)."},"timeout_ms":{"type":"integer","description":"Timeout in milliseconds."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_next_results_page", "Alias of browser_search_next: open the next results page for the active search.", json!({"limit":{"type":"integer","description":"Maximum results to extract (1-30).","minimum":1,"maximum":30},"timeout_ms":{"type":"integer","description":"Timeout in milliseconds."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_prev_results_page", "Alias of browser_search_prev: open the previous results page for the active search.", json!({"limit":{"type":"integer","description":"Maximum results to extract (1-30).","minimum":1,"maximum":30},"timeout_ms":{"type":"integer","description":"Timeout in milliseconds."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_open_search_result", "Alias of browser_open_result: open one result from the active search by rank/index or an explicit URL.", json!({"rank":{"type":"integer","description":"1-based result rank from the last search.","minimum":1},"index":{"type":"integer","description":"0-based result index from the last search.","minimum":0},"url":{"type":"string","description":"Explicit result URL to open instead of using stored results."},"href":{"type":"string","description":"Alias for url."},"new_tab":{"type":"boolean","description":"Open in a new tab instead of navigating the current tab."},"active":{"type":"boolean","description":"Make the new tab active (default true)."},"timeout_ms":{"type":"integer","description":"Navigation timeout in milliseconds."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_check_checkbox", "Check a checkbox (or checkbox/switch role) with real input and verify the state. Consequential controls require confirmation.", json!({"selector":{"type":"string","description":"CSS selector for the checkbox."},"index":{"type":"integer","description":"0-based element index for locator results."},"text":{"type":"string","description":"Visible text of the target element."},"exact":{"type":"boolean","description":"Require exact text match."},"role":{"type":"string","description":"ARIA role of the target element."},"name":{"type":"string","description":"Accessible name when using role or label locators."},"label":{"type":"string","description":"Label text of the checkbox."},"placeholder":{"type":"string","description":"Placeholder text."},"x":{"type":"number","description":"Viewport X coordinate in pixels."},"y":{"type":"number","description":"Viewport Y coordinate in pixels."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_uncheck_checkbox", "Uncheck a checkbox (or checkbox/switch role) with real input and verify the state.", json!({"selector":{"type":"string","description":"CSS selector for the checkbox."},"index":{"type":"integer","description":"0-based element index for locator results."},"text":{"type":"string","description":"Visible text of the target element."},"exact":{"type":"boolean","description":"Require exact text match."},"role":{"type":"string","description":"ARIA role of the target element."},"name":{"type":"string","description":"Accessible name when using role or label locators."},"label":{"type":"string","description":"Label text of the checkbox."},"placeholder":{"type":"string","description":"Placeholder text."},"x":{"type":"number","description":"Viewport X coordinate in pixels."},"y":{"type":"number","description":"Viewport Y coordinate in pixels."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_select_radio", "Select a radio button by target or by radio group name plus value/label, and verify it is checked.", json!({"selector":{"type":"string","description":"CSS selector for the radio button."},"index":{"type":"integer","description":"0-based element index for locator results."},"text":{"type":"string","description":"Visible text of the target element."},"exact":{"type":"boolean","description":"Require exact text match."},"role":{"type":"string","description":"ARIA role of the target element."},"name":{"type":"string","description":"Radio group name or accessible name."},"label":{"type":"string","description":"Label text of the radio button."},"placeholder":{"type":"string","description":"Placeholder text."},"value":{"type":"string","description":"Radio value to select within the group."},"x":{"type":"number","description":"Viewport X coordinate in pixels."},"y":{"type":"number","description":"Viewport Y coordinate in pixels."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_download_file", "Alias of browser_download: download a URL or click a download control into an approved directory.", json!({"url":{"type":"string","description":"Direct URL to download."},"href":{"type":"string","description":"Alias for url."},"selector":{"type":"string","description":"Download link/button CSS selector."},"text":{"type":"string","description":"Download link/button visible text."},"role":{"type":"string","description":"Download control ARIA role."},"name":{"type":"string","description":"Download control accessible name."},"label":{"type":"string","description":"Download control label."},"placeholder":{"type":"string","description":"Download control placeholder."},"index":{"type":"integer","description":"Target index.","minimum":0},"x":{"type":"number","description":"Target X coordinate."},"y":{"type":"number","description":"Target Y coordinate."},"path":{"type":"string","description":"Destination file or directory path inside approved roots."},"filename":{"type":"string","description":"Optional output filename."},"timeout_ms":{"type":"integer","description":"Download timeout in milliseconds."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_get_downloads", "Alias of browser_downloads: list downloads tracked by the current browser session.", json!({"limit":{"type":"integer","description":"Maximum downloads to return (1-200).","minimum":1,"maximum":200}}), &[]));
    out.push(tool("browser_wait_for_download", "Wait for a download to start and complete, optionally filtering by id, URL substring or filename.", json!({"download_id":{"type":"string","description":"Specific download id to wait for."},"url_contains":{"type":"string","description":"Substring match on the download URL."},"filename":{"type":"string","description":"Expected/suggested filename."},"timeout_ms":{"type":"integer","description":"Timeout in milliseconds."}}), &[]));
    out.push(tool("browser_print_page", "Render the page to PDF via CDP and save it under the project media folder or an approved location. Outside paths require confirmation.", json!({"path":{"type":"string","description":"Output .pdf path inside the project or approved location."},"filename":{"type":"string","description":"Alias for path."},"landscape":{"type":"boolean","description":"Landscape orientation."},"print_background":{"type":"boolean","description":"Print background graphics (default true)."},"prefer_css_page_size":{"type":"boolean","description":"Prefer CSS page size."},"scale":{"type":"number","description":"Scale factor (0.1-2)."},"paper_width":{"type":"number","description":"Paper width in inches."},"paper_height":{"type":"number","description":"Paper height in inches."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_save_page", "Save the current page HTML to a file under the project media folder or an approved location. Outside paths require confirmation.", json!({"path":{"type":"string","description":"Output .html path inside the project or approved location."},"filename":{"type":"string","description":"Alias for path."},"selector":{"type":"string","description":"CSS selector to save a subtree instead of the whole document."},"outer":{"type":"boolean","description":"Save outerHTML (default true) or innerHTML."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_screenshot_full_page", "Capture a full-page screenshot and save it under the project media folder with an inline media marker.", json!({"format":{"type":"string","enum":["png","jpeg"],"description":"Image format (default png)."},"quality":{"type":"integer","description":"JPEG quality (1-100).","minimum":1,"maximum":100},"path":{"type":"string","description":"Output path (.png/.jpg) inside the project or approved location."},"filename":{"type":"string","description":"Alias for path."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_get_visible_elements", "List visible interactive elements with indices, selectors, roles, labels, rects and sensitivity flags.", json!({"limit":{"type":"integer","description":"Maximum elements to return (1-400).","minimum":1,"maximum":400},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_inspect_visual_layout", "Return viewport, scroll, layout metrics plus landmark and heading positions for visual layout analysis.", json!({"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_compare_screenshots", "Compare two saved screenshot/image files pixel-by-pixel and report changed pixels, percent changed and max/average channel difference. Paths are restricted to the project and app data directories.", json!({"path_a":{"type":"string","description":"First image path."},"before":{"type":"string","description":"Alias for path_a."},"left":{"type":"string","description":"Alias for path_a."},"first":{"type":"string","description":"Alias for path_a."},"a":{"type":"string","description":"Alias for path_a."},"path_b":{"type":"string","description":"Second image path."},"after":{"type":"string","description":"Alias for path_b."},"right":{"type":"string","description":"Alias for path_b."},"second":{"type":"string","description":"Alias for path_b."},"b":{"type":"string","description":"Alias for path_b."},"threshold":{"type":"integer","description":"Per-channel difference threshold (0-255).","minimum":0,"maximum":255},"max_dim":{"type":"integer","description":"Maximum comparison dimension (256-4096).","minimum":256,"maximum":4096}}), &[]));
    out.push(tool("browser_new_tab", "Alias of browser_tab_new: open a new tab, optionally at a URL.", json!({"url":{"type":"string","description":"Initial URL (default about:blank)."},"active":{"type":"boolean","description":"Make the new tab active (default true)."}}), &[]));
    out.push(tool("browser_close_tab", "Alias of browser_tab_close: close a tab by tab_id or 1-based index.", json!({"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."},"index":{"type":"integer","description":"1-based tab index.","minimum":1}}), &[]));
    out.push(tool("browser_switch_tab", "Alias of browser_tab_switch: switch the active tab by tab_id or 1-based index.", json!({"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."},"index":{"type":"integer","description":"1-based tab index.","minimum":1}}), &[]));
    out.push(tool(
        "browser_list_tabs",
        "Alias of browser_tabs: list all tabs with ids, indices, URLs and titles.",
        json!({}),
        &[],
    ));
    out.push(tool("browser_duplicate_tab", "Open a new tab containing the same URL as the current (or selected) tab.", json!({"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_new_window", "Alias of browser_window_new: open a new browser window containing a tab at an optional URL.", json!({"url":{"type":"string","description":"Initial URL (default about:blank)."},"active":{"type":"boolean","description":"Make the new window/tab active (default true)."}}), &[]));
    out.push(tool("browser_close_window", "Close all tabs belonging to the selected tab's browser window, keeping at least one tab open.", json!({"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."},"index":{"type":"integer","description":"1-based tab index.","minimum":1}}), &[]));
    out.push(tool("browser_get_active_tab", "Return the currently active tab with its id, URL and title.", json!({"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_save_session", "Alias of browser_session_save: save cookies, tabs and site storage to a restricted 0600 session file.", json!({"name":{"type":"string","description":"Session name."},"path":{"type":"string","description":"Optional explicit path inside the profile/project (outside needs confirmation)."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_restore_session", "Alias of browser_session_restore: restore cookies, tabs and site storage from a saved session file.", json!({"name":{"type":"string","description":"Session name."},"path":{"type":"string","description":"Optional explicit path to a session file."},"cookies":{"type":"boolean","description":"Restore cookies (default true)."},"tabs":{"type":"boolean","description":"Restore tabs (default true)."},"storage":{"type":"boolean","description":"Restore site storage (default true)."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_clear_session", "Delete a saved browser session file. Always requires explicit user confirmation.", json!({"name":{"type":"string","description":"Session name."},"path":{"type":"string","description":"Optional explicit path to a session file."}}), &[]));
    out.push(tool("browser_get_cookies", "Alias of browser_cookies_get: list cookies for specific URLs/domains or the whole profile. Cookie values are always masked.", json!({"url":{"type":"string","description":"Single URL or site to read cookies for."},"urls":{"type":"array","items":{"type":"string"},"description":"URLs to read cookies for."},"site":{"type":"string","description":"Alias for url."},"domain":{"type":"string","description":"Domain filter."},"host":{"type":"string","description":"Alias for domain."},"name":{"type":"string","description":"Cookie name filter."},"names":{"type":"array","items":{"type":"string"},"description":"Cookie name filters."},"limit":{"type":"integer","description":"Maximum cookies to return (1-1000).","minimum":1,"maximum":1000},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_set_cookie", "Alias of browser_cookies_set: set one or more cookies in the browser profile. Cookie values are never echoed.", json!({"cookies":{"type":"array","items":{"type":"object","properties":{"name":{"type":"string"},"value":{"type":"string"},"url":{"type":"string"},"site":{"type":"string"},"domain":{"type":"string"},"path":{"type":"string"},"secure":{"type":"boolean"},"http_only":{"type":"boolean"},"httpOnly":{"type":"boolean"},"same_site":{"type":"string"},"sameSite":{"type":"string"},"expires":{"type":"number"},"days":{"type":"number"},"max_age":{"type":"number"}},"required":["name","value"]},"description":"Cookies to set."},"name":{"type":"string","description":"Cookie name (single-cookie shorthand)."},"value":{"type":"string","description":"Cookie value (single-cookie shorthand)."},"url":{"type":"string","description":"Cookie URL/origin."},"site":{"type":"string","description":"Alias for url."},"domain":{"type":"string","description":"Cookie domain."},"path":{"type":"string","description":"Cookie path."},"secure":{"type":"boolean","description":"Secure flag."},"http_only":{"type":"boolean","description":"HttpOnly flag."},"httpOnly":{"type":"boolean","description":"Alias for http_only."},"same_site":{"type":"string","description":"SameSite: Strict, Lax or None."},"sameSite":{"type":"string","description":"Alias for same_site."},"expires":{"type":"number","description":"Expiry Unix timestamp."},"days":{"type":"number","description":"Expiry in days from now."},"max_age":{"type":"number","description":"Max age in seconds."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_clear_cookies", "Alias of browser_cookies_clear: delete cookies for a site/domain/name or all cookies. Always requires confirmation.", json!({"name":{"type":"string","description":"Cookie name to delete."},"url":{"type":"string","description":"URL/site filter."},"site":{"type":"string","description":"Alias for url."},"domain":{"type":"string","description":"Domain filter."},"path":{"type":"string","description":"Path filter."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_get_local_storage", "Read localStorage for the current page. Sensitive keys are masked.", json!({"prefix":{"type":"string","description":"Key prefix filter."},"keys":{"type":"array","items":{"type":"string"},"description":"Specific keys to return."},"key":{"type":"string","description":"Single key filter."},"limit":{"type":"integer","description":"Maximum entries (1-2000).","minimum":1,"maximum":2000},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_get_session_storage", "Read sessionStorage for the current page. Sensitive keys are masked.", json!({"prefix":{"type":"string","description":"Key prefix filter."},"keys":{"type":"array","items":{"type":"string"},"description":"Specific keys to return."},"key":{"type":"string","description":"Single key filter."},"limit":{"type":"integer","description":"Maximum entries (1-2000).","minimum":1,"maximum":2000},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_wait_for_element", "Wait for a selector to reach a state (visible/attached/hidden/detached).", json!({"selector":{"type":"string","description":"CSS selector to wait for."},"state":{"type":"string","enum":["visible","attached","hidden","detached"],"description":"Expected selector state (default visible)."},"timeout_ms":{"type":"integer","description":"Timeout in milliseconds."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_wait_for_text", "Wait for text to appear (or disappear) on the page.", json!({"text":{"type":"string","description":"Text that must appear on the page."},"text_gone":{"type":"string","description":"Text that must disappear from the page."},"timeout_ms":{"type":"integer","description":"Timeout in milliseconds."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_wait_for_navigation", "Wait until the page navigates to a new URL or a URL containing the given substring.", json!({"url_contains":{"type":"string","description":"Substring expected in the new URL; when omitted any URL change matches."},"timeout_ms":{"type":"integer","description":"Timeout in milliseconds."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool(
        "browser_wait_for_popup",
        "Wait for a new tab/popup to open.",
        json!({"timeout_ms":{"type":"integer","description":"Timeout in milliseconds."}}),
        &[],
    ));
    out.push(tool("browser_accept_dialog", "Accept a pending JavaScript dialog, optionally supplying prompt text.", json!({"prompt_text":{"type":"string","description":"Text for a prompt dialog."},"text":{"type":"string","description":"Alias for prompt_text."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_dismiss_dialog", "Dismiss a pending JavaScript dialog.", json!({"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_get_console_logs", "Alias of browser_console: read console messages captured for the selected tab.", json!({"type":{"type":"string","description":"Console type filter such as error, warning, log."},"limit":{"type":"integer","description":"Maximum entries (1-500).","minimum":1,"maximum":500},"clear":{"type":"boolean","description":"Clear captured messages after reading."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_get_page_errors", "Alias of browser_errors: read uncaught page/script errors and crash state.", json!({"limit":{"type":"integer","description":"Maximum errors (1-300).","minimum":1,"maximum":300},"clear":{"type":"boolean","description":"Clear captured errors after reading."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_get_network_requests", "Alias of browser_network: read tracked network requests for the selected tab (URLs are redacted).", json!({"url_contains":{"type":"string","description":"Substring match on request URL."},"method":{"type":"string","description":"HTTP method filter."},"resource_type":{"type":"string","description":"Resource type filter."},"status_min":{"type":"integer","description":"Minimum status code.","minimum":0,"maximum":999},"status_max":{"type":"integer","description":"Maximum status code.","minimum":0,"maximum":999},"failed_only":{"type":"boolean","description":"Only failed requests or status >= 400."},"limit":{"type":"integer","description":"Maximum requests (1-300).","minimum":1,"maximum":300},"clear":{"type":"boolean","description":"Clear captured requests after reading."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_get_page_performance", "Alias of browser_performance: return navigation timing and performance metrics for the selected tab.", json!({"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
    out.push(tool("browser_evaluate_readonly", "Evaluate a read-only JavaScript expression. Mutating expressions (assignment, clicks, submissions, storage/cookie access, navigation, network calls) are rejected instead of executed; use browser_evaluate with confirmation for those.", json!({"expression":{"type":"string","description":"Read-only JavaScript expression."},"script":{"type":"string","description":"Alias for expression."},"tab_id":{"type":"string","description":"Optional tab id; defaults to the active tab."}}), &[]));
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
            | "android_apps"
            | "android_screen"
            | "android_input"
            | "android_ui"
            | "android_logs"
            | "android_device"
            | "android_test"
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
    fn catalog_lists_builtin_and_delegate_tools() {
        let entries = catalog();
        let names: Vec<&str> = entries
            .iter()
            .filter_map(|entry| entry.get("name"))
            .filter_map(Value::as_str)
            .collect();
        assert_eq!(names.len(), 204);
        assert!(names.contains(&"run_shell"));
        assert!(names.contains(&"delegate_task"));
        let shell = entries
            .iter()
            .find(|entry| entry.get("name").and_then(Value::as_str) == Some("run_shell"))
            .expect("run_shell catalog entry");
        assert!(shell
            .get("description")
            .and_then(Value::as_str)
            .is_some_and(|text| !text.is_empty()));
        let preview = entries
            .iter()
            .find(|entry| entry.get("name").and_then(Value::as_str) == Some("preview_app"))
            .expect("preview_app catalog entry");
        assert!(preview
            .get("description")
            .and_then(Value::as_str)
            .is_some_and(|text| text.contains("screenshot")));
    }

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
