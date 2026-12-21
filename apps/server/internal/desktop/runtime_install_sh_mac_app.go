package desktop

// 安装脚本第 3 段：macOS .app 备份与打包、LaunchAgent plist、配置写入。
// 纯常量，不含占位；拼接顺序见 runtime_install_sh.go 的 installSHSections。
const installSHMacAppAndConfig = `# macOS：备份旧 .app 包，避免覆盖后无法回滚。
backup_dir() {
  local target="$1" dest_dir bak
  if [ -d "${target}" ]; then
    dest_dir="${DIR}/backups"
    mkdir -p "${dest_dir}"
    bak="${dest_dir}/$(basename "${target}").bak.${TS}"
    cp -R "${target}" "${bak}" 2>/dev/null || true
    echo "autoai-runtime: backed up ${target} -> ${bak}"
  fi
}
# macOS：只停「本 install 的 app 路径 + AUTOAI_CONFIG 指向本配置」的旧进程；不用全局 pkill/launchctl bootout。
stop_own_app_runtime() {
  local target_bin="${APP}/Contents/MacOS/autoai-runtime" pids pid exe envdump
  pids="$(pgrep -f "${target_bin}" 2>/dev/null || true)"
  [ -n "${pids}" ] || return 0
  for pid in ${pids}; do
    exe="$(ps -o comm= -p "${pid}" 2>/dev/null || true)"
    case "${exe}" in
      "${target_bin}") ;;
      *)
        echo "autoai-runtime: leaving pid ${pid} running (path ${exe:-unknown} is not ${target_bin})"
        continue
        ;;
    esac
    envdump="$(ps eww -p "${pid}" 2>/dev/null || true)"
    case "${envdump}" in
      *AUTOAI_CONFIG=*)
        if ! printf '%%s' "${envdump}" | grep -Fq "AUTOAI_CONFIG=${CONFIG_FILE}"; then
          echo "autoai-runtime: leaving pid ${pid} running (different AUTOAI_CONFIG)"
          continue
        fi
        ;;
    esac
    echo "autoai-runtime: stopping previous AutoAI Runtime pid ${pid} (config ${CONFIG_FILE})"
    kill "${pid}" 2>/dev/null || true
  done
  for _ in 1 2 3 4 5 6 7 8 9 10; do
    pgrep -f "${target_bin}" >/dev/null 2>&1 || break
    sleep 0.2
  done
}
# 已有 systemd user unit 若指向别的配置，拒绝覆盖，避免破坏同机其它 runtime。
if [ "$OS_NAME" = "linux" ] && [ -z "${NO_RESTART}" ]; then
  UNIT_CHECK="${HOME}/.config/systemd/user/autoai-runtime.service"
  if [ -f "${UNIT_CHECK}" ] && ! grep -Fq "AUTOAI_CONFIG=${CONFIG_FILE}" "${UNIT_CHECK}"; then
    echo "autoai-runtime: ${UNIT_CHECK} is configured for a different runtime; refusing to overwrite it. Pass --config with that path or remove the unit manually." >&2
    exit 1
  fi
fi
backup_file "${CONFIG_FILE}"
TMP_CONF="$(mktemp "${CONFIG_FILE}.tmp.XXXXXX")"
cat > "${TMP_CONF}" <<EOF
{
  "url": "${WS_URL}",
  "token": "${TOKEN}",
  "workspaceRoot": "${HOME}"
}
EOF
chmod 600 "${TMP_CONF}"
mv -f "${TMP_CONF}" "${CONFIG_FILE}"
if [ "$(uname -s)" = "Darwin" ]; then
  # 装到 /Applications，TCC 列表更稳定；~/.autoai 只放配置
  APP="/Applications/AutoAI Runtime.app"
  PLIST="${HOME}/Library/LaunchAgents/com.autoai.runtime.plist"
  CONFIG_MATCHES_PLIST=""
  if [ -f "${PLIST}" ]; then
    if grep -Fq "AUTOAI_CONFIG" "${PLIST}" 2>/dev/null && grep -Fq "<string>${CONFIG_FILE}</string>" "${PLIST}" 2>/dev/null; then
      CONFIG_MATCHES_PLIST=1
    fi
  fi
  if [ -n "${NO_RESTART}" ]; then
    echo "autoai-runtime: --no-restart: app bundle and config will be updated; existing runtime/LaunchAgent not stopped or restarted"
  else
    if [ -f "${PLIST}" ] && [ -z "${CONFIG_MATCHES_PLIST}" ]; then
      echo "autoai-runtime: ${PLIST} is configured for a different runtime; refusing to overwrite it. Pass --config with that path or remove the plist manually." >&2
      exit 1
    fi
    # 仅停本 app 路径且 AUTOAI_CONFIG 匹配本配置的进程；不按进程名全局 pkill。
    stop_own_app_runtime
    if [ -n "${CONFIG_MATCHES_PLIST}" ]; then
      launchctl bootout "gui/$(id -u)/com.autoai.runtime" 2>/dev/null || true
    fi
    sleep 0.4
  fi
  # 覆盖 .app 前先备份旧包（带时间戳，放在 ~/.autoai/backups）。
  backup_dir "${APP}"
  backup_dir "${DIR}/AutoAI Runtime.app"
  rm -rf "${APP}" "${DIR}/AutoAI Runtime.app"
  mkdir -p "${APP}/Contents/MacOS"
  mv -f "${TMP_BIN}" "${APP}/Contents/MacOS/autoai-runtime"
  chmod +x "${APP}/Contents/MacOS/autoai-runtime"
  cat > "${APP}/Contents/Info.plist" <<PL
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>CFBundleIdentifier</key><string>com.autoai.runtime</string>
  <key>CFBundleName</key><string>autoai-runtime</string>
  <key>CFBundleDisplayName</key><string>AutoAI Runtime</string>
  <key>CFBundleExecutable</key><string>autoai-runtime</string>
  <key>CFBundlePackageType</key><string>APPL</string>
  <key>CFBundleVersion</key><string>${VER}</string>
  <key>CFBundleShortVersionString</key><string>${VER}</string>
  <key>LSMinimumSystemVersion</key><string>13.0</string>
  <key>LSUIElement</key><true/>
  <key>NSHighResolutionCapable</key><true/>
  <key>NSScreenCaptureUsageDescription</key>
  <string>远控需要录制屏幕画面</string>
  <key>NSAppleEventsUsageDescription</key>
  <string>远控需要辅助功能权限以操作本机</string>
</dict></plist>
PL
  BIN="${APP}/Contents/MacOS/autoai-runtime"
  if command -v codesign >/dev/null 2>&1; then
    codesign --force --deep --sign - --identifier com.autoai.runtime "${APP}" 2>/dev/null || true
  fi
  LSREGISTER="/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister"
  if [ -x "${LSREGISTER}" ]; then
    "${LSREGISTER}" -f "${APP}" 2>/dev/null || true
  fi
  # 经 open 启 .app（勿用 open -W：CLI .app 会立刻退出导致等不到）；引导读 /dev/tty
  pause() { read -r -p "$1" _ </dev/tty || true; }
  run_app() {
    open -n "${APP}" --args "$@" >/dev/null 2>&1 || true
  }
  wait_status() {
    local kind="$1" i
    for i in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20 21 22 23 24 25 26 27 28 29 30 31 32 33 34 35 36 37 38 39 40; do
      if [ -f "${DIR}/rc-status-${kind}" ]; then
        return 0
      fi
      sleep 0.1
    done
    return 1
  }
  check_perm() {
    # $1=ax|screen  必须经 open 检测（直接跑二进制会误用「终端/Cursor」的授权）
    local kind="$1"
    if [ -z "${NO_RESTART}" ]; then
      stop_own_app_runtime
    fi
    sleep 0.5
    rm -f "${DIR}/rc-status-${kind}"
    run_app "--check-rc-${kind}"
    wait_status "${kind}" || true
    [ "$(cat "${DIR}/rc-status-${kind}" 2>/dev/null || true)" = ok ]
  }
  guide_perm() {
    # $1=标题 $2=grant flag $3=ax|screen $4=设置路径说明 $5=tccutil service
    local title="$1" grant="$2" kind="$3" where="$4" tcc="$5"
    echo ""
    echo "======== ${title} ========"
    echo "将弹出系统授权框：点「打开系统设置」，进入 ${where}。"
    echo "请只操作「AutoAI Runtime」（路径应类似 /Applications/AutoAI Runtime.app）。"
    echo "列表没有时：点左下角「+」，选中该 App 添加后再打开开关。"
    echo "有多个同名项：旧的先删掉或全部打开；不要选「终端」或 Cursor。"
    echo "开关显示已开仍失败：先关掉再打开一次，然后回到这里按回车。"
    pause "准备好后按回车开始… "
    # 清掉本 Bundle 旧账，避免「开关开着但 API 仍拒绝」
    tccutil reset "${tcc}" com.autoai.runtime 2>/dev/null || true
    sleep 0.3
    # 只拉起系统授权框；用户在框内点「打开系统设置」进入对应页
    run_app "${grant}"
    sleep 1
    local i
    for i in 1 2 3 4 5 6 7 8 9 10 11 12; do
      if check_perm "${kind}"; then
        echo "✓ ${title} 已就绪"
        return 0
      fi
      echo "当前检测结果：$(cat "${DIR}/rc-status-${kind}" 2>/dev/null || echo 无)（须为 ok）"
      pause "尚未检测到授权，处理完后按回车再检测… "
    done
    echo "⚠ ${title} 仍未就绪，先继续安装；远控相关能力可能不可用。"
  }
  echo "autoai-runtime: 远控授权共 2 步，将逐项引导"
  guide_perm "第 1/2 步：辅助功能" "--grant-rc-ax" "ax" "隐私与安全性 → 辅助功能" "Accessibility"
  guide_perm "第 2/2 步：屏幕录制" "--grant-rc-screen" "screen" "隐私与安全性 → 屏幕录制" "ScreenCapture"
  mkdir -p "$(dirname "$PLIST")"
  if [ -n "${NO_RESTART}" ] && [ -f "${PLIST}" ] && [ -z "${CONFIG_MATCHES_PLIST}" ]; then
    echo "autoai-runtime: ${PLIST} belongs to a different config; --no-restart skips updating it. Pass --config with that path or remove the plist manually." >&2
    exit 1
  fi
  cat > "$PLIST" <<PL
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>Label</key><string>com.autoai.runtime</string>
  <key>ProgramArguments</key><array>
    <string>${BIN}</string>
  </array>
  <key>EnvironmentVariables</key><dict>
    <key>AUTOAI_CONFIG</key><string>${CONFIG_FILE}</string>
    <key>HOME</key><string>${HOME}</string>
  </dict>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>StandardOutPath</key><string>${DIR}/runtime.log</string>
  <key>StandardErrorPath</key><string>${DIR}/runtime.log</string>
</dict></plist>
PL
  if [ -n "${NO_RESTART}" ]; then
    echo "autoai-runtime: --no-restart: LaunchAgent plist updated; existing runtime not stopped or restarted"
  else
    launchctl bootout "gui/$(id -u)/com.autoai.runtime" 2>/dev/null || true
    launchctl bootstrap "gui/$(id -u)" "$PLIST" 2>/dev/null || launchctl load -w "$PLIST"
    echo "autoai-runtime: LaunchAgent loaded"
  fi
`
