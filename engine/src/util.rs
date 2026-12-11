use regex::Regex;
use serde_json::Value;
use std::path::{Component, Path, PathBuf};
use std::sync::OnceLock;

pub const SKIP_DIRS: &[&str] = &[
    "node_modules",
    ".git",
    ".hg",
    ".svn",
    "dist",
    "dist-server",
    "build",
    "coverage",
    ".next",
    ".nuxt",
    ".cache",
    "target",
    ".gradle",
];

pub fn s(v: &Value, key: &str) -> String {
    v.get(key).and_then(Value::as_str).unwrap_or("").to_string()
}

pub fn int(v: &Value, key: &str, fallback: i64, min: i64, max: i64) -> i64 {
    let n = match v.get(key) {
        Some(Value::Number(n)) => n.as_f64(),
        Some(Value::String(text)) => text.parse::<f64>().ok(),
        _ => None,
    };
    match n {
        Some(n) if n.is_finite() => (n.trunc() as i64).clamp(min, max),
        _ => fallback,
    }
}

pub fn bool_v(v: &Value, key: &str, fallback: bool) -> bool {
    v.get(key).and_then(Value::as_bool).unwrap_or(fallback)
}

pub fn truncate(text: &str, limit: usize) -> String {
    if text.chars().count() <= limit {
        return text.to_string();
    }
    let mut out: String = text.chars().take(limit).collect();
    out.push_str("\n[... output truncated]");
    out
}

pub fn is_binary(data: &[u8]) -> bool {
    data.iter().take(4096).any(|b| *b == 0)
}

pub fn strip_ansi(text: &str) -> String {
    static RE: OnceLock<Regex> = OnceLock::new();
    RE.get_or_init(|| {
        Regex::new(r"\x1b\][^\x07]*(?:\x07|\x1b\\)|\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b[@-_]").unwrap()
    })
    .replace_all(text, "")
    .to_string()
}

pub fn clean_relative(input: &str) -> String {
    static PLACEHOLDER: OnceLock<Regex> = OnceLock::new();
    let re = PLACEHOLDER.get_or_init(|| {
        Regex::new(r#"(?i)\$\{projectfolder\}|\$projectfolder\b|%24%7Bprojectfolder%7D"#).unwrap()
    });
    let mut rel = input.trim().to_string();
    if re.is_match(&rel) {
        rel = re.replace_all(&rel, "").to_string();
    }
    rel = rel.replace('\\', "/");
    while rel.contains("//") {
        rel = rel.replace("//", "/");
    }
    rel = rel
        .trim_start_matches("./")
        .trim_start_matches('/')
        .to_string();
    if rel.is_empty() {
        ".".to_string()
    } else {
        rel
    }
}

pub fn resolve_in_project(root: &str, rel: &str) -> Option<PathBuf> {
    if rel.contains('\0') {
        return None;
    }
    let raw = Path::new(rel);
    if raw.is_absolute() || rel.starts_with('~') {
        return None;
    }
    let cleaned = clean_relative(rel);
    if cleaned.contains('\0') {
        return None;
    }
    let root_abs = Path::new(root).canonicalize().ok()?;
    let candidate = root_abs.join(&cleaned);
    let mut depth = 0i32;
    for component in Path::new(&cleaned).components() {
        match component {
            Component::ParentDir => depth -= 1,
            Component::Normal(_) => depth += 1,
            Component::RootDir | Component::Prefix(_) => return None,
            Component::CurDir => {}
        }
        if depth < 0 {
            return None;
        }
    }
    let normalized = candidate
        .components()
        .fold(PathBuf::new(), |mut out, component| {
            match component {
                Component::ParentDir => {
                    out.pop();
                }
                Component::CurDir => {}
                other => out.push(other.as_os_str()),
            }
            out
        });
    if normalized != root_abs && !normalized.starts_with(&root_abs) {
        return None;
    }
    if normalized.exists() {
        let real = normalized.canonicalize().ok()?;
        if real != root_abs && !real.starts_with(&root_abs) {
            return None;
        }
    } else if let Some(parent) = normalized.parent() {
        if parent.exists() {
            let real = parent.canonicalize().ok()?;
            if real != root_abs && !real.starts_with(&root_abs) {
                return None;
            }
        }
    }
    Some(normalized)
}

pub fn rel_within(root: &str, abs: &Path) -> String {
    let root = Path::new(root);
    abs.strip_prefix(root)
        .unwrap_or(abs)
        .to_string_lossy()
        .replace('\\', "/")
}

pub fn blocked_command(command: &str, project_root: &str) -> Option<String> {
    let decoded = percent_decode(command);
    let cmd = decoded.split_whitespace().collect::<Vec<_>>().join(" ");
    let patterns: &[(&str, &str)] = &[
        (r#"\0"#, "NUL byte"),
        (
            r#"(?:^|[\s;&|()`'"=])\.\.(?:[/\\\s;&|)`'"]|$)"#,
            "parent-directory traversal",
        ),
        (
            r#"(?:^|[\s;&|()`'"])(?:~|\$HOME|\$\{HOME\})(?:[/\\\s;&|)`'"]|$)"#,
            "home-directory access",
        ),
        (r"\b(?:sudo|doas|su)\b", "privilege escalation"),
        (
            r"\b(?:mkfs(?:\.\w+)?|mount|umount|shutdown|reboot|halt|poweroff|init)\b",
            "system-level command",
        ),
        (r"\b(?:nc|ncat|netcat)\s+.*\s-l\b", "listening socket"),
        (r"\bchmod\s+(?:-R\s+)?777\s+\/(?:\s|$)", "host-wide chmod"),
        (
            r"\brm\s+(?:-[a-zA-Z]*[rf][a-zA-Z]*\s+)+(?:\/|~|\$HOME)(?:\s|$)",
            "destructive delete of root/home",
        ),
        (r":\(\)\s*\{\s*:\|:&\s*\};:", "fork bomb"),
        (
            r"\b(?:curl|wget)\b[^\n]*(?:localhost|127\.0\.0\.1|0\.0\.0\.0|\[::1\]|10\.\d+\.\d+\.\d+|192\.168\.\d+\.\d+|172\.(?:1[6-9]|2\d|3[01])\.\d+\.\d+)",
            "private-host request",
        ),
        (
            r"\b(?:cat|less|head|tail|grep|sed|awk)\b[^\n]*(?:\/etc\/(?:passwd|shadow|sudoers)|\/root\/|\/proc\/self\/environ)",
            "host secret access",
        ),
    ];
    for (pattern, reason) in patterns {
        if Regex::new(pattern)
            .map(|re| re.is_match(&cmd))
            .unwrap_or(false)
        {
            return Some((*reason).to_string());
        }
    }
    let abs_root = Path::new(project_root).canonicalize().ok();
    let abs_re = Regex::new(r#"(?:^|[\s"'=])(/[^\s"';&|)`]+)"#).unwrap();
    for cap in abs_re.captures_iter(&cmd) {
        let candidate = cap.get(1).map(|m| m.as_str()).unwrap_or("");
        if matches!(candidate, "/dev/null" | "/dev/stdout" | "/dev/stderr") {
            continue;
        }
        let abs = Path::new(candidate).canonicalize().ok();
        if let (Some(root), Some(abs)) = (&abs_root, abs) {
            if abs != *root && !abs.starts_with(root) {
                return Some(format!("absolute path outside project: {candidate}"));
            }
        } else if let Some(root) = &abs_root {
            let lexical = PathBuf::from(candidate);
            if lexical != *root && !lexical.starts_with(root) {
                return Some(format!("absolute path outside project: {candidate}"));
            }
        }
    }
    None
}

fn percent_decode(text: &str) -> String {
    let bytes = text.as_bytes();
    let mut out = Vec::with_capacity(bytes.len());
    let mut i = 0;
    while i < bytes.len() {
        if bytes[i] == b'%' && i + 2 < bytes.len() {
            if let Ok(hex) = u8::from_str_radix(&text[i + 1..i + 3], 16) {
                out.push(hex);
                i += 3;
                continue;
            }
        }
        out.push(bytes[i]);
        i += 1;
    }
    String::from_utf8_lossy(&out).to_string()
}

pub fn walk_files(root: &str, base: &str, max_files: usize) -> Vec<String> {
    let Some(start) = resolve_in_project(root, base) else {
        return Vec::new();
    };
    let mut out = Vec::new();
    let mut stack = vec![start];
    while let Some(dir) = stack.pop() {
        if out.len() >= max_files {
            break;
        }
        let Ok(entries) = std::fs::read_dir(&dir) else {
            continue;
        };
        for entry in entries.flatten() {
            if out.len() >= max_files {
                break;
            }
            let Ok(ft) = entry.file_type() else { continue };
            if ft.is_symlink() {
                continue;
            }
            let path = entry.path();
            if ft.is_dir() {
                let name = entry.file_name().to_string_lossy().to_string();
                if !SKIP_DIRS.contains(&name.as_str()) {
                    stack.push(path);
                }
            } else if ft.is_file() {
                out.push(rel_within(root, &path));
            }
        }
    }
    out
}

pub fn walk_entries(root: &str, base: &str, max_entries: usize) -> Vec<(String, bool)> {
    let Some(start) = resolve_in_project(root, base) else {
        return Vec::new();
    };
    let mut out = Vec::new();
    let mut stack = vec![start];
    while let Some(dir) = stack.pop() {
        if out.len() >= max_entries {
            break;
        }
        let Ok(entries) = std::fs::read_dir(&dir) else {
            continue;
        };
        for entry in entries.flatten() {
            if out.len() >= max_entries {
                break;
            }
            let Ok(ft) = entry.file_type() else { continue };
            if ft.is_symlink() {
                continue;
            }
            let path = entry.path();
            if ft.is_dir() {
                let name = entry.file_name().to_string_lossy().to_string();
                if SKIP_DIRS.contains(&name.as_str()) {
                    continue;
                }
                out.push((rel_within(root, &path), true));
                stack.push(path);
            } else if ft.is_file() {
                out.push((rel_within(root, &path), false));
            }
        }
    }
    out
}

pub fn glob_match(value: &str, pattern: &str) -> bool {
    let pattern = pattern
        .replace('\\', "/")
        .trim_start_matches("./")
        .to_string();
    let full = globset::GlobBuilder::new(&pattern)
        .literal_separator(true)
        .build()
        .map(|g| g.compile_matcher());
    if let Ok(matcher) = full {
        if matcher.is_match(value.replace('\\', "/")) {
            return true;
        }
    }
    if !pattern.contains('/') {
        let base = value.rsplit('/').next().unwrap_or(value);
        if let Ok(matcher) = globset::GlobBuilder::new(&pattern)
            .literal_separator(true)
            .build()
            .map(|g| g.compile_matcher())
        {
            return matcher.is_match(base);
        }
    }
    false
}

pub fn now_millis() -> i64 {
    std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map(|d| d.as_millis() as i64)
        .unwrap_or(0)
}
