//! v2-node 客户端 mTLS（M5.3 / S1）。
//!
//! - [`normalize_mode`]：`off|optional|required` 归一化（与网关 `WS_V2_NODE_TLS_MODE` 同口径）；
//! - [`guard_transport`]：`mode=required` 下拒绝非回环明文 `ws://`（`insecure_transport`）；
//! - [`build_client_config`]：用 `caFile` + `certFile` + `keyFile` 构造 rustls 客户端配置
//!   （强制校验服务端证书，绝不跳过校验；缺任何一项给中文配置错误）；
//! - [`classify_tls_error`] / [`tls_error_text`]：把 rustls/网关错误文本映射为稳定错误码与中文下一步；
//! - [`cert_expiry`]：读取客户端证书到期时间，到期前 14 天告警（S1-D3）。
//!
//! 任何错误都不打印私钥/证书内容或 token。

use std::fs;
use std::sync::Arc;
use std::time::{SystemTime, UNIX_EPOCH};

use base64::Engine as _;
use rustls::pki_types::{CertificateDer, PrivateKeyDer};
use rustls::{ClientConfig, RootCertStore};
use x509_parser::extensions::GeneralName;

use super::client::NodeError;
use crate::v2bot::config::NodeTlsConfig;

pub const TLS_MODE_OFF: &str = "off";
pub const TLS_MODE_OPTIONAL: &str = "optional";
pub const TLS_MODE_REQUIRED: &str = "required";

/// S1-D3：证书默认有效期 90 天，到期前 14 天开始告警。
pub const TLS_WARN_DAYS: i64 = 14;

/// node TLS mode 归一化（大小写/空白不敏感；非法值回退 `off`，与网关一致）。
pub fn normalize_mode(raw: &str) -> &'static str {
    match raw.trim().to_ascii_lowercase().as_str() {
        "optional" => TLS_MODE_OPTIONAL,
        "required" => TLS_MODE_REQUIRED,
        _ => TLS_MODE_OFF,
    }
}

fn url_host(url: &str) -> String {
    let rest = url.split("://").nth(1).unwrap_or("");
    let authority = rest.split(['/', '?', '#']).next().unwrap_or("");
    let hostport = authority.rsplit('@').next().unwrap_or(authority);
    if let Some(stripped) = hostport.strip_prefix('[') {
        return stripped.split(']').next().unwrap_or("").to_string();
    }
    hostport.split(':').next().unwrap_or("").to_string()
}

fn is_loopback_host(host: &str) -> bool {
    let h = host.trim().to_ascii_lowercase();
    h == "127.0.0.1" || h == "localhost" || h == "::1" || h == "[::1]"
}

/// 传输层护栏：`mode=required` 时非回环 `ws://` 直接拒绝（`insecure_transport`）；
/// `wss://` 永远通过（证书校验由 [`build_client_config`] 负责）；回环 `ws://` 允许本地自签体验。
pub fn guard_transport(url: &str, mode: &str) -> Result<(), NodeError> {
    let mode = normalize_mode(mode);
    let trimmed = url.trim();
    let lower = trimmed.to_ascii_lowercase();
    if lower.starts_with("wss://") {
        return Ok(());
    }
    if lower.starts_with("ws://") {
        let host = url_host(&lower);
        if is_loopback_host(&host) || mode != TLS_MODE_REQUIRED {
            return Ok(());
        }
        return Err(NodeError::Config(format!(
            "insecure_transport: {}（{}）",
            tls_error_text("insecure_transport"),
            trimmed
        )));
    }
    Err(NodeError::Config(format!(
        "节点地址必须以 ws:// 或 wss:// 开头：{trimmed}"
    )))
}

/// 解析 PEM 块（base64 → DER）。`label` 例如 `CERTIFICATE` / `PRIVATE KEY`。
fn pem_blocks(text: &str, label: &str) -> Result<Vec<Vec<u8>>, String> {
    let begin = format!("-----BEGIN {label}-----");
    let end = format!("-----END {label}-----");
    let mut out = Vec::new();
    let mut rest = text;
    while let Some(start) = rest.find(&begin) {
        let after = &rest[start + begin.len()..];
        let Some(finish) = after.find(&end) else {
            return Err(format!("{label} PEM 缺少 END 标记"));
        };
        let body: String = after[..finish]
            .chars()
            .filter(|c| !c.is_whitespace())
            .collect();
        let der = base64::engine::general_purpose::STANDARD
            .decode(body.as_bytes())
            .map_err(|err| format!("{label} PEM base64 无效: {err}"))?;
        out.push(der);
        rest = &after[finish + end.len()..];
    }
    Ok(out)
}

fn read_certificates(path: &str) -> Result<Vec<CertificateDer<'static>>, String> {
    let raw = fs::read_to_string(path).map_err(|err| format!("无法读取文件 {path}: {err}"))?;
    let ders = pem_blocks(&raw, "CERTIFICATE")?;
    if ders.is_empty() {
        return Err(format!("文件中没有 CERTIFICATE PEM 块: {path}"));
    }
    Ok(ders.into_iter().map(CertificateDer::from).collect())
}

fn read_private_key(path: &str) -> Result<PrivateKeyDer<'static>, String> {
    let raw = fs::read_to_string(path).map_err(|err| format!("无法读取文件 {path}: {err}"))?;
    for (label, kind) in [
        ("PRIVATE KEY", "pkcs8"),
        ("EC PRIVATE KEY", "sec1"),
        ("RSA PRIVATE KEY", "pkcs1"),
    ] {
        let ders = pem_blocks(&raw, label)?;
        if let Some(der) = ders.into_iter().next() {
            return Ok(match kind {
                "pkcs8" => PrivateKeyDer::Pkcs8(der.into()),
                "sec1" => PrivateKeyDer::Sec1(der.into()),
                _ => PrivateKeyDer::Pkcs1(der.into()),
            });
        }
    }
    Err(format!("文件中没有 PRIVATE KEY PEM 块: {path}"))
}

/// 构造 mTLS rustls 客户端配置（校验服务端证书 + 出示客户端证书）。
///
/// 缺 `caFile`/`certFile`/`keyFile` 或文件不可读/格式错误时返回中文配置错误；
/// 过期证书不在此处拒绝（由服务端握手时判定，`--v2-doctor`/`cert_expiry` 负责提前告警）。
pub fn build_client_config(cfg: &NodeTlsConfig) -> Result<ClientConfig, NodeError> {
    let ca_file = cfg.ca_file.trim();
    if ca_file.is_empty() {
        return Err(NodeError::Config(
            "node.tls.caFile 未配置：mTLS 需要 CA 证书（PEM），可用 `autobot ca init` 生成".into(),
        ));
    }
    let cert_file = cfg.cert_file.trim();
    let key_file = cfg.key_file.trim();
    let mode = normalize_mode(&cfg.mode);
    if cert_file.is_empty() && key_file.is_empty() {
        // optional/off 允许仅校验服务端（不出示客户端证书）；required 必须配置客户端证书。
        if mode == TLS_MODE_REQUIRED {
            return Err(NodeError::Config(
                "node.tls.certFile 未配置：mTLS required 需要客户端证书（PEM），可用 `autobot ca issue` 签发"
                    .into(),
            ));
        }
    } else if cert_file.is_empty() {
        return Err(NodeError::Config(
            "node.tls.certFile 未配置：已配置 keyFile 时必须同时提供客户端证书（PEM）".into(),
        ));
    } else if key_file.is_empty() {
        return Err(NodeError::Config(
            "node.tls.keyFile 未配置：mTLS 需要客户端私钥（PEM，权限建议 0600）".into(),
        ));
    }

    let _ = rustls::crypto::aws_lc_rs::default_provider().install_default();

    let mut roots = RootCertStore::empty();
    let ca_certs = read_certificates(ca_file)
        .map_err(|err| NodeError::Config(format!("读取 node.tls.caFile 失败：{err}")))?;
    for cert in ca_certs {
        roots
            .add(cert)
            .map_err(|err| NodeError::Config(format!("node.tls.caFile 证书无效：{err}")))?;
    }

    let builder = ClientConfig::builder().with_root_certificates(roots);
    if cert_file.is_empty() && key_file.is_empty() {
        return Ok(builder.with_no_client_auth());
    }
    let client_certs = read_certificates(cert_file).map_err(|err| {
        NodeError::Config(format!("读取客户端证书（node.tls.certFile）失败：{err}"))
    })?;
    let key = read_private_key(key_file).map_err(|err| {
        NodeError::Config(format!("读取客户端私钥（node.tls.keyFile）失败：{err}"))
    })?;
    let config = builder
        .with_client_auth_cert(client_certs, key)
        .map_err(|err| NodeError::Config(format!("客户端证书/私钥不匹配或无效：{err}")))?;
    Ok(config)
}

/// rustls/网关错误文本 → 稳定错误码（非 TLS 错误返回 `None`）。
pub fn classify_tls_error(text: &str) -> Option<&'static str> {
    let lower = text.to_ascii_lowercase();
    if lower.contains("certificaterequired")
        || lower.contains("certificate required")
        || lower.contains("client certificate required")
    {
        return Some("certificate_required");
    }
    if lower.contains("certificateexpired")
        || lower.contains("certificate expired")
        || (lower.contains("certificate") && lower.contains("expired"))
    {
        return Some("certificate_expired");
    }
    if lower.contains("badencoding")
        || lower.contains("bad certificate")
        || lower.contains("certificateinvalid")
        || lower.contains("invalid peer certificate")
        || lower.contains("unknownissuer")
        || lower.contains("unknown issuer")
        || lower.contains("certificate unknown")
    {
        return Some("certificate_invalid");
    }
    None
}

/// 错误码 → 中文下一步说明（`node_mismatch` / `certificate_*` / `insecure_transport`）。
pub fn tls_error_text(code: &str) -> String {
    let c = code.trim();
    match c {
        "certificate_required" => {
            "服务端要求客户端证书：请配置 node.tls.certFile/keyFile/CA，或运行 `autobot ca issue <nodeId>` 签发节点证书".to_string()
        }
        "certificate_expired" => {
            "客户端证书已过期：请重新签发节点证书（默认有效期 90 天）并重启 runtime".to_string()
        }
        "certificate_invalid" => {
            "客户端证书无效或不受服务端信任：请检查 node.tls.caFile、证书链与节点 ID".to_string()
        }
        "node_mismatch" => {
            "客户端证书中的节点 ID 与网关侧节点不一致（节点不匹配）：请用当前 nodeId 重新签发证书".to_string()
        }
        "insecure_transport" => {
            "拒绝使用明文 ws:// 连接非回环网关（mode=required）：请改用 wss:// 并配置 CA 与客户端证书".to_string()
        }
        other => format!("TLS 连接失败（{other}）：请检查网关证书与 node.tls 配置"),
    }
}

/// 证书到期摘要（`--v2-doctor` 与运维巡检用）。
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct CertExpiry {
    pub node_id: String,
    pub subject: String,
    pub days_left: i64,
    pub expired: bool,
    pub warning: bool,
}

fn node_id_from_uri(uri: &str) -> Option<String> {
    for prefix in ["spiffe://autobot/node/", "urn:autobot:node:"] {
        if let Some(rest) = uri.strip_prefix(prefix) {
            let id = rest.trim().trim_end_matches('/');
            if !id.is_empty() {
                return Some(id.to_string());
            }
        }
    }
    None
}

/// 读取客户端证书（PEM），提取节点 ID 与到期天数；到期前 14 天内 `warning=true`。
pub fn cert_expiry(path: &str) -> Result<CertExpiry, NodeError> {
    let raw = fs::read_to_string(path)
        .map_err(|err| NodeError::Config(format!("读取证书失败（{path}）：{err}")))?;
    let ders = pem_blocks(&raw, "CERTIFICATE")
        .map_err(|err| NodeError::Config(format!("解析证书失败（{path}）：{err}")))?;
    let der = ders
        .first()
        .ok_or_else(|| NodeError::Config(format!("证书文件中没有 CERTIFICATE 块：{path}")))?;
    let (_, cert) = x509_parser::parse_x509_certificate(der)
        .map_err(|err| NodeError::Config(format!("证书格式无效（{path}）：{err}")))?;

    let now = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_secs() as i64)
        .unwrap_or(0);
    let not_after = cert.validity().not_after.timestamp();
    let remaining = not_after - now;
    let days_left = remaining.div_euclid(86_400);
    let expired = remaining <= 0;
    let warning = expired || days_left < TLS_WARN_DAYS;

    let mut node_id = String::new();
    if let Ok(Some(san)) = cert.subject_alternative_name() {
        for name in &san.value.general_names {
            match name {
                GeneralName::URI(uri) => {
                    if let Some(id) = node_id_from_uri(uri) {
                        node_id = id;
                        break;
                    }
                }
                GeneralName::DNSName(dns) if dns.starts_with("rt-") => {
                    node_id = (*dns).to_string();
                    break;
                }
                _ => {}
            }
        }
    }
    if node_id.is_empty() {
        if let Some(cn) = cert
            .subject()
            .iter_common_name()
            .next()
            .and_then(|attr| attr.as_str().ok())
        {
            if cn.starts_with("rt-") {
                node_id = cn.to_string();
            }
        }
    }

    Ok(CertExpiry {
        node_id,
        subject: cert.subject().to_string(),
        days_left,
        expired,
        warning,
    })
}

/// 连接失败文本 → `NodeError`：命中 TLS 错误码时带上中文说明。
pub fn tls_connect_error(raw: &str) -> NodeError {
    if let Some(code) = classify_tls_error(raw) {
        return NodeError::Transport(format!("{code}: {}（{raw}）", tls_error_text(code)));
    }
    NodeError::Transport(raw.to_string())
}

/// `NodeError` → 面向用户的中文说明（TLS 类错误带下一步；其余沿用英文技术文本）。
pub fn node_error_text(err: &NodeError) -> String {
    match err {
        NodeError::Rejected {
            reason, message, ..
        } => {
            let code = reason.trim();
            if matches!(
                code,
                "certificate_required"
                    | "certificate_expired"
                    | "certificate_invalid"
                    | "node_mismatch"
            ) {
                return format!("{code}: {}（{message}）", tls_error_text(code));
            }
            err.to_string()
        }
        other => {
            let text = other.to_string();
            if let Some(code) = classify_tls_error(&text) {
                return format!("{code}: {}", tls_error_text(code));
            }
            for code in ["insecure_transport"] {
                if text.contains(code) {
                    return format!("{code}: {}", tls_error_text(code));
                }
            }
            text
        }
    }
}

/// 供调用方判断 `ClientConfig` 是否带 ALPN（当前默认不设置，仅用于类型确认）。
pub fn config_has_alpn(cfg: &ClientConfig) -> bool {
    !cfg.alpn_protocols.is_empty()
}

#[allow(dead_code)]
fn _assert_arc_send_sync(_: Arc<ClientConfig>) {}
