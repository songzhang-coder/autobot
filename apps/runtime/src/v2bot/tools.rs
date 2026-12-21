//! M1 最小工具集：`read_file`（限定 workspaceRoot 内，拒绝越界）。
//!
//! 故意不提供 shell/exec：M1 只验证「唤醒 → 模型 → 工具 → 回填」闭环。

use std::path::{Component, Path, PathBuf};

use serde_json::{json, Value};

use super::{V2Error, V2Result};

pub const MAX_READ_BYTES: usize = 256 * 1024;

pub const TOOL_READ_FILE: &str = "read_file";

pub fn tool_specs() -> Vec<Value> {
    vec![json!({
        "type": "function",
        "function": {
            "name": TOOL_READ_FILE,
            "description": "读取工作区内某个文本文件的内容（只读，路径相对 workspaceRoot）",
            "parameters": {
                "type": "object",
                "properties": {
                    "path": {"type": "string", "description": "相对 workspaceRoot 的文件路径"}
                },
                "required": ["path"]
            }
        }
    })]
}

pub fn run_tool(name: &str, args: &Value, workspace_root: &str) -> V2Result<String> {
    match name {
        TOOL_READ_FILE => {
            let raw = args
                .get("path")
                .and_then(Value::as_str)
                .ok_or_else(|| V2Error::Tool("read_file requires path".into()))?;
            read_file(workspace_root, raw)
        }
        other => Err(V2Error::Tool(format!("unknown tool {other}"))),
    }
}

fn read_file(workspace_root: &str, raw_path: &str) -> V2Result<String> {
    let path = resolve_workspace_path(workspace_root, raw_path)?;
    let meta = std::fs::metadata(&path)
        .map_err(|e| V2Error::Tool(format!("read_file {}: {e}", raw_path)))?;
    if !meta.is_file() {
        return Err(V2Error::Tool(format!("{} is not a file", raw_path)));
    }
    if meta.len() as usize > MAX_READ_BYTES {
        return Err(V2Error::Tool(format!(
            "{} is larger than {} bytes",
            raw_path, MAX_READ_BYTES
        )));
    }
    let bytes =
        std::fs::read(&path).map_err(|e| V2Error::Tool(format!("read {}: {e}", raw_path)))?;
    String::from_utf8(bytes).map_err(|_| V2Error::Tool(format!("{} is not valid UTF-8", raw_path)))
}

/// 把相对路径解析到 workspaceRoot 内；绝对路径、`..`、以及 canonicalize 后越界一律拒绝。
pub fn resolve_workspace_path(workspace_root: &str, raw_path: &str) -> V2Result<PathBuf> {
    let raw = raw_path.trim();
    if raw.is_empty() {
        return Err(V2Error::Tool("path is empty".into()));
    }
    let rel = Path::new(raw);
    if rel.is_absolute() {
        return Err(V2Error::Tool(format!(
            "absolute path is not allowed: {raw}"
        )));
    }
    for comp in rel.components() {
        match comp {
            Component::ParentDir => {
                return Err(V2Error::Tool(format!("parent path is not allowed: {raw}")))
            }
            Component::Prefix(_) | Component::RootDir => {
                return Err(V2Error::Tool(format!(
                    "absolute path is not allowed: {raw}"
                )))
            }
            _ => {}
        }
    }
    let root = Path::new(workspace_root)
        .canonicalize()
        .map_err(|e| V2Error::Tool(format!("workspaceRoot {workspace_root}: {e}")))?;
    let candidate = root
        .join(rel)
        .canonicalize()
        .map_err(|e| V2Error::Tool(format!("{raw}: {e}")))?;
    if !candidate.starts_with(&root) {
        return Err(V2Error::Tool(format!("path escapes workspaceRoot: {raw}")));
    }
    Ok(candidate)
}

#[cfg(test)]
mod tests {
    use super::*;

    fn temp_ws(tag: &str) -> PathBuf {
        let nanos = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .map(|d| d.as_nanos())
            .unwrap_or(0);
        let dir = std::env::temp_dir().join(format!("autobot-v2-ws-{tag}-{nanos}"));
        std::fs::create_dir_all(&dir).unwrap();
        dir
    }

    #[test]
    fn read_file_inside_workspace() {
        let ws = temp_ws("read");
        std::fs::write(ws.join("a.txt"), "hello").unwrap();
        let out = run_tool(
            TOOL_READ_FILE,
            &json!({"path": "a.txt"}),
            ws.to_str().unwrap(),
        )
        .unwrap();
        assert_eq!(out, "hello");
        std::fs::remove_dir_all(&ws).ok();
    }

    #[test]
    fn rejects_parent_and_absolute_paths() {
        let ws = temp_ws("guard");
        std::fs::write(ws.join("a.txt"), "x").unwrap();
        let root = ws.to_str().unwrap();
        assert!(run_tool(TOOL_READ_FILE, &json!({"path": "../a.txt"}), root).is_err());
        assert!(run_tool(TOOL_READ_FILE, &json!({"path": "/etc/passwd"}), root).is_err());
        assert!(run_tool(TOOL_READ_FILE, &json!({"path": ""}), root).is_err());
        std::fs::remove_dir_all(&ws).ok();
    }

    #[test]
    fn unknown_tool_is_an_error() {
        let ws = temp_ws("unknown");
        assert!(run_tool("shell", &json!({}), ws.to_str().unwrap()).is_err());
        std::fs::remove_dir_all(&ws).ok();
    }

    #[test]
    fn tool_specs_is_openai_shape() {
        let specs = tool_specs();
        assert_eq!(specs.len(), 1);
        assert_eq!(specs[0]["type"], "function");
        assert_eq!(specs[0]["function"]["name"], TOOL_READ_FILE);
    }
}
