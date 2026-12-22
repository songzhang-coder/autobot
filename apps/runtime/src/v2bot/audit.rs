//! O5a / R3：`--v2-security-audit` 分级安全检查。
//!
//! 约束：
//! - **只读**：只读配置、stat 令牌/证书/工作区文件、读取少量环境变量；
//!   不打开或创建 DB、不取锁、不写文件、不连接网关、不调用模型；
//! - **不改默认行为**：仅输出 PASS / WARN / FAIL 与中文问题/修法，不自动修改配置；
//! - 输出绝不包含节点令牌、模型 apiKey、`sk-`、`enc:v1:` 等凭据明文。
//!
//! 退出码：`0` 无 FAIL（可有 WARN）；`1` 至少一项 FAIL；`2` 配置读取/解析失败（由 CLI 处理）。

use std::path::Path;

use serde_json::{json, Value};

use super::config::{PermissionPolicy, V2BotConfig};

pub const AUDIT_CHECK_TOKEN_FILE: &str = "tokenFilePermissions";
pub const AUDIT_CHECK_EXEC_ENABLED: &str = "execEnabled";
pub const AUDIT_CHECK_PERMISSION_POLICY: &str = "permissionPolicy";
pub const AUDIT_CHECK_NODE_CHANNEL: &str = "nodeChannel";
pub const AUDIT_CHECK_WS_LOCAL_LOGIN: &str = "wsLocalLogin";
pub const AUDIT_CHECK_WORKSPACE_WRITE: &str = "workspaceWriteScope";
pub const AUDIT_CHECK_EXEC_PATH: &str = "execPathAllowlist";
/// O5d / R20：exec 沙箱（bwrap / Landlock / Docker）探测与降级检查。
pub const AUDIT_CHECK_EXEC_SANDBOX: &str = "execSandbox";

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum AuditLevel {
    Pass,
    Warn,
    Fail,
}

impl AuditLevel {
    pub fn as_str(self) -> &'static str {
        match self {
            Self::Pass => "PASS",
            Self::Warn => "WARN",
            Self::Fail => "FAIL",
        }
    }

    fn rank(self) -> u8 {
        match self {
            Self::Pass => 0,
            Self::Warn => 1,
            Self::Fail => 2,
        }
    }
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct AuditCheck {
    pub id: &'static str,
    pub title: &'static str,
    pub level: AuditLevel,
    pub detail: String,
    pub problem: String,
    pub fix: String,
}

fn pass(id: &'static str, title: &'static str, detail: impl Into<String>) -> AuditCheck {
    AuditCheck {
        id,
        title,
        level: AuditLevel::Pass,
        detail: detail.into(),
        problem: String::new(),
        fix: String::new(),
    }
}

fn warn(
    id: &'static str,
    title: &'static str,
    detail: impl Into<String>,
    problem: impl Into<String>,
    fix: impl Into<String>,
) -> AuditCheck {
    AuditCheck {
        id,
        title,
        level: AuditLevel::Warn,
        detail: detail.into(),
        problem: problem.into(),
        fix: fix.into(),
    }
}

fn fail(
    id: &'static str,
    title: &'static str,
    detail: impl Into<String>,
    problem: impl Into<String>,
    fix: impl Into<String>,
) -> AuditCheck {
    AuditCheck {
        id,
        title,
        level: AuditLevel::Fail,
        detail: detail.into(),
        problem: problem.into(),
        fix: fix.into(),
    }
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct AuditReport {
    pub checks: Vec<AuditCheck>,
}

impl AuditReport {
    /// 无 FAIL 即通过（WARN 不改变退出码）。
    pub fn passed(&self) -> bool {
        self.checks.iter().all(|c| c.level != AuditLevel::Fail)
    }

    pub fn exit_code(&self) -> i32 {
        if self.passed() {
            0
        } else {
            1
        }
    }

    pub fn count(&self, level: AuditLevel) -> usize {
        self.checks.iter().filter(|c| c.level == level).count()
    }

    pub fn to_value(&self) -> Value {
        let checks: Vec<Value> = self
            .checks
            .iter()
            .map(|c| {
                json!({
                    "id": c.id,
                    "title": c.title,
                    "level": c.level.as_str(),
                    "detail": c.detail,
                    "problem": c.problem,
                    "fix": c.fix,
                })
            })
            .collect();
        json!({
            "ok": self.passed(),
            "summary": {
                "pass": self.count(AuditLevel::Pass),
                "warn": self.count(AuditLevel::Warn),
                "fail": self.count(AuditLevel::Fail),
                "total": self.checks.len(),
            },
            "checks": checks,
        })
    }

    pub fn to_text(&self) -> String {
        let mut lines: Vec<String> = Vec::new();
        for c in &self.checks {
            lines.push(format!(
                "[{}] {}（{}）: {}",
                c.level.as_str(),
                c.id,
                c.title,
                c.detail
            ));
            if c.level != AuditLevel::Pass {
                lines.push(format!("    问题：{}", c.problem));
                lines.push(format!("    修法：{}", c.fix));
            }
        }
        lines.push(format!(
            "security-audit: {} passed, {} warn, {} failed",
            self.count(AuditLevel::Pass),
            self.count(AuditLevel::Warn),
            self.count(AuditLevel::Fail)
        ));
        lines.join("\n")
    }
}

/// 从配置文件解析 v2bot 配置并审计；配置缺失/非法返回中文错误（CLI 以退出码 2 处理）。
pub fn audit_file(path: &Path) -> Result<AuditReport, String> {
    match V2BotConfig::load_from_file_lenient(path, false) {
        Ok(Some(cfg)) => Ok(audit_config(&cfg)),
        Ok(None) => Err(format!("配置缺少 v2bot 段: {}", path.display())),
        Err(err) => Err(err.to_string()),
    }
}

/// 对已解析配置做八项只读安全检查（顺序固定，便于脚本/`--json` 消费）。
pub fn audit_config(cfg: &V2BotConfig) -> AuditReport {
    let sandbox_probe = super::sandbox::probe_host(&cfg.tools.exec);
    AuditReport {
        checks: vec![
            check_token_file_permissions(cfg),
            check_exec_enabled(cfg),
            check_permission_policy(cfg),
            check_node_channel(cfg),
            check_ws_local_login(),
            check_workspace_write_scope(cfg),
            check_exec_path_allowlist(cfg),
            check_exec_sandbox(cfg, &sandbox_probe),
        ],
    }
}

/// O5d / R20：exec 沙箱检查（只读探测；不执行 bwrap/docker）。
fn check_exec_sandbox(cfg: &V2BotConfig, probe: &super::sandbox::SandboxProbe) -> AuditCheck {
    use super::sandbox::{SandboxKind, SandboxMode};
    const ID: &str = AUDIT_CHECK_EXEC_SANDBOX;
    const TITLE: &str = "exec 沙箱 (tools.exec.sandbox)";
    if !cfg.tools.exec.enabled {
        return pass(
            ID,
            TITLE,
            format!(
                "tools.exec.enabled=false（exec 未启用，无需沙箱；当前 mode={}）",
                cfg.tools.exec.sandbox.mode.as_str()
            ),
        );
    }
    let decision = super::sandbox::resolve(&cfg.tools.exec, probe);
    match decision.requested {
        SandboxMode::Off => warn(
            ID,
            TITLE,
            "tools.exec.enabled=true，但 tools.exec.sandbox.mode=off（无沙箱执行）",
            "exec 已在无沙箱状态启用：模型可执行白名单命令，以运行用户身份读写宿主任意文件并访问网络，会放大 prompt injection 风险。",
            "在 v2bot.tools.exec.sandbox 设 \"mode\":\"auto\"（按 bwrap → Landlock → Docker 顺序自动选择可用者）；也可显式指定 bwrap/landlock/docker。",
        ),
        _ => {
            if decision.refused {
                fail(
                    ID,
                    TITLE,
                    format!(
                        "tools.exec.enabled=true，请求的沙箱（mode={}）不可用：{}",
                        decision.requested.as_str(),
                        probe.unavailable_summary()
                    ),
                    "exec 已启用，但请求的沙箱不可用：运行时会拒绝 exec（不静默降级），助手执行命令会失败。",
                    "安装 bwrap、启用内核 Landlock 或启动 Docker 守护进程；或改 tools.exec.sandbox.mode=auto/off；确需无沙箱执行才设 allowUnsafe=true（不推荐）。",
                )
            } else if decision.effective == SandboxKind::Off {
                warn(
                    ID,
                    TITLE,
                    decision
                        .warning
                        .clone()
                        .unwrap_or_else(|| "请求的沙箱不可用".into()),
                    "请求的沙箱不可用，已按 tools.exec.sandbox.allowUnsafe=true 降级为无沙箱执行：模型可直接读写宿主文件并访问网络。",
                    "安装 bwrap、启用内核 Landlock 或启动 Docker 守护进程，然后把 allowUnsafe 改回 false。",
                )
            } else {
                let detail = probe
                    .item(decision.effective)
                    .map(|i| i.detail.as_str())
                    .unwrap_or("可用");
                pass(
                    ID,
                    TITLE,
                    format!(
                        "exec 沙箱就绪：mode={} → effective={}（{detail}）",
                        decision.requested.as_str(),
                        decision.effective.as_str()
                    ),
                )
            }
        }
    }
}

fn env_flag(name: &str) -> Option<bool> {
    let raw = std::env::var(name).ok()?;
    let value = raw.trim().to_ascii_lowercase();
    match value.as_str() {
        "1" | "true" | "yes" | "on" => Some(true),
        "0" | "false" | "no" | "off" => Some(false),
        _ => None,
    }
}

fn bump_level(level: &mut AuditLevel, next: AuditLevel) {
    if next.rank() > level.rank() {
        *level = next;
    }
}

fn check_token_file_permissions(cfg: &V2BotConfig) -> AuditCheck {
    const ID: &str = AUDIT_CHECK_TOKEN_FILE;
    const TITLE: &str = "节点令牌文件权限";
    let path = cfg.node.token_file.trim();
    if path.is_empty() {
        let env_name = cfg.node.token_env.trim();
        let env_present = !env_name.is_empty()
            && std::env::var(env_name)
                .map(|v| !v.trim().is_empty())
                .unwrap_or(false);
        if env_present {
            return pass(
                ID,
                TITLE,
                format!("节点令牌来自环境变量 {env_name}（未使用 tokenFile）"),
            );
        }
        if cfg.node.enabled {
            let env_hint = if env_name.is_empty() {
                "AUTOBOT_NODE_TOKEN"
            } else {
                env_name
            };
            return fail(
                ID,
                TITLE,
                format!("node.enabled=true，但 tokenFile 为空且环境变量 {env_hint} 未设置"),
                "节点通道已启用却没有可用令牌：--v2-node 会拒绝启动，且无法确认令牌来源是否受限。",
                format!(
                    "创建仅本人可读的令牌文件（chmod 600 <path>）并设 v2bot.node.tokenFile=<path>；或将令牌导出到环境变量 {env_hint}。不要把令牌明文写进配置。"
                ),
            );
        }
        return pass(
            ID,
            TITLE,
            "节点通道未启用（node.enabled=false），无需节点令牌文件",
        );
    }
    let meta = match std::fs::metadata(path) {
        Ok(meta) => meta,
        Err(err) => {
            return fail(
                ID,
                TITLE,
                format!("令牌文件不可读: {path} ({err})"),
                "配置了 node.tokenFile 但文件不存在或不可读，节点将无法读取令牌。",
                format!(
                    "创建令牌文件并收紧权限：install -m 600 /dev/null {path}（随后写入令牌），确认属主为运行 autoai-runtime 的用户"
                ),
            )
        }
    };
    if !meta.is_file() {
        return fail(
            ID,
            TITLE,
            format!("tokenFile 不是普通文件: {path}"),
            "令牌路径不是普通文件（目录/设备等），无法保证权限与内容隔离。",
            format!("把 node.tokenFile 指向普通文件并运行 chmod 600 {path}"),
        );
    }
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        let mode = meta.permissions().mode() & 0o777;
        if mode == 0o600 {
            return pass(ID, TITLE, format!("令牌文件 {path} 权限 0600"));
        }
        if mode & 0o077 == 0 {
            return warn(
                ID,
                TITLE,
                format!("令牌文件 {path} 权限 {mode:04o}（仅属主可访问，但非标准 0600）"),
                "权限未开放给组/其他用户，但与本项目约定的 0600 不一致，后续工具/检查可能拒绝该文件。",
                format!("运行 chmod 600 {path}（保持仅属主可读写）"),
            );
        }
        return fail(
            ID,
            TITLE,
            format!("令牌文件 {path} 权限 {mode:04o} 过宽（组/其他用户可访问）"),
            "节点令牌文件对其他本机用户开放：任何本机账号可读取令牌并冒充该 runtime 节点连接网关。",
            format!(
                "立即运行 chmod 600 {path}，确认文件属主为运行 autoai-runtime 的用户；若怀疑已泄露请轮换节点令牌"
            ),
        );
    }
    #[cfg(not(unix))]
    {
        pass(
            ID,
            TITLE,
            format!("令牌文件存在: {path}（非 Unix 平台跳过 mode 检查，请手动确认仅当前用户可读）"),
        )
    }
}

fn check_exec_enabled(cfg: &V2BotConfig) -> AuditCheck {
    const ID: &str = AUDIT_CHECK_EXEC_ENABLED;
    const TITLE: &str = "命令执行工具 (exec)";
    if !cfg.tools.exec.enabled {
        return pass(
            ID,
            TITLE,
            "tools.exec.enabled=false（默认关闭，模型无法执行命令）",
        );
    }
    let allow_count = cfg.tools.exec.allow.len();
    let allow_summary = if allow_count == 0 {
        "allow 为空（所有命令都会被拒绝）".to_string()
    } else {
        format!("allow 白名单 {allow_count} 条")
    };
    warn(
        ID,
        TITLE,
        format!("tools.exec.enabled=true（{allow_summary}）"),
        "exec 已启用：模型可执行白名单中的命令；exec 不是安全沙箱（以运行用户身份读写文件、访问网络），会放大 prompt injection 风险。",
        "如非必需，设 v2bot.tools.exec.enabled=false；必须开启时把 tools.exec.allow 收敛到最小命令集，并同时设置 tools.exec.path 为可信目录白名单。",
    )
}

fn check_permission_policy(cfg: &V2BotConfig) -> AuditCheck {
    const ID: &str = AUDIT_CHECK_PERMISSION_POLICY;
    const TITLE: &str = "工具权限策略 (permissionPolicy)";
    match cfg.node.permission_policy {
        PermissionPolicy::Deny => warn(
            ID,
            TITLE,
            "node.permissionPolicy=deny（默认）",
            "默认 deny 会拒绝所有工具请求（含 read_file/list_dir/stat）：虽然保守，但装上后只读能力也不可用；仅适合作为非可信 bot 的保守起点。",
            "如希望只读可用，在 v2bot.node 设 \"permissionPolicy\":\"readonly\"；写/执行需浏览器确认用 \"ask\"；仅在受控调试才用 \"allow\"（本批不改变默认值）。",
        ),
        PermissionPolicy::ReadOnly => pass(
            ID,
            TITLE,
            "node.permissionPolicy=readonly（仅 read_file/list_dir/stat 放行，写/执行拒绝）",
        ),
        PermissionPolicy::Ask => pass(
            ID,
            TITLE,
            "node.permissionPolicy=ask（只读放行；写/执行需浏览器审批）",
        ),
        PermissionPolicy::Allow => fail(
            ID,
            TITLE,
            "node.permissionPolicy=allow",
            "allow 放行全部工具（含 write_file/exec），不经过审批：模型可直接改写文件或执行命令。",
            "改为 \"ask\"（写/执行需浏览器审批）或 \"readonly\"/\"deny\"（拒绝写/执行）；仅在受控调试环境短时使用 allow。",
        ),
    }
}

fn check_node_channel(cfg: &V2BotConfig) -> AuditCheck {
    const ID: &str = AUDIT_CHECK_NODE_CHANNEL;
    const TITLE: &str = "节点通道与 mTLS (WS_V2_NODE)";
    let ws_v2_node = env_flag("WS_V2_NODE");
    let env_note = match std::env::var("WS_V2_NODE") {
        Ok(value) => format!("WS_V2_NODE={}", value.trim()),
        Err(_) => "WS_V2_NODE 未设置".to_string(),
    };
    let mode = cfg.node.tls.mode.trim().to_ascii_lowercase();
    let mode = match mode.as_str() {
        "required" | "optional" | "off" => mode,
        _ => "off".to_string(),
    };
    if !cfg.node.enabled {
        if ws_v2_node == Some(true) {
            return warn(
                ID,
                TITLE,
                format!("v2bot.node.enabled=false，但 {env_note}"),
                "网关侧看起来已开启节点通道，而本机 runtime 未启用 v2 节点客户端，两边配置不一致（runtime 不会连接 /ws/v2/node）。",
                "如需节点通道：在 v2bot.node 设 enabled=true、url=wss://... 并配置 0600 tokenFile；否则在网关侧设 WS_V2_NODE=0 并移除相关配置。",
            );
        }
        return pass(
            ID,
            TITLE,
            format!("v2bot.node.enabled=false（离线单机模式，{env_note}；未启用 mTLS）"),
        );
    }
    let url = cfg.node.url.trim();
    let plain_ws = url.to_ascii_lowercase().starts_with("ws://");
    let mut level = AuditLevel::Pass;
    let mut details = vec![format!(
        "node.enabled=true url={url} tls.mode={mode} {env_note}"
    )];
    let mut problems: Vec<String> = Vec::new();
    let mut fixes: Vec<String> = Vec::new();
    if ws_v2_node == Some(false) {
        bump_level(&mut level, AuditLevel::Warn);
        problems.push(
            "runtime 已启用 node 通道，但环境 WS_V2_NODE=0：若这是网关侧配置，网关未注册 /ws/v2/node，runtime 将连不上".into(),
        );
        fixes.push(
            "在网关侧设置 WS_V2_NODE=1 并重启网关；或确认 runtime v2bot.node.enabled=false".into(),
        );
    }
    if plain_ws {
        bump_level(&mut level, AuditLevel::Warn);
        problems.push("节点 url 使用明文 ws://：令牌与消息在传输中不加密，仅适合本机回环".into());
        fixes.push("把 v2bot.node.url 改为 wss:// 并启用 mTLS（见 docs/v2-ops.md §7）".into());
    }
    let file_fields = [
        ("caFile", cfg.node.tls.ca_file.trim()),
        ("certFile", cfg.node.tls.cert_file.trim()),
        ("keyFile", cfg.node.tls.key_file.trim()),
    ];
    let missing_fields: Vec<&str> = file_fields
        .iter()
        .filter(|(_, path)| path.is_empty())
        .map(|(name, _)| *name)
        .collect();
    let missing_files: Vec<&str> = file_fields
        .iter()
        .filter(|(_, path)| !path.is_empty() && !Path::new(path).exists())
        .map(|(name, _)| *name)
        .collect();
    match mode.as_str() {
        "off" => {
            bump_level(&mut level, AuditLevel::Warn);
            problems.push(
                "未启用 mTLS（node.tls.mode=off）：节点令牌是唯一认证，网络路径可被窃听/中间人伪造"
                    .into(),
            );
            fixes.push(
                "设置 v2bot.node.tls.mode=\"required\" 并配置 caFile/certFile/keyFile（参见 docs/v2-ops.md §7）"
                    .into(),
            );
        }
        "required" => {
            if !missing_fields.is_empty() {
                bump_level(&mut level, AuditLevel::Fail);
                problems.push(format!(
                    "mTLS=required 但缺少证书配置：{}",
                    missing_fields.join(", ")
                ));
                fixes.push(
                    "补齐 v2bot.node.tls.caFile / certFile / keyFile（PEM 文件路径），或临时回退 mode=\"optional\" 并记录风险"
                        .into(),
                );
            } else if !missing_files.is_empty() {
                bump_level(&mut level, AuditLevel::Fail);
                problems.push(format!(
                    "mTLS=required 但证书文件不存在：{}",
                    missing_files.join(", ")
                ));
                fixes.push(
                    "检查 caFile/certFile/keyFile 路径是否存在且当前用户可读；用 agent-go ca show 确认证书状态"
                        .into(),
                );
            } else {
                details.push("mTLS=required 且 caFile/certFile/keyFile 已配置".into());
            }
        }
        "optional" => {
            if !missing_fields.is_empty() {
                bump_level(&mut level, AuditLevel::Warn);
                problems.push(format!(
                    "mTLS=optional 但未配置全证书（{} 缺失），实际退化为 token-only",
                    missing_fields.join(", ")
                ));
                fixes.push(
                    "补全 caFile/certFile/keyFile，或升级为 mode=\"required\" 强制双向证书".into(),
                );
            } else if !missing_files.is_empty() {
                bump_level(&mut level, AuditLevel::Warn);
                problems.push(format!(
                    "mTLS=optional 但证书文件不存在：{}",
                    missing_files.join(", ")
                ));
                fixes.push(
                    "检查 caFile/certFile/keyFile 路径是否存在且可读，或修复路径后重启 runtime"
                        .into(),
                );
            } else {
                details.push("mTLS=optional 且 caFile/certFile/keyFile 已配置".into());
            }
        }
        _ => {}
    }
    let detail = details.join("；");
    let problem = problems.join("；");
    let fix = fixes.join("；");
    match level {
        AuditLevel::Pass => pass(ID, TITLE, detail),
        AuditLevel::Warn => warn(ID, TITLE, detail, problem, fix),
        AuditLevel::Fail => fail(ID, TITLE, detail, problem, fix),
    }
}

fn check_ws_local_login() -> AuditCheck {
    const ID: &str = AUDIT_CHECK_WS_LOCAL_LOGIN;
    const TITLE: &str = "本机免登录 (WS_LOCAL_LOGIN)";
    match std::env::var("WS_LOCAL_LOGIN") {
        Ok(raw) => {
            let value = raw.trim();
            let lower = value.to_ascii_lowercase();
            if matches!(lower.as_str(), "1" | "true" | "yes" | "on") {
                fail(
                    ID,
                    TITLE,
                    format!("WS_LOCAL_LOGIN={value} 已启用"),
                    "环境变量 WS_LOCAL_LOGIN=1 开启本机免登录：任何能访问网关端口的请求都可以 local 身份进入；一旦反代或对外暴露等同无鉴权。",
                    "取消该环境变量（unset WS_LOCAL_LOGIN）并重启网关；生产改用 Google 登录并配置 AUTH_PUBLIC_URL + HTTPS（见 docs/production.md §2），并确认登录页不再出现 local 登录入口。",
                )
            } else if lower.is_empty() || lower == "0" || lower == "false" {
                pass(ID, TITLE, "WS_LOCAL_LOGIN 未启用（未开启本机免登）")
            } else {
                pass(
                    ID,
                    TITLE,
                    format!("WS_LOCAL_LOGIN={value}（未启用本机免登）"),
                )
            }
        }
        Err(_) => pass(ID, TITLE, "WS_LOCAL_LOGIN 未设置（未启用本机免登）"),
    }
}

fn check_workspace_write_scope(cfg: &V2BotConfig) -> AuditCheck {
    const ID: &str = AUDIT_CHECK_WORKSPACE_WRITE;
    const TITLE: &str = "工作区可写范围 (workspaceRoot / allowWrite)";
    let ws = cfg.tools.workspace_root.trim();
    let ws = if ws.is_empty() {
        cfg.workspace_root.trim()
    } else {
        ws
    };
    let home = std::env::var("HOME").ok();
    let dangerous = ws == "/"
        || home
            .as_deref()
            .map(|h| !h.trim().is_empty() && ws == h.trim())
            .unwrap_or(false);
    #[cfg(unix)]
    let loose_mode = {
        use std::os::unix::fs::PermissionsExt;
        std::fs::metadata(ws)
            .ok()
            .map(|meta| meta.permissions().mode() & 0o022 != 0)
            .unwrap_or(false)
    };
    #[cfg(not(unix))]
    let loose_mode = false;
    if !cfg.tools.allow_write {
        if dangerous {
            return warn(
                ID,
                TITLE,
                format!("tools.allowWrite=false，但 workspaceRoot={ws} 指向根目录或家目录"),
                "write_file 已关闭，但工作区仍指向根目录/家目录：后续若误开启 allowWrite，影响面会覆盖整个根目录或家目录。",
                "把 v2bot.workspaceRoot 改为专用目录（如 ~/.autoai/workspace）并 chmod 700 <workspaceRoot>。",
            );
        }
        return pass(
            ID,
            TITLE,
            format!("tools.allowWrite=false（write_file 已关闭），workspaceRoot={ws}"),
        );
    }
    if dangerous {
        return fail(
            ID,
            TITLE,
            format!("workspaceRoot={ws} 指向根目录/家目录，且 tools.allowWrite=true"),
            "模型可通过 write_file 在整个根目录或家目录内写文件（默认不覆盖，overwrite=true 时才覆盖），会波及私人文件或系统文件。",
            "把 v2bot.workspaceRoot 指向专用空目录（如 ~/.autoai/workspace）并 chmod 700 <workspaceRoot>；不需要写文件时设 v2bot.tools.allowWrite=false。",
        );
    }
    if loose_mode {
        return warn(
            ID,
            TITLE,
            format!("workspaceRoot={ws} 对组/其他用户可写，且 tools.allowWrite=true"),
            "工作区目录权限过宽（组或其他用户可写）：其他本机账号可篡改文件或预置覆盖目标，放大 write_file 影响。",
            format!("运行 chmod 700 {ws}（或至少去掉组/其他写权限），确认属主为运行 autoai-runtime 的用户。"),
        );
    }
    warn(
        ID,
        TITLE,
        format!(
            "tools.allowWrite=true，workspaceRoot={ws}（单次上限 {} B，默认不覆盖）",
            cfg.tools.max_write_bytes
        ),
        "write_file 默认开启且无逐次确认：模型可写入工作区内任意相对路径文件，overwrite=true 时可覆盖；如果 workspaceRoot 指向项目根或家目录会放大影响面。",
        format!("如无需写文件设 v2bot.tools.allowWrite=false；需要写时把 workspaceRoot 指向专用目录并 chmod 700 {ws}，不要把家目录或源码根设为工作区"),
    )
}

fn check_exec_path_allowlist(cfg: &V2BotConfig) -> AuditCheck {
    const ID: &str = AUDIT_CHECK_EXEC_PATH;
    const TITLE: &str = "exec PATH 白名单 (tools.exec.path)";
    let Some(path) = cfg.tools.exec.path.as_deref().map(str::trim) else {
        if cfg.tools.exec.enabled {
            return fail(
                ID,
                TITLE,
                "tools.exec.enabled=true，但未设置 tools.exec.path（子进程继承宿主 PATH）",
                "exec 已启用却未限定 PATH：allow 中的命令按宿主 PATH 解析，可能被用户可写目录里的同名程序劫持。",
                "设置 v2bot.tools.exec.path=\"/usr/bin:/bin\"（仅可信绝对目录），不要包含 . 或用户可写目录。",
            );
        }
        return warn(
            ID,
            TITLE,
            "未设置 tools.exec.path（exec 当前关闭，开启后将继承宿主 PATH）",
            "当前 exec 关闭，但一旦开启（tools.exec.enabled=true）子进程会继承宿主 PATH，缺少可执行文件解析白名单。",
            "提前设置 v2bot.tools.exec.path=\"/usr/bin:/bin\"（仅可信绝对目录；勿包含 .、空项或用户可写目录）。",
        );
    };
    let sep = if cfg!(windows) { ';' } else { ':' };
    let mut bad: Vec<String> = Vec::new();
    for entry in path.split(sep).map(str::trim) {
        if entry.is_empty() {
            bad.push("空条目".to_string());
        } else if entry == "." || entry == ".." || entry == "/" {
            bad.push(entry.to_string());
        } else if !entry.starts_with('/') && !(cfg!(windows) && entry.chars().nth(1) == Some(':')) {
            bad.push(entry.to_string());
        }
    }
    if !bad.is_empty() {
        let detail = format!("tools.exec.path 含不可信条目：{}", bad.join(", "));
        let problem = "exec 的 PATH 白名单包含相对路径、空项或根目录：命令解析可能被当前目录/可写目录中的同名程序劫持。";
        let fix = "改为只含可信绝对目录，如 v2bot.tools.exec.path=\"/usr/bin:/bin\"（不要包含 .、空项、/ 或用户可写目录）。";
        return if cfg.tools.exec.enabled {
            fail(ID, TITLE, detail, problem, fix)
        } else {
            warn(ID, TITLE, detail, problem, fix)
        };
    }
    pass(
        ID,
        TITLE,
        format!("tools.exec.path={path}（仅绝对目录白名单）"),
    )
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn level_text_and_counts_are_stable() {
        let report = AuditReport {
            checks: vec![
                pass("a", "甲", "ok"),
                warn("b", "乙", "detail", "问题", "修法"),
                fail("c", "丙", "detail", "问题", "修法"),
            ],
        };
        assert!(!report.passed());
        assert_eq!(report.exit_code(), 1);
        assert_eq!(report.count(AuditLevel::Pass), 1);
        assert_eq!(report.count(AuditLevel::Warn), 1);
        assert_eq!(report.count(AuditLevel::Fail), 1);
        let value = report.to_value();
        assert_eq!(value["ok"], json!(false));
        assert_eq!(value["summary"]["total"], json!(3));
        assert_eq!(value["checks"][1]["level"], json!("WARN"));
        let text = report.to_text();
        assert!(text.contains("[WARN] b"), "{text}");
        assert!(text.contains("问题：问题"), "{text}");
        assert!(text.contains("修法：修法"), "{text}");
        assert!(text.contains("1 passed, 1 warn, 1 failed"), "{text}");
    }
}
