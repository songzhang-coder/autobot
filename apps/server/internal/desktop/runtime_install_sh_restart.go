package desktop

// 安装脚本第 4 段：Android/Linux 安装、旧 runtime 停止与新 runtime 启动、收尾提示。
// 纯常量，不含占位；拼接顺序见 runtime_install_sh.go 的 installSHSections。
const installSHInstallAndRestart = `elif [ "$OS_NAME" = "android" ]; then
  mkdir -p "${DIR}/bin"
  BIN="${DIR}/bin/autoai-runtime"
  backup_file "${BIN}"
  if [ -z "${NO_RESTART}" ]; then
    stop_pidfile_runtime
  fi
  mv -f "${TMP_BIN}" "${BIN}"
  chmod +x "${BIN}"
  PREFIX_BIN=""
  if [ -n "${PREFIX:-}" ]; then
    PREFIX_BIN="${PREFIX}/bin:"
  fi
  BOOT="${HOME}/.termux/boot"
  mkdir -p "${BOOT}"
  cat > "${BOOT}/autoai-runtime" <<BOOTSH
#!/data/data/com.termux/files/usr/bin/sh
command -v termux-wake-lock >/dev/null && termux-wake-lock
exec env AUTOAI_CONFIG="${CONFIG_FILE}" HOME="${HOME}" PREFIX="${PREFIX:-}" PATH="${PREFIX_BIN}${PATH}" "${BIN}" >>"${DIR}/runtime.log" 2>&1
BOOTSH
  chmod +x "${BOOT}/autoai-runtime"
  if [ -n "${NO_RESTART}" ]; then
    echo "autoai-runtime: --no-restart: binary and config updated; existing runtime not restarted"
  else
    if command -v termux-wake-lock >/dev/null 2>&1; then
      termux-wake-lock
    fi
    nohup env AUTOAI_CONFIG="${CONFIG_FILE}" HOME="${HOME}" PREFIX="${PREFIX:-}" PATH="${PREFIX_BIN}${PATH}" "${BIN}" >>"${DIR}/runtime.log" 2>&1 &
    echo $! > "${PID_FILE}"
    echo "autoai-runtime: started"
  fi
else
  mkdir -p "${DIR}/bin"
  BIN="${DIR}/bin/autoai-runtime"
  backup_file "${BIN}"
  mv -f "${TMP_BIN}" "${BIN}"
  chmod +x "${BIN}"
  if [ -n "${NO_RESTART}" ]; then
    echo "autoai-runtime: --no-restart: binary and config updated; existing runtime not stopped or restarted"
    echo "autoai-runtime: restart it manually to load the new binary (for example: systemctl --user restart autoai-runtime.service)"
  else
    # 停掉本安装的旧常驻，确保加载新二进制（仅按 pidfile 精确停止，不做全局 stop/pkill）
    stop_pidfile_runtime
    sleep 0.4
    UNIT="${HOME}/.config/systemd/user/autoai-runtime.service"
    mkdir -p "$(dirname "$UNIT")"
    UID_NUM="$(id -u)"
    DISPLAY_ENV=""
    UNSET_ENV="UnsetEnvironment=DISPLAY SSH_CONNECTION SSH_TTY"
    case "${DISPLAY:-}" in
      :[0-9]*|unix:*)
        DISPLAY_ENV="Environment=DISPLAY=${DISPLAY}"
        UNSET_ENV="UnsetEnvironment=SSH_CONNECTION SSH_TTY"
        ;;
    esac
    cat > "$UNIT" <<UN
[Unit]
Description=autoai runtime
After=network-online.target
Wants=network-online.target

[Service]
ExecStart=${BIN}
Environment=AUTOAI_CONFIG=${CONFIG_FILE}
Environment=HOME=${HOME}
Environment=XDG_RUNTIME_DIR=/run/user/${UID_NUM}
${DISPLAY_ENV}
${UNSET_ENV}
Restart=always
RestartSec=3
StandardOutput=append:${DIR}/runtime.log
StandardError=append:${DIR}/runtime.log

[Install]
WantedBy=default.target
UN
    export XDG_RUNTIME_DIR="${XDG_RUNTIME_DIR:-/run/user/${UID_NUM}}"
    run_with_timeout() {
      if command -v timeout >/dev/null 2>&1; then
        timeout 5 "$@"
      else
        "$@"
      fi
    }
    # 仅在存在可用的 user systemd 会话时才尝试 enable-linger；无 D-Bus/polkit 的机器
    # （如 CentOS 7）跳过 linger，避免交互式密码提示阻塞，直接走下方 nohup 回退。
    USER_SYSTEMD_OK=""
    if [ -S "${XDG_RUNTIME_DIR}/systemd/private" ]; then
      LINGER_STATUS="$(run_with_timeout loginctl show-user "${UID_NUM}" -p Linger </dev/null 2>/dev/null || true)"
      case "${LINGER_STATUS}" in
        *Linger=yes*) USER_SYSTEMD_OK=1 ;;
        *Linger=no*)
          run_with_timeout loginctl enable-linger "${UID_NUM}" </dev/null >/dev/null 2>&1 || \
            run_with_timeout loginctl enable-linger "$(id -un)" </dev/null >/dev/null 2>&1 || true
          LINGER_STATUS="$(run_with_timeout loginctl show-user "${UID_NUM}" -p Linger </dev/null 2>/dev/null || true)"
          case "${LINGER_STATUS}" in
            *Linger=yes*) USER_SYSTEMD_OK=1 ;;
          esac
          ;;
      esac
    fi
    for _ in 1 2 3 4 5 6 7 8 9 10; do
      [ -S "${XDG_RUNTIME_DIR}/systemd/private" ] && break
      sleep 0.2
    done
    started=""
    if [ -n "${USER_SYSTEMD_OK}" ]; then
      systemctl --user daemon-reload 2>/dev/null || true
      if systemctl --user enable autoai-runtime.service 2>/dev/null; then
        systemctl --user restart autoai-runtime.service 2>/dev/null || systemctl --user start autoai-runtime.service 2>/dev/null || true
        if wait_systemd_active; then
          started=systemd
        else
          echo "autoai-runtime: systemd user unit failed to become active" >&2
          show_runtime_log_tail
          exit 1
        fi
      fi
    fi
    if [ -z "${started}" ]; then
      if [ -n "${USER_SYSTEMD_OK}" ]; then
        run_with_timeout systemctl --user disable --now autoai-runtime.service </dev/null >/dev/null 2>&1 || true
      fi
      nohup env DISPLAY= AUTOAI_CONFIG="${CONFIG_FILE}" HOME="${HOME}" "${BIN}" >>"${DIR}/runtime.log" 2>&1 &
      NEW_PID=$!
      echo "${NEW_PID}" > "${PID_FILE}"
      if ! wait_pid_alive "${NEW_PID}"; then
        echo "autoai-runtime: failed to start runtime (pid ${NEW_PID} exited); see ${DIR}/runtime.log" >&2
        rm -f "${PID_FILE}"
        show_runtime_log_tail
        exit 1
      fi
    fi
    echo "autoai-runtime: started"
  fi
fi
if [ -n "${NO_RESTART}" ]; then
  echo "autoai-runtime: installing done (--no-restart) — restart the existing runtime to load the new binary/config"
else
  echo "autoai-runtime: installing done — the machine should now appear online in the work environment list in the browser"
fi
`
