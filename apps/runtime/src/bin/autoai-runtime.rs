//! 无头运行时：本机/云桌面/SSH 主机常驻，出站连网关 /ws/device，承接 runtime.exec/fs/pty/rc。
//!
//! 配置（文件路径优先级：--config > AUTOAI_CONFIG > ~/.autoai/config.json）：
//!   AUTOAI_RUNTIME_URL / url
//!   AUTOAI_RUNTIME_TOKEN / token
//!   HOME 或 workspaceRoot
//!
//! 默认值来源优先级：环境变量 > 配置文件。显式传 `--config PATH`（或 `--no-env-overrides`）时
//! 不再让 AUTOAI_RUNTIME_URL / AUTOAI_RUNTIME_TOKEN / AUTOAI_CONFIG 覆盖文件，并打印 warning，
//! 避免从宿主 AutoAI 会话继承的环境变量把隔离实例连到错误的网关或顶掉宿主 workspace。
//!
//! deviceId 由本机机器标识计算（`rt-` + sha256 前 16 hex），不读配置/环境变量。

use autoai_runtime::device_id::compute_device_id;
use autoai_runtime::audio::{AudioConn, AudioDialer, AudioHost, AudioTransport};
use autoai_runtime::rc::{Backend, RcConn, RcDialer, RcHost, RcTransport};
use autoai_runtime::{Outbound, Runtime};
use futures_util::{SinkExt, StreamExt};
use rustls::client::danger::{HandshakeSignatureValid, ServerCertVerified, ServerCertVerifier};
use rustls::pki_types::{CertificateDer, ServerName, UnixTime};
use rustls::{ClientConfig, DigitallySignedStruct, Error as TlsError, SignatureScheme};
use serde_json::{json, Value};
use std::path::PathBuf;
use std::sync::{Arc, Mutex, RwLock};
use std::time::Duration;
use tokio::sync::mpsc::{self, UnboundedSender};
use tokio_tungstenite::Connector;
use tokio_tungstenite::tungstenite::client::IntoClientRequest;
use tokio_tungstenite::tungstenite::Message;

const CLIENT_KIND: &str = "autoai-runtime";
const HEARTBEAT: Duration = Duration::from_secs(30);
/// 每 N 次心跳对照一次网关制品版本（约 5 分钟）。
const UPDATE_CHECK_EVERY: u32 = 10;

struct WsOutbound {
  tx: RwLock<Option<UnboundedSender<String>>>,
}

impl Outbound for WsOutbound {
  fn send(&self, msg: Value) {
    if let Some(tx) = self.tx.read().expect("outbound lock").as_ref() {
      let _ = tx.send(msg.to_string());
    }
  }
}

/// 远控写出：文本/关闭走无界通道；二进制有界（2）丢旧保新，避免网慢时堆延迟帧。
enum RcOut {
  Text(String),
  Close,
}

struct WsTransport {
  tx: UnboundedSender<RcOut>,
  /// 最新待发二进制帧，容量 2，溢出丢最旧。
  bin_q: Arc<Mutex<std::collections::VecDeque<Vec<u8>>>>,
  bin_notify: Arc<tokio::sync::Notify>,
}

impl RcTransport for WsTransport {
  fn send_text(&self, text: String) -> bool {
    self.tx.send(RcOut::Text(text)).is_ok()
  }
  fn send_binary(&self, data: Vec<u8>) -> bool {
    let Ok(mut q) = self.bin_q.lock() else {
      return false;
    };
    if q.len() >= 2 {
      let _ = q.pop_front();
    }
    q.push_back(data);
    self.bin_notify.notify_one();
    true
  }
  fn close(&self) {
    let _ = self.tx.send(RcOut::Close);
  }
}

struct NoopDialer;

impl RcDialer for NoopDialer {
  fn dial(&self, _path: String, _conn: RcConn) {}
}

struct SmokeOut {
  tx: Mutex<Option<Value>>,
}

impl Outbound for SmokeOut {
  fn send(&self, msg: Value) {
    if let Ok(mut g) = self.tx.lock() {
      *g = Some(msg);
    }
  }
}

struct WsDialer {
  url: String,
  token: String,
  rt: tokio::runtime::Handle,
}

impl RcDialer for WsDialer {
  fn dial(&self, path: String, conn: RcConn) {
    let Some(url) = rc_url(&self.url, &path) else {
      eprintln!("autoai-runtime: 远控地址无效 {path}");
      return;
    };
    let token = self.token.clone();
    self.rt.spawn(async move {
      if let Err(err) = serve_rc(&url, &token, conn.clone()).await {
        eprintln!("autoai-runtime: 远控通道: {err}");
      }
      conn.closed();
    });
  }
}

impl AudioDialer for WsDialer {
  fn dial(&self, path: String, conn: AudioConn) {
    let Some(url) = rc_url(&self.url, &path) else {
      eprintln!("autoai-runtime: 音频地址无效 {path}");
      return;
    };
    let token = self.token.clone();
    self.rt.spawn(async move {
      if let Err(err) = serve_audio(&url, &token, conn.clone()).await {
        eprintln!("autoai-runtime: 音频通道: {err}");
      }
      conn.closed();
    });
  }
}

fn rc_url(control: &str, path: &str) -> Option<String> {
  let idx = control.find("/ws/device")?;
  let origin = &control[..idx];
  let query = control.split_once('?').map(|(_, q)| q).unwrap_or("");
  let sep = if path.contains('?') { '&' } else { '?' };
  Some(if query.is_empty() {
    format!("{origin}{path}")
  } else {
    format!("{origin}{path}{sep}{query}")
  })
}

/// 接受网关自签证书（含 CN=IP、域名不匹配）。Windows SChannel 对 native-tls 的
/// danger_accept_* 不可靠，故用 rustls 自定义校验。
#[derive(Debug)]
struct SkipServerVerify;

impl ServerCertVerifier for SkipServerVerify {
  fn verify_server_cert(
    &self,
    _end_entity: &CertificateDer<'_>,
    _intermediates: &[CertificateDer<'_>],
    _server_name: &ServerName<'_>,
    _ocsp_response: &[u8],
    _now: UnixTime,
  ) -> Result<ServerCertVerified, TlsError> {
    Ok(ServerCertVerified::assertion())
  }

  fn verify_tls12_signature(
    &self,
    _message: &[u8],
    _cert: &CertificateDer<'_>,
    _dss: &DigitallySignedStruct,
  ) -> Result<HandshakeSignatureValid, TlsError> {
    Ok(HandshakeSignatureValid::assertion())
  }

  fn verify_tls13_signature(
    &self,
    _message: &[u8],
    _cert: &CertificateDer<'_>,
    _dss: &DigitallySignedStruct,
  ) -> Result<HandshakeSignatureValid, TlsError> {
    Ok(HandshakeSignatureValid::assertion())
  }

  fn supported_verify_schemes(&self) -> Vec<SignatureScheme> {
    rustls::crypto::aws_lc_rs::default_provider()
      .signature_verification_algorithms
      .supported_schemes()
  }
}

fn ws_connector(url: &str) -> Option<Connector> {
  if !(url.starts_with("wss://") || url.starts_with("https://")) {
    return None;
  }
  let _ = rustls::crypto::aws_lc_rs::default_provider().install_default();
  let config = ClientConfig::builder()
    .dangerous()
    .with_custom_certificate_verifier(Arc::new(SkipServerVerify))
    .with_no_client_auth();
  Some(Connector::Rustls(Arc::new(config)))
}

async fn connect_ws(url: &str, token: &str) -> Result<tokio_tungstenite::WebSocketStream<tokio_tungstenite::MaybeTlsStream<tokio::net::TcpStream>>, String> {
  let mut req = url.into_client_request().map_err(|e| format!("地址无效: {e}"))?;
  let auth = format!("Bearer {token}").parse().map_err(|e| format!("令牌无效: {e}"))?;
  req.headers_mut().insert("Authorization", auth);
  let connector = ws_connector(url);
  let (stream, _) = tokio_tungstenite::connect_async_tls_with_config(req, None, false, connector)
    .await
    .map_err(|e| format!("连接失败: {e}"))?;
  Ok(stream)
}

async fn serve_rc(url: &str, token: &str, conn: RcConn) -> Result<(), String> {
  let stream = connect_ws(url, token).await?;
  let (mut write, mut read) = stream.split();
  let (tx, mut rx) = mpsc::unbounded_channel::<RcOut>();
  let bin_q = Arc::new(Mutex::new(std::collections::VecDeque::with_capacity(2)));
  let bin_notify = Arc::new(tokio::sync::Notify::new());
  conn.attach(Arc::new(WsTransport {
    tx,
    bin_q: Arc::clone(&bin_q),
    bin_notify: Arc::clone(&bin_notify),
  }));
  loop {
    tokio::select! {
      Some(msg) = rx.recv() => {
        match msg {
          RcOut::Text(t) => {
            write.send(Message::Text(t.into())).await.map_err(|e| format!("发送失败: {e}"))?;
          }
          RcOut::Close => {
            write.send(Message::Close(None)).await.map_err(|e| format!("发送失败: {e}"))?;
            return Ok(());
          }
        }
      }
      _ = bin_notify.notified() => {}
      incoming = read.next() => {
        match incoming {
          Some(Ok(Message::Text(t))) => conn.on_text(t.as_str()),
          Some(Ok(Message::Close(_))) | None => return Ok(()),
          Some(Ok(_)) => {}
          Some(Err(e)) => return Err(format!("读取失败: {e}")),
        }
      }
    }
    let frames: Vec<Vec<u8>> = {
      let Ok(mut q) = bin_q.lock() else { continue };
      q.drain(..).collect()
    };
    for data in frames {
      write.send(Message::Binary(data.into())).await.map_err(|e| format!("发送失败: {e}"))?;
    }
  }
}

struct AudioWsTransport {
  tx: mpsc::UnboundedSender<Message>,
}

impl AudioTransport for AudioWsTransport {
  fn send_text(&self, text: String) -> bool {
    self.tx.send(Message::Text(text.into())).is_ok()
  }
  fn send_binary(&self, data: Vec<u8>) -> bool {
    self.tx.send(Message::Binary(data.into())).is_ok()
  }
  fn close(&self) {
    let _ = self.tx.send(Message::Close(None));
  }
}

async fn serve_audio(url: &str, token: &str, conn: AudioConn) -> Result<(), String> {
  let stream = connect_ws(url, token).await?;
  let (mut write, mut read) = stream.split();
  let (tx, mut rx) = mpsc::unbounded_channel::<Message>();
  conn.attach(Arc::new(AudioWsTransport { tx }));
  loop {
    tokio::select! {
      Some(msg) = rx.recv() => {
        let closing = matches!(msg, Message::Close(_));
        write.send(msg).await.map_err(|e| format!("发送失败: {e}"))?;
        if closing {
          return Ok(());
        }
      }
      incoming = read.next() => {
        match incoming {
          Some(Ok(Message::Text(t))) => conn.on_text(t.as_str()),
          Some(Ok(Message::Binary(b))) => conn.on_binary(&b),
          Some(Ok(Message::Close(_))) | None => return Ok(()),
          Some(Ok(_)) => {}
          Some(Err(e)) => return Err(format!("读取失败: {e}")),
        }
      }
    }
  }
}

struct Config {
  url: String,
  token: String,
  device_id: String,
  workspace_root: String,
  hostname: String,
}

fn env_or(key: &str) -> Option<String> {
  std::env::var(key).ok().map(|s| s.trim().to_string()).filter(|s| !s.is_empty())
}

fn config_path_from(cli: &CliOptions, env_config: Option<String>, home: Option<String>) -> PathBuf {
  if let Some(p) = cli.config.as_deref().map(str::trim).filter(|s| !s.is_empty()) {
    return PathBuf::from(p);
  }
  if !cli.no_env_overrides {
    if let Some(p) = env_config.as_deref().map(str::trim).filter(|s| !s.is_empty()) {
      return PathBuf::from(p);
    }
  }
  if let Some(home) = home.as_deref().map(str::trim).filter(|s| !s.is_empty()) {
    return PathBuf::from(home).join(".autoai").join("config.json");
  }
  PathBuf::from(".autoai").join("config.json")
}

fn config_path(cli: &CliOptions) -> PathBuf {
  config_path_from(cli, env_or("AUTOAI_CONFIG"), env_or("HOME").or_else(|| env_or("USERPROFILE")))
}

fn load_file_config(path: &std::path::Path) -> Value {
  match std::fs::read_to_string(path) {
    // PowerShell 5.1 Set-Content -Encoding UTF8 会写 BOM，去掉后再解析。
    Ok(raw) => {
      let raw = raw.strip_prefix('\u{feff}').unwrap_or(&raw);
      serde_json::from_str(raw).unwrap_or(json!({}))
    }
    Err(_) => json!({}),
  }
}

fn pick_cfg_value(file: &Value, json_keys: &[&str], env_value: Option<String>, allow_env: bool) -> String {
  if allow_env {
    if let Some(v) = env_value.map(|s| s.trim().to_string()).filter(|s| !s.is_empty()) {
      return v;
    }
  }
  for k in json_keys {
    if let Some(v) = file.get(*k).and_then(|x| x.as_str()).map(str::trim).filter(|s| !s.is_empty()) {
      return v.to_string();
    }
  }
  String::new()
}

/// 显式 --config / --no-env-overrides 时列出被忽略的继承环境变量，供 warning 与单测使用。
fn ignored_env_override_names(
  cli: &CliOptions,
  env_config: Option<&str>,
  env_url: Option<&str>,
  env_token: Option<&str>,
) -> Vec<&'static str> {
  let explicit = cli.config.as_deref().map(str::trim).is_some_and(|s| !s.is_empty());
  if !explicit && !cli.no_env_overrides {
    return Vec::new();
  }
  let mut out = Vec::new();
  if let Some(cfg) = env_config.map(str::trim).filter(|s| !s.is_empty()) {
    let differs = cli.config.as_deref().map(str::trim) != Some(cfg);
    if differs || cli.no_env_overrides {
      out.push("AUTOAI_CONFIG");
    }
  }
  if env_url.map(str::trim).is_some_and(|s| !s.is_empty()) {
    out.push("AUTOAI_RUNTIME_URL");
  }
  if env_token.map(str::trim).is_some_and(|s| !s.is_empty()) {
    out.push("AUTOAI_RUNTIME_TOKEN");
  }
  out
}

fn load_config(cli: &CliOptions) -> Config {
  let explicit_config = cli.config.as_deref().map(str::trim).is_some_and(|s| !s.is_empty());
  let ignore_env = explicit_config || cli.no_env_overrides;
  let allow_env = !ignore_env;
  let path = config_path(cli);
  let env_config = env_or("AUTOAI_CONFIG");
  let env_url = env_or("AUTOAI_RUNTIME_URL");
  let env_token = env_or("AUTOAI_RUNTIME_TOKEN");
  if ignore_env {
    let names = ignored_env_override_names(cli, env_config.as_deref(), env_url.as_deref(), env_token.as_deref());
    if !names.is_empty() {
      let why = if explicit_config { "--config was given" } else { "--no-env-overrides is set" };
      eprintln!(
        "autoai-runtime: warning: ignoring inherited environment variable(s) {} because {}; using {}",
        names.join(", "),
        why,
        path.display()
      );
    }
  }
  let file = load_file_config(&path);
  let url = pick_cfg_value(&file, &["url"], env_url, allow_env);
  let token = pick_cfg_value(&file, &["token"], env_token, allow_env);
  let workspace_root = if allow_env {
    pick_cfg_value(&file, &["workspaceRoot", "workspace_root"], env_or("HOME"), true)
  } else {
    pick_cfg_value(&file, &["workspaceRoot", "workspace_root"], None, false)
  };
  if url.is_empty() || token.is_empty() {
    eprintln!("autoai-runtime: 需要 url/token（环境变量或 {}）", path.display());
    std::process::exit(2);
  }
  let device_id = match compute_device_id() {
    Ok(id) => id,
    Err(err) => {
      eprintln!("autoai-runtime: 无法计算 deviceId: {err}");
      std::process::exit(2);
    }
  };
  let workspace_root = if workspace_root.is_empty() {
    env_or("HOME")
      .or_else(|| env_or("USERPROFILE"))
      .unwrap_or_else(|| ".".into())
  } else {
    workspace_root
  };
  let hostname = hostname();
  Config {
    url,
    token,
    device_id,
    workspace_root,
    hostname,
  }
}

fn hostname() -> String {
  #[cfg(target_os = "android")]
  {
    android_hostname()
  }
  #[cfg(not(target_os = "android"))]
  {
    std::fs::read_to_string("/etc/hostname")
      .map(|s| s.trim().to_string())
      .unwrap_or_else(|_| {
        env_or("HOSTNAME")
          .or_else(|| env_or("COMPUTERNAME"))
          .unwrap_or_default()
      })
  }
}

#[cfg(target_os = "android")]
fn android_hostname() -> String {
  for (bin, arg) in [("getprop", "net.hostname"), ("getprop", "persist.sys.device_name")] {
    if let Ok(out) = std::process::Command::new(bin).arg(arg).output() {
      let s = String::from_utf8_lossy(&out.stdout).trim().to_string();
      if !s.is_empty() && s != "unknown" {
        return s;
      }
    }
  }
  env_or("HOSTNAME").unwrap_or_else(|| "android".into())
}

fn platform_backend() -> Option<Arc<dyn Backend>> {
  #[cfg(all(feature = "x11", target_os = "linux"))]
  {
    if env_or("DISPLAY").is_none() {
      return None;
    }
    // 云桌面 entrypoint 先起 Xvfb 再起本进程；短等 DISPLAY，避免竞态漏报 rc2。
    for _ in 0..20 {
      if autoai_runtime::rc::x11::X11Backend::display_available() {
        return Some(Arc::new(autoai_runtime::rc::x11::X11Backend::new()));
      }
      std::thread::sleep(Duration::from_millis(100));
    }
    return None;
  }
  #[cfg(target_os = "macos")]
  {
    return Some(Arc::new(autoai_runtime::rc::macos::MacBackend::new()));
  }
  #[cfg(windows)]
  {
    return Some(Arc::new(autoai_runtime::rc::windows::WindowsBackend::new()));
  }
  #[cfg(target_os = "android")]
  {
    return Some(Arc::new(autoai_runtime::rc::android::AndroidBackend::new()));
  }
  #[allow(unreachable_code)]
  None
}

/// 当前应上报的能力：Linux 在 DISPLAY 未设时从心跳去掉 rc2（不在事件循环里连 X）。
fn live_capabilities(has_backend: bool) -> Vec<&'static str> {
  let has_rc = {
    #[cfg(all(feature = "x11", target_os = "linux"))]
    {
      has_backend && env_or("DISPLAY").is_some()
    }
    #[cfg(not(all(feature = "x11", target_os = "linux")))]
    {
      has_backend
    }
  };
  #[cfg(target_os = "android")]
  {
    if has_rc {
      return vec!["rc2"];
    }
    return vec![];
  }
  #[cfg(not(target_os = "android"))]
  {
    let mut caps = vec!["exec", "fs", "pty", "proc", "search", "cursor", "git"];
    // Linux x11 制品可按需起虚拟桌面（runtime.desktop.ensure）。
    #[cfg(all(feature = "x11", target_os = "linux"))]
    {
      caps.push("desktop");
    }
    if has_rc {
      caps.push("rc2");
    }
    if AudioHost::available() {
      caps.push("audio");
    }
    // macOS / Windows：本机专用 Chrome。Linux：DISPLAY 可用且本机有 Chrome/autoai-chrome（含云桌面与按需桌面 ~/.local/bin）。
    #[cfg(any(target_os = "macos", target_os = "windows"))]
    {
      caps.push("cdp");
    }
    #[cfg(all(feature = "x11", target_os = "linux"))]
    {
      if has_rc && autoai_runtime::chrome::chrome_present() {
        caps.push("cdp");
      }
    }
    caps
  }
}

fn print_usage() {
  eprintln!(
    "autoai-runtime — 无头执行目标\n  (默认) 连接网关\n  --config PATH       使用指定配置文件（优先级最高；显式指定时忽略 AUTOAI_CONFIG / AUTOAI_RUNTIME_* 环境变量）\n  --no-env-overrides  忽略 AUTOAI_CONFIG / AUTOAI_RUNTIME_URL / AUTOAI_RUNTIME_TOKEN 环境变量\n  --grant-rc          申请远控权限（辅助功能→屏幕录制，顺序）\n  --grant-rc-ax       仅申请辅助功能\n  --grant-rc-screen   仅申请屏幕录制\n  --check-rc-ax       检测辅助功能并写入 ~/.autoai/rc-status-ax\n  --check-rc-screen   检测屏幕录制并写入 ~/.autoai/rc-status-screen\n  --smoke-computer    本机跑一遍 listApps（不连网关，验收 Computer*）\n  --smoke-chrome      本机跑一遍 chrome.ensure（不连网关，验收 CDP）\n  --uninstall         卸载本机安装并清理授权\n  --version           打印版本\n  --help              说明"
  );
  #[cfg(feature = "v2-bot")]
  {
    eprintln!("  --v2-selftest       本地跑一轮唤醒闭环（需 --config 含 v2bot.llm；不连网关）");
    eprintln!("  --v2-init --config PATH [--bot-id ID] [--model MODEL] [--force]  生成不含密钥的 v2bot 配置模板");
    eprintln!("  --v2-check-config --config PATH  校验 v2bot 配置并打印脱敏摘要");
    eprintln!("  --v2-daemon --config PATH        前台常驻：同步配置 bots → 单进程锁 → 恢复 → 定时调度");
    eprintln!("  --v2-outbox status|dump|ack|prune --config PATH [--limit N] [--status S] [--ids a,b]  离线发件箱状态/导出/确认/裁剪");
    eprintln!("  --v2-sessions [--bot ID] [--json] [--config PATH]  列出本地会话（只读 DB；库不存在输出空列表/退出 0）");
    eprintln!("  --v2-status [--json] [--config PATH]  只读运行态摘要（不启动调度、不取锁、不写 DB）");
    eprintln!("  --v2-usage [--bot ID] [--json] [--day N|--month N] [--config PATH]  只读汇总 token 用量/估算费用/预算使用率（N=向前偏移天数/月数，0=今天/本月；库不存在输出空摘要/退出 0）");
    eprintln!("  --v2-metrics [--config PATH]  输出 Prometheus 文本指标（只读 DB，供抓取/落盘）");
    eprintln!("  --v2-doctor [--config PATH]  离线自检（配置/DB/workspace/curl/LLM/锁/凭据到期/outbox 积压），全 PASS 退出 0，否则 1");
    eprintln!("  --v2-security-audit [--json] [--config PATH]  分级安全检查（只读；PASS/WARN/FAIL + 中文修法；0=无 FAIL、1=有 FAIL、2=配置错误）");
    eprintln!("  --v2-import --from <jsonl> [--dry-run] [--bot ID] [--config PATH]  从 PG 导出的 JSONL 迁移到本地库（单事务、幂等、失败回滚）");
    eprintln!("  --v2-memory list|search|add|forget|export|stats|file [--bot ID] [--layer L] [--limit N] [--json] [--key K --content TEXT --source S --provenance P] --config PATH  本地三层记忆（profile|projects|episodic；只读子命令不建库）；file 只读查看工作区 memoryFile 路径/存在/字节/行数/截断预算");
    eprintln!("  --v2-log-json  把 v2bot 唤醒日志输出为单行 JSON（等价 v2bot.logJson=true；不打印密钥）");
  }
  #[cfg(feature = "v2-node")]
  {
    eprintln!("  --v2-node --config PATH  连接 v2 节点通道（hello 握手后心跳保活；令牌从环境变量或 0600 文件读取，不打印）");
  }
}

#[derive(Debug, Default, Clone, PartialEq, Eq)]
struct CliOptions {
  config: Option<String>,
  no_env_overrides: bool,
  command: Option<String>,
  #[cfg(feature = "v2-bot")]
  bot_id: Option<String>,
  #[cfg(feature = "v2-bot")]
  model: Option<String>,
  #[cfg(feature = "v2-bot")]
  force: bool,
  #[cfg(feature = "v2-bot")]
  outbox_action: Option<String>,
  /// `--limit`：`--v2-outbox dump` 与 `--v2-memory list/search` 共用。
  #[cfg(feature = "v2-bot")]
  limit: Option<usize>,
  #[cfg(feature = "v2-bot")]
  memory_action: Option<String>,
  #[cfg(feature = "v2-bot")]
  memory_target: Option<String>,
  #[cfg(feature = "v2-bot")]
  memory_layer: Option<String>,
  #[cfg(feature = "v2-bot")]
  memory_key: Option<String>,
  #[cfg(feature = "v2-bot")]
  memory_content: Option<String>,
  #[cfg(feature = "v2-bot")]
  memory_source: Option<String>,
  #[cfg(feature = "v2-bot")]
  memory_provenance: Option<String>,
  #[cfg(feature = "v2-bot")]
  outbox_status: Option<String>,
  #[cfg(feature = "v2-bot")]
  outbox_ids: Option<Vec<i64>>,
  #[cfg(feature = "v2-bot")]
  sessions_bot: Option<String>,
  #[cfg(feature = "v2-bot")]
  sessions_json: bool,
  #[cfg(feature = "v2-bot")]
  log_json: bool,
  #[cfg(feature = "v2-bot")]
  import_from: Option<String>,
  #[cfg(feature = "v2-bot")]
  import_dry_run: bool,
  #[cfg(feature = "v2-bot")]
  wake_id: Option<String>,
  #[cfg(feature = "v2-bot")]
  pause_reason: Option<String>,
  #[cfg(feature = "v2-bot")]
  usage_day: Option<u32>,
  #[cfg(feature = "v2-bot")]
  usage_month: Option<u32>,
}

fn parse_cli(args: &[String]) -> Result<CliOptions, String> {
  let mut out = CliOptions::default();
  let mut i = 0;
  while i < args.len() {
    let arg = args[i].as_str();
    match arg {
      "--config" => {
        i += 1;
        let Some(value) = args.get(i).map(|s| s.trim()).filter(|s| !s.is_empty()) else {
          return Err("--config requires a path".into());
        };
        out.config = Some(value.to_string());
      }
      "--no-env-overrides" => out.no_env_overrides = true,
      _ if arg.starts_with("--config=") => {
        let value = arg["--config=".len()..].trim();
        if value.is_empty() {
          return Err("--config requires a path".into());
        }
        out.config = Some(value.to_string());
      }
      #[cfg(feature = "v2-bot")]
      "--v2-selftest" => {
        // 允许 `--config <路径>` 跟在后面：`--v2-selftest --config /path/to/runtime.json`。
        out.command = Some(arg.to_string());
      }
      #[cfg(feature = "v2-bot")]
      "--v2-init" | "--v2-check-config" | "--v2-daemon" | "--v2-sessions" | "--v2-status"
      | "--v2-usage" | "--v2-metrics" | "--v2-doctor" | "--v2-security-audit" | "--v2-import"
      | "--v2-runs" | "--v2-events" | "--v2-pause" | "--v2-resume" | "--v2-rerun"
      | "--v2-wake-once" => {
        out.command = Some(arg.to_string());
      }
      #[cfg(feature = "v2-bot")]
      "--from" => {
        i += 1;
        let Some(value) = args.get(i).map(|s| s.trim()).filter(|s| !s.is_empty()) else {
          return Err("--from requires a path".into());
        };
        out.import_from = Some(value.to_string());
      }
      #[cfg(feature = "v2-bot")]
      "--dry-run" => out.import_dry_run = true,
      #[cfg(feature = "v2-node")]
      "--v2-node" => {
        out.command = Some(arg.to_string());
      }
      #[cfg(feature = "v2-bot")]
      "--v2-log-json" => out.log_json = true,
      #[cfg(feature = "v2-bot")]
      "--bot" => {
        i += 1;
        let Some(value) = args.get(i).map(|s| s.trim()).filter(|s| !s.is_empty()) else {
          return Err("--bot requires a value".into());
        };
        out.sessions_bot = Some(value.to_string());
      }
      #[cfg(feature = "v2-bot")]
      "--json" => out.sessions_json = true,
      #[cfg(feature = "v2-bot")]
      "--bot-id" => {
        i += 1;
        let Some(value) = args.get(i).map(|s| s.trim()).filter(|s| !s.is_empty()) else {
          return Err("--bot-id requires a value".into());
        };
        out.bot_id = Some(value.to_string());
      }
      #[cfg(feature = "v2-bot")]
      "--model" => {
        i += 1;
        let Some(value) = args.get(i).map(|s| s.trim()).filter(|s| !s.is_empty()) else {
          return Err("--model requires a value".into());
        };
        out.model = Some(value.to_string());
      }
      #[cfg(feature = "v2-bot")]
      "--force" => out.force = true,
      #[cfg(feature = "v2-bot")]
      "--v2-outbox" => {
        out.command = Some(arg.to_string());
        if let Some(next) = args.get(i + 1) {
          if !next.starts_with("--") {
            out.outbox_action = Some(next.clone());
            i += 1;
          }
        }
      }
      #[cfg(feature = "v2-bot")]
      "--v2-memory" => {
        out.command = Some(arg.to_string());
        if let Some(next) = args.get(i + 1) {
          if !next.starts_with("--") {
            out.memory_action = Some(next.clone());
            i += 1;
          }
        }
      }
      #[cfg(feature = "v2-bot")]
      "--layer" => {
        i += 1;
        let Some(value) = args.get(i).map(|s| s.trim()).filter(|s| !s.is_empty()) else {
          return Err("--layer requires a value".into());
        };
        out.memory_layer = Some(value.to_string());
      }
      #[cfg(feature = "v2-bot")]
      "--key" => {
        i += 1;
        let Some(value) = args.get(i) else {
          return Err("--key requires a value".into());
        };
        out.memory_key = Some(value.trim().to_string());
      }
      #[cfg(feature = "v2-bot")]
      "--content" => {
        i += 1;
        let Some(value) = args.get(i) else {
          return Err("--content requires text".into());
        };
        out.memory_content = Some(value.clone());
      }
      #[cfg(feature = "v2-bot")]
      "--source" => {
        i += 1;
        let Some(value) = args.get(i).map(|s| s.trim()).filter(|s| !s.is_empty()) else {
          return Err("--source requires a value".into());
        };
        out.memory_source = Some(value.to_string());
      }
      #[cfg(feature = "v2-bot")]
      "--provenance" => {
        i += 1;
        let Some(value) = args.get(i).map(|s| s.trim()).filter(|s| !s.is_empty()) else {
          return Err("--provenance requires a value".into());
        };
        out.memory_provenance = Some(value.to_string());
      }
      #[cfg(feature = "v2-bot")]
      "--limit" => {
        i += 1;
        let Some(value) = args.get(i).and_then(|s| s.trim().parse::<usize>().ok()) else {
          return Err("--limit requires a non-negative integer".into());
        };
        out.limit = Some(value);
      }
      #[cfg(feature = "v2-bot")]
      "--wake-id" => {
        i += 1;
        let Some(value) = args.get(i).map(|s| s.trim()).filter(|s| !s.is_empty()) else {
          return Err("--wake-id requires a value".into());
        };
        out.wake_id = Some(value.to_string());
      }
      #[cfg(feature = "v2-bot")]
      "--reason" => {
        i += 1;
        let Some(value) = args.get(i) else {
          return Err("--reason requires text".into());
        };
        out.pause_reason = Some(value.trim().to_string());
      }
      #[cfg(feature = "v2-bot")]
      "--status" => {
        i += 1;
        let Some(value) = args.get(i).map(|s| s.trim()).filter(|s| !s.is_empty()) else {
          return Err("--status requires a value".into());
        };
        out.outbox_status = Some(value.to_string());
      }
      #[cfg(feature = "v2-bot")]
      "--day" => {
        i += 1;
        let Some(value) = args.get(i).map(|s| s.trim()) else {
          return Err("--day requires a non-negative integer".into());
        };
        let n = value
          .parse::<u32>()
          .map_err(|_| "--day requires a non-negative integer".to_string())?;
        if n > 12_000 {
          return Err("--day out of range (0..=12000)".into());
        }
        out.usage_day = Some(n);
      }
      #[cfg(feature = "v2-bot")]
      "--month" => {
        i += 1;
        let Some(value) = args.get(i).map(|s| s.trim()) else {
          return Err("--month requires a non-negative integer".into());
        };
        let n = value
          .parse::<u32>()
          .map_err(|_| "--month requires a non-negative integer".to_string())?;
        if n > 1_200 {
          return Err("--month out of range (0..=1200)".into());
        }
        out.usage_month = Some(n);
      }
      #[cfg(feature = "v2-bot")]
      "--ids" => {
        i += 1;
        let Some(value) = args.get(i).map(|s| s.trim()).filter(|s| !s.is_empty()) else {
          return Err("--ids requires comma separated ids".into());
        };
        let mut ids = Vec::new();
        for part in value.split(',') {
          let id = part
            .trim()
            .parse::<i64>()
            .map_err(|_| "--ids requires comma separated integers".to_string())?;
          ids.push(id);
        }
        out.outbox_ids = Some(ids);
      }
      "--help" | "-h" | "--version" | "--grant-rc" | "--grant-rc-ax" | "--grant-rc-screen"
      | "--check-rc-ax" | "--check-rc-screen" | "--smoke-computer" | "--smoke-chrome" | "--uninstall" => {
        if i + 1 != args.len() {
          return Err(format!("unexpected argument after {arg}"));
        }
        out.command = Some(arg.to_string());
      }
      #[cfg(feature = "v2-bot")]
      other
        if !other.starts_with("--")
          && out.memory_target.is_none()
          && matches!(out.memory_action.as_deref(), Some("search") | Some("forget")) =>
      {
        out.memory_target = Some(other.to_string());
      }
      other => return Err(format!("unknown argument {other}")),
    }
    i += 1;
  }
  Ok(out)
}

#[cfg(feature = "v2-bot")]
fn dispatch_sessions(cli: &CliOptions) -> ! {
  use autoai_runtime::v2bot::{config::V2BotConfig, db::Db};

  let path = config_path(cli);
  let cfg = match V2BotConfig::load_from_file_lenient(&path, false) {
    Ok(Some(cfg)) => cfg,
    Ok(None) => {
      eprintln!(
        "autoai-runtime: --v2-sessions 配置缺少 v2bot 段: {}",
        path.display()
      );
      std::process::exit(2);
    }
    Err(err) => {
      eprintln!("autoai-runtime: --v2-sessions 读取配置失败: {err}");
      std::process::exit(2);
    }
  };
  // 只读语义：DB 文件不存在时不创建库/目录，直接输出空列表并退出 0。
  let db_exists = cfg.db_path == ":memory:" || std::path::Path::new(&cfg.db_path).exists();
  let rows = if !db_exists {
    Vec::new()
  } else {
    let db = match Db::open(&cfg.db_path) {
      Ok(db) => db,
      Err(err) => {
        eprintln!("autoai-runtime: --v2-sessions 打开本地库失败: {err}");
        std::process::exit(1);
      }
    };
    match db.list_sessions(cli.sessions_bot.as_deref(), 100) {
      Ok(rows) => rows,
      Err(err) => {
        eprintln!("autoai-runtime: --v2-sessions 读取会话失败: {err}");
        std::process::exit(1);
      }
    }
  };
  if cli.sessions_json {
    let items: Vec<serde_json::Value> = rows
      .iter()
      .map(|r| {
        serde_json::json!({
          "sessionId": r.session_id,
          "botId": r.bot_id,
          "title": r.title,
          "titleSource": r.title_source,
          "messages": r.message_count,
          "createdAt": r.created_at,
          "updatedAt": r.updated_at,
          "lastTurnAt": r.last_turn_at,
        })
      })
      .collect();
    match serde_json::to_string_pretty(&serde_json::Value::Array(items)) {
      Ok(text) => println!("{text}"),
      Err(err) => {
        eprintln!("autoai-runtime: --v2-sessions JSON 输出失败: {err}");
        std::process::exit(1);
      }
    }
  } else if rows.is_empty() {
    println!("sessions: 0");
  } else {
    println!("sessions: {}", rows.len());
    for r in &rows {
      println!(
        "{} bot={} title={} titleSource={} messages={} updatedAt={} ({})",
        r.session_id,
        r.bot_id,
        if r.title.is_empty() { "-" } else { r.title.as_str() },
        r.title_source,
        r.message_count,
        r.updated_at,
        autoai_runtime::v2bot::format_ts(r.updated_at)
      );
    }
  }
  std::process::exit(0);
}

#[cfg(feature = "v2-bot")]
fn dispatch_usage(cli: &CliOptions) -> ! {
  use autoai_runtime::v2bot::{config::V2BotConfig, usage};

  if cli.usage_day.is_some() && cli.usage_month.is_some() {
    eprintln!("autoai-runtime: --v2-usage 的 --day 与 --month 不能同时使用");
    std::process::exit(2);
  }
  let window = match (cli.usage_day, cli.usage_month) {
    (Some(n), None) => usage::UsageWindow::Day(n),
    (None, Some(n)) => usage::UsageWindow::Month(n),
    _ => usage::UsageWindow::CurrentMonth,
  };
  let path = config_path(cli);
  let cfg = match V2BotConfig::load_from_file_lenient(&path, false) {
    Ok(Some(cfg)) => cfg,
    Ok(None) => {
      eprintln!(
        "autoai-runtime: --v2-usage 配置缺少 v2bot 段: {}",
        path.display()
      );
      std::process::exit(2);
    }
    Err(err) => {
      eprintln!("autoai-runtime: --v2-usage 读取配置失败: {err}");
      std::process::exit(2);
    }
  };
  let now = autoai_runtime::v2bot::now_secs();
  match usage::collect_usage(
    &path.to_string_lossy(),
    &cfg,
    cli.sessions_bot.as_deref(),
    window,
    now,
  ) {
    Ok(report) => {
      if cli.sessions_json {
        match serde_json::to_string_pretty(&report.to_value()) {
          Ok(text) => println!("{text}"),
          Err(err) => {
            eprintln!("autoai-runtime: --v2-usage JSON 输出失败: {err}");
            std::process::exit(1);
          }
        }
      } else {
        println!("{}", report.to_text());
      }
      std::process::exit(0);
    }
    Err(err) => {
      eprintln!("autoai-runtime: --v2-usage 读取本地库失败: {err}");
      std::process::exit(1);
    }
  }
}

#[cfg(feature = "v2-bot")]
fn dispatch_runs(cli: &CliOptions) -> ! {
  use autoai_runtime::v2bot::{config::V2BotConfig, db::Db};

  let path = config_path(cli);
  let cfg = match V2BotConfig::load_from_file_lenient(&path, false) {
    Ok(Some(cfg)) => cfg,
    Ok(None) => {
      eprintln!("autoai-runtime: --v2-runs 配置缺少 v2bot 段: {}", path.display());
      std::process::exit(2);
    }
    Err(err) => {
      eprintln!("autoai-runtime: --v2-runs 读取配置失败: {err}");
      std::process::exit(2);
    }
  };
  let db_exists = cfg.db_path == ":memory:" || std::path::Path::new(&cfg.db_path).exists();
  let limit = cli.limit.unwrap_or(50);
  let rows = if !db_exists {
    Vec::new()
  } else {
    let db = match Db::open(&cfg.db_path) {
      Ok(db) => db,
      Err(err) => {
        eprintln!("autoai-runtime: --v2-runs 打开本地库失败: {err}");
        std::process::exit(1);
      }
    };
    let result = match cli.sessions_bot.as_deref() {
      Some(bot) => db.list_wake_runs(bot).map(|mut rows| {
        if rows.len() > limit {
          rows.drain(0..rows.len() - limit);
        }
        rows
      }),
      None => db.latest_wake_runs(limit),
    };
    match result {
      Ok(rows) => rows,
      Err(err) => {
        eprintln!("autoai-runtime: --v2-runs 读取唤醒记录失败: {err}");
        std::process::exit(1);
      }
    }
  };
  if cli.sessions_json {
    let items: Vec<serde_json::Value> = rows
      .iter()
      .map(|r| {
        serde_json::json!({
          "wakeId": r.wake_id,
          "botId": r.bot_id,
          "sessionId": r.session_id,
          "trigger": r.trigger,
          "eventId": r.event_id,
          "rerunOf": r.rerun_of,
          "status": r.status,
          "attempt": r.attempt,
          "scheduledAt": r.scheduled_at,
          "startedAt": r.started_at,
          "finishedAt": r.finished_at,
          "lastError": r.last_error,
        })
      })
      .collect();
    match serde_json::to_string_pretty(&serde_json::Value::Array(items)) {
      Ok(text) => println!("{text}"),
      Err(err) => {
        eprintln!("autoai-runtime: --v2-runs JSON 输出失败: {err}");
        std::process::exit(1);
      }
    }
  } else if rows.is_empty() {
    println!("runs: 0");
  } else {
    println!("runs: {}", rows.len());
    for r in &rows {
      println!(
        "{} bot={} trigger={} eventId={} rerunOf={} status={} attempt={} startedAt={}",
        r.wake_id,
        r.bot_id,
        r.trigger,
        r.event_id.as_deref().unwrap_or("-"),
        r.rerun_of.as_deref().unwrap_or("-"),
        r.status,
        r.attempt,
        autoai_runtime::v2bot::format_ts(r.started_at)
      );
    }
  }
  std::process::exit(0);
}

#[cfg(feature = "v2-bot")]
fn dispatch_events(cli: &CliOptions) -> ! {
  use autoai_runtime::v2bot::{config::V2BotConfig, db::Db};

  let path = config_path(cli);
  let cfg = match V2BotConfig::load_from_file_lenient(&path, false) {
    Ok(Some(cfg)) => cfg,
    Ok(None) => {
      eprintln!("autoai-runtime: --v2-events 配置缺少 v2bot 段: {}", path.display());
      std::process::exit(2);
    }
    Err(err) => {
      eprintln!("autoai-runtime: --v2-events 读取配置失败: {err}");
      std::process::exit(2);
    }
  };
  let db_exists = cfg.db_path == ":memory:" || std::path::Path::new(&cfg.db_path).exists();
  let limit = cli.limit.unwrap_or(50);
  let rows = if !db_exists {
    Vec::new()
  } else {
    let db = match Db::open(&cfg.db_path) {
      Ok(db) => db,
      Err(err) => {
        eprintln!("autoai-runtime: --v2-events 打开本地库失败: {err}");
        std::process::exit(1);
      }
    };
    let result = match cli.sessions_bot.as_deref() {
      Some(bot) => db.list_wake_queue(bot, cli.outbox_status.as_deref(), limit),
      None => db.list_wake_queue_all(cli.outbox_status.as_deref(), limit),
    };
    match result {
      Ok(rows) => rows,
      Err(err) => {
        eprintln!("autoai-runtime: --v2-events 读取排队事件失败: {err}");
        std::process::exit(1);
      }
    }
  };
  if cli.sessions_json {
    let items: Vec<serde_json::Value> = rows
      .iter()
      .map(|r| {
        serde_json::json!({
          "queueId": r.queue_id,
          "botId": r.bot_id,
          "trigger": r.trigger,
          "eventId": r.event_id,
          "rerunOf": r.rerun_of,
          "status": r.status,
          "createdAt": r.created_at,
          "consumedAt": r.consumed_at,
        })
      })
      .collect();
    match serde_json::to_string_pretty(&serde_json::Value::Array(items)) {
      Ok(text) => println!("{text}"),
      Err(err) => {
        eprintln!("autoai-runtime: --v2-events JSON 输出失败: {err}");
        std::process::exit(1);
      }
    }
  } else if rows.is_empty() {
    println!("events: 0");
  } else {
    println!("events: {}", rows.len());
    for r in &rows {
      println!(
        "{} bot={} trigger={} eventId={} rerunOf={} status={} createdAt={}",
        r.queue_id,
        r.bot_id,
        r.trigger,
        r.event_id.as_deref().unwrap_or("-"),
        r.rerun_of.as_deref().unwrap_or("-"),
        r.status,
        autoai_runtime::v2bot::format_ts(r.created_at)
      );
    }
  }
  std::process::exit(0);
}

#[cfg(feature = "v2-bot")]
fn dispatch_pause(cli: &CliOptions, paused: bool) -> ! {
  use autoai_runtime::v2bot::{config::V2BotConfig, db::Db, now_secs};

  let cmd = if paused { "--v2-pause" } else { "--v2-resume" };
  let Some(bot_id) = cli.sessions_bot.as_deref() else {
    eprintln!("autoai-runtime: {cmd} requires --bot ID");
    std::process::exit(2);
  };
  let path = config_path(cli);
  let cfg = match V2BotConfig::load_from_file_lenient(&path, false) {
    Ok(Some(cfg)) => cfg,
    Ok(None) => {
      eprintln!("autoai-runtime: {cmd} 配置缺少 v2bot 段: {}", path.display());
      std::process::exit(2);
    }
    Err(err) => {
      eprintln!("autoai-runtime: {cmd} 读取配置失败: {err}");
      std::process::exit(2);
    }
  };
  let db = match Db::open(&cfg.db_path) {
    Ok(db) => db,
    Err(err) => {
      eprintln!("autoai-runtime: {cmd} 打开本地库失败: {err}");
      std::process::exit(1);
    }
  };
  match db.get_bot(bot_id) {
    Ok(Some(_)) => {}
    Ok(None) => {
      eprintln!("autoai-runtime: {cmd} 本地没有 bot {bot_id}");
      std::process::exit(1);
    }
    Err(err) => {
      eprintln!("autoai-runtime: {cmd} 读取 bot 失败: {err}");
      std::process::exit(1);
    }
  }
  let changed = match db.set_bot_paused(bot_id, paused, cli.pause_reason.as_deref().unwrap_or(""), now_secs()) {
    Ok(changed) => changed,
    Err(err) => {
      eprintln!("autoai-runtime: {cmd} 更新暂停状态失败: {err}");
      std::process::exit(1);
    }
  };
  println!(
    "bot={bot_id} paused={} changed={changed}",
    if paused { "true" } else { "false" }
  );
  if paused {
    println!("提示：暂停后新事件只入队（wake_queue），--v2-resume 恢复后由 --v2-wake-once / daemon drain。");
  }
  std::process::exit(0);
}

#[cfg(feature = "v2-bot")]
fn dispatch_rerun(cli: &CliOptions) -> ! {
  use autoai_runtime::v2bot::{config::V2BotConfig, db::Db, now_secs};

  let Some(wake_id) = cli.wake_id.as_deref() else {
    eprintln!("autoai-runtime: --v2-rerun requires --wake-id ID");
    std::process::exit(2);
  };
  let path = config_path(cli);
  let cfg = match V2BotConfig::load_from_file_lenient(&path, false) {
    Ok(Some(cfg)) => cfg,
    Ok(None) => {
      eprintln!("autoai-runtime: --v2-rerun 配置缺少 v2bot 段: {}", path.display());
      std::process::exit(2);
    }
    Err(err) => {
      eprintln!("autoai-runtime: --v2-rerun 读取配置失败: {err}");
      std::process::exit(2);
    }
  };
  let db = match Db::open(&cfg.db_path) {
    Ok(db) => db,
    Err(err) => {
      eprintln!("autoai-runtime: --v2-rerun 打开本地库失败: {err}");
      std::process::exit(1);
    }
  };
  let run = match db.get_wake_run(wake_id) {
    Ok(Some(run)) => run,
    Ok(None) => {
      eprintln!("autoai-runtime: --v2-rerun 找不到唤醒记录 {wake_id}");
      std::process::exit(1);
    }
    Err(err) => {
      eprintln!("autoai-runtime: --v2-rerun 读取唤醒记录失败: {err}");
      std::process::exit(1);
    }
  };
  let bot_id = run.bot_id.clone();
  let text = run.trigger_text.clone().unwrap_or_default();
  let queue_id = format!("{}:rq:{}:{}", bot_id, now_secs(), wake_id);
  match db.enqueue_wake(&queue_id, &bot_id, "rerun", None, &text, Some(wake_id), now_secs()) {
    Ok(true) => {}
    Ok(false) => {
      eprintln!("autoai-runtime: --v2-rerun 队列已存在 {queue_id}（幂等跳过）");
      std::process::exit(1);
    }
    Err(err) => {
      eprintln!("autoai-runtime: --v2-rerun 入队失败: {err}");
      std::process::exit(1);
    }
  }
  println!("queued={queue_id} bot={bot_id} rerunOf={wake_id}");
  println!("提示：bot 未暂停时下一次 daemon tick 或 --v2-wake-once 会执行该重跑。");
  std::process::exit(0);
}

#[cfg(feature = "v2-bot")]
fn dispatch_wake_once(cli: &CliOptions) -> ! {
  use autoai_runtime::v2bot::{config::V2BotConfig, db::Db, events, now_secs, scheduler};

  let path = config_path(cli);
  let cfg = match V2BotConfig::load_from_file_lenient(&path, false) {
    Ok(Some(cfg)) => cfg,
    Ok(None) => {
      eprintln!("autoai-runtime: --v2-wake-once 配置缺少 v2bot 段: {}", path.display());
      std::process::exit(2);
    }
    Err(err) => {
      eprintln!("autoai-runtime: --v2-wake-once 读取配置失败: {err}");
      std::process::exit(2);
    }
  };
  let db = match Db::open(&cfg.db_path) {
    Ok(db) => db,
    Err(err) => {
      eprintln!("autoai-runtime: --v2-wake-once 打开本地库失败: {err}");
      std::process::exit(1);
    }
  };
  let now = now_secs();
  let due = match scheduler::run_due_wakes_once(&db, &cfg, now) {
    Ok(report) => report,
    Err(err) => {
      eprintln!("autoai-runtime: --v2-wake-once 定时唤醒失败: {err}");
      std::process::exit(1);
    }
  };
  let queued = match events::run_queued_wakes_once(&db, &cfg, now, 4) {
    Ok(report) => report,
    Err(err) => {
      eprintln!("autoai-runtime: --v2-wake-once 队列 drain 失败: {err}");
      std::process::exit(1);
    }
  };
  let payload = serde_json::json!({
    "due": {"due": due.due, "ran": due.ran, "skipped": due.skipped, "failed": due.failed},
    "queue": {"picked": queued.picked, "ran": queued.ran, "skipped": queued.skipped, "failed": queued.failed},
  });
  match serde_json::to_string_pretty(&payload) {
    Ok(text) => println!("{text}"),
    Err(err) => {
      eprintln!("autoai-runtime: --v2-wake-once JSON 输出失败: {err}");
      std::process::exit(1);
    }
  }
  std::process::exit(if due.failed + queued.failed == 0 { 0 } else { 1 });
}

#[cfg(feature = "v2-bot")]
fn dispatch_status(cli: &CliOptions) -> ! {
  use autoai_runtime::v2bot::{config::V2BotConfig, status};

  let path = config_path(cli);
  let cfg = match V2BotConfig::load_from_file_lenient(&path, false) {
    Ok(Some(cfg)) => cfg,
    Ok(None) => {
      eprintln!("autoai-runtime: --v2-status 配置缺少 v2bot 段: {}", path.display());
      std::process::exit(1);
    }
    Err(err) => {
      eprintln!("autoai-runtime: --v2-status 读取配置失败: {err}");
      std::process::exit(1);
    }
  };
  match status::collect_status(&path.to_string_lossy(), &cfg) {
    Ok(report) => {
      if cli.sessions_json {
        match serde_json::to_string_pretty(&report.to_value()) {
          Ok(text) => println!("{text}"),
          Err(err) => {
            eprintln!("autoai-runtime: --v2-status JSON 输出失败: {err}");
            std::process::exit(1);
          }
        }
      } else {
        println!("{}", report.to_text());
      }
      std::process::exit(0);
    }
    Err(err) => {
      eprintln!("autoai-runtime: --v2-status 读取本地库失败: {err}");
      std::process::exit(1);
    }
  }
}

#[cfg(feature = "v2-bot")]
fn dispatch_metrics(cli: &CliOptions) -> ! {
  use autoai_runtime::v2bot::{config::V2BotConfig, status};

  let path = config_path(cli);
  let cfg = match V2BotConfig::load_from_file_lenient(&path, false) {
    Ok(Some(cfg)) => cfg,
    Ok(None) => {
      eprintln!("autoai-runtime: --v2-metrics 配置缺少 v2bot 段: {}", path.display());
      std::process::exit(1);
    }
    Err(err) => {
      eprintln!("autoai-runtime: --v2-metrics 读取配置失败: {err}");
      std::process::exit(1);
    }
  };
  match status::collect_metrics(&path.to_string_lossy(), &cfg) {
    Ok(text) => {
      print!("{text}");
      std::process::exit(0);
    }
    Err(err) => {
      eprintln!("autoai-runtime: --v2-metrics 读取本地库失败: {err}");
      std::process::exit(1);
    }
  }
}

#[cfg(feature = "v2-bot")]
fn dispatch_import(cli: &CliOptions) -> ! {
  use autoai_runtime::v2bot::db::Db;
  use autoai_runtime::v2bot::migrate;
  use autoai_runtime::v2bot::config::V2BotConfig;

  let Some(from) = cli.import_from.as_deref() else {
    eprintln!("autoai-runtime: --v2-import 需要 --from <jsonl>");
    std::process::exit(2);
  };
  if !migrate::file_exists(from) {
    eprintln!("autoai-runtime: 迁移文件不存在: {from}");
    std::process::exit(2);
  }
  let path = config_path(cli);
  let cfg = match V2BotConfig::load_from_file_lenient(&path, false) {
    Ok(Some(cfg)) => cfg,
    Ok(None) => {
      eprintln!("autoai-runtime: --v2-import 配置缺少 v2bot 段: {}", path.display());
      std::process::exit(1);
    }
    Err(err) => {
      eprintln!("autoai-runtime: --v2-import 读取配置失败: {err}");
      std::process::exit(1);
    }
  };
  let result = if cli.import_dry_run {
    migrate::dry_run_jsonl(from, cli.sessions_bot.as_deref())
  } else {
    match Db::open(&cfg.db_path) {
      Ok(db) => migrate::import_jsonl(&db, from, cli.sessions_bot.as_deref(), false),
      Err(err) => {
        eprintln!("autoai-runtime: --v2-import 打开本地库失败: {err}");
        std::process::exit(1);
      }
    }
  };
  match result {
    Ok(report) => {
      println!("{}", report.to_text());
      std::process::exit(0);
    }
    Err(err) => {
      eprintln!("autoai-runtime: --v2-import 失败（已回滚）: {err}");
      std::process::exit(1);
    }
  }
}

#[cfg(feature = "v2-bot")]
fn dispatch_doctor(cli: &CliOptions) -> ! {
  use autoai_runtime::v2bot::status;

  let path = config_path(cli);
  let report = status::doctor(&path);
  println!("{}", report.to_text());
  std::process::exit(if report.passed() { 0 } else { 1 });
}

#[cfg(feature = "v2-bot")]
fn dispatch_security_audit(cli: &CliOptions) -> ! {
  use autoai_runtime::v2bot::audit;

  let path = config_path(cli);
  let report = match audit::audit_file(&path) {
    Ok(report) => report,
    Err(err) => {
      eprintln!("autoai-runtime: --v2-security-audit 配置读取失败: {err}");
      std::process::exit(2);
    }
  };
  if cli.sessions_json {
    match serde_json::to_string_pretty(&report.to_value()) {
      Ok(text) => println!("{text}"),
      Err(err) => {
        eprintln!("autoai-runtime: --v2-security-audit JSON 输出失败: {err}");
        std::process::exit(2);
      }
    }
  } else {
    println!("{}", report.to_text());
  }
  std::process::exit(report.exit_code());
}

#[cfg(feature = "v2-bot")]
fn dispatch_outbox(cli: &CliOptions) -> ! {
  use autoai_runtime::v2bot::{config::V2BotConfig, db::Db, outbox};

  let Some(path) = cli.config.as_deref() else {
    eprintln!("autoai-runtime: --v2-outbox requires --config PATH");
    std::process::exit(2);
  };
  let Some(action) = cli.outbox_action.as_deref() else {
    eprintln!("autoai-runtime: --v2-outbox 缺少动作词（支持 status|dump|ack|prune）");
    std::process::exit(2);
  };
  if !matches!(action, "status" | "dump" | "ack" | "prune") {
    eprintln!("autoai-runtime: --v2-outbox 动作词非法: {action}（支持 status|dump|ack|prune）");
    std::process::exit(2);
  }
  let cfg = match V2BotConfig::load_from_file_lenient(std::path::Path::new(path), false) {
    Ok(Some(cfg)) => cfg,
    Ok(None) => {
      eprintln!("autoai-runtime: --v2-outbox 配置缺少 v2bot 段: {path}");
      std::process::exit(2);
    }
    Err(err) => {
      eprintln!("autoai-runtime: --v2-outbox 读取配置失败: {err}");
      std::process::exit(2);
    }
  };
  let db = match Db::open(&cfg.db_path) {
    Ok(db) => db,
    Err(err) => {
      eprintln!("autoai-runtime: --v2-outbox 打开本地库失败: {err}");
      std::process::exit(1);
    }
  };
  let now = autoai_runtime::v2bot::now_secs();
  match action {
    "status" => {
      let summary = match outbox::summary(&db) {
        Ok(s) => s,
        Err(err) => {
          eprintln!("autoai-runtime: --v2-outbox status 失败: {err}");
          std::process::exit(1);
        }
      };
      println!(
        "outbox: pending={} sent={} failed={}",
        summary.pending, summary.sent, summary.failed
      );
      match summary.oldest_pending_at {
        Some(ts) => println!(
          "oldest_pending_at={ts} ({})",
          autoai_runtime::v2bot::format_ts(ts)
        ),
        None => println!("oldest_pending_at=-"),
      }
      let histogram: Vec<String> = summary
        .attempts_histogram
        .iter()
        .map(|(attempts, count)| format!("{attempts}={count}"))
        .collect();
      println!("attempts: {}", histogram.join(" "));
      std::process::exit(0);
    }
    "dump" => {
      let limit = cli
        .limit
        .unwrap_or(cfg.outbox.batch_size)
        .clamp(1, 10_000);
      match outbox::export_jsonl(&db, cli.outbox_status.as_deref(), limit) {
        Ok(text) => {
          print!("{text}");
          std::process::exit(0);
        }
        Err(err) => {
          eprintln!("autoai-runtime: --v2-outbox dump 失败: {err}");
          std::process::exit(1);
        }
      }
    }
    "ack" => {
      let Some(ids) = cli.outbox_ids.as_deref() else {
        eprintln!("autoai-runtime: --v2-outbox ack 需要 --ids id1,id2");
        std::process::exit(2);
      };
      match outbox::mark_sent(&db, ids, now) {
        Ok(n) => {
          println!("acked={n}");
          std::process::exit(0);
        }
        Err(err) => {
          eprintln!("autoai-runtime: --v2-outbox ack 失败: {err}");
          std::process::exit(1);
        }
      }
    }
    "prune" => match outbox::prune(&db, &cfg.outbox, now) {
      Ok(n) => {
        println!("pruned={n}");
        std::process::exit(0);
      }
      Err(err) => {
        eprintln!("autoai-runtime: --v2-outbox prune 失败: {err}");
        std::process::exit(1);
      }
    },
    other => {
      eprintln!("autoai-runtime: --v2-outbox 动作词非法: {other}（支持 status|dump|ack|prune）");
      std::process::exit(2);
    }
  }
}

#[cfg(feature = "v2-bot")]
fn dispatch_memory(cli: &CliOptions) -> ! {
  use autoai_runtime::v2bot::config::V2BotConfig;
  use autoai_runtime::v2bot::db::{Db, SCHEMA_VERSION};
  use autoai_runtime::v2bot::memory::{self, MemoryFilter, MemoryRow, NewMemory};
  use autoai_runtime::v2bot::status::MemoryStatus;

  let Some(action) = cli.memory_action.as_deref() else {
    eprintln!(
      "autoai-runtime: --v2-memory 缺少动作词（支持 list|search|add|forget|export|stats|file）"
    );
    std::process::exit(2);
  };
  if !matches!(
    action,
    "list" | "search" | "add" | "forget" | "export" | "stats" | "file"
  ) {
    eprintln!(
      "autoai-runtime: --v2-memory 动作词非法: {action}（支持 list|search|add|forget|export|stats|file）"
    );
    std::process::exit(2);
  }
  let path = config_path(cli);
  let cfg = match V2BotConfig::load_from_file_lenient(&path, false) {
    Ok(Some(cfg)) => cfg,
    Ok(None) => {
      eprintln!("autoai-runtime: --v2-memory 配置缺少 v2bot 段: {}", path.display());
      std::process::exit(2);
    }
    Err(err) => {
      eprintln!("autoai-runtime: --v2-memory 读取配置失败: {err}");
      std::process::exit(2);
    }
  };
  // R32：`--v2-memory file` —— 只读查看工作区 memoryFile（不建库、不写文件、不读 DB）。
  if action == "file" {
    let status = match autoai_runtime::v2bot::context::memory_file_status_in(
      &cfg.workspace_root,
      &cfg.memory_file,
      cfg.context.memory_max_chars,
    ) {
      Ok(s) => s,
      Err(err) => {
        eprintln!("autoai-runtime: --v2-memory file 失败: {err}");
        std::process::exit(2);
      }
    };
    let append_enabled = cfg.tools.memory.enabled
      && cfg.tools.memory.write != autoai_runtime::v2bot::tools::MemoryWritePolicy::Deny;
    let write_policy = cfg.tools.memory.write.as_str();
    if cli.sessions_json {
      let mut value = status.to_value();
      value["appendToolEnabled"] = serde_json::json!(append_enabled);
      value["writePolicy"] = serde_json::json!(write_policy);
      match serde_json::to_string_pretty(&value) {
        Ok(text) => println!("{text}"),
        Err(err) => {
          eprintln!("autoai-runtime: --v2-memory JSON 输出失败: {err}");
          std::process::exit(1);
        }
      }
    } else {
      println!(
        "{} appendToolEnabled={} writePolicy={}",
        status.to_text(),
        append_enabled,
        write_policy
      );
    }
    std::process::exit(0);
  }
  // R8：`--v2-memory stats` —— 只读预算/分层计数摘要（库不存在时输出 0 且不建库）。
  if action == "stats" {
    let mut mem = MemoryStatus::from_config(&cfg);
    let mut schema_version = 0i64;
    let db_exists = cfg.db_path == ":memory:" || std::path::Path::new(&cfg.db_path).exists();
    if db_exists && cfg.db_path != ":memory:" {
      let db = match Db::open_readonly(&cfg.db_path) {
        Ok(db) => db,
        Err(err) => {
          eprintln!("autoai-runtime: --v2-memory 只读打开本地库失败: {err}");
          std::process::exit(1);
        }
      };
      let ver = match db.schema_version() {
        Ok(v) => v,
        Err(err) => {
          eprintln!("autoai-runtime: --v2-memory 读取 schema 版本失败: {err}");
          std::process::exit(1);
        }
      };
      if ver > SCHEMA_VERSION {
        eprintln!("autoai-runtime: --v2-memory stats 本地库 schema 版本 {ver} 高于支持的 {SCHEMA_VERSION}");
        std::process::exit(1);
      }
      schema_version = ver;
      // 仅当 schema 已是最新（memories 表存在）时统计；旧 schema 不迁移，按全 0 输出。
      if ver == SCHEMA_VERSION {
        match memory::layer_stats(&db) {
          Ok(layers) => mem.layers = layers,
          Err(err) => {
            eprintln!("autoai-runtime: --v2-memory stats 失败: {err}");
            std::process::exit(2);
          }
        }
      }
    }
    if cli.sessions_json {
      let mut value = mem.to_value();
      value["schemaVersion"] = serde_json::json!(schema_version);
      match serde_json::to_string_pretty(&value) {
        Ok(text) => println!("{text}"),
        Err(err) => {
          eprintln!("autoai-runtime: --v2-memory JSON 输出失败: {err}");
          std::process::exit(1);
        }
      }
    } else {
      println!("schemaVersion={schema_version}");
      println!(
        "budgetChars={} profileMaxChars={} projectsMaxChars={} episodicMaxChars={} projectsTopK={} episodicTopK={} toolsEnabled={} writePolicy={}",
        mem.budget_chars,
        mem.profile_max_chars,
        mem.projects_max_chars,
        mem.episodic_max_chars,
        mem.projects_top_k,
        mem.episodic_top_k,
        mem.tools_enabled,
        mem.write_policy,
      );
      println!(
        "layers: profile={} projects={} episodic={} total={} totalChars={}",
        mem.layers.profile,
        mem.layers.projects,
        mem.layers.episodic,
        mem.layers.total,
        mem.layers.total_chars,
      );
    }
    std::process::exit(0);
  }
  let filter = MemoryFilter::new(cli.sessions_bot.as_deref(), cli.memory_layer.as_deref());
  let limit = cli.limit.unwrap_or(50).clamp(1, memory::MAX_LIMIT);
  let print_json = |rows: &[MemoryRow]| {
    let items: Vec<serde_json::Value> = rows.iter().map(|r| r.to_json()).collect();
    match serde_json::to_string_pretty(&serde_json::Value::Array(items)) {
      Ok(text) => println!("{text}"),
      Err(err) => {
        eprintln!("autoai-runtime: --v2-memory JSON 输出失败: {err}");
        std::process::exit(1);
      }
    }
  };
  let print_rows = |rows: &[MemoryRow], needle: &str| {
    for r in rows {
      let key = if r.key.is_empty() { "-" } else { r.key.as_str() };
      let body = if needle.is_empty() {
        memory::snippet(&r.content, "", 80)
      } else {
        memory::snippet(&r.content, needle, 40)
      };
      println!(
        "{} bot={} layer={} key={} updatedAt={} ({}) content={}",
        r.id,
        r.bot_id,
        r.layer,
        key,
        r.updated_at,
        autoai_runtime::v2bot::format_ts(r.updated_at),
        body
      );
    }
  };

  let read_only = matches!(action, "list" | "search" | "export");
  if read_only {
    // 只读语义：库不存在时不建库/不迁移，直接输出空结果并退出 0。
    let db_exists = cfg.db_path == ":memory:" || std::path::Path::new(&cfg.db_path).exists();
    let rows: Vec<MemoryRow> = if !db_exists {
      Vec::new()
    } else {
      let db = match Db::open_readonly(&cfg.db_path) {
        Ok(db) => db,
        Err(err) => {
          eprintln!("autoai-runtime: --v2-memory 只读打开本地库失败: {err}");
          std::process::exit(1);
        }
      };
      let ver = match db.schema_version() {
        Ok(v) => v,
        Err(err) => {
          eprintln!("autoai-runtime: --v2-memory 读取 schema 版本失败: {err}");
          std::process::exit(1);
        }
      };
      if ver < SCHEMA_VERSION {
        eprintln!(
          "autoai-runtime: --v2-memory 本地库 schema 版本 {ver} 低于 {SCHEMA_VERSION}（只读子命令不迁移；先运行 `--v2-memory add` 或 `--v2-daemon` 完成升级）"
        );
        std::process::exit(1);
      }
      match action {
        "list" => match memory::list(&db, &filter, limit) {
          Ok(rows) => rows,
          Err(err) => {
            eprintln!("autoai-runtime: --v2-memory list 失败: {err}");
            std::process::exit(2);
          }
        },
        "search" => {
          let Some(query) = cli.memory_target.as_deref().map(str::trim).filter(|q| !q.is_empty()) else {
            eprintln!("autoai-runtime: --v2-memory search 需要检索词（如 `--v2-memory search 记忆`）");
            std::process::exit(2);
          };
          match memory::search(&db, &filter, query, limit) {
            Ok(rows) => rows,
            Err(err) => {
              eprintln!("autoai-runtime: --v2-memory search 失败: {err}");
              std::process::exit(2);
            }
          }
        }
        _ => match memory::export(&db, &filter) {
          Ok(rows) => rows,
          Err(err) => {
            eprintln!("autoai-runtime: --v2-memory export 失败: {err}");
            std::process::exit(2);
          }
        },
      }
    };
    match action {
      "list" => {
        if cli.sessions_json {
          print_json(&rows);
        } else {
          println!("memories: {}", rows.len());
          print_rows(&rows, "");
        }
      }
      "search" => {
        let query = cli.memory_target.as_deref().unwrap_or("").trim();
        if cli.sessions_json {
          print_json(&rows);
        } else {
          println!("matches: {}", rows.len());
          print_rows(&rows, query);
        }
      }
      _ => {
        if cli.sessions_json {
          print_json(&rows);
        } else {
          for r in &rows {
            println!("{}", r.to_json());
          }
        }
      }
    }
    std::process::exit(0);
  }

  // 写子命令（add / forget）：走 Db::open，会自动把旧 schema 迁移到最新版。
  if action == "add" {
    let Some(content) = cli.memory_content.as_deref() else {
      eprintln!("autoai-runtime: --v2-memory add 需要 --content 文本");
      std::process::exit(2);
    };
    let Some(layer) = cli.memory_layer.as_deref() else {
      eprintln!(
        "autoai-runtime: --v2-memory add 需要 --layer profile|projects|episodic"
      );
      std::process::exit(2);
    };
    if let Err(err) = memory::normalize_layer(layer) {
      eprintln!("autoai-runtime: --v2-memory add 失败: {err}");
      std::process::exit(2);
    }
    let Some(bot) = cli.sessions_bot.as_deref() else {
      eprintln!("autoai-runtime: --v2-memory add 需要 --bot ID");
      std::process::exit(2);
    };
    let db = match Db::open(&cfg.db_path) {
      Ok(db) => db,
      Err(err) => {
        eprintln!("autoai-runtime: --v2-memory 打开本地库失败: {err}");
        std::process::exit(1);
      }
    };
    let input = NewMemory::new(bot, layer, cli.memory_key.as_deref().unwrap_or(""), content)
      .with_source(cli.memory_source.as_deref().unwrap_or("cli"))
      .with_provenance(cli.memory_provenance.as_deref().unwrap_or(""));
    match memory::add(&db, &input, autoai_runtime::v2bot::now_secs()) {
      Ok(row) => {
        let key = if row.key.is_empty() { "-" } else { row.key.as_str() };
        println!(
          "added {} bot={} layer={} key={}",
          row.id, row.bot_id, row.layer, key
        );
        std::process::exit(0);
      }
      Err(err) => {
        eprintln!("autoai-runtime: --v2-memory add 失败: {err}");
        std::process::exit(2);
      }
    }
  }

  // forget <id>
  let Some(target) = cli.memory_target.as_deref().map(str::trim).filter(|s| !s.is_empty()) else {
    eprintln!("autoai-runtime: --v2-memory forget 需要记忆 id（先用 list/search 查 id）");
    std::process::exit(2);
  };
  let db = match Db::open(&cfg.db_path) {
    Ok(db) => db,
    Err(err) => {
      eprintln!("autoai-runtime: --v2-memory 打开本地库失败: {err}");
      std::process::exit(1);
    }
  };
  match memory::forget(&db, target, autoai_runtime::v2bot::now_secs()) {
    Ok(true) => {
      println!("forgotten {target}");
      std::process::exit(0);
    }
    Ok(false) => {
      eprintln!("autoai-runtime: --v2-memory forget 未找到未删除的记忆: {target}");
      std::process::exit(1);
    }
    Err(err) => {
      eprintln!("autoai-runtime: --v2-memory forget 失败: {err}");
      std::process::exit(2);
    }
  }
}

fn dispatch_cli(command: &str, cli: &CliOptions) -> ! {
  match command {
    "--help" | "-h" => {
      print_usage();
      std::process::exit(0);
    }
    "--version" => {
      println!("autoai-runtime {}", env!("CARGO_PKG_VERSION"));
      std::process::exit(0);
    }
    "--grant-rc" => {
      if let Err(err) = autoai_runtime::lifecycle::grant_rc_permissions() {
        eprintln!("autoai-runtime: 授权失败: {err}");
        std::process::exit(1);
      }
      std::process::exit(0);
    }
    "--grant-rc-ax" => {
      if let Err(err) = autoai_runtime::lifecycle::grant_rc_accessibility() {
        eprintln!("autoai-runtime: 辅助功能授权失败: {err}");
        std::process::exit(1);
      }
      std::process::exit(0);
    }
    "--grant-rc-screen" => {
      if let Err(err) = autoai_runtime::lifecycle::grant_rc_screen() {
        eprintln!("autoai-runtime: 屏幕录制授权失败: {err}");
        std::process::exit(1);
      }
      std::process::exit(0);
    }
    "--check-rc-ax" => {
      let ok = autoai_runtime::lifecycle::check_rc_accessibility();
      std::process::exit(if ok { 0 } else { 1 });
    }
    "--check-rc-screen" => {
      let ok = autoai_runtime::lifecycle::check_rc_screen();
      std::process::exit(if ok { 0 } else { 1 });
    }
    "--smoke-computer" => {
      let Some(backend) = platform_backend() else {
        eprintln!("autoai-runtime: 无远控 Backend，无法 Computer");
        std::process::exit(1);
      };
      let dialer = Arc::new(NoopDialer);
      let rc = RcHost::new(backend, dialer);
      // 直接走与 runtime.computer.action 相同路径
      let out = Arc::new(SmokeOut {
        tx: std::sync::Mutex::new(None),
      });
      autoai_runtime::computer::handle(
        out.clone(),
        &rc,
        &json!({"requestId": "smoke", "action": "listApps", "args": {}}),
      );
      for _ in 0..100 {
        if let Some(msg) = out.tx.lock().ok().and_then(|g| g.clone()) {
          println!("{}", serde_json::to_string_pretty(&msg).unwrap_or_default());
          let ok = msg.get("ok").and_then(|v| v.as_bool()).unwrap_or(false);
          std::process::exit(if ok { 0 } else { 1 });
        }
        std::thread::sleep(Duration::from_millis(50));
      }
      eprintln!("autoai-runtime: smoke-computer timeout");
      std::process::exit(1);
    }
    "--smoke-chrome" => {
      match autoai_runtime::chrome::ensure_chrome() {
        Ok(port) => {
          println!("{{\"ok\":true,\"port\":{port}}}");
          std::process::exit(0);
        }
        Err(err) => {
          eprintln!("autoai-runtime: smoke-chrome failed: {err}");
          std::process::exit(1);
        }
      }
    }
    "--uninstall" => {
      if let Err(err) = autoai_runtime::lifecycle::self_uninstall() {
        eprintln!("autoai-runtime: 卸载失败: {err}");
        std::process::exit(1);
      }
      eprintln!("autoai-runtime: uninstalled");
      std::process::exit(0);
    }
    #[cfg(feature = "v2-bot")]
    "--v2-selftest" => {
      let path = cli.config.as_deref().map(std::path::Path::new);
      match autoai_runtime::v2bot::selftest::run(path) {
        Ok(report) => {
          println!("{}", report.to_json());
          std::process::exit(if report.ok { 0 } else { 1 });
        }
        Err(err) => {
          eprintln!("autoai-runtime: v2-selftest failed: {err}");
          std::process::exit(1);
        }
      }
    }
    #[cfg(feature = "v2-bot")]
    "--v2-init" => {
      let Some(path) = cli.config.as_deref() else {
        eprintln!("autoai-runtime: --v2-init requires --config PATH");
        std::process::exit(2);
      };
      match autoai_runtime::v2bot::onboarding::init_config(
        std::path::Path::new(path),
        cli.bot_id.as_deref(),
        cli.model.as_deref(),
        cli.force,
      ) {
        Ok(written) => {
          println!("autoai-runtime: wrote {}", written.display());
          println!("下一步：导出 OPENAI_API_KEY（或修改 v2bot.llm），然后运行 --v2-check-config / --v2-daemon");
          std::process::exit(0);
        }
        Err(err) => {
          eprintln!("autoai-runtime: v2-init failed: {err}");
          std::process::exit(2);
        }
      }
    }
    #[cfg(feature = "v2-bot")]
    "--v2-check-config" => {
      let Some(path) = cli.config.as_deref() else {
        eprintln!("autoai-runtime: --v2-check-config requires --config PATH");
        std::process::exit(1);
      };
      match autoai_runtime::v2bot::onboarding::check_config(std::path::Path::new(path)) {
        Ok(check) => {
          println!("{}", check.to_text());
          let ready = check.api_key_configured || !check.enabled;
          std::process::exit(if ready { 0 } else { 1 });
        }
        Err(err) => {
          eprintln!("autoai-runtime: v2-check-config failed: {err}");
          std::process::exit(1);
        }
      }
    }
    #[cfg(feature = "v2-bot")]
    "--v2-outbox" => {
      dispatch_outbox(cli);
    }
    #[cfg(feature = "v2-bot")]
    "--v2-memory" => {
      dispatch_memory(cli);
    }
    #[cfg(feature = "v2-bot")]
    "--v2-sessions" => {
      dispatch_sessions(cli);
    }
    #[cfg(feature = "v2-bot")]
    "--v2-status" => {
      dispatch_status(cli);
    }
    #[cfg(feature = "v2-bot")]
    "--v2-usage" => {
      dispatch_usage(cli);
    }
    #[cfg(feature = "v2-bot")]
    "--v2-metrics" => {
      dispatch_metrics(cli);
    }
    #[cfg(feature = "v2-bot")]
    "--v2-doctor" => {
      dispatch_doctor(cli);
    }
    #[cfg(feature = "v2-bot")]
    "--v2-security-audit" => {
      dispatch_security_audit(cli);
    }
    #[cfg(feature = "v2-bot")]
    "--v2-import" => {
      dispatch_import(cli);
    }
    #[cfg(feature = "v2-bot")]
    "--v2-runs" => {
      dispatch_runs(cli);
    }
    #[cfg(feature = "v2-bot")]
    "--v2-events" => {
      dispatch_events(cli);
    }
    #[cfg(feature = "v2-bot")]
    "--v2-pause" => {
      dispatch_pause(cli, true);
    }
    #[cfg(feature = "v2-bot")]
    "--v2-resume" => {
      dispatch_pause(cli, false);
    }
    #[cfg(feature = "v2-bot")]
    "--v2-rerun" => {
      dispatch_rerun(cli);
    }
    #[cfg(feature = "v2-bot")]
    "--v2-wake-once" => {
      dispatch_wake_once(cli);
    }
    #[cfg(feature = "v2-node")]
    "--v2-node" => {
      let Some(path) = cli.config.as_deref() else {
        eprintln!("autoai-runtime: --v2-node requires --config PATH");
        std::process::exit(2);
      };
      let cfg = match autoai_runtime::v2bot::config::V2BotConfig::load_from_file(
        std::path::Path::new(path),
        true,
      ) {
        Ok(Some(cfg)) => cfg,
        Ok(None) => {
          eprintln!("autoai-runtime: --v2-node 配置缺少 v2bot 段: {path}");
          std::process::exit(2);
        }
        Err(err) => {
          eprintln!("autoai-runtime: --v2-node 读取配置失败: {err}");
          std::process::exit(2);
        }
      };
      if !cfg.node.enabled {
        eprintln!("autoai-runtime: --v2-node 需要 v2bot.node.enabled=true");
        std::process::exit(2);
      }
      let node_id = match compute_device_id() {
        Ok(id) => id,
        Err(err) => {
          eprintln!("autoai-runtime: --v2-node 计算 deviceId 失败: {err}");
          std::process::exit(2);
        }
      };
      let token = match autoai_runtime::v2bot::node::resolve_token(&cfg.node) {
        Ok(Some(token)) => token,
        Ok(None) => {
          eprintln!(
            "autoai-runtime: --v2-node 缺少节点令牌（请设置 {} 或用 0600 的 tokenFile）",
            cfg.node.token_env
          );
          std::process::exit(2);
        }
        Err(err) => {
          eprintln!("autoai-runtime: {err}");
          std::process::exit(2);
        }
      };
      println!(
        "autoai-runtime: v2-node starting nodeId={node_id} url={} token=configured",
        cfg.node.url
      );
      let db = match autoai_runtime::v2bot::db::Db::open(&cfg.db_path) {
        Ok(db) => db,
        Err(err) => {
          eprintln!("autoai-runtime: --v2-node 打开本地库失败: {err}");
          std::process::exit(2);
        }
      };
      // M4.5：上次进程被 kill -9/崩溃时遗留的 running prompt 置 failed 并补发 terminal。
      match autoai_runtime::v2bot::node::sync::recover_interrupted_prompts(
        &db,
        autoai_runtime::v2bot::now_secs(),
      ) {
        Ok(0) => {}
        Ok(n) => println!("autoai-runtime: v2-node recovered interrupted prompts={n}"),
        Err(err) => eprintln!("autoai-runtime: v2-node recover interrupted prompts failed: {err}"),
      }
      let session = autoai_runtime::v2bot::node::NodeSession::new(
        db,
        cfg.node.clone(),
        node_id.clone(),
        cfg.tz_offset_minutes,
      )
      .with_token(token.clone())
      .with_config(cfg.clone());
      let mut client = autoai_runtime::v2bot::node::NodeClient::new(
        cfg.node.clone(),
        node_id,
        token,
        Box::new(autoai_runtime::v2bot::node::WsConnector),
      )
      .with_handler(Box::new(session));
      match client.run_forever(None) {
        Ok(summary) => {
          println!(
            "autoai-runtime: v2-node exited sessions={} connectFailures={} lastError={}",
            summary.sessions,
            summary.connect_failures,
            summary.last_error.as_deref().unwrap_or("-")
          );
          std::process::exit(0);
        }
        Err(err) => {
          eprintln!("autoai-runtime: v2-node stopped: {err}");
          std::process::exit(1);
        }
      }
    }
    #[cfg(feature = "v2-bot")]
    "--v2-daemon" => {
      let Some(path) = cli.config.as_deref() else {
        eprintln!("autoai-runtime: --v2-daemon requires --config PATH");
        std::process::exit(1);
      };
      match autoai_runtime::v2bot::onboarding::run_daemon(std::path::Path::new(path)) {
        Ok(()) => std::process::exit(0),
        Err(autoai_runtime::v2bot::V2Error::Lock(err)) => {
          eprintln!("autoai-runtime: v2-daemon lock busy: {err}");
          std::process::exit(2);
        }
        Err(err) => {
          eprintln!("autoai-runtime: v2-daemon failed: {err}");
          std::process::exit(1);
        }
      }
    }
    other => {
      eprintln!("autoai-runtime: unknown argument {other}");
      print_usage();
      std::process::exit(2);
    }
  }
}

fn ignore_sigpipe() {
  #[cfg(unix)]
  unsafe {
    libc::signal(libc::SIGPIPE, libc::SIG_IGN);
  }
}

/// 连接被网关按作废令牌拒绝（HTTP 401）。其它断开继续重连。
fn token_rejected(err: &str) -> bool {
  let lower = err.to_ascii_lowercase();
  lower.contains("http error: 401") || lower.contains("401 unauthorized")
}

#[tokio::main]
async fn main() {
  ignore_sigpipe();
  let args: Vec<String> = std::env::args().skip(1).collect();
  let cli = match parse_cli(&args) {
    Ok(cli) => cli,
    Err(err) => {
      eprintln!("autoai-runtime: {err}");
      print_usage();
      std::process::exit(2);
    }
  };
  #[cfg(feature = "v2-bot")]
  if cli.log_json {
    autoai_runtime::v2bot::scheduler::set_log_json(true);
  }
  if let Some(command) = cli.command.as_deref() {
    dispatch_cli(command, &cli);
  }
  let cfg = load_config(&cli);
  let out = Arc::new(WsOutbound { tx: RwLock::new(None) });
  let dialer_impl = Arc::new(WsDialer {
    url: cfg.url.clone(),
    token: cfg.token.clone(),
    rt: tokio::runtime::Handle::current(),
  });
  let dialer: Arc<dyn RcDialer> = dialer_impl.clone();
  let audio_dialer: Arc<dyn AudioDialer> = dialer_impl;
  let runtime = if let Some(backend) = platform_backend() {
    Arc::new(Runtime::with_rc(out.clone(), RcHost::new(backend, dialer.clone()), dialer.clone()))
  } else {
    let rt = Arc::new(Runtime::new(out.clone()));
    rt.set_dialer(dialer.clone());
    rt
  };
  if AudioHost::available() {
    runtime.set_audio(AudioHost::new(audio_dialer));
  }
  // 网关重启期间连接失败会叠退避；上限过大时，网关已恢复仍要空等数秒才重连。
  // 正常断线用 1s 起跳，封顶 2s，避免部署后首轮 turn.started 卡在「等设备」。
  let mut backoff = Duration::from_secs(1);
  loop {
    match serve(&cfg, &out, &runtime).await {
      Ok(()) => backoff = Duration::from_secs(1),
      Err(err) => {
        eprintln!("autoai-runtime: {err}");
        // 令牌已废：停常驻，避免 401 空转；不在这里清 TCC。
        if token_rejected(&err) {
          autoai_runtime::lifecycle::stop_resident_and_exit();
        }
      }
    }
    *out.tx.write().expect("outbound lock") = None;
    runtime.close_all();
    tokio::time::sleep(backoff).await;
    backoff = (backoff * 2).min(Duration::from_secs(2));
  }
}

async fn serve(cfg: &Config, out: &Arc<WsOutbound>, runtime: &Arc<Runtime>) -> Result<(), String> {
  let stream = connect_ws(&cfg.url, &cfg.token).await.map_err(|e| format!("连接网关失败: {e}"))?;
  let caps = live_capabilities(runtime.has_rc());
  eprintln!("autoai-runtime: connected deviceId={} caps={:?}", cfg.device_id, caps);
  let (mut write, mut read) = stream.split();
  let (tx, mut rx) = mpsc::unbounded_channel::<String>();
  *out.tx.write().expect("outbound lock") = Some(tx.clone());

  // 写独立出去：CDP / PTY / 截图回包走同一条控制面时，select 里 write.send 会占住任务，
  // 下行（心跳 ack、RPC）堆在套接字里把窗口打满，网关侧表现为心跳超时。
  let writer = tokio::spawn(async move {
    while let Some(text) = rx.recv().await {
      if write.send(Message::Text(text.into())).await.is_err() {
        break;
      }
    }
  });

  let mut heartbeat = tokio::time::interval(HEARTBEAT);
  heartbeat.set_missed_tick_behavior(tokio::time::MissedTickBehavior::Delay);
  heartbeat.tick().await;
  let mut beats: u32 = 0;
  let result = loop {
    tokio::select! {
      _ = heartbeat.tick() => {
        let caps = live_capabilities(runtime.has_rc());
        let _ = tx.send(device_message(cfg, &caps, "device.heartbeat").to_string());
        beats = beats.wrapping_add(1);
        if beats % UPDATE_CHECK_EVERY == 0 {
          autoai_runtime::update::spawn_check(cfg.url.clone(), cfg.token.clone(), false);
        }
      }
      incoming = read.next() => {
        let text = match incoming {
          Some(Ok(Message::Text(t))) => t.to_string(),
          Some(Ok(Message::Binary(b))) => String::from_utf8_lossy(&b).into_owned(),
          Some(Ok(Message::Close(_))) | None => break Ok(()),
          Some(Ok(_)) => continue,
          Some(Err(e)) => break Err(format!("读取失败: {e}")),
        };
        let Ok(obj) = serde_json::from_str::<Value>(&text) else { continue };
        match obj.get("type").and_then(|v| v.as_str()).unwrap_or("") {
          "device.ready" => {
            let caps = live_capabilities(runtime.has_rc());
            let _ = tx.send(device_message(cfg, &caps, "device.register").to_string());
            autoai_runtime::update::spawn_check(cfg.url.clone(), cfg.token.clone(), false);
          }
          "runtime.self_update" => {
            let request_id = obj.get("requestId").and_then(|v| v.as_str()).unwrap_or("");
            let _ = tx.send(json!({
              "type": "runtime.self_update.result",
              "requestId": request_id,
              "ok": true,
              "message": "updating",
            }).to_string());
            autoai_runtime::update::spawn_check(cfg.url.clone(), cfg.token.clone(), true);
          }
          "device.error" => {
            let msg = obj.get("message").and_then(|v| v.as_str()).unwrap_or("");
            eprintln!("autoai-runtime: 网关拒绝: {msg}");
            // 令牌作废：停常驻；清权限只走 runtime.self_uninstall。
            if msg.to_ascii_lowercase().contains("revoked") {
              autoai_runtime::lifecycle::stop_resident_and_exit();
            }
          }
          _ => {
            runtime.handle_msg(&obj);
          }
        }
      }
    }
  };
  writer.abort();
  let _ = writer.await;
  result
}

fn device_message(cfg: &Config, caps: &[&str], typ: &str) -> Value {
  json!({
    "type": typ,
    "clientKind": CLIENT_KIND,
    "deviceId": cfg.device_id,
    "os": std::env::consts::OS,
    "arch": autoai_runtime::update::artifact_arch(),
    "version": autoai_runtime::update::package_version(),
    "hostname": cfg.hostname,
    "workspaceRoot": cfg.workspace_root,
    "capabilities": caps,
  })
}

#[cfg(test)]
mod tests {
  use super::{
    config_path_from, ignored_env_override_names, parse_cli, pick_cfg_value, rc_url, token_rejected,
    CliOptions,
  };
  use serde_json::json;

  #[test]
  fn parse_cli_accepts_config_and_isolation_flag() {
    let args = |v: &[&str]| v.iter().map(|s| s.to_string()).collect::<Vec<_>>();
    let cli = parse_cli(&args(&["--config", "/tmp/runtime.json", "--no-env-overrides"])).unwrap();
    assert_eq!(cli.config.as_deref(), Some("/tmp/runtime.json"));
    assert!(cli.no_env_overrides);
    assert!(cli.command.is_none());
    let cli = parse_cli(&args(&["--config=/tmp/a.json"])).unwrap();
    assert_eq!(cli.config.as_deref(), Some("/tmp/a.json"));
    assert!(parse_cli(&args(&["--config"])).is_err());
    assert!(parse_cli(&args(&["--config", ""])).is_err());
    assert!(parse_cli(&args(&["--config", "/tmp/a.json", "--help"])).unwrap().command.as_deref() == Some("--help"));
    assert!(parse_cli(&args(&["--version"])).unwrap().command.as_deref() == Some("--version"));
    assert!(parse_cli(&args(&["--help", "extra"])).is_err());
    assert!(parse_cli(&args(&["--bogus"])).is_err());
  }

  #[cfg(feature = "v2-bot")]
  #[test]
  fn parse_cli_accepts_v2_commands_and_init_flags() {
    let args = |v: &[&str]| v.iter().map(|s| s.to_string()).collect::<Vec<_>>();
    let cli = parse_cli(&args(&["--v2-init", "--config", "/tmp/c.json", "--bot-id", "demo", "--model", "m1", "--force"])).unwrap();
    assert_eq!(cli.command.as_deref(), Some("--v2-init"));
    assert_eq!(cli.bot_id.as_deref(), Some("demo"));
    assert_eq!(cli.model.as_deref(), Some("m1"));
    assert!(cli.force);
    let cli = parse_cli(&args(&["--config", "/tmp/c.json", "--v2-daemon"])).unwrap();
    assert_eq!(cli.command.as_deref(), Some("--v2-daemon"));
    assert!(parse_cli(&args(&["--bot-id"])).is_err());

    let cli = parse_cli(&args(&[
      "--v2-outbox", "dump", "--limit", "2", "--status", "pending", "--ids", "1,2", "--config", "/tmp/c.json",
    ]))
    .unwrap();
    assert_eq!(cli.command.as_deref(), Some("--v2-outbox"));
    assert_eq!(cli.outbox_action.as_deref(), Some("dump"));
    assert_eq!(cli.limit, Some(2));
    assert_eq!(cli.outbox_status.as_deref(), Some("pending"));
    assert_eq!(cli.outbox_ids.as_deref(), Some(&[1, 2][..]));
    // 非法/缺失动作词不在 parse 阶段吞掉，交由 dispatch 以退出码 2 + 中文错误处理。
    let cli = parse_cli(&args(&["--v2-outbox", "bogus", "--config", "/tmp/c.json"])).unwrap();
    assert_eq!(cli.outbox_action.as_deref(), Some("bogus"));
    let cli = parse_cli(&args(&["--v2-outbox", "--config", "/tmp/c.json"])).unwrap();
    assert_eq!(cli.outbox_action, None);
    assert!(parse_cli(&args(&["--v2-outbox", "ack", "--ids", "1,x"])).is_err());

    let cli = parse_cli(&args(&[
      "--v2-sessions", "--bot", "bot-a", "--json", "--config", "/tmp/c.json",
    ]))
    .unwrap();
    assert_eq!(cli.command.as_deref(), Some("--v2-sessions"));
    assert_eq!(cli.sessions_bot.as_deref(), Some("bot-a"));
    assert!(cli.sessions_json);
    let cli = parse_cli(&args(&["--v2-sessions", "--config", "/tmp/c.json"])).unwrap();
    assert_eq!(cli.sessions_bot, None);
    assert!(!cli.sessions_json);
    assert!(parse_cli(&args(&["--v2-sessions", "--bot"])).is_err());

    let cli = parse_cli(&args(&["--v2-status", "--json", "--config", "/tmp/c.json"])).unwrap();
    assert_eq!(cli.command.as_deref(), Some("--v2-status"));
    assert!(cli.sessions_json);
    let cli = parse_cli(&args(&["--v2-doctor", "--config", "/tmp/c.json"])).unwrap();
    assert_eq!(cli.command.as_deref(), Some("--v2-doctor"));
    let cli = parse_cli(&args(&["--v2-metrics", "--config", "/tmp/c.json"])).unwrap();
    assert_eq!(cli.command.as_deref(), Some("--v2-metrics"));
    let cli = parse_cli(&args(&[
      "--v2-security-audit",
      "--json",
      "--config",
      "/tmp/c.json",
    ]))
    .unwrap();
    assert_eq!(cli.command.as_deref(), Some("--v2-security-audit"));
    assert!(cli.sessions_json);
    let cli = parse_cli(&args(&["--v2-selftest", "--v2-log-json", "--config", "/tmp/c.json"])).unwrap();
    assert_eq!(cli.command.as_deref(), Some("--v2-selftest"));
    assert!(cli.log_json);

    let cli = parse_cli(&args(&[
      "--v2-import", "--from", "/tmp/m.jsonl", "--dry-run", "--bot", "bot-a", "--config", "/tmp/c.json",
    ])).unwrap();
    assert_eq!(cli.command.as_deref(), Some("--v2-import"));
    assert_eq!(cli.import_from.as_deref(), Some("/tmp/m.jsonl"));
    assert!(cli.import_dry_run);
    assert_eq!(cli.sessions_bot.as_deref(), Some("bot-a"));
    let cli = parse_cli(&args(&["--v2-import", "--config", "/tmp/c.json"])).unwrap();
    assert_eq!(cli.import_from, None);
    assert!(!cli.import_dry_run);
    assert!(parse_cli(&args(&["--v2-import", "--from"])).is_err());

    let cli = parse_cli(&args(&[
      "--v2-memory",
      "add",
      "--bot",
      "bot-a",
      "--layer",
      "profile",
      "--key",
      "identity",
      "--content",
      "记住 Alice",
      "--source",
      "cli",
      "--provenance",
      "r6",
      "--config",
      "/tmp/c.json",
    ]))
    .unwrap();
    assert_eq!(cli.command.as_deref(), Some("--v2-memory"));
    assert_eq!(cli.memory_action.as_deref(), Some("add"));
    assert_eq!(cli.sessions_bot.as_deref(), Some("bot-a"));
    assert_eq!(cli.memory_layer.as_deref(), Some("profile"));
    assert_eq!(cli.memory_key.as_deref(), Some("identity"));
    assert_eq!(cli.memory_content.as_deref(), Some("记住 Alice"));
    assert_eq!(cli.memory_source.as_deref(), Some("cli"));
    assert_eq!(cli.memory_provenance.as_deref(), Some("r6"));
    let cli = parse_cli(&args(&["--v2-memory", "search", "记忆", "--json", "--config", "/tmp/c.json"]))
      .unwrap();
    assert_eq!(cli.memory_action.as_deref(), Some("search"));
    assert_eq!(cli.memory_target.as_deref(), Some("记忆"));
    assert!(cli.sessions_json);
    let cli = parse_cli(&args(&["--v2-memory", "forget", "mem-1", "--config", "/tmp/c.json"]))
      .unwrap();
    assert_eq!(cli.memory_action.as_deref(), Some("forget"));
    assert_eq!(cli.memory_target.as_deref(), Some("mem-1"));
    let cli = parse_cli(&args(&["--v2-memory", "--config", "/tmp/c.json"])).unwrap();
    assert_eq!(cli.memory_action, None);
    assert!(parse_cli(&args(&["--v2-memory", "list", "--layer"])).is_err());
    let cli = parse_cli(&args(&[
      "--v2-usage", "--bot", "bot-a", "--json", "--day", "2", "--config", "/tmp/c.json",
    ]))
    .unwrap();
    assert_eq!(cli.command.as_deref(), Some("--v2-usage"));
    assert_eq!(cli.sessions_bot.as_deref(), Some("bot-a"));
    assert_eq!(cli.usage_day, Some(2));
    assert_eq!(cli.usage_month, None);
    assert!(cli.sessions_json);
    let cli = parse_cli(&args(&["--v2-usage", "--month", "1", "--config", "/tmp/c.json"])).unwrap();
    assert_eq!(cli.usage_month, Some(1));
    assert_eq!(cli.usage_day, None);
    assert!(parse_cli(&args(&["--v2-usage", "--day", "x"])).is_err());
    assert!(parse_cli(&args(&["--v2-usage", "--day"])).is_err());
    assert!(parse_cli(&args(&["--v2-usage", "--month", "-1"])).is_err());
  }

  #[cfg(feature = "v2-node")]
  #[test]
  fn parse_cli_accepts_v2_node_with_feature() {
    let args = |v: &[&str]| v.iter().map(|s| s.to_string()).collect::<Vec<_>>();
    let cli = parse_cli(&args(&["--v2-node", "--config", "/tmp/c.json"])).unwrap();
    assert_eq!(cli.command.as_deref(), Some("--v2-node"));
    assert_eq!(cli.config.as_deref(), Some("/tmp/c.json"));
  }

  #[cfg(all(feature = "v2-bot", not(feature = "v2-node")))]
  #[test]
  fn v2_node_is_unknown_without_v2_node_feature() {
    let args = |v: &[&str]| v.iter().map(|s| s.to_string()).collect::<Vec<_>>();
    let err = parse_cli(&args(&["--v2-node", "--config", "/tmp/c.json"])).unwrap_err();
    assert!(err.contains("unknown argument"), "{err}");
  }

    #[cfg(not(feature = "v2-bot"))]
  #[test]
  fn v2_status_doctor_log_json_are_unknown_without_v2_feature() {
    let args = |v: &[&str]| v.iter().map(|s| s.to_string()).collect::<Vec<_>>();
    for flag in [
      "--v2-status",
      "--v2-metrics",
      "--v2-doctor",
      "--v2-security-audit",
      "--v2-log-json",
      "--v2-sessions",
      "--v2-usage",
      "--day",
      "--month",
      "--v2-import",
      "--from",
      "--dry-run",
      "--v2-memory",
      "--layer",
      "--key",
      "--content",
      "--provenance",
    ] {
      let err = parse_cli(&args(&[flag])).unwrap_err();
      assert!(err.contains("unknown argument"), "{flag}: {err}");
    }
  }

  #[test]
  fn config_path_prefers_cli_then_env_then_home() {
    let cli_config = CliOptions { config: Some("/cli/runtime.json".into()), ..Default::default() };
    assert_eq!(
      config_path_from(
        &cli_config,
        Some("/env/runtime.json".into()),
        Some("/home/u".into())
      ),
      std::path::PathBuf::from("/cli/runtime.json")
    );
    let default_cli = CliOptions::default();
    assert_eq!(
      config_path_from(
        &default_cli,
        Some("/env/runtime.json".into()),
        Some("/home/u".into())
      ),
      std::path::PathBuf::from("/env/runtime.json")
    );
    assert_eq!(
      config_path_from(&default_cli, None, Some("/home/u".into())),
      std::path::PathBuf::from("/home/u/.autoai/config.json")
    );
    let no_env = CliOptions { no_env_overrides: true, ..Default::default() };
    assert_eq!(
      config_path_from(&no_env, Some("/env/runtime.json".into()), Some("/home/u".into())),
      std::path::PathBuf::from("/home/u/.autoai/config.json")
    );
  }

  #[test]
  fn explicit_config_uses_file_values_not_inherited_env() {
    let file = json!({"url": "ws://127.0.0.1:18080/ws/device?userId=e2e-local", "token": "file-token"});
    // 默认模式：环境变量优先（既有行为）。
    assert_eq!(
      pick_cfg_value(&file, &["url"], Some("ws://host/ws/device?userId=host".into()), true),
      "ws://host/ws/device?userId=host"
    );
    // --config / --no-env-overrides：文件值优先，忽略宿主继承的环境变量。
    assert_eq!(
      pick_cfg_value(&file, &["url"], Some("ws://host/ws/device?userId=host".into()), false),
      "ws://127.0.0.1:18080/ws/device?userId=e2e-local"
    );
    assert_eq!(
      pick_cfg_value(&file, &["token"], Some("host-token".into()), false),
      "file-token"
    );
  }

  #[test]
  fn ignored_env_warning_lists_inherited_variables() {
    let default_cli = CliOptions::default();
    assert!(ignored_env_override_names(
      &default_cli,
      Some("/env.json"),
      Some("ws://host/ws/device"),
      Some("tok")
    )
    .is_empty());

    let explicit = CliOptions { config: Some("/cli.json".into()), ..Default::default() };
    let names = ignored_env_override_names(
      &explicit,
      Some("/env.json"),
      Some("ws://host/ws/device"),
      Some("tok"),
    );
    assert_eq!(names, vec!["AUTOAI_CONFIG", "AUTOAI_RUNTIME_URL", "AUTOAI_RUNTIME_TOKEN"]);

    let same_path = ignored_env_override_names(
      &explicit,
      Some("/cli.json"),
      None,
      None,
    );
    assert!(same_path.is_empty());

    let no_env = CliOptions { no_env_overrides: true, ..Default::default() };
    let names = ignored_env_override_names(&no_env, Some("/env.json"), None, Some("tok"));
    assert_eq!(names, vec!["AUTOAI_CONFIG", "AUTOAI_RUNTIME_TOKEN"]);
  }

  #[test]
  fn rc_url_keeps_user_query() {
    assert_eq!(
      rc_url("ws://10.0.0.1:8765/ws/device?userId=u1", "/ws/device/rc?sid=abc").as_deref(),
      Some("ws://10.0.0.1:8765/ws/device/rc?sid=abc&userId=u1")
    );
  }

  #[test]
  fn token_rejected_matches_http_401_only() {
    assert!(token_rejected("连接失败: HTTP error: 401 Unauthorized"));
    assert!(token_rejected("HTTP error: 401 Unauthorized"));
    assert!(!token_rejected("连接失败: connection reset"));
    assert!(!token_rejected("读取失败: closed"));
    assert!(!token_rejected("proxy unauthorized html"));
  }
  #[cfg(feature = "v2-bot")]
  #[test]
  fn parse_cli_accepts_r10_run_and_queue_commands() {
    let args = |v: &[&str]| v.iter().map(|s| s.to_string()).collect::<Vec<_>>();
    for cmd in [
      "--v2-runs",
      "--v2-events",
      "--v2-pause",
      "--v2-resume",
      "--v2-rerun",
      "--v2-wake-once",
    ] {
      let cli = parse_cli(&args(&[cmd])).unwrap();
      assert_eq!(cli.command.as_deref(), Some(cmd), "command {cmd}");
    }
    let cli = parse_cli(&args(&["--v2-rerun", "--wake-id", "bot-1:100", "--config", "/tmp/c.json"]))
      .unwrap();
    assert_eq!(cli.wake_id.as_deref(), Some("bot-1:100"));
    assert!(parse_cli(&args(&["--v2-rerun", "--wake-id"])).is_err());
    assert!(parse_cli(&args(&["--v2-rerun", "--wake-id", ""])).is_err());
    let cli = parse_cli(&args(&[
      "--v2-pause", "--bot", "demo", "--reason", "手动暂停", "--config", "/tmp/c.json",
    ]))
    .unwrap();
    assert_eq!(cli.sessions_bot.as_deref(), Some("demo"));
    assert_eq!(cli.pause_reason.as_deref(), Some("手动暂停"));
    assert!(parse_cli(&args(&["--v2-pause", "--reason"])).is_err());
    let cli = parse_cli(&args(&["--v2-runs", "--bot", "demo", "--json", "--config", "/tmp/c.json"]))
      .unwrap();
    assert_eq!(cli.sessions_bot.as_deref(), Some("demo"));
    assert!(cli.sessions_json);
  }
}
