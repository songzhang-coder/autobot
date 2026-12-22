//! M5.3 / S1：v2-node 客户端 mTLS 测试（离线夹具，不连真实网关）。
//!
//! 覆盖规划 §4 S1 的 T1–T5：
//! - T1 明文 `ws://` 非回环在 required 下拒绝（`insecure_transport`）；
//! - T2 用夹具 CA + 客户端证书构造 rustls 配置成功；
//! - T3 required 模式缺 CA/证书时报中文配置错误；
//! - T4 rustls 错误文本 → 稳定错误码（`certificate_required` / `certificate_expired`）；
//! - T5 证书到期判断与 14 天告警（S1-D3）。
//!
//! 真实握手（Go 网关 mTLS ↔ rustls 客户端）由 `scripts/v2-node-e2e.sh` 的 S1 小节覆盖。

#![cfg(feature = "v2-node")]

use std::path::PathBuf;

use autoai_runtime::v2bot::config::NodeTlsConfig;
use autoai_runtime::v2bot::node::client::NodeError;
use autoai_runtime::v2bot::node::tls::{
    build_client_config, cert_expiry, classify_tls_error, guard_transport, normalize_mode,
    tls_error_text, TLS_MODE_OFF, TLS_MODE_OPTIONAL, TLS_MODE_REQUIRED, TLS_WARN_DAYS,
};

fn fixture(name: &str) -> String {
    let mut path = PathBuf::from(env!("CARGO_MANIFEST_DIR"));
    path.push("tests/fixtures/tls");
    path.push(name);
    path.to_string_lossy().to_string()
}

fn tls_cfg(cert: &str, key: &str) -> NodeTlsConfig {
    NodeTlsConfig {
        mode: TLS_MODE_REQUIRED.to_string(),
        ca_file: fixture("ca.pem"),
        cert_file: fixture(cert),
        key_file: fixture(key),
        server_name: "127.0.0.1".to_string(),
    }
}

// T1：mode 归一化 + 明文传输护栏。
#[test]
fn t1_transport_guard_rejects_plaintext_non_loopback() {
    assert_eq!(normalize_mode(""), TLS_MODE_OFF);
    assert_eq!(normalize_mode("REQUIRED"), TLS_MODE_REQUIRED);
    assert_eq!(normalize_mode(" optional "), TLS_MODE_OPTIONAL);
    assert_eq!(normalize_mode("nonsense"), TLS_MODE_OFF);

    // 回环 + 明文：required 下也放行（本地自签体验），但 optional/off 一律放行。
    assert!(guard_transport("ws://127.0.0.1:18082/ws/v2/node", TLS_MODE_REQUIRED).is_ok());
    assert!(guard_transport("ws://localhost:18082/ws/v2/node", TLS_MODE_REQUIRED).is_ok());
    assert!(guard_transport("ws://[::1]:18082/ws/v2/node", TLS_MODE_REQUIRED).is_ok());
    // wss 永远允许（是否校验证书由 TLS 配置决定）。
    assert!(guard_transport("wss://gw.example.com/ws/v2/node", TLS_MODE_REQUIRED).is_ok());
    // 非回环明文 + required → insecure_transport。
    let err = guard_transport("ws://10.1.2.3:18082/ws/v2/node", TLS_MODE_REQUIRED).unwrap_err();
    let text = err.to_string();
    assert!(
        text.contains("insecure_transport"),
        "unexpected error: {text}"
    );
    assert!(
        tls_error_text("insecure_transport").contains("明文"),
        "中文文案缺失"
    );
    // optional 不强制：允许明文非回环（alpha 阶段兼容）。
    assert!(guard_transport("ws://10.1.2.3:18082/ws/v2/node", TLS_MODE_OPTIONAL).is_ok());
}

// T2：夹具 CA + 客户端证书 → rustls 配置。
#[test]
fn t2_build_client_config_from_fixtures() {
    let cfg = build_client_config(&tls_cfg("client.pem", "client-key.pem")).expect("client config");
    // 配置可用：能构造出 connector（这里只断言不 panic 且为 TLS 配置）。
    let _ = cfg.alpn_protocols.len();
}

// T3：required 模式缺 CA / 证书 / key → 中文配置错误。
#[test]
fn t3_missing_tls_material_reports_chinese_config_error() {
    let mut cfg = tls_cfg("client.pem", "client-key.pem");
    cfg.ca_file = String::new();
    let err = build_client_config(&cfg).unwrap_err();
    assert!(err.to_string().contains("caFile"), "unexpected: {err}");

    let mut cfg = tls_cfg("client.pem", "client-key.pem");
    cfg.cert_file = fixture("no-such-cert.pem");
    let err = build_client_config(&cfg).unwrap_err();
    assert!(
        err.to_string().contains("证书") || err.to_string().contains("certFile"),
        "unexpected: {err}"
    );

    let mut cfg = tls_cfg("client.pem", "client-key.pem");
    cfg.key_file = String::new();
    let err = build_client_config(&cfg).unwrap_err();
    assert!(!err.to_string().is_empty());

    // 过期证书：客户端仍能构造（TLS 层由服务端判定），但 doctor 必须告警。
    let expired = build_client_config(&tls_cfg("expired.pem", "expired-key.pem"));
    assert!(expired.is_ok());

    // optional 模式允许只校验服务端（不出示客户端证书），便于灰度。
    let mut optional = tls_cfg("client.pem", "client-key.pem");
    optional.mode = TLS_MODE_OPTIONAL.to_string();
    optional.cert_file.clear();
    optional.key_file.clear();
    assert!(build_client_config(&optional).is_ok());
}

// T4：rustls/网关错误文本 → 稳定错误码 + 中文下一步。
#[test]
fn t4_tls_error_classification() {
    assert_eq!(
        classify_tls_error("received fatal alert: CertificateRequired"),
        Some("certificate_required")
    );
    assert_eq!(
        classify_tls_error("invalid peer certificate: Expired"),
        Some("certificate_expired")
    );
    assert_eq!(
        classify_tls_error("received fatal alert: CertificateExpired"),
        Some("certificate_expired")
    );
    assert_eq!(
        classify_tls_error("invalid peer certificate: BadEncoding"),
        Some("certificate_invalid")
    );
    assert_eq!(
        classify_tls_error("Connection refused (os error 111)"),
        None
    );

    assert!(tls_error_text("certificate_required").contains("客户端证书"));
    assert!(tls_error_text("certificate_expired").contains("过期"));
    assert!(tls_error_text("node_mismatch").contains("节点"));
    assert!(!tls_error_text("unknown_code").is_empty());

    // 网关 node.reject{code:node_mismatch} 走既有 Rejected 分支。
    let rejected = NodeError::Rejected {
        reason: "node_mismatch".to_string(),
        supported_versions: vec![],
        message: "cert node id does not match".to_string(),
    };
    assert!(rejected.is_fatal());
}

// T5：证书到期与 14 天告警（S1-D3）。
#[test]
fn t5_cert_expiry_and_warning() {
    let fresh = cert_expiry(&fixture("client.pem")).expect("fresh cert");
    assert_eq!(fresh.node_id, "rt-0123456789abcdef");
    assert!(!fresh.expired);
    // 夹具证书为长有效期（CA 2036 年到期，不用近 90 天的短有效期，避免时间炸弹）。
    assert!(!fresh.warning, "长有效期夹具证书不应告警: {fresh:?}");
    assert!(
        fresh.days_left > TLS_WARN_DAYS,
        "days_left = {}",
        fresh.days_left
    );
    assert!(fresh.subject.contains("rt-0123456789abcdef"));

    let expired = cert_expiry(&fixture("expired.pem")).expect("expired cert");
    assert!(expired.expired);
    assert!(expired.warning);
    assert!(expired.days_left < 0);

    assert_eq!(TLS_WARN_DAYS, 14);

    let missing = cert_expiry(&fixture("nope.pem"));
    assert!(missing.is_err());
}

// T6（S1-D3）：`--v2-doctor` 对 mTLS 客户端证书做到期可视化，到期前 14 天内 / 已过期 FAIL。
#[test]
fn t6_doctor_reports_mtls_cert_expiry() {
    let dir = std::env::temp_dir().join(format!("v2bot-tls-doctor-{}", std::process::id()));
    let ws = dir.join("ws");
    std::fs::create_dir_all(&ws).expect("create temp ws");
    let cfg_path = dir.join("config.json");
    let write_cfg = |cert: &str| {
        let cfgs = doctor_cfg(&dir, &ws, &fixture(cert), &fixture("client-key.pem"));
        std::fs::write(&cfg_path, cfgs).expect("write config");
    };
    let run = || {
        std::process::Command::new(env!("CARGO_BIN_EXE_autoai-runtime"))
            .args(["--v2-doctor", "--config"])
            .arg(&cfg_path)
            .output()
            .expect("run doctor")
    };

    // 过期证书：credentialExpiry FAIL、exit 1，且明确给出 EXPIRED。
    write_cfg("expired.pem");
    let out = run();
    let stdout = String::from_utf8_lossy(&out.stdout).to_string();
    assert_eq!(out.status.code(), Some(1), "stdout={stdout}");
    assert!(stdout.contains("[FAIL] credentialExpiry"), "{stdout}");
    assert!(stdout.contains("status=EXPIRED"), "{stdout}");
    assert!(stdout.contains("daysLeft=-"), "{stdout}");

    // 长有效期证书：不告警。
    write_cfg("client.pem");
    let out = run();
    let stdout = String::from_utf8_lossy(&out.stdout).to_string();
    assert!(stdout.contains("[PASS] credentialExpiry"), "{stdout}");
    assert!(stdout.contains("status=OK"), "{stdout}");
    assert!(
        stdout.contains("certNodeId=rt-0123456789abcdef"),
        "{stdout}"
    );

    // 3 天后到期：进入 14 天告警窗 → FAIL + status=WARN（运行时用 openssl 现签，避免静态时间炸弹）。
    if let Some(soon) = issue_soon_cert(&dir) {
        let (cert_path, key_path) = soon;
        let cfgs = doctor_cfg(
            &dir,
            &ws,
            &cert_path.to_string_lossy(),
            &key_path.to_string_lossy(),
        );
        std::fs::write(&cfg_path, cfgs).expect("write config");
        let out = run();
        let stdout = String::from_utf8_lossy(&out.stdout).to_string();
        assert_eq!(out.status.code(), Some(1), "stdout={stdout}");
        assert!(stdout.contains("[FAIL] credentialExpiry"), "{stdout}");
        assert!(stdout.contains("status=WARN"), "{stdout}");
        assert!(stdout.contains("expired=false"), "{stdout}");
    } else {
        eprintln!("skip WARN 窗口断言：未找到可用的 openssl");
    }

    let _ = std::fs::remove_dir_all(&dir);
}

/// 生成 doctor 用配置 JSON（用 serde_json 序列化，避免 Windows 路径反斜杠破坏 JSON 转义）。
fn doctor_cfg(dir: &std::path::Path, ws: &std::path::Path, cert: &str, key: &str) -> String {
    serde_json::json!({
        "v2bot": {
            "enabled": true,
            "dbPath": dir.join("db.sqlite").to_string_lossy(),
            "workspaceRoot": ws.to_string_lossy(),
            "llm": {
                "baseUrl": "http://127.0.0.1:9",
                "apiKey": "test-key",
                "model": "mock-model",
                "timeoutSec": 20
            },
            "node": {
                "enabled": true,
                "url": "wss://127.0.0.1:18443/ws/v2/node",
                "features": ["bot.host"],
                "tls": {
                    "mode": "required",
                    "caFile": fixture("ca.pem"),
                    "certFile": cert,
                    "keyFile": key
                }
            }
        }
    })
    .to_string()
}

/// 用夹具 CA 现签一张 3 天后到期的客户端证书；openssl 不可用时返回 None。
fn issue_soon_cert(dir: &std::path::Path) -> Option<(PathBuf, PathBuf)> {
    let key = dir.join("soon-key.pem");
    let csr = dir.join("soon.csr");
    let cert = dir.join("soon.pem");
    let fixture_dir = |name: &str| fixture(name);
    let ca = fixture_dir("ca.pem");
    let ca_key = fixture_dir("ca-key.pem");
    let gen = std::process::Command::new("openssl")
        .args([
            "req",
            "-new",
            "-newkey",
            "ec",
            "-pkeyopt",
            "ec_paramgen_curve:P-256",
            "-nodes",
            "-keyout",
        ])
        .arg(&key)
        .args(["-out"])
        .arg(&csr)
        .args(["-subj", "/CN=rt-0123456789abcdef"])
        .output()
        .ok()?;
    if !gen.status.success() {
        return None;
    }
    let ext = dir.join("soon-ext.cnf");
    std::fs::write(
        &ext,
        "basicConstraints=CA:FALSE\nkeyUsage=digitalSignature\nextendedKeyUsage=clientAuth\nsubjectAltName=URI:spiffe://autobot/node/rt-0123456789abcdef\n",
    )
    .ok()?;
    let sign = std::process::Command::new("openssl")
        .args(["x509", "-req", "-in"])
        .arg(&csr)
        .args(["-CA"])
        .arg(&ca)
        .args(["-CAkey"])
        .arg(&ca_key)
        .args(["-set_serial", "0x2001", "-days", "3", "-sha256", "-extfile"])
        .arg(&ext)
        .arg("-out")
        .arg(&cert)
        .output()
        .ok()?;
    if !sign.status.success() {
        return None;
    }
    Some((cert, key))
}
