//! 客户端静默自更新：对照 `/api/runtime/version`，下载校验后替换本机二进制并重启常驻。
//! Android 本阶段不接网关自更新。

use crate::lifecycle;
use serde_json::Value;
use sha2::{Digest, Sha256};
use std::env;
use std::fs;
use std::path::{Path, PathBuf};
use std::process::Command;
use std::sync::atomic::{AtomicBool, Ordering};
use std::thread;
use std::time::Duration;

static UPDATING: AtomicBool = AtomicBool::new(false);

/// 当前包版本（与 Cargo.toml 一致）。
pub fn package_version() -> &'static str {
  env!("CARGO_PKG_VERSION")
}

/// 制品 arch：x64 / arm64。
pub fn artifact_arch() -> &'static str {
  match env::consts::ARCH {
    "x86_64" => "x64",
    "aarch64" => "arm64",
    other => other,
  }
}

/// 制品 os：darwin / linux / windows / android。
pub fn artifact_os() -> &'static str {
  match env::consts::OS {
    "macos" => "darwin",
    other => other,
  }
}

/// 由控制面 WS URL 推导 HTTP origin（`wss://host/ws/device?…` → `https://host`）。
pub fn http_origin(ws_url: &str) -> Option<String> {
  let idx = ws_url.find("/ws/device")?;
  let origin = ws_url[..idx].trim_end_matches('/');
  if origin.starts_with("wss://") {
    Some(format!("https://{}", &origin["wss://".len()..]))
  } else if origin.starts_with("ws://") {
    Some(format!("http://{}", &origin["ws://".len()..]))
  } else if origin.starts_with("https://") || origin.starts_with("http://") {
    Some(origin.to_string())
  } else {
    None
  }
}

fn user_id_from_ws(ws_url: &str) -> String {
  ws_url
    .split(&['?', '&'][..])
    .find_map(|p| p.strip_prefix("userId="))
    .unwrap_or("")
    .to_string()
}

/// semver 比较：a < b → -1；相等 0；a > b → 1。解析失败按字符串。
pub fn semver_cmp(a: &str, b: &str) -> i32 {
  let ap = parse_semver(a);
  let bp = parse_semver(b);
  match (ap, bp) {
    (Some(a), Some(b)) => {
      for i in 0..3 {
        if a[i] < b[i] {
          return -1;
        }
        if a[i] > b[i] {
          return 1;
        }
      }
      0
    }
    _ => {
      let as_ = a.trim().trim_start_matches(['v', 'V']).to_ascii_lowercase();
      let bs = b.trim().trim_start_matches(['v', 'V']).to_ascii_lowercase();
      as_.cmp(&bs) as i32
    }
  }
}

fn parse_semver(s: &str) -> Option<[u64; 3]> {
  let mut s = s.trim().trim_start_matches(['v', 'V']);
  if let Some(i) = s.find(['-', '+']) {
    s = &s[..i];
  }
  if s.is_empty() {
    return None;
  }
  let mut out = [0u64; 3];
  let parts: Vec<&str> = s.split('.').collect();
  if parts.is_empty() || parts.len() > 3 {
    return None;
  }
  for (i, p) in parts.iter().enumerate() {
    out[i] = p.parse().ok()?;
  }
  Some(out)
}

struct RemoteVersion {
  version: String,
  sha256: String,
  size: u64,
}

fn parse_version_json(body: &str) -> Option<RemoteVersion> {
  let v: Value = serde_json::from_str(body).ok()?;
  // 兼容网关 httpx.Success 的 {data:{...}} 与扁平 {version,...}。
  let v = v.get("data").cloned().unwrap_or(v);
  let version = v.get("version")?.as_str()?.trim().to_string();
  if version.is_empty() {
    return None;
  }
  let sha256 = v
    .get("sha256")
    .and_then(|x| x.as_str())
    .unwrap_or("")
    .trim()
    .to_ascii_lowercase();
  let size = v.get("size").and_then(|x| x.as_u64()).unwrap_or(0);
  Some(RemoteVersion {
    version,
    sha256,
    size,
  })
}

fn curl_bin() -> &'static str {
  #[cfg(windows)]
  {
    "curl.exe"
  }
  #[cfg(not(windows))]
  {
    "curl"
  }
}

fn curl_get(url: &str, out_path: Option<&Path>) -> Result<String, String> {
  let bin = curl_bin();
  let run = |insecure: bool| -> Result<std::process::Output, String> {
    let mut cmd = Command::new(bin);
    if insecure {
      cmd.arg("-k");
    }
    cmd.args(["-fsSL", "--retry", "2", "--connect-timeout", "15"]);
    if let Some(path) = out_path {
      cmd.arg("-o").arg(path);
    }
    cmd.arg(url);
    cmd.output().map_err(|e| format!("{bin}: {e}"))
  };
  let out = run(false)?;
  if out.status.success() {
    return Ok(String::from_utf8_lossy(&out.stdout).into_owned());
  }
  let out2 = run(true)?;
  if !out2.status.success() {
    return Err(format!(
      "download failed: {}",
      String::from_utf8_lossy(&out2.stderr)
    ));
  }
  Ok(String::from_utf8_lossy(&out2.stdout).into_owned())
}

fn sha256_file(path: &Path) -> Result<String, String> {
  let raw = fs::read(path).map_err(|e| format!("read: {e}"))?;
  let digest = Sha256::digest(&raw);
  Ok(digest.iter().map(|b| format!("{b:02x}")).collect::<String>())
}

fn installed_bin() -> PathBuf {
  env::current_exe().unwrap_or_else(|_| {
    #[cfg(target_os = "macos")]
    {
      return lifecycle::app_bundle_path()
        .join("Contents")
        .join("MacOS")
        .join("autoai-runtime");
    }
    #[cfg(windows)]
    {
      return lifecycle::install_dir()
        .join("bin")
        .join("autoai-runtime.exe");
    }
    #[cfg(not(any(target_os = "macos", windows)))]
    {
      lifecycle::install_dir().join("bin").join("autoai-runtime")
    }
  })
}

fn apply_replace(new_bin: &Path, target: &Path) -> Result<(), String> {
  #[cfg(target_os = "macos")]
  {
    let app = lifecycle::app_bundle_path();
    let dest = app.join("Contents").join("MacOS").join("autoai-runtime");
    let parent = dest.parent().ok_or("no parent")?;
    fs::create_dir_all(parent).map_err(|e| e.to_string())?;
    fs::copy(new_bin, &dest).map_err(|e| format!("copy: {e}"))?;
    #[cfg(unix)]
    {
      use std::os::unix::fs::PermissionsExt;
      let _ = fs::set_permissions(&dest, fs::Permissions::from_mode(0o755));
    }
    let _ = Command::new("codesign")
      .args([
        "--force",
        "--deep",
        "--sign",
        "-",
        "--identifier",
        lifecycle::RUNTIME_BUNDLE_ID,
      ])
      .arg(&app)
      .status();
    let _ = new_bin;
    let _ = target;
    return Ok(());
  }
  #[cfg(not(target_os = "macos"))]
  {
    let dest = if target.exists() {
      target.to_path_buf()
    } else {
      installed_bin()
    };
    let parent = dest.parent().ok_or("no parent")?;
    fs::create_dir_all(parent).map_err(|e| e.to_string())?;
    // 先落到旁路再 rename，避免半截文件。
    let staged = dest.with_extension("replace");
    fs::copy(new_bin, &staged).map_err(|e| format!("copy: {e}"))?;
    #[cfg(unix)]
    {
      use std::os::unix::fs::PermissionsExt;
      let _ = fs::set_permissions(&staged, fs::Permissions::from_mode(0o755));
    }
    fs::rename(&staged, &dest).map_err(|e| format!("rename: {e}"))?;
    let _ = fs::remove_file(new_bin);
    Ok(())
  }
}

fn restart_after_update() -> ! {
  // 常驻（LaunchAgent / systemd / Startup）会拉起新二进制；本进程退出即可。
  #[cfg(windows)]
  {
    if let Ok(exe) = env::current_exe() {
      let dir = lifecycle::install_dir();
      let bat = dir.join("self-update-restart.cmd");
      let bin = dir.join("bin").join("autoai-runtime.exe");
      let content = format!(
        "@echo off\r\ntimeout /t 2 /nobreak >nul\r\nmove /y \"{new}\" \"{bin}\" >nul 2>&1\r\nstart \"\" \"{bin}\"\r\ndel \"%~f0\"\r\n",
        new = exe.with_extension("new").display(),
        bin = bin.display()
      );
      let _ = fs::write(&bat, content);
      let _ = Command::new("cmd.exe")
        .args(["/C", "start", "", "/MIN", &bat.to_string_lossy()])
        .spawn();
    }
  }
  thread::sleep(Duration::from_millis(300));
  std::process::exit(0);
}

/// 查询远端版本；已是最新返回 Ok(false)；需要升级并已调度返回 Ok(true)。
pub fn check_and_update(ws_url: &str, token: &str, force: bool) -> Result<bool, String> {
  #[cfg(target_os = "android")]
  {
    let _ = (ws_url, token, force);
    return Ok(false);
  }
  #[cfg(not(target_os = "android"))]
  {
    if UPDATING.swap(true, Ordering::SeqCst) {
      return Ok(false);
    }
    let result = check_and_update_inner(ws_url, token, force);
    if matches!(result, Ok(false) | Err(_)) {
      UPDATING.store(false, Ordering::SeqCst);
    }
    result
  }
}

#[cfg(not(target_os = "android"))]
fn check_and_update_inner(ws_url: &str, token: &str, force: bool) -> Result<bool, String> {
  // 云桌容器无 /usr/local 写权限，自更新必失败；且云桌跟制品通道分开维护。
  if std::path::Path::new("/.dockerenv").exists() {
    return Ok(false);
  }
  if let Ok(v) = std::env::var("AUTOAI_RUNTIME_NO_UPDATE") {
    let v = v.trim().to_ascii_lowercase();
    if matches!(v.as_str(), "1" | "true" | "yes" | "on") {
      return Ok(false);
    }
  }
  let origin = http_origin(ws_url).ok_or("invalid runtime url")?;
  let os = artifact_os();
  let arch = artifact_arch();
  let user_id = user_id_from_ws(ws_url);
  let ver_url = format!("{origin}/api/runtime/version?os={os}&arch={arch}");
  let body = curl_get(&ver_url, None)?;
  let remote = parse_version_json(&body).ok_or("version response missing version")?;
  let local = package_version();
  if !force && semver_cmp(local, &remote.version) >= 0 {
    return Ok(false);
  }
  if remote.sha256.is_empty() {
    return Err("version response missing sha256".into());
  }
  eprintln!(
    "autoai-runtime: update {} → {} (sha256={})",
    local, remote.version, remote.sha256
  );
  let target = installed_bin();
  let tmp = target.with_extension("new");
  let dl = format!(
    "{origin}/api/runtime/download?os={os}&arch={arch}&token={token}&userId={user_id}"
  );
  let _ = fs::remove_file(&tmp);
  curl_get(&dl, Some(&tmp))?;
  let meta = fs::metadata(&tmp).map_err(|e| format!("stat new: {e}"))?;
  if remote.size > 0 && meta.len() != remote.size {
    let _ = fs::remove_file(&tmp);
    return Err(format!(
      "size mismatch: got {} want {}",
      meta.len(),
      remote.size
    ));
  }
  let got = sha256_file(&tmp)?;
  if got != remote.sha256 {
    let _ = fs::remove_file(&tmp);
    return Err(format!("sha256 mismatch: got {got} want {}", remote.sha256));
  }
  #[cfg(windows)]
  {
    // Windows：先把 .new 留下，由 restart bat 替换；避免自删锁定。
    restart_after_update();
  }
  #[cfg(not(windows))]
  {
    apply_replace(&tmp, &target)?;
    let _ = fs::remove_file(&tmp);
    restart_after_update();
  }
}

/// 后台线程执行检查/升级（不阻塞控制面）。
pub fn spawn_check(ws_url: String, token: String, force: bool) {
  thread::spawn(move || {
    match check_and_update(&ws_url, &token, force) {
      Ok(true) => {}
      Ok(false) => {}
      Err(err) => eprintln!("autoai-runtime: self-update: {err}"),
    }
  });
}

#[cfg(test)]
mod tests {
  use super::{http_origin, parse_version_json, semver_cmp};

  #[test]
  fn origin_from_wss() {
    assert_eq!(
      http_origin("wss://example.com/ws/device?userId=u1").as_deref(),
      Some("https://example.com")
    );
  }

  #[test]
  fn semver_orders() {
    assert_eq!(semver_cmp("1.0.0", "1.1.0"), -1);
    assert_eq!(semver_cmp("1.1.0", "1.1.0"), 0);
    assert_eq!(semver_cmp("1.2.0", "1.1.9"), 1);
  }

  #[test]
  fn parse_flat_and_wrapped_version() {
    let flat = r#"{"ok":true,"version":"1.1.4","sha256":"abc","size":12}"#;
    let wrapped = r#"{"ok":true,"data":{"ok":true,"version":"1.1.4","sha256":"abc","size":12}}"#;
    let a = parse_version_json(flat).expect("flat");
    let b = parse_version_json(wrapped).expect("wrapped");
    assert_eq!(a.version, "1.1.4");
    assert_eq!(b.version, "1.1.4");
    assert_eq!(a.sha256, "abc");
    assert_eq!(a.size, 12);
  }
}
