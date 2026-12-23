//! M2.4 工具集与权限边界：`read_file` / `write_file` / `list_dir` / `stat` / `exec`。
//!
//! 所有路径工具都限定在 `workspaceRoot` 内（拒绝绝对路径、`..` 与逃逸 symlink）。
//! `exec` 默认关闭：仅 argv 数组 + 命令 allowlist + workspace cwd + 超时 + 输出上限，
//! 不做 shell 插值。**exec 不是安全沙箱，只对可信 bot 开启**。

use std::io::Read;
use std::path::{Component, Path, PathBuf};
use std::process::{Command, Stdio};
use std::time::{Duration, Instant, SystemTime, UNIX_EPOCH};

use serde_json::{json, Value};

use super::{V2Error, V2Result};

pub const MAX_READ_BYTES: usize = 256 * 1024;
pub const DEFAULT_MAX_WRITE_BYTES: usize = 256 * 1024;
pub const DEFAULT_MAX_LIST_ENTRIES: usize = 500;
pub const DEFAULT_EXEC_TIMEOUT_SEC: u64 = 10;
pub const DEFAULT_MAX_OUTPUT_BYTES: usize = 64 * 1024;

pub const LIMIT_MAX_WRITE_BYTES: usize = 16 * 1024 * 1024;
pub const LIMIT_MAX_LIST_ENTRIES: usize = 10_000;
pub const LIMIT_EXEC_TIMEOUT_SEC: u64 = 300;
pub const LIMIT_MAX_OUTPUT_BYTES: usize = 10 * 1024 * 1024;

pub const TOOL_READ_FILE: &str = "read_file";
pub const TOOL_WRITE_FILE: &str = "write_file";
pub const TOOL_LIST_DIR: &str = "list_dir";
pub const TOOL_STAT: &str = "stat";
pub const TOOL_EXEC: &str = "exec";
/// R8：agent 可调用的记忆写入/忘记工具（需显式启用 `v2bot.tools.memory.enabled=true`）。
pub const TOOL_MEMORY_ADD: &str = "memory_add";
pub const TOOL_MEMORY_FORGET: &str = "memory_forget";
/// R32：受控追加写入工作区记忆文件（`v2bot.memoryFile`）。
pub const TOOL_MEMORY_APPEND: &str = "memory_append";
pub const MEMORY_TOOLS: [&str; 3] = [TOOL_MEMORY_ADD, TOOL_MEMORY_FORGET, TOOL_MEMORY_APPEND];

/// R8：记忆写入确认策略（`v2bot.tools.memory.write`，默认 `ask`）。
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum MemoryWritePolicy {
    /// 需浏览器确认（v2-node 权限 gate）；未获批/无确认通道一律不落库。
    Ask,
    /// 直接落库（无需确认）。
    Allow,
    /// 禁止写入：不暴露记忆工具，伪造调用也拒绝。
    Deny,
}

impl Default for MemoryWritePolicy {
    fn default() -> Self {
        Self::Ask
    }
}

impl MemoryWritePolicy {
    pub fn parse(raw: &str) -> Option<Self> {
        match raw.trim().to_ascii_lowercase().as_str() {
            "ask" => Some(Self::Ask),
            "allow" => Some(Self::Allow),
            "deny" => Some(Self::Deny),
            _ => None,
        }
    }

    pub fn as_str(self) -> &'static str {
        match self {
            Self::Ask => "ask",
            Self::Allow => "allow",
            Self::Deny => "deny",
        }
    }
}

/// `v2bot.tools.memory`（R8）：是否对 agent 暴露记忆工具 + 写入确认策略。
/// `enabled` 默认 false（保持既有默认工具清单不变）；启用后 `write` 默认 `ask`。
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct MemoryToolPolicy {
    pub enabled: bool,
    pub write: MemoryWritePolicy,
}

impl Default for MemoryToolPolicy {
    fn default() -> Self {
        Self {
            enabled: false,
            write: MemoryWritePolicy::Ask,
        }
    }
}

/// `is_memory_tool`：是否为记忆工具名（供 agent/权限层识别）。
pub fn is_memory_tool(name: &str) -> bool {
    MEMORY_TOOLS.contains(&name.trim())
}

/// 记忆工具执行上下文（由 agent 在执行记忆工具时注入；未获批/无库时拒绝）。
pub struct MemoryToolEnv<'a> {
    pub db: &'a super::db::Db,
    pub bot_id: &'a str,
    pub now: i64,
    /// ask 策略下是否已获浏览器确认（allow 策略恒真；deny/未批为 false）。
    pub approved: bool,
}

/// `tools.exec` 配置：默认关闭；开启后仍需 `allow` 列出可执行命令名。
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct ExecPolicy {
    pub enabled: bool,
    pub allow: Vec<String>,
    pub timeout_sec: u64,
    pub max_output_bytes: usize,
    /// 注入给子进程的 PATH；`None` 使用平台默认。
    pub path: Option<String>,
    /// O5d / R20：沙箱三选（bwrap / Landlock / Docker）与降级策略；默认 `off` 保持 M2.4 行为。
    pub sandbox: super::sandbox::ExecSandboxPolicy,
}

impl Default for ExecPolicy {
    fn default() -> Self {
        Self {
            enabled: false,
            allow: Vec::new(),
            timeout_sec: DEFAULT_EXEC_TIMEOUT_SEC,
            max_output_bytes: DEFAULT_MAX_OUTPUT_BYTES,
            path: None,
            sandbox: super::sandbox::ExecSandboxPolicy::default(),
        }
    }
}

/// 工具权限策略（`v2bot.tools`）：配置缺失时保持 M1 行为（read 开、exec 关）。
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct ToolPolicy {
    pub workspace_root: String,
    pub allow_write: bool,
    pub allow_list_dir: bool,
    pub allow_stat: bool,
    pub max_write_bytes: usize,
    pub max_list_entries: usize,
    pub exec: ExecPolicy,
    /// R8：记忆工具暴露与写入确认策略。
    pub memory: MemoryToolPolicy,
    /// R32：工作区记忆文件（相对 workspaceRoot，`memory_append` 的唯一目标）。
    pub memory_file: String,
}

impl ToolPolicy {
    /// 默认策略：read/write/list/stat 开，exec 关。
    pub fn new(workspace_root: &str) -> Self {
        Self {
            workspace_root: workspace_root.to_string(),
            allow_write: true,
            allow_list_dir: true,
            allow_stat: true,
            max_write_bytes: DEFAULT_MAX_WRITE_BYTES,
            max_list_entries: DEFAULT_MAX_LIST_ENTRIES,
            exec: ExecPolicy::default(),
            memory: MemoryToolPolicy::default(),
            memory_file: "MEMORY.md".to_string(),
        }
    }
}

/// 只暴露已启用的工具；模型无法看到（也无法调用）被关闭的工具。
pub fn tool_specs(policy: &ToolPolicy) -> Vec<Value> {
    let mut specs = vec![json!({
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
    })];
    if policy.allow_write {
        specs.push(json!({
            "type": "function",
            "function": {
                "name": TOOL_WRITE_FILE,
                "description": "在工作区内写入文本文件（路径相对 workspaceRoot；默认不覆盖，overwrite=true 才允许覆盖；单次不超过 maxWriteBytes）",
                "parameters": {
                    "type": "object",
                    "properties": {
                        "path": {"type": "string", "description": "相对 workspaceRoot 的文件路径"},
                        "content": {"type": "string", "description": "要写入的完整文本内容"},
                        "overwrite": {"type": "boolean", "description": "目标已存在时是否允许覆盖（默认 false）"}
                    },
                    "required": ["path", "content"]
                }
            }
        }));
    }
    if policy.allow_list_dir {
        specs.push(json!({
            "type": "function",
            "function": {
                "name": TOOL_LIST_DIR,
                "description": "列出工作区内目录条目（path 缺省为工作区根；depth 1-3，默认 1；不跟随 symlink 目录；条目上限 maxListEntries）",
                "parameters": {
                    "type": "object",
                    "properties": {
                        "path": {"type": "string", "description": "相对 workspaceRoot 的目录路径，缺省为根"},
                        "depth": {"type": "integer", "description": "递归深度 1-3，默认 1"}
                    },
                    "required": []
                }
            }
        }));
    }
    if policy.allow_stat {
        specs.push(json!({
            "type": "function",
            "function": {
                "name": TOOL_STAT,
                "description": "查看工作区内文件或目录的元信息（type/size/mtime），不读取文件内容",
                "parameters": {
                    "type": "object",
                    "properties": {
                        "path": {"type": "string", "description": "相对 workspaceRoot 的路径"}
                    },
                    "required": ["path"]
                }
            }
        }));
    }
    if policy.memory.enabled && policy.memory.write != MemoryWritePolicy::Deny {
        specs.push(json!({
            "type": "function",
            "function": {
                "name": TOOL_MEMORY_ADD,
                "description": "写入一条本地长期记忆（三层：profile 常驻 / projects 项目 / episodic 情景）。默认 ask 策略需用户确认后才落库；未获批不会写入。",
                "parameters": {
                    "type": "object",
                    "properties": {
                        "layer": {"type": "string", "enum": ["profile", "projects", "episodic"], "description": "记忆层"},
                        "key": {"type": "string", "description": "可选键名（同 bot+层+key 覆盖旧值；空为追加型记忆）"},
                        "content": {"type": "string", "description": "要记住的正文"},
                        "provenance": {"type": "string", "description": "可选来源说明"}
                    },
                    "required": ["layer", "content"]
                }
            }
        }));
        specs.push(json!({
            "type": "function",
            "function": {
                "name": TOOL_MEMORY_FORGET,
                "description": "忘记一条本地长期记忆（软删除）：按 id 或 layer+key 指定。默认 ask 策略需用户确认后才删除。",
                "parameters": {
                    "type": "object",
                    "properties": {
                        "id": {"type": "string", "description": "记忆 id（与 layer+key 二选一）"},
                        "layer": {"type": "string", "enum": ["profile", "projects", "episodic"], "description": "记忆层（配合 key 使用）"},
                        "key": {"type": "string", "description": "记忆键名（配合 layer 使用）"}
                    },
                    "required": []
                }
            }
        }));
        specs.push(json!({
            "type": "function",
            "function": {
                "name": TOOL_MEMORY_APPEND,
                "description": "追加一条长期记忆到工作区记忆文件（v2bot.memoryFile，默认 MEMORY.md；受控目标、原子写、保留旧内容；单次与写入后总字节不超过 maxWriteBytes）。默认 ask 策略需用户确认后才写入。",
                "parameters": {
                    "type": "object",
                    "properties": {
                        "content": {"type": "string", "description": "要追加的记忆正文（纯文本，建议一两行一条）"}
                    },
                    "required": ["content"]
                }
            }
        }));
    }
    if policy.exec.enabled {
        specs.push(json!({
            "type": "function",
            "function": {
                "name": TOOL_EXEC,
                "description": "在工作区内执行一个命令：只接受 argv 数组（不使用 shell，不做字符串拼接），argv[0] 必须在 allow 列表内；注意 exec 不是安全沙箱，只对可信 bot 开启（配置 tools.exec.sandbox.mode 后在沙箱内运行：只读根、仅 workspace 可写、禁网）；超过超时会 kill，输出按 maxOutputBytes 截断",
                "parameters": {
                    "type": "object",
                    "properties": {
                        "argv": {
                            "type": "array",
                            "items": {"type": "string"},
                            "description": "命令与参数数组，例如 [\"printf\", \"%s\", \"ok\"]"
                        },
                        "cwd": {"type": "string", "description": "相对 workspaceRoot 的工作目录（缺省为根）"},
                        "timeoutSec": {"type": "integer", "description": "超时秒数，不超过 tools.exec.timeoutSec"}
                    },
                    "required": ["argv"]
                }
            }
        }));
    }
    specs
}

/// 执行工具；每次调用都按 policy 二次校验（防模型伪造 name / 绕过 tool_specs）。
/// 记忆工具需要本地 DB 上下文，请用 [`run_tool_with_memory`]；此处直接调用会返回禁用/缺上下文错误。
pub fn run_tool(policy: &ToolPolicy, name: &str, args: &Value) -> V2Result<String> {
    run_tool_with_memory(policy, name, args, None)
}

/// R8：同 [`run_tool`]，并为 `memory_add`/`memory_forget` 提供本地记忆库上下文与确认结果。
pub fn run_tool_with_memory(
    policy: &ToolPolicy,
    name: &str,
    args: &Value,
    env: Option<MemoryToolEnv<'_>>,
) -> V2Result<String> {
    match name {
        TOOL_MEMORY_ADD | TOOL_MEMORY_FORGET | TOOL_MEMORY_APPEND => {
            run_memory_tool(policy, name, args, env)
        }
        TOOL_READ_FILE => {
            let raw = require_str(args, "path", "read_file requires path")?;
            read_file(policy, raw)
        }
        TOOL_WRITE_FILE => {
            if !policy.allow_write {
                return Err(V2Error::Tool("tool write_file is disabled".into()));
            }
            write_file(policy, args)
        }
        TOOL_LIST_DIR => {
            if !policy.allow_list_dir {
                return Err(V2Error::Tool("tool list_dir is disabled".into()));
            }
            list_dir(policy, args)
        }
        TOOL_STAT => {
            if !policy.allow_stat {
                return Err(V2Error::Tool("tool stat is disabled".into()));
            }
            let raw = require_str(args, "path", "stat requires path")?;
            stat_path(policy, raw)
        }
        TOOL_EXEC => {
            if !policy.exec.enabled {
                return Err(V2Error::Tool(
                    "tool exec is disabled (tools.exec.enabled=false)".into(),
                ));
            }
            exec_tool(policy, args)
        }
        other => Err(V2Error::Tool(format!("unknown tool {other}"))),
    }
}

fn run_memory_tool(
    policy: &ToolPolicy,
    name: &str,
    args: &Value,
    env: Option<MemoryToolEnv<'_>>,
) -> V2Result<String> {
    if !policy.memory.enabled {
        return Err(V2Error::Tool(format!(
            "tool {name} is disabled (tools.memory.enabled=false)"
        )));
    }
    if policy.memory.write == MemoryWritePolicy::Deny {
        return Err(V2Error::Tool(format!(
            "tool {name} is disabled (tools.memory.write=deny)"
        )));
    }
    if name == TOOL_MEMORY_APPEND {
        let approved = env.as_ref().map(|e| e.approved).unwrap_or(false);
        if policy.memory.write == MemoryWritePolicy::Ask && !approved {
            return Err(V2Error::Tool(format!(
                "{name}: memory write requires confirmation (ask policy): not approved, nothing stored"
            )));
        }
        let content = require_str(args, "content", "memory_append requires content")?;
        let (path, bytes) = super::context::append_memory_file(
            &policy.workspace_root,
            &policy.memory_file,
            content,
            policy.max_write_bytes,
        )?;
        return Ok(format!(
            "memory_append OK: total {bytes} bytes at {path} (memoryFile={})",
            policy.memory_file
        ));
    }
    let Some(env) = env else {
        return Err(V2Error::Tool(format!(
            "{name} requires local memory database context"
        )));
    };
    if policy.memory.write == MemoryWritePolicy::Ask && !env.approved {
        return Err(V2Error::Tool(format!(
            "{name}: memory write requires confirmation (ask policy): not approved, nothing stored"
        )));
    }
    match name {
        TOOL_MEMORY_ADD => {
            let layer = require_str(args, "layer", "memory_add requires layer")?;
            let content = require_str(args, "content", "memory_add requires content")?;
            let key = args.get("key").and_then(Value::as_str).unwrap_or("");
            let provenance = args.get("provenance").and_then(Value::as_str).unwrap_or("");
            let input = super::memory::NewMemory::new(env.bot_id, layer, key, content)
                .with_source("agent")
                .with_provenance(provenance);
            let row = super::memory::add(env.db, &input, env.now)?;
            Ok(format!(
                "memory_add OK: id={} layer={} key={} source={}",
                row.id,
                row.layer,
                if row.key.is_empty() {
                    "-"
                } else {
                    row.key.as_str()
                },
                row.source
            ))
        }
        TOOL_MEMORY_FORGET => {
            if let Some(id) = args
                .get("id")
                .and_then(Value::as_str)
                .map(str::trim)
                .filter(|s| !s.is_empty())
            {
                let removed = super::memory::forget(env.db, id, env.now)?;
                if removed {
                    Ok(format!("memory_forget OK: forgotten id={id}"))
                } else {
                    Err(V2Error::Tool(format!(
                        "memory_forget: not found or already forgotten: {id}"
                    )))
                }
            } else {
                let layer = require_str(args, "layer", "memory_forget requires id or layer+key")?;
                let key = require_str(args, "key", "memory_forget requires id or layer+key")?;
                let removed =
                    super::memory::forget_by_key(env.db, env.bot_id, layer, key, env.now)?;
                if removed > 0 {
                    Ok(format!(
                        "memory_forget OK: forgotten layer={layer} key={key}"
                    ))
                } else {
                    Err(V2Error::Tool(format!(
                        "memory_forget: not found or already forgotten: layer={layer} key={key}"
                    )))
                }
            }
        }
        other => Err(V2Error::Tool(format!("unknown memory tool {other}"))),
    }
}

fn require_str<'a>(args: &'a Value, key: &str, msg: &str) -> V2Result<&'a str> {
    args.get(key)
        .and_then(Value::as_str)
        .ok_or_else(|| V2Error::Tool(msg.to_string()))
}

fn read_file(policy: &ToolPolicy, raw_path: &str) -> V2Result<String> {
    let path = resolve_workspace_path(&policy.workspace_root, raw_path)?;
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
/// canonicalize 会展开 symlink，因此指向工作区外的 symlink 也会被拒绝。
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

pub(crate) fn validate_relative(raw: &str) -> V2Result<PathBuf> {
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
    Ok(rel.to_path_buf())
}

fn write_file(policy: &ToolPolicy, args: &Value) -> V2Result<String> {
    let raw_path = require_str(args, "path", "write_file requires path")?;
    let content = require_str(args, "content", "write_file requires content")?;
    let overwrite = args
        .get("overwrite")
        .and_then(Value::as_bool)
        .unwrap_or(false);
    if content.len() > policy.max_write_bytes {
        return Err(V2Error::Tool(format!(
            "content is larger than maxWriteBytes {} ({} bytes)",
            policy.max_write_bytes,
            content.len()
        )));
    }
    let raw = raw_path.trim();
    let rel = validate_relative(raw)?;
    let root = Path::new(&policy.workspace_root)
        .canonicalize()
        .map_err(|e| V2Error::Tool(format!("workspaceRoot {}: {e}", policy.workspace_root)))?;
    let candidate = root.join(&rel);
    let file_name = candidate
        .file_name()
        .ok_or_else(|| V2Error::Tool(format!("invalid file path: {raw}")))?;
    let parent = candidate
        .parent()
        .ok_or_else(|| V2Error::Tool(format!("invalid file path: {raw}")))?;
    let parent_canon = parent
        .canonicalize()
        .map_err(|e| V2Error::Tool(format!("write_file {raw}: parent directory: {e}")))?;
    if !parent_canon.starts_with(&root) {
        return Err(V2Error::Tool(format!("path escapes workspaceRoot: {raw}")));
    }
    let target = parent_canon.join(file_name);
    if let Ok(meta) = std::fs::symlink_metadata(&target) {
        if meta.file_type().is_symlink() {
            return Err(V2Error::Tool(format!("target is a symlink: {raw}")));
        }
        if meta.is_dir() {
            return Err(V2Error::Tool(format!("{} is a directory", raw)));
        }
        if !overwrite {
            return Err(V2Error::Tool(format!(
                "{raw} already exists; pass overwrite=true to replace"
            )));
        }
    }
    let nanos = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_nanos())
        .unwrap_or(0);
    let tmp = parent_canon.join(format!(".autobot-write-{}-{nanos}.tmp", std::process::id()));
    if let Err(e) = std::fs::write(&tmp, content.as_bytes()) {
        let _ = std::fs::remove_file(&tmp);
        return Err(V2Error::Tool(format!("write_file {raw}: {e}")));
    }
    if let Err(e) = std::fs::rename(&tmp, &target) {
        let _ = std::fs::remove_file(&tmp);
        return Err(V2Error::Tool(format!("write_file {raw}: rename: {e}")));
    }
    Ok(format!("wrote {} bytes to {}", content.len(), raw))
}

fn list_dir(policy: &ToolPolicy, args: &Value) -> V2Result<String> {
    let raw_path = args
        .get("path")
        .and_then(Value::as_str)
        .map(str::trim)
        .filter(|s| !s.is_empty() && *s != ".")
        .unwrap_or("");
    let depth = args
        .get("depth")
        .and_then(Value::as_u64)
        .map(|v| v.clamp(1, 3))
        .unwrap_or(1);
    let (base, display) = if raw_path.is_empty() {
        let root = Path::new(&policy.workspace_root)
            .canonicalize()
            .map_err(|e| V2Error::Tool(format!("workspaceRoot {}: {e}", policy.workspace_root)))?;
        (root, ".".to_string())
    } else {
        let dir = resolve_workspace_path(&policy.workspace_root, raw_path)?;
        let meta = std::fs::metadata(&dir)
            .map_err(|e| V2Error::Tool(format!("list_dir {raw_path}: {e}")))?;
        if !meta.is_dir() {
            return Err(V2Error::Tool(format!("{raw_path} is not a directory")));
        }
        (dir, raw_path.to_string())
    };
    let limit = policy.max_list_entries;
    let mut collected: Vec<(String, Value)> = Vec::new();
    let mut truncated = false;
    collect_entries(
        &base,
        "",
        depth as usize,
        limit,
        &mut collected,
        &mut truncated,
    );
    collected.sort_by(|a, b| a.0.cmp(&b.0));
    if collected.len() > limit {
        collected.truncate(limit);
        truncated = true;
    }
    let entries: Vec<Value> = collected.into_iter().map(|(_, v)| v).collect();
    Ok(json!({
        "path": display,
        "depth": depth,
        "truncated": truncated,
        "entries": entries,
    })
    .to_string())
}

fn collect_entries(
    dir: &Path,
    prefix: &str,
    remaining_depth: usize,
    limit: usize,
    out: &mut Vec<(String, Value)>,
    truncated: &mut bool,
) {
    if *truncated {
        return;
    }
    let Ok(read) = std::fs::read_dir(dir) else {
        return;
    };
    let mut items: Vec<(String, PathBuf)> = Vec::new();
    for entry in read.flatten() {
        let name = entry.file_name().to_string_lossy().to_string();
        items.push((name, entry.path()));
    }
    items.sort_by(|a, b| a.0.cmp(&b.0));
    for (name, path) in items {
        if out.len() >= limit {
            *truncated = true;
            return;
        }
        let rel = if prefix.is_empty() {
            name.clone()
        } else {
            format!("{prefix}/{name}")
        };
        let Ok(meta) = std::fs::symlink_metadata(&path) else {
            continue;
        };
        let ft = meta.file_type();
        let (kind, is_dir) = if ft.is_symlink() {
            ("symlink", false)
        } else if ft.is_dir() {
            ("dir", true)
        } else if ft.is_file() {
            ("file", false)
        } else {
            ("other", false)
        };
        let mut value = json!({"path": rel, "type": kind});
        if kind == "file" {
            value["size"] = json!(meta.len());
        }
        out.push((rel.clone(), value));
        if is_dir && remaining_depth > 1 {
            collect_entries(&path, &rel, remaining_depth - 1, limit, out, truncated);
        }
    }
}

fn stat_path(policy: &ToolPolicy, raw_path: &str) -> V2Result<String> {
    let path = resolve_workspace_path(&policy.workspace_root, raw_path)?;
    let meta =
        std::fs::metadata(&path).map_err(|e| V2Error::Tool(format!("stat {raw_path}: {e}")))?;
    let kind = if meta.is_dir() {
        "dir"
    } else if meta.is_file() {
        "file"
    } else {
        "other"
    };
    let mtime = meta
        .modified()
        .ok()
        .and_then(|t| t.duration_since(UNIX_EPOCH).ok())
        .map(|d| d.as_secs() as i64)
        .unwrap_or(0);
    Ok(json!({
        "path": raw_path.trim(),
        "type": kind,
        "size": meta.len(),
        "mtime": mtime,
    })
    .to_string())
}

pub(crate) fn default_exec_path() -> String {
    #[cfg(unix)]
    {
        "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin".to_string()
    }
    #[cfg(not(unix))]
    {
        std::env::var("PATH").unwrap_or_default()
    }
}

fn exec_tool(policy: &ToolPolicy, args: &Value) -> V2Result<String> {
    let argv_val = args
        .get("argv")
        .and_then(Value::as_array)
        .ok_or_else(|| V2Error::Tool("exec requires argv array".into()))?;
    if argv_val.is_empty() {
        return Err(V2Error::Tool("exec requires non-empty argv array".into()));
    }
    let mut parts: Vec<String> = Vec::with_capacity(argv_val.len());
    for item in argv_val {
        let s = item
            .as_str()
            .ok_or_else(|| V2Error::Tool("exec argv items must be strings".into()))?;
        parts.push(s.to_string());
    }
    let program = parts[0].trim().to_string();
    if program.is_empty() {
        return Err(V2Error::Tool("exec argv[0] is empty".into()));
    }
    if !policy.exec.allow.iter().any(|a| a == &program) {
        return Err(V2Error::Tool(format!(
            "command not allowed by tools.exec.allow: {program}"
        )));
    }
    let cwd = match args
        .get("cwd")
        .and_then(Value::as_str)
        .map(str::trim)
        .filter(|s| !s.is_empty())
    {
        Some(raw) => {
            let dir = resolve_workspace_path(&policy.workspace_root, raw)?;
            let meta = std::fs::metadata(&dir)
                .map_err(|e| V2Error::Tool(format!("exec cwd {raw}: {e}")))?;
            if !meta.is_dir() {
                return Err(V2Error::Tool(format!("exec cwd {raw} is not a directory")));
            }
            dir
        }
        None => Path::new(&policy.workspace_root)
            .canonicalize()
            .map_err(|e| V2Error::Tool(format!("workspaceRoot {}: {e}", policy.workspace_root)))?,
    };
    let policy_timeout = policy.exec.timeout_sec.max(1);
    let timeout_sec = args
        .get("timeoutSec")
        .and_then(Value::as_u64)
        .map(|v| v.clamp(1, policy_timeout))
        .unwrap_or(policy_timeout);
    let path_value = policy.exec.path.clone().unwrap_or_else(default_exec_path);
    // O5d / R20：沙箱探测 + 裁决（不可用且未 allowUnsafe=true 时拒绝执行并给出中文告警）。
    let ws_canon = super::sandbox::canonical_workspace(&policy.workspace_root);
    let probe = super::sandbox::probe_host(&policy.exec);
    let (plan, decision) =
        super::sandbox::build_plan(&ws_canon, &cwd, &parts, &path_value, &policy.exec, &probe)?;
    let mut cmd = Command::new(&plan.program);
    cmd.args(&plan.args)
        .current_dir(&cwd)
        .env_clear()
        .env("PATH", path_value)
        .stdin(Stdio::null())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped());
    // Landlock：父进程准备规则集（写访问仅 workspace），子进程 pre_exec 生效。
    #[cfg(all(
        target_os = "linux",
        any(target_arch = "x86_64", target_arch = "aarch64")
    ))]
    let _landlock_fd = if plan.sandbox == super::sandbox::SandboxKind::Landlock {
        use std::os::fd::AsRawFd;
        let fd = super::sandbox::prepare_landlock(&ws_canon)
            .map_err(|e| V2Error::Tool(format!("exec 沙箱 landlock 初始化失败：{e}")))?;
        let raw = fd.as_raw_fd();
        unsafe {
            use std::os::unix::process::CommandExt;
            cmd.pre_exec(move || super::sandbox::landlock_restrict_self(raw));
        }
        Some(fd)
    } else {
        None
    };
    let mut child = cmd
        .spawn()
        .map_err(|e| V2Error::Tool(format!("exec {program}: {e}")))?;
    #[cfg(all(
        target_os = "linux",
        any(target_arch = "x86_64", target_arch = "aarch64")
    ))]
    drop(_landlock_fd);
    let limit = policy.exec.max_output_bytes;
    let out_pipe = child.stdout.take();
    let err_pipe = child.stderr.take();
    let out_handle = std::thread::spawn(move || read_capped(out_pipe, limit));
    let err_handle = std::thread::spawn(move || read_capped(err_pipe, limit));
    let deadline = Instant::now() + Duration::from_secs(timeout_sec);
    let status = loop {
        match child.try_wait() {
            Ok(Some(status)) => break status,
            Ok(None) => {
                if Instant::now() >= deadline {
                    let _ = child.kill();
                    let _ = child.wait();
                    let _ = out_handle.join();
                    let _ = err_handle.join();
                    return Err(V2Error::Tool(format!(
                        "exec {program} timed out after {timeout_sec}s and was killed"
                    )));
                }
                std::thread::sleep(Duration::from_millis(20));
            }
            Err(e) => {
                let _ = child.kill();
                let _ = child.wait();
                return Err(V2Error::Tool(format!("exec {program}: wait: {e}")));
            }
        }
    };
    let (stdout, stdout_truncated) = out_handle.join().unwrap_or((String::new(), false));
    let (stderr, stderr_truncated) = err_handle.join().unwrap_or((String::new(), false));
    Ok(json!({
        "exitCode": status.code().unwrap_or(-1),
        "stdout": stdout,
        "stderr": stderr,
        "stdoutTruncated": stdout_truncated,
        "stderrTruncated": stderr_truncated,
        "sandbox": plan.sandbox_value(&decision),
    })
    .to_string())
}

fn read_capped<R: Read>(pipe: Option<R>, limit: usize) -> (String, bool) {
    let Some(mut reader) = pipe else {
        return (String::new(), false);
    };
    let mut kept: Vec<u8> = Vec::new();
    let mut truncated = false;
    let mut buf = [0u8; 8192];
    loop {
        match reader.read(&mut buf) {
            Ok(0) => break,
            Ok(n) => {
                if kept.len() < limit {
                    let take = (limit - kept.len()).min(n);
                    kept.extend_from_slice(&buf[..take]);
                    if take < n {
                        truncated = true;
                    }
                } else {
                    truncated = true;
                }
            }
            Err(_) => break,
        }
    }
    (String::from_utf8_lossy(&kept).to_string(), truncated)
}

#[cfg(test)]
mod tests {
    use super::*;

    fn temp_ws(tag: &str) -> PathBuf {
        let nanos = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .map(|d| d.as_nanos())
            .unwrap_or(0);
        let dir = std::env::temp_dir().join(format!("autobot-v2-tools-{tag}-{nanos}"));
        std::fs::create_dir_all(&dir).unwrap();
        dir
    }

    fn policy_for(ws: &Path) -> ToolPolicy {
        ToolPolicy::new(ws.to_str().unwrap())
    }

    fn names(specs: &[Value]) -> Vec<String> {
        specs
            .iter()
            .filter_map(|t| t["function"]["name"].as_str().map(str::to_string))
            .collect()
    }

    #[test]
    fn read_file_inside_workspace_and_guards() {
        let ws = temp_ws("read");
        std::fs::write(ws.join("a.txt"), "hello").unwrap();
        let p = policy_for(&ws);
        let out = run_tool(&p, TOOL_READ_FILE, &json!({"path": "a.txt"})).unwrap();
        assert_eq!(out, "hello");
        assert!(run_tool(&p, TOOL_READ_FILE, &json!({"path": "../a.txt"})).is_err());
        assert!(run_tool(&p, TOOL_READ_FILE, &json!({"path": "/etc/passwd"})).is_err());
        assert!(run_tool(&p, TOOL_READ_FILE, &json!({"path": ""})).is_err());
        std::fs::remove_dir_all(&ws).ok();
    }

    #[cfg(unix)]
    #[test]
    fn read_file_rejects_symlink_escape() {
        let ws = temp_ws("symread");
        let outside = temp_ws("outside");
        std::fs::write(outside.join("secret.txt"), "secret").unwrap();
        std::os::unix::fs::symlink(outside.join("secret.txt"), ws.join("link.txt")).unwrap();
        let p = policy_for(&ws);
        let err = run_tool(&p, TOOL_READ_FILE, &json!({"path": "link.txt"})).unwrap_err();
        assert!(err.to_string().contains("escapes workspaceRoot"), "{err}");
        std::fs::remove_dir_all(&ws).ok();
        std::fs::remove_dir_all(&outside).ok();
    }

    #[test]
    fn unknown_tool_is_an_error() {
        let ws = temp_ws("unknown");
        let p = policy_for(&ws);
        assert!(run_tool(&p, "shell", &json!({})).is_err());
        std::fs::remove_dir_all(&ws).ok();
    }

    #[test]
    fn write_file_creates_and_respects_overwrite_and_limits() {
        let ws = temp_ws("write");
        let mut p = policy_for(&ws);
        let out = run_tool(
            &p,
            TOOL_WRITE_FILE,
            &json!({"path": "a.txt", "content": "first"}),
        )
        .unwrap();
        assert!(out.contains("wrote"));
        assert_eq!(std::fs::read_to_string(ws.join("a.txt")).unwrap(), "first");

        // 默认不覆盖。
        let err = run_tool(
            &p,
            TOOL_WRITE_FILE,
            &json!({"path": "a.txt", "content": "second"}),
        )
        .unwrap_err();
        assert!(err.to_string().contains("already exists"), "{err}");
        assert_eq!(std::fs::read_to_string(ws.join("a.txt")).unwrap(), "first");

        // overwrite=true 才覆盖。
        run_tool(
            &p,
            TOOL_WRITE_FILE,
            &json!({"path": "a.txt", "content": "second", "overwrite": true}),
        )
        .unwrap();
        assert_eq!(std::fs::read_to_string(ws.join("a.txt")).unwrap(), "second");

        // 超 maxWriteBytes 拒绝。
        p.max_write_bytes = 4;
        let err = run_tool(
            &p,
            TOOL_WRITE_FILE,
            &json!({"path": "b.txt", "content": "12345"}),
        )
        .unwrap_err();
        assert!(err.to_string().contains("maxWriteBytes"), "{err}");
        assert!(!ws.join("b.txt").exists());

        // ../ 与绝对路径拒绝。
        assert!(run_tool(
            &p,
            TOOL_WRITE_FILE,
            &json!({"path": "../x.txt", "content": "x"})
        )
        .is_err());
        assert!(run_tool(
            &p,
            TOOL_WRITE_FILE,
            &json!({"path": "/tmp/x.txt", "content": "x"})
        )
        .is_err());
        std::fs::remove_dir_all(&ws).ok();
    }

    #[cfg(unix)]
    #[test]
    fn write_file_rejects_symlink_target_and_missing_parent() {
        let ws = temp_ws("writesym");
        let outside = temp_ws("writeout");
        std::fs::write(outside.join("target.txt"), "orig").unwrap();
        std::os::unix::fs::symlink(outside.join("target.txt"), ws.join("link.txt")).unwrap();
        let p = policy_for(&ws);
        let err = run_tool(
            &p,
            TOOL_WRITE_FILE,
            &json!({"path": "link.txt", "content": "pwned", "overwrite": true}),
        )
        .unwrap_err();
        assert!(err.to_string().contains("symlink"), "{err}");
        assert_eq!(
            std::fs::read_to_string(outside.join("target.txt")).unwrap(),
            "orig"
        );
        // 不存在的父目录不自动创建。
        assert!(run_tool(
            &p,
            TOOL_WRITE_FILE,
            &json!({"path": "no/such/dir/f.txt", "content": "x"})
        )
        .is_err());
        std::fs::remove_dir_all(&ws).ok();
        std::fs::remove_dir_all(&outside).ok();
    }

    #[cfg(unix)]
    #[test]
    fn list_dir_sorted_depth_truncates_and_skips_symlink_dirs() {
        let ws = temp_ws("list");
        std::fs::create_dir_all(ws.join("sub/deep")).unwrap();
        std::fs::write(ws.join("b.txt"), "bb").unwrap();
        std::fs::write(ws.join("a.txt"), "a").unwrap();
        std::fs::write(ws.join("sub/c.txt"), "ccc").unwrap();
        std::fs::write(ws.join("sub/deep/d.txt"), "d").unwrap();
        let outside = temp_ws("listout");
        std::fs::write(outside.join("secret.txt"), "s").unwrap();
        std::os::unix::fs::symlink(&outside, ws.join("outlink")).unwrap();

        let mut p = policy_for(&ws);
        let v: Value =
            serde_json::from_str(&run_tool(&p, TOOL_LIST_DIR, &json!({})).unwrap()).unwrap();
        assert_eq!(v["truncated"], false);
        let entries = v["entries"].as_array().unwrap();
        let paths: Vec<&str> = entries
            .iter()
            .map(|e| e["path"].as_str().unwrap())
            .collect();
        assert_eq!(
            paths,
            vec!["a.txt", "b.txt", "outlink", "sub"],
            "sorted by name, depth 1"
        );
        let a = entries.iter().find(|e| e["path"] == "a.txt").unwrap();
        assert_eq!(a["type"], "file");
        assert_eq!(a["size"], 1);
        let sub = entries.iter().find(|e| e["path"] == "sub").unwrap();
        assert_eq!(sub["type"], "dir");

        // depth=2 展开一层，不跟随 symlink 目录。
        let v2: Value =
            serde_json::from_str(&run_tool(&p, TOOL_LIST_DIR, &json!({"depth": 2})).unwrap())
                .unwrap();
        let paths2: Vec<String> = v2["entries"]
            .as_array()
            .unwrap()
            .iter()
            .map(|e| e["path"].as_str().unwrap().to_string())
            .collect();
        assert!(paths2.contains(&"sub/c.txt".to_string()), "{paths2:?}");
        assert!(!paths2.iter().any(|s| s.contains("secret")), "{paths2:?}");
        assert!(
            !paths2.iter().any(|s| s.starts_with("outlink/")),
            "{paths2:?}"
        );

        // depth 超限按 3 处理：depth=9 仍能看到 sub/deep/d.txt（但不会无限深）。
        let v3: Value =
            serde_json::from_str(&run_tool(&p, TOOL_LIST_DIR, &json!({"depth": 9})).unwrap())
                .unwrap();
        assert_eq!(v3["depth"], 3);
        let paths3: Vec<String> = v3["entries"]
            .as_array()
            .unwrap()
            .iter()
            .map(|e| e["path"].as_str().unwrap().to_string())
            .collect();
        assert!(paths3.contains(&"sub/deep/d.txt".to_string()), "{paths3:?}");

        // maxListEntries 截断并标记 truncated。
        p.max_list_entries = 2;
        let v4: Value =
            serde_json::from_str(&run_tool(&p, TOOL_LIST_DIR, &json!({"depth": 3})).unwrap())
                .unwrap();
        assert_eq!(v4["truncated"], true);
        assert_eq!(v4["entries"].as_array().unwrap().len(), 2);
        std::fs::remove_dir_all(&ws).ok();
        std::fs::remove_dir_all(&outside).ok();
    }

    #[test]
    fn stat_file_dir_and_missing() {
        let ws = temp_ws("stat");
        std::fs::write(ws.join("f.txt"), "12345").unwrap();
        std::fs::create_dir_all(ws.join("d")).unwrap();
        let p = policy_for(&ws);
        let f: Value =
            serde_json::from_str(&run_tool(&p, TOOL_STAT, &json!({"path": "f.txt"})).unwrap())
                .unwrap();
        assert_eq!(f["type"], "file");
        assert_eq!(f["size"], 5);
        assert!(f["mtime"].as_i64().unwrap_or(0) > 0);
        let d: Value =
            serde_json::from_str(&run_tool(&p, TOOL_STAT, &json!({"path": "d"})).unwrap()).unwrap();
        assert_eq!(d["type"], "dir");
        let err = run_tool(&p, TOOL_STAT, &json!({"path": "missing.txt"})).unwrap_err();
        assert!(err.to_string().contains("missing.txt"), "{err}");
        assert!(run_tool(&p, TOOL_STAT, &json!({"path": "../x"})).is_err());
        std::fs::remove_dir_all(&ws).ok();
    }

    #[test]
    fn exec_disabled_by_default_in_specs_and_run() {
        let ws = temp_ws("execoff");
        let p = policy_for(&ws);
        let specs = tool_specs(&p);
        assert!(!names(&specs).contains(&"exec".to_string()));
        let err = run_tool(&p, TOOL_EXEC, &json!({"argv": ["true"]})).unwrap_err();
        assert!(err.to_string().contains("disabled"), "{err}");
        std::fs::remove_dir_all(&ws).ok();
    }

    // R24：exec 端到端会真正 spawn 子进程，`printf/true/sleep/env` 与 `/usr/bin:/bin` 是 Unix 语义；
    // Windows 上由 CLI/config 用例覆盖配置与拒绝路径，执行路径见 `docs/v2-node.md` Windows 说明。
    // R24：跨平台（不 spawn）：allowlist 外的 argv 在启动子进程前就被拒绝，Windows 同样成立。
    #[test]
    fn exec_allowlist_rejects_before_spawn_cross_platform() {
        let ws = temp_ws("execreject");
        let mut p = policy_for(&ws);
        p.exec.enabled = true;
        p.exec.allow = vec!["echo".into()];
        let err = run_tool(&p, TOOL_EXEC, &json!({"argv": ["not-in-allowlist", "x"]})).unwrap_err();
        assert!(err.to_string().contains("not allowed"), "{err}");
        std::fs::remove_dir_all(&ws).ok();
    }

    #[cfg(unix)]
    #[test]
    fn exec_allowlist_success_denied_and_cwd_escape() {
        let ws = temp_ws("execok");
        std::fs::create_dir_all(ws.join("sub")).unwrap();
        let mut p = policy_for(&ws);
        p.exec.enabled = true;
        p.exec.allow = vec!["printf".into(), "true".into()];
        p.exec.path = Some("/usr/bin:/bin".into());

        let out = run_tool(&p, TOOL_EXEC, &json!({"argv": ["printf", "hi-%s", "tool"]})).unwrap();
        let v: Value = serde_json::from_str(&out).unwrap();
        assert_eq!(v["exitCode"], 0);
        assert_eq!(v["stdout"], "hi-tool");
        assert_eq!(v["stderr"], "");

        let t = run_tool(&p, TOOL_EXEC, &json!({"argv": ["true"]})).unwrap();
        let tv: Value = serde_json::from_str(&t).unwrap();
        assert_eq!(tv["exitCode"], 0);

        // allowlist 外拒绝。
        let err = run_tool(&p, TOOL_EXEC, &json!({"argv": ["rm", "-rf", "/"]})).unwrap_err();
        assert!(err.to_string().contains("not allowed"), "{err}");

        // cwd 在 workspace 内可用，越界拒绝。
        let ok = run_tool(&p, TOOL_EXEC, &json!({"argv": ["true"], "cwd": "sub"})).unwrap();
        assert_eq!(serde_json::from_str::<Value>(&ok).unwrap()["exitCode"], 0);
        let err = run_tool(&p, TOOL_EXEC, &json!({"argv": ["true"], "cwd": "../"})).unwrap_err();
        assert!(err.to_string().contains("not allowed"), "{err}");

        // argv 必须是字符串数组且非空。
        assert!(run_tool(&p, TOOL_EXEC, &json!({"argv": []})).is_err());
        assert!(run_tool(&p, TOOL_EXEC, &json!({"argv": "true"})).is_err());
        std::fs::remove_dir_all(&ws).ok();
    }

    #[cfg(unix)]
    #[test]
    fn exec_timeout_kills_and_output_truncates_and_env_cleared() {
        let ws = temp_ws("exectime");
        let mut p = policy_for(&ws);
        p.exec.enabled = true;
        p.exec.allow = vec!["sleep".into(), "printf".into(), "env".into()];
        p.exec.path = Some("/usr/bin:/bin".into());

        // 超时 kill。
        p.exec.timeout_sec = 1;
        let started = std::time::Instant::now();
        let err = run_tool(&p, TOOL_EXEC, &json!({"argv": ["sleep", "5"]})).unwrap_err();
        assert!(
            err.to_string().contains("timed out") || err.to_string().contains("timeout"),
            "{err}"
        );
        assert!(started.elapsed().as_secs() < 4, "must kill on timeout");

        // 输出截断。
        p.exec.max_output_bytes = 8;
        let out = run_tool(
            &p,
            TOOL_EXEC,
            &json!({"argv": ["printf", "0123456789ABCDEF"]}),
        )
        .unwrap();
        let v: Value = serde_json::from_str(&out).unwrap();
        assert_eq!(v["stdout"], "01234567");
        assert_eq!(v["stdoutTruncated"], true);

        // env_clear 后只注入 PATH。
        p.exec.max_output_bytes = 64 * 1024;
        let out = run_tool(&p, TOOL_EXEC, &json!({"argv": ["env"]})).unwrap();
        let v: Value = serde_json::from_str(&out).unwrap();
        let stdout = v["stdout"].as_str().unwrap();
        assert!(stdout.contains("PATH=/usr/bin:/bin"), "{stdout}");
        assert!(!stdout.contains("HOME="), "env must be cleared: {stdout}");
        std::fs::remove_dir_all(&ws).ok();
    }

    #[test]
    fn tool_specs_only_enabled_and_openai_shape() {
        let ws = temp_ws("specs");
        let mut p = policy_for(&ws);
        p.allow_write = false;
        p.allow_list_dir = false;
        p.allow_stat = false;
        p.exec.enabled = false;
        let specs = tool_specs(&p);
        assert_eq!(names(&specs), vec!["read_file".to_string()]);
        for spec in &specs {
            assert_eq!(spec["type"], "function");
            assert!(spec["function"]["name"].is_string());
            assert_eq!(spec["function"]["parameters"]["type"], "object");
            assert!(spec["function"]["parameters"]["required"].is_array());
        }

        p.allow_write = true;
        p.allow_list_dir = true;
        p.allow_stat = true;
        p.exec.enabled = true;
        let specs = tool_specs(&p);
        let n = names(&specs);
        for want in ["read_file", "write_file", "list_dir", "stat", "exec"] {
            assert!(n.contains(&want.to_string()), "missing {want}: {n:?}");
        }
        let exec = specs
            .iter()
            .find(|s| s["function"]["name"] == "exec")
            .unwrap();
        let desc = exec["function"]["description"].as_str().unwrap();
        assert!(desc.contains("不是安全沙箱"), "{desc}");
        assert_eq!(exec["function"]["parameters"]["required"][0], "argv");
        assert!(run_tool(&p, "write_file", &json!({"path": "a.txt"})).is_err());
        std::fs::remove_dir_all(&ws).ok();
    }
}
