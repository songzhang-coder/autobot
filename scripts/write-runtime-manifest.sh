#!/usr/bin/env bash
# 为已就位的 runtime 二进制写 sidecar 清单：autoai-runtime-{os}-{arch}[.exe].json
# 用法：
#   write-runtime-manifest.sh <binary-path> [os] [arch] [version]
# 省略 os/arch 时从文件名解析；省略 version 时读 apps/runtime/Cargo.toml。
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
BIN="${1:-}"
if [ -z "$BIN" ] || [ ! -f "$BIN" ]; then
  echo "usage: $0 <binary-path> [os] [arch] [version]" >&2
  exit 2
fi
BASE="$(basename "$BIN")"
OS_NAME="${2:-}"
ARCH_NAME="${3:-}"
VERSION="${4:-}"
if [ -z "$OS_NAME" ] || [ -z "$ARCH_NAME" ]; then
  # autoai-runtime-darwin-arm64 | autoai-runtime-windows-x64.exe
  REST="${BASE#autoai-runtime-}"
  REST="${REST%.exe}"
  OS_NAME="${REST%%-*}"
  ARCH_NAME="${REST#*-}"
fi
if [ -z "$VERSION" ]; then
  VERSION="$(sed -n 's/^version *= *"\([^"]*\)".*/\1/p' "$ROOT/apps/runtime/Cargo.toml" | head -1)"
fi
if [ -z "$VERSION" ] || [ -z "$OS_NAME" ] || [ -z "$ARCH_NAME" ]; then
  echo "cannot resolve version/os/arch for $BIN" >&2
  exit 1
fi
SIZE="$(wc -c < "$BIN" | tr -d ' ')"
# 从 `shasum -a 256` / `sha256sum` 的输出取 64 位 hex。
# 注意：GNU coreutils 在文件名含反斜杠或换行时会在哈希前加一个 `\` 转义前缀
# （Windows runner 的 `D:\a\...` 路径即触发），直接取第一列会得到 65 字节
# 的 `\`+hex，写出非法 JSON 清单（R23b I0：v2.0.0-alpha.4 的 Windows .json）。
# 这里统一剥离前缀并强校验，任何异常输出直接失败而不是写出坏产物。
normalize_sha256() {
  local first
  first="$(printf '%s\n' "$1" | awk '{print $1}')"
  first="${first#\\}"
  first="$(printf '%s' "$first" | tr 'A-F' 'a-f')"
  if ! printf '%s' "$first" | grep -Eq '^[0-9a-f]{64}$'; then
    echo "invalid sha256 output: '$1'" >&2
    return 1
  fi
  printf '%s\n' "$first"
}
if command -v shasum >/dev/null 2>&1; then
  SHA="$(normalize_sha256 "$(shasum -a 256 "$BIN")")"
elif command -v sha256sum >/dev/null 2>&1; then
  SHA="$(normalize_sha256 "$(sha256sum "$BIN")")"
else
  echo "need shasum or sha256sum" >&2
  exit 1
fi
PUBLISHED="$(date -u +"%Y-%m-%dT%H:%M:%SZ")"
MANIFEST="${BIN}.json"
# Windows 二进制旁：autoai-runtime-windows-x64.exe.json
cat > "$MANIFEST" <<EOF
{
  "clientKind": "autoai-runtime",
  "version": "${VERSION}",
  "os": "${OS_NAME}",
  "arch": "${ARCH_NAME}",
  "size": ${SIZE},
  "sha256": "${SHA}",
  "publishedAt": "${PUBLISHED}"
}
EOF
echo "wrote $MANIFEST (version=${VERSION} sha256=${SHA})"
