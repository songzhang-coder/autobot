#!/usr/bin/env bash
# 把当前平台编好的 autoai-runtime 拷到制品目录，并写 sidecar 清单，供 /api/runtime/download 使用。
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
ART="${AUTOAI_RUNTIME_ARTIFACTS:-${WS_AGENTS_ROOT:-$ROOT/.ws-agents}/runtime-artifacts}"
OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
ARCH="$(uname -m)"
if [ "$(uname -o 2>/dev/null | tr '[:upper:]' '[:lower:]')" = "android" ] || [ -n "${TERMUX_VERSION:-}" ] || [ -x /system/bin/getprop ]; then
  OS_NAME=android
else
  case "$OS" in
    darwin) OS_NAME=darwin ;;
    linux) OS_NAME=linux ;;
    mingw*|msys*|cygwin*) OS_NAME=windows ;;
    *) echo "unsupported OS $OS" >&2; exit 1 ;;
  esac
fi
case "$ARCH" in
  x86_64|amd64) ARCH_NAME=x64 ;;
  arm64|aarch64) ARCH_NAME=arm64 ;;
  *) echo "unsupported arch $ARCH" >&2; exit 1 ;;
esac
FEATURES=headless,audio
if [ "$OS_NAME" = "linux" ]; then
  FEATURES=headless,x11,linux-audio
fi
if [ "$OS_NAME" = "android" ]; then
  FEATURES=headless
fi
# R21：CI（v2 预发布）可整体覆盖特性；未设置或为空时保持上面的平台默认（main 线零影响）。
if [ -n "${AUTOAI_RUNTIME_FEATURES:-}" ]; then
  FEATURES="$AUTOAI_RUNTIME_FEATURES"
fi
SRC="$ROOT/apps/runtime/target/release/autoai-runtime"
NAME="autoai-runtime-${OS_NAME}-${ARCH_NAME}"
if [ "$OS_NAME" = "windows" ]; then
  SRC="${SRC}.exe"
  NAME="${NAME}.exe"
fi
# 干跑：只打印构建命令与发布参数，不编译、不写制品（供本机/CI 断言特性口径）。
if [ "${PUBLISH_DRY_RUN:-0}" = "1" ]; then
  echo "[dry-run] cargo build --release --features $FEATURES --manifest-path $ROOT/apps/runtime/Cargo.toml"
  echo "[dry-run] published $ART/$NAME (features=$FEATURES)"
  exit 0
fi
cargo build --release --features "$FEATURES" --manifest-path "$ROOT/apps/runtime/Cargo.toml"
mkdir -p "$ART"
cp -f "$SRC" "$ART/$NAME"
chmod +x "$ART/$NAME" 2>/dev/null || true
# macOS：打上稳定标识，便于安装授权与解绑时 tccutil reset
if [ "$OS_NAME" = "darwin" ] && command -v codesign >/dev/null 2>&1; then
  codesign --force --sign - --identifier com.autoai.runtime "$ART/$NAME" 2>/dev/null || true
fi
"$ROOT/scripts/write-runtime-manifest.sh" "$ART/$NAME" "$OS_NAME" "$ARCH_NAME"
echo "published $ART/$NAME (features=$FEATURES)"
