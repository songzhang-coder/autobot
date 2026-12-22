//! O5d / R20：exec 沙箱三选（bwrap / Landlock / Docker）探测、裁决、降级告警集成测试。
//!
//! 全部离线：纯逻辑用注入的 `HostFacts` / `SandboxProbe`，不执行 docker、不拉镜像、不起容器；
//! 真实子进程只用 `/bin/echo`、`/bin/sh` 与临时目录。无 bwrap 的环境稳定通过。
//!
//! 需要 `--features headless,v2-bot`。

#![cfg(all(feature = "headless", feature = "v2-bot"))]

use std::path::{Path, PathBuf};

use serde_json::{json, Value};

use autoai_runtime::v2bot::config::V2BotConfig;
use autoai_runtime::v2bot::sandbox::{
    self, ExecSandboxPolicy, HostFacts, SandboxKind, SandboxMode, SandboxProbe,
};
use autoai_runtime::v2bot::tools::ExecPolicy;

mod common;
use common::{temp_path, workspace};

fn facts_none() -> HostFacts {
    HostFacts {
        bwrap_path: None,
        unprivileged_userns: false,
        landlock_abi: None,
        docker_path: None,
        docker_daemon: false,
    }
}

fn probe_none() -> SandboxProbe {
    sandbox::probe(&facts_none())
}

fn probe_bwrap() -> SandboxProbe {
    sandbox::probe(&HostFacts {
        bwrap_path: Some("/usr/bin/bwrap".into()),
        unprivileged_userns: true,
        ..facts_none()
    })
}

fn probe_landlock() -> SandboxProbe {
    sandbox::probe(&HostFacts {
        landlock_abi: Some(4),
        ..facts_none()
    })
}

fn probe_docker() -> SandboxProbe {
    sandbox::probe(&HostFacts {
        docker_path: Some("/usr/bin/docker".into()),
        docker_daemon: true,
        ..facts_none()
    })
}

fn exec_with(sandbox: ExecSandboxPolicy) -> ExecPolicy {
    let mut exec = ExecPolicy::default();
    exec.enabled = true;
    exec.sandbox = sandbox;
    exec
}

fn policy(mode: SandboxMode, allow_unsafe: bool) -> ExecSandboxPolicy {
    ExecSandboxPolicy {
        mode,
        allow_unsafe,
        ..ExecSandboxPolicy::default()
    }
}

// ---------- 探测纯逻辑矩阵 ----------

#[test]
fn s1_probe_matrix_and_priority() {
    // 全不可用：三项都为空，中文原因可读。
    let p = probe_none();
    assert!(!p.bwrap.available && !p.landlock.available && !p.docker.available);
    assert!(p.bwrap.detail.contains("bwrap"), "{}", p.bwrap.detail);
    assert!(
        p.landlock.detail.contains("Landlock"),
        "{}",
        p.landlock.detail
    );
    assert!(p.docker.detail.contains("docker"), "{}", p.docker.detail);
    assert_eq!(p.first_available(), None);

    // bwrap 已安装但 userns 不可用 → 不可用且原因明确。
    let p = sandbox::probe(&HostFacts {
        bwrap_path: Some("/usr/bin/bwrap".into()),
        unprivileged_userns: false,
        ..facts_none()
    });
    assert!(!p.bwrap.available);
    assert!(
        p.bwrap.detail.contains("user namespace"),
        "{}",
        p.bwrap.detail
    );

    // bwrap-only：auto 选 bwrap，即使 landlock/docker 也可用也优先 bwrap。
    let p = probe_bwrap();
    assert_eq!(p.first_available(), Some(SandboxKind::Bwrap));
    assert_eq!(p.bwrap.path.as_deref(), Some("/usr/bin/bwrap"));

    // landlock + docker：auto 选 landlock。
    let p = sandbox::probe(&HostFacts {
        landlock_abi: Some(4),
        docker_path: Some("/usr/bin/docker".into()),
        docker_daemon: true,
        ..facts_none()
    });
    assert_eq!(p.first_available(), Some(SandboxKind::Landlock));

    // docker-only：auto 选 docker；docker 已装但守护进程不可达 → 不可用。
    let p = probe_docker();
    assert_eq!(p.first_available(), Some(SandboxKind::Docker));
    let p = sandbox::probe(&HostFacts {
        docker_path: Some("/usr/bin/docker".into()),
        docker_daemon: false,
        ..facts_none()
    });
    assert!(!p.docker.available);
    assert!(p.docker.detail.contains("守护进程"), "{}", p.docker.detail);

    // 汇总文本包含三项。
    let summary = probe_none().unavailable_summary();
    for want in ["bwrap", "landlock", "docker"] {
        assert!(summary.contains(want), "{summary}");
    }

    // 配置缺省：mode=off，allowUnsafe=false，dockerImage=debian:stable-slim。
    let d = ExecSandboxPolicy::default();
    assert_eq!(d.mode, SandboxMode::Off);
    assert!(!d.allow_unsafe);
    assert_eq!(d.docker_image, sandbox::DEFAULT_DOCKER_IMAGE);
}

// ---------- 裁决与降级/拒绝语义 ----------

#[test]
fn s2_resolve_auto_matrix() {
    // off：不探测、不降级、不告警。
    let d = sandbox::resolve(&exec_with(policy(SandboxMode::Off, false)), &probe_none());
    assert_eq!(d.effective, SandboxKind::Off);
    assert!(!d.degraded && !d.refused && d.warning.is_none());

    // auto + 有可用：按 bwrap→landlock→docker 选。
    let d = sandbox::resolve(&exec_with(policy(SandboxMode::Auto, false)), &probe_bwrap());
    assert_eq!(d.effective, SandboxKind::Bwrap);
    assert!(!d.degraded && !d.refused);
    let d = sandbox::resolve(
        &exec_with(policy(SandboxMode::Auto, false)),
        &probe_landlock(),
    );
    assert_eq!(d.effective, SandboxKind::Landlock);
    let d = sandbox::resolve(
        &exec_with(policy(SandboxMode::Auto, false)),
        &probe_docker(),
    );
    assert_eq!(d.effective, SandboxKind::Docker);

    // auto + 全不可用 + allowUnsafe=false：拒绝（不静默降级）。
    let d = sandbox::resolve(&exec_with(policy(SandboxMode::Auto, false)), &probe_none());
    assert!(d.refused, "{d:?}");
    assert!(!d.degraded);
    assert_eq!(d.effective, SandboxKind::Off);
    let reason = d.refuse_reason.as_deref().unwrap_or_default();
    assert!(
        reason.contains("拒绝") && reason.contains("allowUnsafe"),
        "{reason}"
    );
    assert!(reason.contains("bwrap") && reason.contains("landlock") && reason.contains("docker"));

    // auto + 全不可用 + allowUnsafe=true：显式降级 + 中文告警。
    let d = sandbox::resolve(&exec_with(policy(SandboxMode::Auto, true)), &probe_none());
    assert!(!d.refused && d.degraded, "{d:?}");
    assert_eq!(d.effective, SandboxKind::Off);
    let warn = d.warning.as_deref().unwrap_or_default();
    assert!(warn.contains("降级") && warn.contains("无沙箱"), "{warn}");
}

#[test]
fn s3_resolve_explicit_modes() {
    // 显式 bwrap 可用则用 bwrap，即使 landlock 也探测到。
    let p = sandbox::probe(&HostFacts {
        bwrap_path: Some("/usr/bin/bwrap".into()),
        unprivileged_userns: true,
        landlock_abi: Some(4),
        ..facts_none()
    });
    let d = sandbox::resolve(&exec_with(policy(SandboxMode::Bwrap, false)), &p);
    assert_eq!(d.effective, SandboxKind::Bwrap);

    // 显式 landlock → landlock（不是 bwrap）。
    let d = sandbox::resolve(&exec_with(policy(SandboxMode::Landlock, false)), &p);
    assert_eq!(d.effective, SandboxKind::Landlock);

    // 显式 docker 不可用：拒绝并给出该模式原因。
    let d = sandbox::resolve(&exec_with(policy(SandboxMode::Docker, false)), &p);
    assert!(d.refused, "{d:?}");
    let reason = d.refuse_reason.as_deref().unwrap_or_default();
    assert!(reason.contains("docker"), "{reason}");
    assert!(reason.contains("不可用"), "{reason}");

    // 显式 landlock 不可用：拒绝，不悄悄换成 docker。
    let d = sandbox::resolve(
        &exec_with(policy(SandboxMode::Landlock, false)),
        &probe_docker(),
    );
    assert!(d.refused);
    assert_eq!(d.effective, SandboxKind::Off);

    // 显式 docker + allowUnsafe=true：降级并告警。
    let d = sandbox::resolve(
        &exec_with(policy(SandboxMode::Docker, true)),
        &probe_bwrap(),
    );
    assert!(d.degraded && !d.refused, "{d:?}");
    assert!(d.warning.as_deref().unwrap_or_default().contains("降级"));

    // 结构化输出键（只增）：mode/effective/degraded/refused/warning。
    let v = d.to_value();
    assert_eq!(v["mode"], "docker");
    assert_eq!(v["effective"], "off");
    assert_eq!(v["degraded"], true);
    assert_eq!(v["refused"], false);
    assert!(v["warning"].as_str().unwrap_or_default().contains("降级"));
}

// ---------- 执行计划（bwrap / docker argv 断言） ----------

#[test]
fn s4_build_plan_wrappers() {
    let ws = PathBuf::from("/tmp/ws-r20");
    let cwd = ws.clone();
    let parts: Vec<String> = vec!["/bin/echo".into(), "hi".into()];
    let path_value = "/usr/bin:/bin";

    // bwrap：只读根 + 仅 workspace 可写 + 禁网 + 原命令。
    let exec = exec_with(policy(SandboxMode::Bwrap, false));
    let (plan, decision) =
        sandbox::build_plan(&ws, &cwd, &parts, path_value, &exec, &probe_bwrap()).expect("plan");
    assert_eq!(plan.sandbox, SandboxKind::Bwrap);
    assert_eq!(plan.program, "/usr/bin/bwrap");
    for flag in [
        "--die-with-parent",
        "--unshare-net",
        "--ro-bind",
        "/",
        "--dev",
        "--proc",
        "--bind",
        "--chdir",
        "/tmp/ws-r20",
        "--setenv",
        "PATH",
        "--",
        "/bin/echo",
        "hi",
    ] {
        assert!(
            plan.args.iter().any(|a| a == flag),
            "missing {flag}: {:?}",
            plan.args
        );
    }
    let idx_ro = plan.args.iter().position(|a| a == "--ro-bind").unwrap();
    assert_eq!(&plan.args[idx_ro + 1..idx_ro + 3], ["/", "/"]);
    let idx_bind = plan.args.iter().position(|a| a == "--bind").unwrap();
    assert_eq!(
        &plan.args[idx_bind + 1..idx_bind + 3],
        ["/tmp/ws-r20", "/tmp/ws-r20"]
    );
    let _ = decision;

    // docker：--network none / --read-only / cap-drop ALL / no-new-privileges / 只挂 workspace。
    let exec = exec_with(policy(SandboxMode::Docker, false));
    let (plan, _) =
        sandbox::build_plan(&ws, &cwd, &parts, path_value, &exec, &probe_docker()).expect("plan");
    assert_eq!(plan.sandbox, SandboxKind::Docker);
    assert_eq!(plan.program, "/usr/bin/docker");
    assert_eq!(&plan.args[..2], ["run", "--rm"]);
    assert!(plan.args.windows(2).any(|w| w == ["--network", "none"]));
    assert!(plan.args.iter().any(|a| a == "--read-only"));
    assert!(plan.args.windows(2).any(|w| w == ["--cap-drop", "ALL"]));
    assert!(plan
        .args
        .windows(2)
        .any(|w| w == ["--security-opt", "no-new-privileges"]));
    assert!(plan
        .args
        .windows(2)
        .any(|w| w == ["-v", "/tmp/ws-r20:/tmp/ws-r20"]));
    assert!(plan
        .args
        .windows(2)
        .any(|w| w == ["--entrypoint", "/bin/echo"]));
    // 镜像在 entrypoint 之后、原始参数之前。
    let img = plan
        .args
        .iter()
        .position(|a| a == sandbox::DEFAULT_DOCKER_IMAGE)
        .expect("image");
    assert_eq!(&plan.args[img + 1..], ["hi"]);

    // off：原样执行，不包装。
    let exec = exec_with(policy(SandboxMode::Off, false));
    let (plan, _) =
        sandbox::build_plan(&ws, &cwd, &parts, path_value, &exec, &probe_none()).expect("plan");
    assert_eq!(plan.sandbox, SandboxKind::Off);
    assert_eq!(plan.program, "/bin/echo");
    assert_eq!(plan.args, vec!["hi"]);

    // 拒绝：auto 无可用且 allowUnsafe=false → Err 中文原因。
    let exec = exec_with(policy(SandboxMode::Auto, false));
    let err = sandbox::build_plan(&ws, &cwd, &parts, path_value, &exec, &probe_none())
        .expect_err("must refuse");
    let msg = err.to_string();
    assert!(msg.contains("沙箱不可用") && msg.contains("拒绝"), "{msg}");

    // 沙箱结果 JSON（exec 工具输出新增键）：mode/effective/degraded/warning。
    let exec = exec_with(policy(SandboxMode::Auto, true));
    let (plan, decision) =
        sandbox::build_plan(&ws, &cwd, &parts, path_value, &exec, &probe_none()).expect("plan");
    let v = plan.sandbox_value(&decision);
    assert_eq!(v["mode"], "auto");
    assert_eq!(v["effective"], "off");
    assert_eq!(v["degraded"], true);
    assert!(v["warning"].as_str().unwrap_or_default().contains("降级"));
}

#[test]
fn s5_build_plan_bwrap_missing_and_docker_missing() {
    // probe 声称不可用但 build_plan 不会走到 bwrap；若有人手工拼出 effective=bwrap 而 path 缺失，
    // 只验证现有公开路径：auto 会选 landlock 而不是 bwrap。
    let ws = PathBuf::from("/tmp/ws-r20");
    let parts = vec!["/bin/echo".to_string()];
    let exec = exec_with(policy(SandboxMode::Auto, false));
    let (plan, decision) =
        sandbox::build_plan(&ws, &ws, &parts, "/bad/path", &exec, &probe_landlock()).expect("plan");
    assert_eq!(plan.sandbox, SandboxKind::Landlock);
    assert_eq!(plan.program, "/bin/echo");
    assert_eq!(plan.args, Vec::<String>::new());
    assert_eq!(decision.effective, SandboxKind::Landlock);

    // find_executable：仅认可执行文件。
    let bin = temp_path("find-bin");
    std::fs::create_dir_all(&bin).expect("mkdir");
    let f = bin.join("onlydata");
    std::fs::write(&f, "x").expect("write");
    assert!(sandbox::find_executable("onlydata", bin.to_string_lossy().as_ref()).is_none());
    let e = bin.join("toolx");
    std::fs::write(&e, "#!/bin/sh\nexit 0\n").expect("write");
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        std::fs::set_permissions(&e, std::fs::Permissions::from_mode(0o755)).expect("chmod");
        assert_eq!(
            sandbox::find_executable("toolx", bin.to_string_lossy().as_ref()).as_deref(),
            Some(e.to_string_lossy().as_ref())
        );
        // 含 `/` 的名字按路径检查。

        assert!(sandbox::find_executable(e.to_string_lossy().as_ref(), "").is_some());
    }
    #[cfg(windows)]
    {
        // Windows：按 PATHEXT 补全扩展名，仅含扩展名的文件才算可执行。
        let w = bin.join("toolx.exe");
        std::fs::write(&w, "MZ").expect("write");
        assert_eq!(
            sandbox::find_executable("toolx", bin.to_string_lossy().as_ref()).as_deref(),
            Some(w.to_string_lossy().as_ref())
        );
        assert!(sandbox::find_executable(w.to_string_lossy().as_ref(), "").is_some());
    }
    let _ = std::fs::remove_dir_all(&bin);
}

// ---------- 配置解析 ----------

#[test]
fn s6_config_parse_sandbox() {
    let root_default = json!({"v2bot": {"enabled": false}});
    let cfg = V2BotConfig::from_value(&root_default, false)
        .unwrap()
        .unwrap();
    assert_eq!(cfg.tools.exec.sandbox, ExecSandboxPolicy::default());
    assert_eq!(cfg.tools.exec.sandbox.mode, SandboxMode::Off);

    for (raw, want) in [
        ("off", SandboxMode::Off),
        ("auto", SandboxMode::Auto),
        ("bwrap", SandboxMode::Bwrap),
        ("landlock", SandboxMode::Landlock),
        ("docker", SandboxMode::Docker),
        (" AUTO ", SandboxMode::Auto),
    ] {
        let root = json!({"v2bot": {"enabled": false, "tools": {"exec": {
            "sandbox": {"mode": raw, "allowUnsafe": true, "dockerImage": "my/img:1"}
        }}}});
        let cfg = V2BotConfig::from_value(&root, false).unwrap().unwrap();
        assert_eq!(cfg.tools.exec.sandbox.mode, want, "mode={raw}");
        assert!(cfg.tools.exec.sandbox.allow_unsafe);
        assert_eq!(cfg.tools.exec.sandbox.docker_image, "my/img:1");
        // 其它 exec 字段不受影响（默认值仍保持）。
        assert_eq!(cfg.tools.exec.timeout_sec, 10);
        assert_eq!(cfg.tools.exec.max_output_bytes, 64 * 1024);
    }

    // null sandbox → 默认值。
    let root = json!({"v2bot": {"enabled": false, "tools": {"exec": {"sandbox": null}}}});
    let cfg = V2BotConfig::from_value(&root, false).unwrap().unwrap();
    assert_eq!(cfg.tools.exec.sandbox, ExecSandboxPolicy::default());

    // 非法值 → 中文配置错误。
    for (bad, needle) in [
        (json!({"mode": "seccomp"}), "off|auto|bwrap|landlock|docker"),
        (json!({"mode": 1}), "must be a string"),
        (json!({"allowUnsafe": "yes"}), "must be a boolean"),
        (json!({"dockerImage": "  "}), "non-empty string"),
    ] {
        let root = json!({"v2bot": {"enabled": false, "tools": {"exec": {"sandbox": bad}}}});
        let err = V2BotConfig::from_value(&root, false)
            .expect_err("must reject")
            .to_string();
        assert!(err.contains(needle), "needle={needle} err={err}");
    }
    let root = json!({"v2bot": {"enabled": false, "tools": {"exec": {"sandbox": []}}}});
    let err = V2BotConfig::from_value(&root, false)
        .expect_err("must reject")
        .to_string();
    assert!(err.contains("must be an object"), "{err}");
}

// ---------- 真实子进程（无 bwrap 环境稳定通过） ----------

#[test]
fn s7_host_probe_is_readonly_and_stable() {
    // 探测宿主只读、不 panic；结果与平台一致即可（本机通常 landlock 可用、bwrap 未装）。
    let exec = ExecPolicy::default();
    let probe = sandbox::probe_host(&exec);
    let _ = probe.to_value();
    let _ = sandbox::summary_line(&exec, &probe, &sandbox::resolve(&exec, &probe));
    if cfg!(all(
        target_os = "linux",
        any(target_arch = "x86_64", target_arch = "aarch64")
    )) {
        // 只读探测：即使失败也不报错。
        let _ = sandbox::probe_landlock_abi();
    }
    // canonical_workspace 对存在目录返回绝对路径。
    let ws = workspace("s7-ws");
    let canon = sandbox::canonical_workspace(ws.to_string_lossy().as_ref());
    assert!(canon.is_absolute());
    let _ = std::fs::remove_dir_all(&ws);
}

#[cfg(all(
    target_os = "linux",
    any(target_arch = "x86_64", target_arch = "aarch64")
))]
#[test]
fn s8_landlock_restricts_writes_outside_workspace() {
    if sandbox::probe_landlock_abi().is_none() {
        eprintln!("skip: Landlock 不可用");
        return;
    }
    use std::os::fd::AsRawFd;
    use std::os::unix::process::CommandExt;

    let ws = workspace("s8-ws");
    let outside = temp_path("s8-outside");
    let _ = std::fs::remove_dir_all(&outside);
    std::fs::create_dir_all(&outside).expect("mkdir outside");
    let ws_canon = sandbox::canonical_workspace(ws.to_string_lossy().as_ref());
    let script = format!(
        "echo ok > inside.txt; echo bad > {}/escape.txt; echo after",
        outside.display()
    );
    let mut cmd = std::process::Command::new("/bin/sh");
    cmd.args(["-c", &script])
        .current_dir(&ws)
        .env_clear()
        .env("PATH", "/usr/bin:/bin")
        .stdout(std::process::Stdio::piped())
        .stderr(std::process::Stdio::piped());
    let fd = sandbox::prepare_landlock(&ws_canon).expect("prepare landlock");
    let raw = fd.as_raw_fd();
    unsafe {
        cmd.pre_exec(move || sandbox::landlock_restrict_self(raw));
    }
    let out = cmd.output().expect("spawn sh");
    drop(fd);
    let stderr = String::from_utf8_lossy(&out.stderr).to_string();
    // workspace 内可写；workspace 外写入失败（只读根 + 仅 workspace 可写）。
    assert!(
        ws.join("inside.txt").exists(),
        "inside should be writable: {stderr}"
    );
    assert!(
        !outside.join("escape.txt").exists(),
        "outside must be blocked: {stderr}"
    );
    assert!(
        stderr.contains("Permission denied") || stderr.contains("Read-only"),
        "stderr={stderr}"
    );
    // 根目录读仍允许。
    assert!(Path::new("/etc/hostname").exists() || Path::new("/etc").is_dir());
    let _ = std::fs::remove_dir_all(&ws);
    let _ = std::fs::remove_dir_all(&outside);
}

// ---------- exec 工具端到端（mock LLM 离线） ----------

fn exec_cfg(
    mock_url: &str,
    db_path: &Path,
    ws: &Path,
    sandbox: Value,
) -> autoai_runtime::v2bot::config::V2BotConfig {
    let raw = json!({"v2bot": {
        "enabled": true,
        "dbPath": db_path.to_string_lossy(),
        "workspaceRoot": ws.to_string_lossy(),
        "llm": {"baseUrl": mock_url, "apiKey": "test-key", "model": "mock-model", "timeoutSec": 20},
        "tools": {"exec": {
            "enabled": true,
            "allow": ["/bin/echo"],
            "timeoutSec": 5,
            "path": "/nonexistent-r20-path",
            "sandbox": sandbox
        }}
    }});
    V2BotConfig::from_value(&raw, false).unwrap().unwrap()
}

fn run_one_exec(
    mock: &common::MockLlm,
    cfg: &autoai_runtime::v2bot::config::V2BotConfig,
    ws: &Path,
) -> String {
    use autoai_runtime::v2bot::db::Db;
    use autoai_runtime::v2bot::{now_secs, scheduler};
    use common::bot;
    let db_path = temp_path("r20-exec.sqlite");
    let now = now_secs();
    let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");
    db.upsert_bot(&bot(Some(now), "")).expect("upsert bot");
    let report = scheduler::run_due_wakes_once(&db, cfg, now).expect("run wake");
    assert_eq!(report.ran, 1);
    assert_eq!(mock.request_count(), 2, "tool call then final");
    let (_, second) = mock.request(1);
    let tool_msg = second["messages"]
        .as_array()
        .expect("messages")
        .iter()
        .find(|m| m["role"] == "tool")
        .expect("tool message");
    let text = tool_msg["content"].as_str().unwrap_or_default().to_string();
    drop(db);
    let _ = std::fs::remove_file(&db_path);
    let _ = ws;
    text
}

// R24：s9 三个分支都会真正执行 `/bin/echo`（argv allowlist + PATH/env_clear 属 Unix 语义），
// 因此只在 Unix 上跑；Windows 上的 exec 配置/拒绝路径由 v2bot_tools.rs 与 CLI 用例覆盖。
#[cfg(unix)]
#[test]
fn s9_exec_tool_refuses_when_sandbox_unavailable_and_honors_allow_unsafe() {
    let ws = workspace("s9-ws");
    // PATH 指向不存在目录 + 显式 mode=bwrap ⇒ 探测不到 bwrap ⇒ 默认拒绝。
    let mock = common::MockLlm::start(vec![
        json!({"choices": [{"message": {"role": "assistant", "content": null, "tool_calls": [
            {"id": "c1", "type": "function", "function": {"name": "exec",
             "arguments": "{\"argv\":[\"/bin/echo\",\"hello\"]}"}}
        ]}}]}),
        json!({"choices": [{"message": {"role": "assistant", "content": "done"}}]}),
    ]);
    let cfg = exec_cfg(
        &mock.base_url,
        &temp_path("s9a.sqlite"),
        &ws,
        json!({"mode": "bwrap"}),
    );
    let text = run_one_exec(&mock, &cfg, &ws);
    assert!(text.starts_with("ERROR:"), "{text}");
    assert!(text.contains("沙箱") && text.contains("拒绝"), "{text}");

    // allowUnsafe=true ⇒ 降级执行并带中文告警 + sandbox 键。
    let mock = common::MockLlm::start(vec![
        json!({"choices": [{"message": {"role": "assistant", "content": null, "tool_calls": [
            {"id": "c2", "type": "function", "function": {"name": "exec",
             "arguments": "{\"argv\":[\"/bin/echo\",\"hello-r20\"]}"}}
        ]}}]}),
        json!({"choices": [{"message": {"role": "assistant", "content": "done"}}]}),
    ]);
    let cfg = exec_cfg(
        &mock.base_url,
        &temp_path("s9b.sqlite"),
        &ws,
        json!({"mode": "bwrap", "allowUnsafe": true}),
    );
    let text = run_one_exec(&mock, &cfg, &ws);
    assert!(!text.starts_with("ERROR:"), "{text}");
    let v: Value = serde_json::from_str(&text).expect("exec output json");
    assert!(
        v["stdout"]
            .as_str()
            .unwrap_or_default()
            .contains("hello-r20"),
        "{text}"
    );
    assert_eq!(v["sandbox"]["mode"], "bwrap");
    assert_eq!(v["sandbox"]["effective"], "off");
    assert_eq!(v["sandbox"]["degraded"], true);
    assert!(
        v["sandbox"]["warning"]
            .as_str()
            .unwrap_or_default()
            .contains("降级"),
        "{text}"
    );
    // 既有键保持（只增不改）。
    for key in [
        "exitCode",
        "stdout",
        "stderr",
        "stdoutTruncated",
        "stderrTruncated",
    ] {
        assert!(v.get(key).is_some(), "missing {key}: {text}");
    }

    // mode=off：既有行为不变，sandbox.effective=off/degraded=false。
    let mock = common::MockLlm::start(vec![
        json!({"choices": [{"message": {"role": "assistant", "content": null, "tool_calls": [
            {"id": "c3", "type": "function", "function": {"name": "exec",
             "arguments": "{\"argv\":[\"/bin/echo\",\"plain\"]}"}}
        ]}}]}),
        json!({"choices": [{"message": {"role": "assistant", "content": "done"}}]}),
    ]);
    let cfg = exec_cfg(
        &mock.base_url,
        &temp_path("s9c.sqlite"),
        &ws,
        json!({"mode": "off"}),
    );
    let text = run_one_exec(&mock, &cfg, &ws);
    let v: Value = serde_json::from_str(&text).expect("exec output json");
    assert_eq!(v["sandbox"]["mode"], "off");
    assert_eq!(v["sandbox"]["effective"], "off");
    assert_eq!(v["sandbox"]["degraded"], false);
    assert!(v["sandbox"]["warning"].is_null(), "{text}");

    let _ = std::fs::remove_dir_all(&ws);
}

// ---------- status / doctor / audit 联动（新键只增不改） ----------

fn cli_out(args: &[&str]) -> std::process::Output {
    let mut cmd = std::process::Command::new(env!("CARGO_BIN_EXE_autoai-runtime"));
    cmd.args(args);
    for key in [
        "WS_LOCAL_LOGIN",
        "WS_V2_NODE",
        "AUTOBOT_NODE_TOKEN",
        "WS_V2_NODE_TLS_MODE",
        "WS_V2_NODE_TLS_CA_FILE",
        "WS_V2_NODE_TLS_CERT_FILE",
        "WS_V2_NODE_TLS_KEY_FILE",
    ] {
        cmd.env_remove(key);
    }
    cmd.output().expect("run autoai-runtime")
}

#[test]
fn s10_status_doctor_audit_expose_sandbox() {
    let ws = workspace("s10-ws");
    let cfg_path = temp_path("s10-cfg.json");
    let cfg = json!({"v2bot": {
        "enabled": true,
        "dbPath": temp_path("s10.sqlite").to_string_lossy(),
        "workspaceRoot": ws.to_string_lossy(),
        "llm": {"baseUrl": "http://127.0.0.1:9/v1", "apiKey": "k", "model": "m"},
        "tools": {"exec": {"enabled": true, "allow": ["/bin/echo"], "path": "/nonexistent-r20-path",
                            "sandbox": {"mode": "bwrap"}}}
    }});
    std::fs::write(&cfg_path, cfg.to_string()).expect("write cfg");
    let cfg_s = cfg_path.to_string_lossy().to_string();

    // --v2-status --json：新增 execSandbox 键（含 decision 与 probe）。
    let out = cli_out(&["--v2-status", "--json", "--config", &cfg_s]);
    let stdout = String::from_utf8_lossy(&out.stdout).to_string();
    assert!(out.status.success(), "status rc={:?} {stdout}", out.status);
    let v: Value = serde_json::from_str(&stdout).expect("status json");
    let sb = &v["execSandbox"];
    assert_eq!(sb["mode"], "bwrap", "{stdout}");
    assert_eq!(sb["effective"], "off");
    assert_eq!(sb["refused"], true);
    assert_eq!(sb["allowUnsafe"], false);
    assert!(sb["probe"]["bwrap"]["available"] == false, "{stdout}");
    assert!(sb["probe"]["landlock"].is_object() && sb["probe"]["docker"].is_object());
    // 既有键保持。
    for key in [
        "schemaVersion",
        "dbPath",
        "counts",
        "bots",
        "outboxByStatus",
        "llm",
    ] {
        assert!(v.get(key).is_some(), "missing status key {key}: {stdout}");
    }

    // --v2-doctor：新增 sandbox 检查项且为 FAIL（exec 启用但沙箱不可用→拒绝）。
    let out = cli_out(&["--v2-doctor", "--config", &cfg_s]);
    let stdout = String::from_utf8_lossy(&out.stdout).to_string();
    assert!(stdout.contains("sandbox"), "{stdout}");
    assert!(stdout.contains("FAIL"), "{stdout}");
    assert!(stdout.contains("exec 已启用但沙箱不可用"), "{stdout}");

    // --v2-security-audit --json：新增 execSandbox 检查项，拒绝时 fail。
    let out = cli_out(&["--v2-security-audit", "--json", "--config", &cfg_s]);
    let stdout = String::from_utf8_lossy(&out.stdout).to_string();
    let v: Value = serde_json::from_str(&stdout).expect("audit json");
    let checks = v["checks"].as_array().expect("checks");
    let sb = checks
        .iter()
        .find(|c| c["id"] == "execSandbox")
        .expect("execSandbox check");
    assert_eq!(sb["level"], "FAIL", "{stdout}");
    assert_eq!(checks.len(), 8, "{stdout}");
    assert_ne!(out.status.code(), Some(0), "fail audit exits nonzero");

    // exec 启用 + mode=off → audit warn；doctor FAIL；status degraded=false refused=false。
    let cfg_off = json!({"v2bot": {
        "enabled": true,
        "dbPath": temp_path("s10b.sqlite").to_string_lossy(),
        "workspaceRoot": ws.to_string_lossy(),
        "llm": {"baseUrl": "http://127.0.0.1:9/v1", "apiKey": "k", "model": "m"},
        "tools": {"exec": {"enabled": true, "allow": ["/bin/echo"], "path": "/nonexistent-r20-path"}}
    }});
    let cfg_off_path = temp_path("s10b-cfg.json");
    std::fs::write(&cfg_off_path, cfg_off.to_string()).expect("write cfg2");
    let out = cli_out(&[
        "--v2-security-audit",
        "--json",
        "--config",
        cfg_off_path.to_string_lossy().as_ref(),
    ]);
    let stdout = String::from_utf8_lossy(&out.stdout).to_string();
    let v: Value = serde_json::from_str(&stdout).expect("audit json off");
    let sb = v["checks"]
        .as_array()
        .expect("checks")
        .iter()
        .find(|c| c["id"] == "execSandbox")
        .expect("execSandbox check")
        .clone();
    assert_eq!(sb["level"], "WARN", "{stdout}");

    // --v2-check-config：只增行（sandbox 摘要 + 探测 + WARNING）。
    let out = cli_out(&["--v2-check-config", "--config", &cfg_s]);
    let stdout = String::from_utf8_lossy(&out.stdout).to_string();
    assert!(stdout.contains("tools.exec.sandbox.mode=bwrap"), "{stdout}");
    assert!(stdout.contains("sandbox.probe: bwrap="), "{stdout}");
    assert!(stdout.contains("WARNING"), "{stdout}");

    // exec 未启用：audit pass、doctor PASS sandbox，且不打印 WARNING。
    let cfg_disabled = json!({"v2bot": {
        "enabled": true,
        "dbPath": temp_path("s10c.sqlite").to_string_lossy(),
        "workspaceRoot": ws.to_string_lossy(),
        "llm": {"baseUrl": "http://127.0.0.1:9/v1", "apiKey": "k", "model": "m"}
    }});
    let p3 = temp_path("s10c-cfg.json");
    std::fs::write(&p3, cfg_disabled.to_string()).expect("write cfg3");
    let out = cli_out(&[
        "--v2-security-audit",
        "--json",
        "--config",
        p3.to_string_lossy().as_ref(),
    ]);
    let stdout = String::from_utf8_lossy(&out.stdout).to_string();
    let v: Value = serde_json::from_str(&stdout).expect("audit json disabled");
    let sb = v["checks"]
        .as_array()
        .expect("checks")
        .iter()
        .find(|c| c["id"] == "execSandbox")
        .expect("execSandbox check")
        .clone();
    assert_eq!(sb["level"], "PASS", "{stdout}");

    let _ = std::fs::remove_file(&cfg_path);
    let _ = std::fs::remove_file(&cfg_off_path);
    let _ = std::fs::remove_file(&p3);
    let _ = std::fs::remove_dir_all(&ws);
}
