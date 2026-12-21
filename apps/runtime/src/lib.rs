//! autoai 执行目标运行时：承接网关经 /ws/device 下发的 runtime.exec / fs / pty / rc / computer，
//! 在目标内以同一身份完成读写与进程管理，结果经 [`Outbound`] 回推控制面。
//! 无头二进制 `autoai-runtime` 用于云桌面、本机、SSH 主机与 Android（Termux）。

pub mod audio;
pub mod cdp;
pub mod chrome;
pub mod computer;
pub mod cursor_agent;
pub mod desktop_session;
pub mod device_id;
pub mod env;
pub mod exec;
pub mod fs;
pub mod git_tool;
pub mod lifecycle;
pub mod proc;
pub mod pty;
pub mod rc;
pub mod search;
pub mod shell;
pub mod update;

/// v2 bot 宿主（M1 起）。只在 `v2-bot` feature 下编译，不启用时零影响。
#[cfg(feature = "v2-bot")]
pub mod v2bot;

use serde_json::Value;
use std::sync::{Arc, RwLock};

/// 回推通道：把 runtime.* 结果与事件发回网关控制面。
pub trait Outbound: Send + Sync + 'static {
  fn send(&self, msg: Value);
}

/// 数据面入口：持有回推通道、PTY 会话表、管道进程表与远控宿主。
pub struct Runtime {
  out: Arc<dyn Outbound>,
  pty: pty::PtyHub,
  proc: proc::ProcHub,
  rc: RwLock<Option<rc::RcHost>>,
  audio: RwLock<Option<audio::AudioHost>>,
  dialer: RwLock<Option<Arc<dyn rc::RcDialer>>>,
}

impl Runtime {
  pub fn new(out: Arc<dyn Outbound>) -> Self {
    Self {
      out,
      pty: pty::PtyHub::new(),
      proc: proc::ProcHub::new(),
      rc: RwLock::new(None),
      audio: RwLock::new(None),
      dialer: RwLock::new(None),
    }
  }

  /// 带远控能力的运行时：runtime.rc.* 交给 `rc`。
  pub fn with_rc(out: Arc<dyn Outbound>, rc_host: rc::RcHost, dialer: Arc<dyn rc::RcDialer>) -> Self {
    let rt = Self::new(out);
    *rt.dialer.write().expect("dialer lock") = Some(dialer);
    *rt.rc.write().expect("rc lock") = Some(rc_host);
    rt
  }

  /// 挂上本机声卡宿主（cap audio）。
  pub fn set_audio(&self, host: audio::AudioHost) {
    *self.audio.write().expect("audio lock") = Some(host);
  }

  pub fn has_audio(&self) -> bool {
    self.audio.read().expect("audio lock").is_some()
  }

  /// 保存拨号器，供事后挂载 X11 远控 Backend（Linux 按需桌面）。
  pub fn set_dialer(&self, dialer: Arc<dyn rc::RcDialer>) {
    *self.dialer.write().expect("dialer lock") = Some(dialer);
  }

  /// 当前是否已挂远控 Backend。
  pub fn has_rc(&self) -> bool {
    self.rc.read().expect("rc lock").is_some()
  }

  /// 挂上远控 Backend（已有则覆盖）。
  pub fn attach_rc(&self, backend: Arc<dyn rc::Backend>) -> Result<(), String> {
    let dialer = self
      .dialer
      .read()
      .expect("dialer lock")
      .clone()
      .ok_or_else(|| "远控拨号器未就绪".to_string())?;
    let host = rc::RcHost::new(backend, dialer);
    *self.rc.write().expect("rc lock") = Some(host);
    Ok(())
  }

  /// Linux：按当前 DISPLAY 挂 X11 Backend。
  pub fn attach_x11_backend(&self) -> Result<(), String> {
    #[cfg(all(feature = "x11", target_os = "linux"))]
    {
      if !rc::x11::X11Backend::display_available() {
        return Err("当前无可用 DISPLAY".into());
      }
      return self.attach_rc(Arc::new(rc::x11::X11Backend::new()));
    }
    #[cfg(not(all(feature = "x11", target_os = "linux")))]
    {
      Err("当前平台不支持 X11 远控 Backend".into())
    }
  }

  /// 处理下行消息（含按需桌面：需要 `Arc<Runtime>` 以便后台线程挂载 Backend）。
  pub fn handle_msg(self: &Arc<Self>, obj: &Value) -> bool {
    let typ = obj.get("type").and_then(|v| v.as_str()).unwrap_or("");
    if typ.starts_with("runtime.desktop.") {
      desktop_session::handle(self.out.clone(), obj, Arc::clone(self));
      return true;
    }
    self.handle(obj)
  }

  /// 处理一条下行消息：属于数据面时执行并返回 true，其余返回 false 交给调用方。
  pub fn handle(&self, obj: &Value) -> bool {
    let typ = obj.get("type").and_then(|v| v.as_str()).unwrap_or("");
    if typ == "runtime.self_uninstall" {
      let request_id = str_field(obj, "requestId");
      self.out.send(serde_json::json!({
        "type": "runtime.self_uninstall.result",
        "requestId": request_id,
        "ok": true,
      }));
      lifecycle::schedule_self_uninstall_and_exit();
      return true;
    }
    if typ == "runtime.chrome.ensure" {
      chrome::handle_ensure(self.out.clone(), obj);
      return true;
    }
    if typ.starts_with("runtime.cdp.") {
      cdp::handle(self.out.clone(), obj);
      return true;
    }
    if typ.starts_with("runtime.live.") {
      let host = self.rc.read().expect("rc lock").clone();
      if let Some(rc) = host {
        return rc.handle_live(self.out.clone(), obj);
      }
      let request_id = str_field(obj, "requestId");
      if !request_id.is_empty() {
        self.out.send(serde_json::json!({
          "type": "runtime.live.result", "requestId": request_id, "ok": false,
          "message": "该设备不支持远控",
        }));
      }
      return true;
    }
    if typ.starts_with("runtime.rc.") {
      let host = self.rc.read().expect("rc lock").clone();
      if let Some(rc) = host {
        return rc.handle(self.out.clone(), obj);
      }
      let request_id = str_field(obj, "requestId");
      if !request_id.is_empty() {
        self.out.send(serde_json::json!({
          "type": "runtime.rc.result", "requestId": request_id, "ok": false,
          "code": "unsupported", "message": "该设备不支持远控",
        }));
      }
      return true;
    }
    if typ.starts_with("runtime.audio.") {
      let host = self.audio.read().expect("audio lock").clone();
      if let Some(audio) = host {
        return audio.handle(self.out.clone(), obj);
      }
      return true;
    }
    if typ == "runtime.computer.action" {
      let host = self.rc.read().expect("rc lock").clone();
      if let Some(rc) = host {
        computer::handle(self.out.clone(), &rc, obj);
      } else {
        let request_id = str_field(obj, "requestId");
        self.out.send(serde_json::json!({
          "type": "runtime.computer.result", "requestId": request_id, "ok": false,
          "error": "该设备不支持 Computer", "message": "该设备不支持 Computer",
        }));
      }
      return true;
    }
    if typ.starts_with("runtime.cursor.") {
      cursor_agent::handle(self.out.clone(), obj);
      return true;
    }
    if typ.starts_with("runtime.git.") {
      git_tool::handle(self.out.clone(), obj);
      return true;
    }
    if typ.starts_with("runtime.exec.") {
      exec::handle(self.out.clone(), obj);
      return true;
    }
    if typ.starts_with("runtime.fs.") {
      fs::handle(self.out.as_ref(), obj);
      return true;
    }
    if typ.starts_with("runtime.pty.") {
      self.pty.handle(self.out.clone(), obj);
      return true;
    }
    if typ.starts_with("runtime.search.") {
      search::handle(self.out.clone(), obj);
      return true;
    }
    if typ.starts_with("runtime.proc.") {
      self.proc.handle(self.out.clone(), obj);
      return true;
    }
    false
  }

  /// 控制面断开时结束全部交互壳与管道进程：网关侧中继已失效，留着只会成为孤儿进程。
  pub fn close_all(&self) {
    self.pty.close_all();
    self.proc.close_all();
    if let Some(rc) = self.rc.read().expect("rc lock").as_ref() {
      rc.close_all();
    }
    if let Some(audio) = self.audio.read().expect("audio lock").as_ref() {
      audio.close_all();
    }
  }
}

/// 从 JSON 取去空白的字符串字段。
pub(crate) fn str_field(obj: &Value, key: &str) -> String {
  obj
    .get(key)
    .and_then(|v| v.as_str())
    .unwrap_or("")
    .trim()
    .to_string()
}

/// 解析网关下发的 env：对象 {"K":"v"} 或数组 ["K=v"]，返回键值对；PATH 单独取出供 [`env::child_path`] 合成。
pub(crate) fn parse_env(env: Option<&Value>) -> (Vec<(String, String)>, Option<String>) {
  let mut pairs = Vec::new();
  let mut path = None;
  let mut put = |k: &str, v: &str| {
    let key = k.trim();
    if key.is_empty() {
      return;
    }
    if key.eq_ignore_ascii_case("PATH") {
      path = Some(v.to_string());
      return;
    }
    pairs.push((key.to_string(), v.to_string()));
  };
  if let Some(map) = env.and_then(|v| v.as_object()) {
    for (k, v) in map {
      if let Some(val) = v.as_str() {
        put(k, val);
      }
    }
  } else if let Some(arr) = env.and_then(|v| v.as_array()) {
    for item in arr {
      if let Some((k, v)) = item.as_str().and_then(|s| s.split_once('=')) {
        put(k, v);
      }
    }
  }
  (pairs, path)
}
