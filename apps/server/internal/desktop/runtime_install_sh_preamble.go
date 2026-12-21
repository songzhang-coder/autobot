package desktop

// 安装脚本第 1 段：命令行参数、ORIGIN/WS_URL/TOKEN 注入、OS/arch 探测、路径与 --dry-run。
// 纯常量，不含占位；拼接顺序见 runtime_install_sh.go 的 installSHSections。
const installSHPreamble = `#!/usr/bin/env bash
# autoai-runtime installer
#
# Options (pass through bash, e.g. curl -kfsSL ".../install.sh?..." | bash -s -- --no-restart):
#   --no-restart    Linux/Android/macOS: install the binary and config only; do not stop or restart the runtime.
#   --dry-run       Print detected OS/arch and target paths, then exit without downloading or writing anything.
#   --config PATH   Use PATH as the config file instead of ~/.autoai/config.json (must match the
#                   AUTOAI_CONFIG of the runtime process you want this install to manage).
#
# Warning: without --no-restart, the installer stops the old runtime only when it belongs to this
# install (pidfile with a process whose AUTOAI_CONFIG matches this config file, or on macOS a
# process running this app bundle path with matching AUTOAI_CONFIG / a LaunchAgent plist pointing
# at this config file), then starts a new one. It never runs a global "systemctl --user stop",
# "launchctl bootout" for a different config, or a broad "pkill"/Stop-Process by process name
# against unrelated autoai-runtime processes. Existing config/binary files (and the macOS app
# bundle) are backed up as *.bak.<timestamp> before being overwritten.
set -euo pipefail
NO_RESTART=""
DRY_RUN=""
CONFIG_PATH=""
while [ "$#" -gt 0 ]; do
  case "$1" in
    --no-restart) NO_RESTART=1 ;;
    --dry-run) DRY_RUN=1 ;;
    --config)
      if [ "$#" -lt 2 ]; then
        echo "autoai-runtime: --config requires a path" >&2
        exit 2
      fi
      CONFIG_PATH="$2"
      shift
      ;;
    --config=*) CONFIG_PATH="${1#--config=}" ;;
    -h|--help)
      echo "Usage: install.sh [--no-restart] [--dry-run] [--config PATH]"
      echo "  --no-restart  install binary/config only; do not stop or restart the old runtime (Linux/Android/macOS)"
      echo "  --dry-run     print detected OS/arch and target paths; change nothing"
      echo "  --config PATH config file path (default: ~/.autoai/config.json)"
      echo "Note: without --no-restart this script stops the old runtime matching this config and starts a new one."
      exit 0
      ;;
    *) echo "autoai-runtime: unknown option $1" >&2; exit 2 ;;
  esac
  shift
done
ORIGIN=%q
WS_URL=%q
TOKEN=%q
OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
ARCH="$(uname -m)"
# Termux 的 uname -s 是 Linux；用 uname -o / TERMUX_VERSION / getprop 认 Android。
UNAME_O="$(uname -o 2>/dev/null | tr '[:upper:]' '[:lower:]')"
if [ "$UNAME_O" = "android" ] || [ -n "${TERMUX_VERSION:-}" ] || [ -x /system/bin/getprop ]; then
  OS_NAME=android
else
  case "$OS" in
    darwin) OS_NAME=darwin ;;
    linux) OS_NAME=linux ;;
    *) echo "autoai-runtime: unsupported OS $OS" >&2; exit 1 ;;
  esac
fi
case "$ARCH" in
  x86_64|amd64) ARCH_NAME=x64 ;;
  arm64|aarch64) ARCH_NAME=arm64 ;;
  *) echo "autoai-runtime: unsupported arch $ARCH" >&2; exit 1 ;;
esac
DIR="${HOME}/.autoai"
CONFIG_FILE="${CONFIG_PATH:-${DIR}/config.json}"
if [ "${CONFIG_FILE}" = "${DIR}/config.json" ]; then
  PID_FILE="${DIR}/runtime.pid"
else
  PID_FILE="${CONFIG_FILE}.pid"
fi
case "$OS_NAME" in
  darwin) TARGET_BIN="/Applications/AutoAI Runtime.app/Contents/MacOS/autoai-runtime" ;;
  *) TARGET_BIN="${DIR}/bin/autoai-runtime" ;;
esac
if [ -n "${DRY_RUN}" ]; then
  echo "autoai-runtime: dry-run: detected ${OS_NAME}-${ARCH_NAME}"
  echo "autoai-runtime: dry-run: config would be written to ${CONFIG_FILE} (existing file backed up to *.bak.<timestamp>)"
  echo "autoai-runtime: dry-run: binary would be installed to ${TARGET_BIN} (existing binary backed up)"
  if [ -n "${NO_RESTART}" ]; then
    echo "autoai-runtime: dry-run: --no-restart is set; existing runtime would not be stopped or restarted"
  else
    echo "autoai-runtime: dry-run: existing runtime matching this config/pidfile would be stopped and restarted"
  fi
  echo "autoai-runtime: dry-run: no files were written and no processes were touched"
  exit 0
fi
mkdir -p "${DIR}" "$(dirname "${CONFIG_FILE}")"
`
