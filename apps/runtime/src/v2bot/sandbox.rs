//! O5d / R20：`exec` 工具沙箱三选（bwrap / Landlock / Docker）探测、裁决与降级告警。
//!
//! 设计要点：
//! - **默认 `mode=off`**：`exec.enabled` 默认仍是 false，既有配置保持 M2.4 行为；
//!   需要沙箱的 bot 显式设 `tools.exec.sandbox.mode=auto|bwrap|landlock|docker`。
//! - **只读探测**：bwrap 只看 PATH 中是否存在可执行文件 + 非特权 userns 是否可用；
//!   Landlock 只调 `landlock_create_ruleset(NULL, 0, VERSION)` 取 ABI；docker 只看 CLI
//!   与守护进程 socket 是否可达——不执行 bwrap/docker、不拉镜像、不起容器。
//! - **不静默降级**：`auto` 无任何可用沙箱时默认**拒绝** exec（`allowUnsafe=true` 才允许
//!   无沙箱执行），并把中文告警输出到 `--v2-status` / `--v2-doctor` / `--v2-security-audit`
//!   以及 exec 的工具结果 JSON（新增 `sandbox` 键）。
//! - 沙箱约束：只读根 + 仅 workspace 可写 + 尽量禁网络；超时 kill / 输出截断 / env_clear /
//!   allowlist 沿用 `tools::exec_tool`。

use std::path::{Path, PathBuf};

use serde_json::{json, Value};

use super::tools::{ExecPolicy, DEFAULT_EXEC_TIMEOUT_SEC, DEFAULT_MAX_OUTPUT_BYTES};

pub const DEFAULT_DOCKER_IMAGE: &str = "debian:stable-slim";

/// `tools.exec.sandbox.mode`：`off|auto|bwrap|landlock|docker`，默认 [`SandboxMode::Off`]。
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum SandboxMode {
    Off,
    Auto,
    Bwrap,
    Landlock,
    Docker,
}

impl Default for SandboxMode {
    fn default() -> Self {
        Self::Off
    }
}

impl SandboxMode {
    pub fn parse(raw: &str) -> Option<Self> {
        match raw.trim().to_ascii_lowercase().as_str() {
            "off" => Some(Self::Off),
            "auto" => Some(Self::Auto),
            "bwrap" => Some(Self::Bwrap),
            "landlock" => Some(Self::Landlock),
            "docker" => Some(Self::Docker),
            _ => None,
        }
    }

    pub fn as_str(self) -> &'static str {
        match self {
            Self::Off => "off",
            Self::Auto => "auto",
            Self::Bwrap => "bwrap",
            Self::Landlock => "landlock",
            Self::Docker => "docker",
        }
    }
}

/// 实际生效的沙箱类别。
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum SandboxKind {
    Off,
    Bwrap,
    Landlock,
    Docker,
}

impl SandboxKind {
    pub fn as_str(self) -> &'static str {
        match self {
            Self::Off => "off",
            Self::Bwrap => "bwrap",
            Self::Landlock => "landlock",
            Self::Docker => "docker",
        }
    }
}

/// `tools.exec.sandbox` 配置（R20）。
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct ExecSandboxPolicy {
    pub mode: SandboxMode,
    /// 请求的沙箱全部不可用时，是否允许无沙箱降级执行（默认 false = 拒绝）。
    pub allow_unsafe: bool,
    /// 仅 `mode=docker` 使用的镜像（不自动拉取，需本机已有）。
    pub docker_image: String,
}

impl Default for ExecSandboxPolicy {
    fn default() -> Self {
        Self {
            mode: SandboxMode::Off,
            allow_unsafe: false,
            docker_image: DEFAULT_DOCKER_IMAGE.to_string(),
        }
    }
}

/// 单项探测结果（`detail` 为中文可读说明）。
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct ProbeItem {
    pub available: bool,
    pub detail: String,
    /// 探测到的可执行文件绝对路径（bwrap / docker；landlock 恒 None）。
    pub path: Option<String>,
}

impl ProbeItem {
    fn unavailable(detail: impl Into<String>) -> Self {
        Self {
            available: false,
            detail: detail.into(),
            path: None,
        }
    }
    fn available(detail: impl Into<String>, path: Option<String>) -> Self {
        Self {
            available: true,
            detail: detail.into(),
            path,
        }
    }
    pub fn to_value(&self) -> Value {
        json!({ "available": self.available, "detail": self.detail })
    }
}

/// 三选沙箱探测快照。
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct SandboxProbe {
    pub bwrap: ProbeItem,
    pub landlock: ProbeItem,
    pub docker: ProbeItem,
}

impl SandboxProbe {
    pub fn available(&self, kind: SandboxKind) -> bool {
        match kind {
            SandboxKind::Off => true,
            SandboxKind::Bwrap => self.bwrap.available,
            SandboxKind::Landlock => self.landlock.available,
            SandboxKind::Docker => self.docker.available,
        }
    }

    pub fn item(&self, kind: SandboxKind) -> Option<&ProbeItem> {
        match kind {
            SandboxKind::Off => None,
            SandboxKind::Bwrap => Some(&self.bwrap),
            SandboxKind::Landlock => Some(&self.landlock),
            SandboxKind::Docker => Some(&self.docker),
        }
    }

    /// auto 探测顺序：bwrap → landlock → docker。
    pub fn first_available(&self) -> Option<SandboxKind> {
        for kind in [
            SandboxKind::Bwrap,
            SandboxKind::Landlock,
            SandboxKind::Docker,
        ] {
            if self.available(kind) {
                return Some(kind);
            }
        }
        None
    }

    /// 汇总三项不可用原因（用于降级/拒绝告警）。
    pub fn unavailable_summary(&self) -> String {
        format!(
            "bwrap：{}；landlock：{}；docker：{}",
            self.bwrap.detail, self.landlock.detail, self.docker.detail
        )
    }

    pub fn to_value(&self) -> Value {
        json!({
            "bwrap": self.bwrap.to_value(),
            "landlock": self.landlock.to_value(),
            "docker": self.docker.to_value(),
        })
    }
}

/// 宿主探测事实（可注入，便于单测不依赖宿主环境）。
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct HostFacts {
    pub bwrap_path: Option<String>,
    pub unprivileged_userns: bool,
    pub landlock_abi: Option<u32>,
    pub docker_path: Option<String>,
    pub docker_daemon: bool,
}

/// 纯逻辑：把宿主事实转成中文探测结果。
pub fn probe(facts: &HostFacts) -> SandboxProbe {
    let bwrap = match (&facts.bwrap_path, facts.unprivileged_userns) {
        (None, _) => ProbeItem::unavailable("未安装 bwrap（tools.exec.path 未找到可执行文件）"),
        (Some(path), true) => ProbeItem::available(
            format!("bwrap 已安装（{path}）且非特权 user namespace 可用"),
            Some(path.clone()),
        ),
        (Some(path), false) => ProbeItem::unavailable(format!(
            "bwrap 已安装（{path}）但非特权 user namespace 不可用（unprivileged_userns_clone=0 或 max_user_namespaces=0）"
        )),
    };
    let landlock = match facts.landlock_abi {
        Some(abi) if abi > 0 => ProbeItem::available(format!("Landlock ABI v{abi} 可用"), None),
        _ => ProbeItem::unavailable("内核不支持 Landlock，或当前平台不是 Linux x86_64/aarch64"),
    };
    let docker = match (&facts.docker_path, facts.docker_daemon) {
        (None, _) => ProbeItem::unavailable("未安装 docker CLI（tools.exec.path 未找到可执行文件）"),
        (Some(path), false) => ProbeItem::unavailable(format!(
            "已安装 docker CLI（{path}）但守护进程不可达（未找到 /var/run/docker.sock 且未配置 DOCKER_HOST）"
        )),
        (Some(path), true) => ProbeItem::available(
            format!("docker CLI（{path}）与守护进程可用"),
            Some(path.clone()),
        ),
    };
    SandboxProbe {
        bwrap,
        landlock,
        docker,
    }
}

/// 探测宿主事实（只读：找可执行文件、读 /proc、stat socket，不执行 bwrap/docker）。
pub fn collect_host_facts(path_value: &str) -> HostFacts {
    HostFacts {
        bwrap_path: find_executable("bwrap", path_value),
        unprivileged_userns: detect_userns(),
        landlock_abi: probe_landlock_abi(),
        docker_path: find_executable("docker", path_value),
        docker_daemon: detect_docker_daemon(),
    }
}

/// 组合入口：按 `tools.exec.path`（缺省系统 PATH）探测宿主。
pub fn probe_host(exec: &ExecPolicy) -> SandboxProbe {
    let path_value = exec
        .path
        .clone()
        .unwrap_or_else(super::tools::default_exec_path);
    probe(&collect_host_facts(&path_value))
}

/// 在 `path_value`（冒号分隔目录，unix）中查找可执行文件；`name` 含 `/` 时按路径检查。
pub fn find_executable(name: &str, path_value: &str) -> Option<String> {
    let is_exec = |p: &Path| -> bool {
        let meta = match std::fs::metadata(p) {
            Ok(m) => m,
            Err(_) => return false,
        };
        if !meta.is_file() {
            return false;
        }
        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            meta.permissions().mode() & 0o111 != 0
        }
        #[cfg(not(unix))]
        {
            has_windows_exec_ext(p)
        }
    };
    if name.contains('/') || (cfg!(windows) && name.contains('\\')) {
        let p = Path::new(name);
        return if is_exec(p) {
            Some(name.to_string())
        } else {
            None
        };
    }
    let sep = if cfg!(windows) { ';' } else { ':' };
    #[cfg(windows)]
    let suffixes: Vec<String> = windows_pathext();
    #[cfg(not(windows))]
    let suffixes: Vec<String> = vec![String::new()];
    for dir in path_value.split(sep).map(str::trim) {
        if dir.is_empty() {
            continue;
        }
        for suffix in &suffixes {
            let cand = Path::new(dir).join(format!("{name}{suffix}"));
            if is_exec(&cand) {
                return Some(cand.to_string_lossy().to_string());
            }
        }
    }
    None
}

/// Windows：PATHEXT 列表（缺省 `.COM;.EXE;.BAT;.CMD`）。
#[cfg(windows)]
fn windows_pathext() -> Vec<String> {
    let raw = std::env::var("PATHEXT").unwrap_or_else(|_| ".COM;.EXE;.BAT;.CMD".to_string());
    raw.split(';')
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .map(|s| s.to_ascii_lowercase())
        .collect()
}

/// 非 Unix 平台：文件扩展名是否在 PATHEXT 中（Windows 不以 mode 位判断可执行）。
#[cfg(not(unix))]
fn has_windows_exec_ext(p: &Path) -> bool {
    #[cfg(windows)]
    {
        let ext = match p.extension().and_then(|e| e.to_str()) {
            Some(e) => format!(".{}", e.to_ascii_lowercase()),
            None => return false,
        };
        windows_pathext().iter().any(|x| *x == ext)
    }
    #[cfg(not(windows))]
    {
        let _ = p;
        true
    }
}

#[cfg(target_os = "linux")]
fn detect_userns() -> bool {
    if let Ok(s) = std::fs::read_to_string("/proc/sys/kernel/unprivileged_userns_clone") {
        if s.trim() == "0" {
            return false;
        }
    }
    if let Ok(s) = std::fs::read_to_string("/proc/sys/user/max_user_namespaces") {
        if let Ok(n) = s.trim().parse::<u64>() {
            if n == 0 {
                return false;
            }
        }
    }
    true
}

#[cfg(not(target_os = "linux"))]
fn detect_userns() -> bool {
    false
}

/// 探测 Landlock ABI：`landlock_create_ruleset(NULL, 0, LANDLOCK_CREATE_RULESET_VERSION)`。
pub fn probe_landlock_abi() -> Option<u32> {
    #[cfg(all(
        target_os = "linux",
        any(target_arch = "x86_64", target_arch = "aarch64")
    ))]
    {
        const LANDLOCK_CREATE_RULESET_VERSION: u32 = 1;
        const SYS_LANDLOCK_CREATE_RULESET: libc::c_long = 444;
        let rc = unsafe {
            libc::syscall(
                SYS_LANDLOCK_CREATE_RULESET,
                std::ptr::null::<libc::c_void>(),
                0usize,
                LANDLOCK_CREATE_RULESET_VERSION,
            )
        };
        if rc > 0 {
            Some(rc as u32)
        } else {
            None
        }
    }
    #[cfg(not(all(
        target_os = "linux",
        any(target_arch = "x86_64", target_arch = "aarch64")
    )))]
    {
        None
    }
}

#[cfg(unix)]
fn detect_docker_daemon() -> bool {
    if let Ok(host) = std::env::var("DOCKER_HOST") {
        let h = host.trim();
        if let Some(p) = h.strip_prefix("unix://") {
            return Path::new(p).exists();
        }
        if h.starts_with("tcp://") || h.starts_with("http://") || h.starts_with("https://") {
            // 远端守护进程：只认配置，不在探测阶段发起网络请求。
            return true;
        }
    }
    Path::new("/var/run/docker.sock").exists()
}

#[cfg(not(unix))]
fn detect_docker_daemon() -> bool {
    false
}

/// 沙箱裁决（请求模式 → 实际生效 + 是否降级/拒绝 + 中文告警）。
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct SandboxDecision {
    pub requested: SandboxMode,
    pub effective: SandboxKind,
    /// 请求了沙箱但未能生效（含 allowUnsafe 显式放宽）。
    pub degraded: bool,
    /// 请求了沙箱但不可用且未允许无沙箱执行 → 拒绝 exec。
    pub refused: bool,
    pub warning: Option<String>,
    pub refuse_reason: Option<String>,
}

impl SandboxDecision {
    pub fn to_value(&self) -> Value {
        json!({
            "mode": self.requested.as_str(),
            "effective": self.effective.as_str(),
            "degraded": self.degraded,
            "refused": self.refused,
            "warning": self.warning,
        })
    }
}

/// 纯逻辑裁决：按配置 mode + 探测结果决定 effective / 降级 / 拒绝。
pub fn resolve(exec: &ExecPolicy, probe: &SandboxProbe) -> SandboxDecision {
    let sandbox = &exec.sandbox;
    let requested = sandbox.mode;
    match requested {
        SandboxMode::Off => SandboxDecision {
            requested,
            effective: SandboxKind::Off,
            degraded: false,
            refused: false,
            warning: None,
            refuse_reason: None,
        },
        SandboxMode::Auto => match probe.first_available() {
            Some(kind) => SandboxDecision {
                requested,
                effective: kind,
                degraded: false,
                refused: false,
                warning: None,
                refuse_reason: None,
            },
            None => degrade_or_refuse(exec, probe, requested, None),
        },
        SandboxMode::Bwrap => explicit_or_degrade(exec, probe, SandboxKind::Bwrap),
        SandboxMode::Landlock => explicit_or_degrade(exec, probe, SandboxKind::Landlock),
        SandboxMode::Docker => explicit_or_degrade(exec, probe, SandboxKind::Docker),
    }
}

fn explicit_or_degrade(
    exec: &ExecPolicy,
    probe: &SandboxProbe,
    kind: SandboxKind,
) -> SandboxDecision {
    let requested = exec.sandbox.mode;
    if probe.available(kind) {
        return SandboxDecision {
            requested,
            effective: kind,
            degraded: false,
            refused: false,
            warning: None,
            refuse_reason: None,
        };
    }
    degrade_or_refuse(exec, probe, requested, Some(kind))
}

fn degrade_or_refuse(
    exec: &ExecPolicy,
    probe: &SandboxProbe,
    requested: SandboxMode,
    explicit: Option<SandboxKind>,
) -> SandboxDecision {
    let base = match explicit {
        Some(kind) => {
            let detail = probe
                .item(kind)
                .map(|i| i.detail.as_str())
                .unwrap_or("不可用");
            format!("请求的 exec 沙箱 {} 不可用：{detail}", kind.as_str())
        }
        None => format!("未探测到可用沙箱（{}）", probe.unavailable_summary()),
    };
    if exec.sandbox.allow_unsafe {
        let warning = format!(
            "{base}；已按 tools.exec.sandbox.allowUnsafe=true 降级为无沙箱执行（模型可直接读写宿主文件并访问网络，风险自负）"
        );
        SandboxDecision {
            requested,
            effective: SandboxKind::Off,
            degraded: true,
            refused: false,
            warning: Some(warning),
            refuse_reason: None,
        }
    } else {
        let reason = format!(
            "{base}；已拒绝 exec（不静默降级）。请安装 bwrap / 启用内核 Landlock / 启动 Docker 守护进程，或改用其他 tools.exec.sandbox.mode；确需无沙箱执行时显式设置 tools.exec.sandbox.allowUnsafe=true（不推荐）"
        );
        SandboxDecision {
            requested,
            effective: SandboxKind::Off,
            degraded: false,
            refused: true,
            warning: Some(base),
            refuse_reason: Some(reason),
        }
    }
}

/// 执行计划：最终启动的 program/args 与沙箱信息（纯函数可测）。
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct ExecPlan {
    pub program: String,
    pub args: Vec<String>,
    pub sandbox: SandboxKind,
    pub degraded: bool,
    pub warning: Option<String>,
}

impl ExecPlan {
    /// exec 工具结果里新增的 `sandbox` 键（只增不改既有键）。
    pub fn sandbox_value(&self, decision: &SandboxDecision) -> Value {
        json!({
            "mode": decision.requested.as_str(),
            "effective": self.sandbox.as_str(),
            "degraded": self.degraded,
            "warning": self.warning,
        })
    }
}

/// 纯逻辑：根据裁决构造最终执行计划（bwrap/docker 包装，或原样执行）。
pub fn build_plan(
    workspace_root: &Path,
    cwd: &Path,
    parts: &[String],
    path_value: &str,
    exec: &ExecPolicy,
    probe: &SandboxProbe,
) -> Result<(ExecPlan, SandboxDecision), super::V2Error> {
    let decision = resolve(exec, probe);
    if decision.refused {
        return Err(super::V2Error::Tool(format!(
            "exec 沙箱不可用：{}",
            decision
                .refuse_reason
                .clone()
                .unwrap_or_else(|| "沙箱不可用且未允许无沙箱执行".to_string())
        )));
    }
    let program = parts[0].clone();
    let rest: Vec<String> = parts[1..].to_vec();
    let ws = workspace_root.to_string_lossy().to_string();
    let cwd_s = cwd.to_string_lossy().to_string();
    let plan = match decision.effective {
        SandboxKind::Off => ExecPlan {
            program,
            args: rest,
            sandbox: SandboxKind::Off,
            degraded: decision.degraded,
            warning: decision.warning.clone(),
        },
        SandboxKind::Bwrap => {
            let bwrap = probe
                .bwrap
                .path
                .clone()
                .or_else(|| find_executable("bwrap", path_value))
                .ok_or_else(|| {
                    super::V2Error::Tool(
                        "exec 沙箱 bwrap 不可用：未找到 bwrap 可执行文件".to_string(),
                    )
                })?;
            let mut args = vec![
                "--die-with-parent".to_string(),
                "--unshare-net".to_string(),
                "--ro-bind".to_string(),
                "/".to_string(),
                "/".to_string(),
                "--dev".to_string(),
                "/dev".to_string(),
                "--proc".to_string(),
                "/proc".to_string(),
                "--bind".to_string(),
                ws.clone(),
                ws,
                "--chdir".to_string(),
                cwd_s,
                "--setenv".to_string(),
                "PATH".to_string(),
                path_value.to_string(),
                "--".to_string(),
                program,
            ];
            args.extend(rest);
            ExecPlan {
                program: bwrap,
                args,
                sandbox: SandboxKind::Bwrap,
                degraded: decision.degraded,
                warning: decision.warning.clone(),
            }
        }
        SandboxKind::Landlock => ExecPlan {
            program,
            args: rest,
            sandbox: SandboxKind::Landlock,
            degraded: decision.degraded,
            warning: decision.warning.clone(),
        },
        SandboxKind::Docker => {
            let docker = probe
                .docker
                .path
                .clone()
                .or_else(|| find_executable("docker", path_value))
                .ok_or_else(|| {
                    super::V2Error::Tool(
                        "exec 沙箱 docker 不可用：未找到 docker 可执行文件".to_string(),
                    )
                })?;
            let mut args = vec![
                "run".to_string(),
                "--rm".to_string(),
                "--network".to_string(),
                "none".to_string(),
                "--read-only".to_string(),
                "--tmpfs".to_string(),
                "/tmp:rw,noexec,nosuid".to_string(),
                "--cap-drop".to_string(),
                "ALL".to_string(),
                "--security-opt".to_string(),
                "no-new-privileges".to_string(),
                "-v".to_string(),
                format!("{ws}:{ws}"),
                "-w".to_string(),
                cwd_s,
                "--entrypoint".to_string(),
                program,
                exec.sandbox.docker_image.trim().to_string(),
            ];
            args.extend(rest);
            ExecPlan {
                program: docker,
                args,
                sandbox: SandboxKind::Docker,
                degraded: decision.degraded,
                warning: decision.warning.clone(),
            }
        }
    };
    Ok((plan, decision))
}

impl ExecPolicy {
    /// 本策略的探测输入 PATH（`tools.exec.path` 缺省用系统默认 PATH）。
    pub fn sandbox_path(&self) -> String {
        self.path
            .clone()
            .unwrap_or_else(super::tools::default_exec_path)
    }
}

#[cfg(all(
    target_os = "linux",
    any(target_arch = "x86_64", target_arch = "aarch64")
))]
mod landlock_impl {
    use std::os::fd::{FromRawFd, OwnedFd, RawFd};
    use std::path::Path;

    const SYS_CREATE_RULESET: libc::c_long = 444;
    const SYS_ADD_RULE: libc::c_long = 445;
    const LANDLOCK_RULE_PATH_BENEATH: u32 = 1;

    // Landlock ABI v1 写类访问位（不处理 READ/EXECUTE ⇒ 读根保持只读）。
    const ACCESS_FS_WRITE_FILE: u64 = 1 << 1;
    const ACCESS_FS_REMOVE_DIR: u64 = 1 << 4;
    const ACCESS_FS_REMOVE_FILE: u64 = 1 << 5;
    const ACCESS_FS_MAKE_CHAR: u64 = 1 << 6;
    const ACCESS_FS_MAKE_DIR: u64 = 1 << 7;
    const ACCESS_FS_MAKE_REG: u64 = 1 << 8;
    const ACCESS_FS_MAKE_SOCK: u64 = 1 << 9;
    const ACCESS_FS_MAKE_FIFO: u64 = 1 << 10;
    const ACCESS_FS_MAKE_BLOCK: u64 = 1 << 11;
    const ACCESS_FS_MAKE_SYM: u64 = 1 << 12;
    const ACCESS_FS_REFER: u64 = 1 << 13;
    const ACCESS_FS_TRUNCATE: u64 = 1 << 14;

    #[repr(C)]
    struct LandlockRulesetAttr {
        handled_access_fs: u64,
    }

    #[repr(C, packed)]
    struct LandlockPathBeneathAttr {
        allowed_access: u64,
        parent_fd: i32,
    }

    pub(super) fn access_mask(abi: u32) -> u64 {
        let mut mask = ACCESS_FS_WRITE_FILE
            | ACCESS_FS_REMOVE_DIR
            | ACCESS_FS_REMOVE_FILE
            | ACCESS_FS_MAKE_CHAR
            | ACCESS_FS_MAKE_DIR
            | ACCESS_FS_MAKE_REG
            | ACCESS_FS_MAKE_SOCK
            | ACCESS_FS_MAKE_FIFO
            | ACCESS_FS_MAKE_BLOCK
            | ACCESS_FS_MAKE_SYM;
        if abi >= 2 {
            mask |= ACCESS_FS_REFER;
        }
        if abi >= 3 {
            mask |= ACCESS_FS_TRUNCATE;
        }
        mask
    }

    /// 为 `<workspace>` 创建 Landlock 规则集（写访问仅允许 workspace 目录树）。
    /// 返回的 fd 在子进程 `pre_exec` 里 `landlock_restrict_self` 后关闭。
    pub(super) fn prepare_landlock_ruleset(workspace: &Path) -> Result<OwnedFd, String> {
        let abi = super::probe_landlock_abi().ok_or_else(|| "Landlock 不可用".to_string())?;
        let attr = LandlockRulesetAttr {
            handled_access_fs: access_mask(abi),
        };
        let ruleset_fd = unsafe {
            libc::syscall(
                SYS_CREATE_RULESET,
                &attr as *const LandlockRulesetAttr,
                std::mem::size_of::<LandlockRulesetAttr>(),
                0u32,
            )
        };
        if ruleset_fd < 0 {
            return Err(format!(
                "landlock_create_ruleset failed: {}",
                std::io::Error::last_os_error()
            ));
        }
        let ruleset_fd = ruleset_fd as RawFd;
        let dir = std::fs::File::open(workspace)
            .map_err(|e| format!("open workspace {}: {e}", workspace.display()))?;
        let path_attr = LandlockPathBeneathAttr {
            allowed_access: attr.handled_access_fs,
            parent_fd: std::os::fd::AsRawFd::as_raw_fd(&dir),
        };
        let rc = unsafe {
            libc::syscall(
                SYS_ADD_RULE,
                ruleset_fd,
                LANDLOCK_RULE_PATH_BENEATH,
                &path_attr as *const LandlockPathBeneathAttr,
                0u32,
            )
        };
        if rc < 0 {
            let err = std::io::Error::last_os_error();
            unsafe { libc::close(ruleset_fd) };
            return Err(format!("landlock_add_rule failed: {err}"));
        }
        Ok(unsafe { OwnedFd::from_raw_fd(ruleset_fd) })
    }

    /// 在子进程内生效：`prctl(PR_SET_NO_NEW_PRIVS)` + `landlock_restrict_self`（async-signal-safe）。
    ///
    /// # Safety
    /// 仅应在 `CommandExt::pre_exec` 中调用；`fd` 必须是本进程打开的 Landlock 规则集。
    pub(super) unsafe fn restrict_self(fd: RawFd) -> std::io::Result<()> {
        if libc::prctl(libc::PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0) != 0 {
            return Err(std::io::Error::last_os_error());
        }
        if libc::syscall(libc::SYS_landlock_restrict_self as libc::c_long, fd, 0u32) != 0 {
            return Err(std::io::Error::last_os_error());
        }
        Ok(())
    }
}

/// Landlock 规则集句柄：只有 Linux x86_64/aarch64 真正使用（Unix 用 `OwnedFd`）；
/// 其它平台（含 Windows / macOS）恒返回错误，句柄类型用 `()` 占位，保证跨平台可编译。
#[cfg(unix)]
pub type LandlockFd = std::os::fd::OwnedFd;
/// 非 Unix：Landlock 不可用（返回错误），句柄占位为 `()`。
#[cfg(not(unix))]
pub type LandlockFd = ();

/// 准备 Landlock 规则集；非 Linux x86_64/aarch64 直接返回错误。
pub fn prepare_landlock(workspace: &Path) -> Result<LandlockFd, String> {
    #[cfg(all(
        target_os = "linux",
        any(target_arch = "x86_64", target_arch = "aarch64")
    ))]
    {
        landlock_impl::prepare_landlock_ruleset(workspace)
    }
    #[cfg(not(all(
        target_os = "linux",
        any(target_arch = "x86_64", target_arch = "aarch64")
    )))]
    {
        let _ = workspace;
        Err("Landlock 仅支持 Linux x86_64/aarch64".to_string())
    }
}

/// 在子进程内启用 Landlock（供 `CommandExt::pre_exec` 调用）。
///
/// # Safety
/// 见 [`prepare_landlock`] 与 `pre_exec` 的安全约定；只能在子进程 fork 后、exec 前调用。
#[cfg(all(
    target_os = "linux",
    any(target_arch = "x86_64", target_arch = "aarch64")
))]
pub unsafe fn landlock_restrict_self(fd: std::os::fd::RawFd) -> std::io::Result<()> {
    landlock_impl::restrict_self(fd)
}

/// 给 `--v2-status` / `--v2-doctor` / `--v2-security-audit` 的中文摘要行。
pub fn summary_line(exec: &ExecPolicy, probe: &SandboxProbe, decision: &SandboxDecision) -> String {
    let mut line = format!(
        "mode={} effective={} degraded={} refused={}",
        decision.requested.as_str(),
        decision.effective.as_str(),
        decision.degraded,
        decision.refused
    );
    if let Some(warn) = &decision.warning {
        line.push_str(&format!(" warning={warn}"));
    }
    let _ = (exec, probe);
    line
}

/// 供测试/文档引用：`exec` 默认超时与输出上限（沿用 tools 常量）。
pub fn defaults_note() -> String {
    format!(
        "exec defaults unchanged: timeoutSec={DEFAULT_EXEC_TIMEOUT_SEC} maxOutputBytes={DEFAULT_MAX_OUTPUT_BYTES}"
    )
}

/// 规范化工作区路径（存在则 canonicalize，否则原样）。
pub fn canonical_workspace(workspace_root: &str) -> PathBuf {
    Path::new(workspace_root)
        .canonicalize()
        .unwrap_or_else(|_| PathBuf::from(workspace_root))
}
