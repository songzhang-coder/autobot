package desktop

// 安装脚本第 2 段：Linux 依赖预检（glibc / libasound）与制品下载、SHA256 校验。
// 纯常量，不含占位；拼接顺序见 runtime_install_sh.go 的 installSHSections。
const installSHLinuxDepsAndDownload = `# Linux 本机听说依赖 ALSA：安装脚本装好 libasound，再下二进制。
if [ "$OS_NAME" = "linux" ]; then
  # 预检 glibc（Linux 制品基线 GLIBC_2.34，如 Ubuntu 22.04+/Debian 12+/RHEL 9+）；
  # 低于 2.34 或无法检测到 glibc 时不下载：低版本直接报错退出，检测不到则放行。
  GLIBC_VER=""
  if command -v getconf >/dev/null 2>&1; then
    GLIBC_VER="$(getconf GNU_LIBC_VERSION 2>/dev/null | awk '{print $2}' | head -1 || true)"
  fi
  if [ -z "${GLIBC_VER}" ] && command -v ldd >/dev/null 2>&1; then
    GLIBC_VER="$(ldd --version 2>/dev/null | head -1 | grep -oE '[0-9]+\.[0-9]+' | head -1 || true)"
  fi
  if [ -n "${GLIBC_VER}" ]; then
    GLIBC_MAJOR="$(echo "${GLIBC_VER}" | cut -d. -f1)"
    GLIBC_MINOR="$(echo "${GLIBC_VER}" | cut -d. -f2)"
    case "${GLIBC_MAJOR}" in ''|*[!0-9]*) GLIBC_MAJOR=0 ;; esac
    case "${GLIBC_MINOR}" in ''|*[!0-9]*) GLIBC_MINOR=0 ;; esac
    if [ "${GLIBC_MAJOR}" -lt 2 ] || { [ "${GLIBC_MAJOR}" -eq 2 ] && [ "${GLIBC_MINOR}" -lt 34 ]; }; then
      echo "autoai-runtime: unsupported glibc ${GLIBC_VER}: Linux runtime requires GLIBC_2.34 or newer (for example Ubuntu 22.04+, Debian 12+, RHEL 9+); CentOS 7 (glibc 2.17) is not supported yet." >&2
      exit 1
    fi
  fi
  # 普通用户的 PATH 通常不含 /sbin，ldconfig 找不到时不能据此认为缺 libasound。
  HAVE_ASOUND=""
  for LDCONFIG in "$(command -v ldconfig 2>/dev/null)" /sbin/ldconfig /usr/sbin/ldconfig; do
    if [ -n "${LDCONFIG}" ] && [ -x "${LDCONFIG}" ] && "${LDCONFIG}" -p 2>/dev/null | grep -q 'libasound\.so\.2'; then
      HAVE_ASOUND=1
      break
    fi
  done
  if [ -z "${HAVE_ASOUND}" ]; then
    for LIB in /lib/libasound.so.2 /usr/lib/libasound.so.2 /lib64/libasound.so.2 /usr/lib64/libasound.so.2 /lib/*/libasound.so.2 /usr/lib/*/libasound.so.2; do
      if [ -e "${LIB}" ]; then
        HAVE_ASOUND=1
        break
      fi
    done
  fi
  if [ -z "${HAVE_ASOUND}" ]; then
    echo "autoai-runtime: installing ALSA (libasound) for audio…"
    if command -v apt-get >/dev/null 2>&1; then
      sudo apt-get update -qq
      sudo apt-get install -y -qq libasound2t64 2>/dev/null || sudo apt-get install -y -qq libasound2
    elif command -v dnf >/dev/null 2>&1; then
      sudo dnf install -y alsa-lib
    elif command -v yum >/dev/null 2>&1; then
      sudo yum install -y alsa-lib
    elif command -v pacman >/dev/null 2>&1; then
      sudo pacman -Sy --noconfirm alsa-lib
    elif command -v zypper >/dev/null 2>&1; then
      sudo zypper install -y alsa
    else
      echo "autoai-runtime: 请先安装 libasound.so.2（包名多为 libasound2 / alsa-lib）" >&2
      exit 1
    fi
  fi
fi
echo "autoai-runtime: downloading ${OS_NAME}-${ARCH_NAME}…"
USER_ID="$(printf %%s "${WS_URL}" | sed -n 's/.*userId=//p')"
# 不用 -f：-f 会丢掉网关的错误响应体，制品缺失时用户只看到 curl 的 404 一行。
CURL=(curl -sSL)
# 自签证书网关：探测失败则改用 -k
if ! curl -fsSIL "${ORIGIN}/api/runtime/version" >/dev/null 2>&1; then
  CURL=(curl -ksSL)
fi
TMP_BIN="$(mktemp)"
CURL_CODE=0
HTTP_CODE="$("${CURL[@]}" -w '%%{http_code}' "${ORIGIN}/api/runtime/download?os=${OS_NAME}&arch=${ARCH_NAME}&token=${TOKEN}&userId=${USER_ID}" -o "${TMP_BIN}")" || CURL_CODE=$?
if [ "${CURL_CODE}" -ne 0 ] || [ "${HTTP_CODE}" != "200" ]; then
  DETAIL=""
  if [ -s "${TMP_BIN}" ] && [ "$(wc -c < "${TMP_BIN}")" -lt 4096 ] && ! grep -q '[^[:print:][:space:]]' "${TMP_BIN}" 2>/dev/null; then
    DETAIL="$(tr -d '\r' < "${TMP_BIN}" | head -c 1000)"
  fi
  if [ -n "${DETAIL}" ]; then
    echo "autoai-runtime: download failed (HTTP ${HTTP_CODE}): ${DETAIL}" >&2
  else
    echo "autoai-runtime: download failed (HTTP ${HTTP_CODE}, curl exit ${CURL_CODE})" >&2
  fi
  rm -f "${TMP_BIN}"
  exit 1
fi
chmod +x "${TMP_BIN}"
if command -v xattr >/dev/null 2>&1; then
  xattr -d com.apple.quarantine "${TMP_BIN}" 2>/dev/null || true
fi
VER="$("${CURL[@]}" "${ORIGIN}/api/runtime/version?os=${OS_NAME}&arch=${ARCH_NAME}" 2>/dev/null | sed -n 's/.*"version"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -1)"
VER="${VER:-0.0.0}"
TS="$(date +%%Y%%m%%d-%%H%%M%%S)"
backup_file() {
  local target="$1"
  if [ -f "${target}" ]; then
    local bak="${target}.bak.${TS}"
    cp -p "${target}" "${bak}" 2>/dev/null || cp "${target}" "${bak}"
    echo "autoai-runtime: backed up ${target} -> ${bak}"
  fi
}
# 只停止本安装 pidfile 记录、且 AUTOAI_CONFIG 指向本配置的旧进程；不用全局 pkill/systemctl stop。
stop_pidfile_runtime() {
  [ -f "${PID_FILE}" ] || return 0
  OLD_PID="$(cat "${PID_FILE}" 2>/dev/null || true)"
  case "${OLD_PID}" in
    ''|*[!0-9]*)
      echo "autoai-runtime: ignoring invalid pidfile ${PID_FILE}"
      rm -f "${PID_FILE}"
      return 0
      ;;
  esac
  if ! kill -0 "${OLD_PID}" 2>/dev/null; then
    rm -f "${PID_FILE}"
    return 0
  fi
  CMDLINE=""
  if [ -r "/proc/${OLD_PID}/cmdline" ]; then
    CMDLINE="$(tr '\0' ' ' < "/proc/${OLD_PID}/cmdline" 2>/dev/null || true)"
  fi
  if [ -n "${CMDLINE}" ] && ! printf '%%s' " ${CMDLINE} " | grep -q 'autoai-runtime'; then
    echo "autoai-runtime: pid ${OLD_PID} in ${PID_FILE} is not autoai-runtime; leaving it running"
    rm -f "${PID_FILE}"
    return 0
  fi
  OWNER_CONFIG=""
  if [ -r "/proc/${OLD_PID}/environ" ]; then
    OWNER_CONFIG="$(tr '\0' '\n' < "/proc/${OLD_PID}/environ" 2>/dev/null | sed -n 's/^AUTOAI_CONFIG=//p' | head -1)"
  fi
  if [ -n "${OWNER_CONFIG}" ] && [ "${OWNER_CONFIG}" != "${CONFIG_FILE}" ]; then
    echo "autoai-runtime: pid ${OLD_PID} belongs to AUTOAI_CONFIG=${OWNER_CONFIG}; leaving it running"
    return 0
  fi
  echo "autoai-runtime: stopping previous runtime pid ${OLD_PID} (config ${OWNER_CONFIG:-unknown})"
  kill "${OLD_PID}" 2>/dev/null || true
  for _ in 1 2 3 4 5 6 7 8 9 10; do
    kill -0 "${OLD_PID}" 2>/dev/null || break
    sleep 0.2
  done
  if kill -0 "${OLD_PID}" 2>/dev/null; then
    echo "autoai-runtime: previous pid ${OLD_PID} did not exit; leaving it alone (no broad pkill)" >&2
  fi
  rm -f "${PID_FILE}"
}
# 启动后等待约 3 秒校验进程仍存活（nohup 回退路径）。
wait_pid_alive() {
  local pid="$1" i state
  case "${pid}" in ''|*[!0-9]*) return 1 ;; esac
  for i in 1 2 3 4 5 6; do
    sleep 0.5
    kill -0 "${pid}" 2>/dev/null || return 1
    if [ -r "/proc/${pid}/stat" ]; then
      state="$(awk '{print $3}' "/proc/${pid}/stat" 2>/dev/null || true)"
      [ "${state}" = "Z" ] && return 1
    fi
  done
  kill -0 "${pid}" 2>/dev/null
}
# systemd 启动后校验 unit 处于 active；失败由调用方打印日志并 exit 非 0。
wait_systemd_active() {
  local i
  for i in 1 2 3 4 5 6 7 8 9 10; do
    if systemctl --user is-active --quiet autoai-runtime.service 2>/dev/null; then
      return 0
    fi
    sleep 0.2
  done
  return 1
}
# 启动失败时输出 runtime.log 尾部摘要；不得在失败路径打印 started / installing done。
show_runtime_log_tail() {
  if [ -f "${DIR}/runtime.log" ]; then
    echo "autoai-runtime: runtime.log tail:" >&2
    tail -n 20 "${DIR}/runtime.log" >&2 || true
  else
    echo "autoai-runtime: runtime.log not found at ${DIR}/runtime.log" >&2
  fi
}
`
