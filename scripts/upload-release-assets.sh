#!/usr/bin/env bash
# autobot GitHub Release 预编译产物打包与上传
#
# 用法：
#   scripts/upload-release-assets.sh --version 0.2.14 [--release-id 123456 | --tag v0.2.14]
#        [--server-file dist/server/agent-go]
#        [--runtime-file .ws-agents/runtime-artifacts/autoai-runtime-linux-x64]...   # 可重复；多平台时逐个给
#        （每个 --runtime-file 的同名 .json 清单若存在会一起上传；--runtime-only 支持一次传多个平台）
#        [--web-dir dist/web]
#        [--out-dir dist/release-assets]
#        [--repo songzhang-coder/autobot]
#        [--token-file ~/.autoai/github-token | --token-env GITHUB_TOKEN]
#        [--no-runtime | --runtime-only] [--wait-release-seconds 0] [--dry-run]
#
# 产物命名（固定）：
#   autobot-server-linux-x64
#   autoai-runtime-linux-x64（--no-runtime 时跳过）
#   autoai-runtime-linux-x64.json（清单存在时）
#   autobot-web-<version>.tar.gz（含 web 构建产物 + 根 LICENSE 与 NOTICE）
#   SHA256SUMS.txt（本次上传文件的 sha256）
#
# 行为：
#   - 从本地构建产物生成 tar/SHA256SUMS（不打印 token；token 只由 python 读文件或环境变量）；
#   - 通过 GitHub API 上传到指定 release；
#   - 幂等：同名 asset 已存在且大小一致则 SKIP；大小不同则删除旧 asset 后重新上传；
#   - --no-runtime 只上传 server/web/SHA256SUMS（不含 runtime）；
#   - --runtime-only 只上传 runtime(+json)，并把它们合并进 Release 已有的 SHA256SUMS（供 CI runtime job）；
#   - --wait-release-seconds N：按 tag 查找 Release 时最多等待 N 秒（tag push 后 Release 尚未创建）；
#   - --dry-run 只打包并打印将上传的文件与大小，不调用网络。
#
# 依赖：bash、tar、sha256sum（或 shasum）、python3（标准库 urllib）。
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
VERSION=""
RELEASE_ID=""
TAG=""
REPO="songzhang-coder/autobot"
SERVER_FILE="$ROOT_DIR/dist/server/agent-go"
RUNTIME_FILES=()
WEB_DIR="$ROOT_DIR/dist/web"
OUT_DIR="$ROOT_DIR/dist/release-assets"
TOKEN_FILE="${HOME}/.autoai/github-token"
TOKEN_ENV=""
NO_RUNTIME=0
RUNTIME_ONLY=0
WAIT_RELEASE=0
DRY_RUN=0

while [ $# -gt 0 ]; do
  case "$1" in
    --version) VERSION="${2:-}"; shift 2 ;;
    --release-id) RELEASE_ID="${2:-}"; shift 2 ;;
    --tag) TAG="${2:-}"; shift 2 ;;
    --repo) REPO="${2:-}"; shift 2 ;;
    --server-file) SERVER_FILE="${2:-}"; shift 2 ;;
    --runtime-file) RUNTIME_FILES+=("${2:-}"); shift 2 ;;
    --web-dir) WEB_DIR="${2:-}"; shift 2 ;;
    --out-dir) OUT_DIR="${2:-}"; shift 2 ;;
    --token-file) TOKEN_FILE="${2:-}"; shift 2 ;;
    --token-env) TOKEN_ENV="${2:-}"; shift 2 ;;
    --no-runtime) NO_RUNTIME=1; shift ;;
    --runtime-only) RUNTIME_ONLY=1; shift ;;
    --wait-release-seconds) WAIT_RELEASE="${2:-0}"; shift 2 ;;
    --dry-run) DRY_RUN=1; shift ;;
    -h|--help) sed -n '2,34p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) echo "unknown argument: $1" >&2; exit 2 ;;
  esac
done

[ -n "$VERSION" ] || { echo "--version is required" >&2; exit 2; }
[ -n "$RELEASE_ID" ] || [ -n "$TAG" ] || { echo "--release-id or --tag is required" >&2; exit 2; }
# 未显式给 --runtime-file 时沿用历史上的 Linux x64 制品路径。
if [ "${#RUNTIME_FILES[@]}" -eq 0 ]; then
  RUNTIME_FILES=("$ROOT_DIR/.ws-agents/runtime-artifacts/autoai-runtime-linux-x64")
fi
if [ "$RUNTIME_ONLY" -eq 0 ]; then
  [ -f "$SERVER_FILE" ] || { echo "server file not found: $SERVER_FILE" >&2; exit 2; }
  [ -d "$WEB_DIR" ] || { echo "web dir not found: $WEB_DIR" >&2; exit 2; }
  if [ "$NO_RUNTIME" -eq 0 ]; then
    for f in "${RUNTIME_FILES[@]}"; do
      [ -f "$f" ] || { echo "runtime file not found: $f" >&2; exit 2; }
    done
  fi
else
  for f in "${RUNTIME_FILES[@]}"; do
    [ -f "$f" ] || { echo "runtime file not found: $f" >&2; exit 2; }
  done
fi
if [ "$DRY_RUN" -eq 0 ]; then
  if [ -n "$TOKEN_ENV" ]; then
    if [ -z "${!TOKEN_ENV:-}" ]; then
      echo "token env $TOKEN_ENV is empty" >&2
      exit 2
    fi
  elif [ ! -f "$TOKEN_FILE" ]; then
    echo "token file not found: $TOKEN_FILE" >&2
    exit 2
  fi
fi

sha256_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  else
    shasum -a 256 "$1" | awk '{print $1}'
  fi
}

mkdir -p "$OUT_DIR"
SERVER_ASSET="$OUT_DIR/autobot-server-linux-x64"
WEB_ASSET="$OUT_DIR/autobot-web-${VERSION}.tar.gz"
SUMS_ASSET="$OUT_DIR/SHA256SUMS.txt"
FILES=()
PY_MODE_ARGS=()

# 把每个 runtime 制品（及其同名 .json 清单）复制到 OUT_DIR，返回/累积上传列表；
# 多平台（linux-x64 / darwin-x64 / darwin-arm64 / windows-x64[.exe]）共用同一套命名。
copy_runtime_assets() {
  local src base dst
  for src in "${RUNTIME_FILES[@]}"; do
    base="$(basename "$src")"
    dst="$OUT_DIR/$base"
    cp -f "$src" "$dst"
    FILES+=("$dst")
    if [ -f "${src}.json" ]; then
      cp -f "${src}.json" "$OUT_DIR/${base}.json"
      FILES+=("$OUT_DIR/${base}.json")
    fi
  done
}

if [ "$RUNTIME_ONLY" -eq 1 ]; then
  copy_runtime_assets
  PY_MODE_ARGS=(--runtime-only)
else
  cp -f "$SERVER_FILE" "$SERVER_ASSET"
  rm -f "$WEB_ASSET"
  FILES=("$SERVER_ASSET")
  SUMS_LINES=("$(sha256_file "$SERVER_ASSET")  autobot-server-linux-x64")
  if [ "$NO_RUNTIME" -eq 0 ]; then
    copy_runtime_assets
    for src in "${RUNTIME_FILES[@]}"; do
      base="$(basename "$src")"
      SUMS_LINES+=("$(sha256_file "$OUT_DIR/$base")  $base")
      if [ -f "${src}.json" ]; then
        SUMS_LINES+=("$(sha256_file "$OUT_DIR/${base}.json")  ${base}.json")
      fi
    done
  fi
    # web 包同时附带根 LICENSE 与 NOTICE（分发物许可文书）；用临时目录拼装，不改动 dist/web。
  [ -f "$ROOT_DIR/LICENSE" ] || { echo "LICENSE not found: $ROOT_DIR/LICENSE" >&2; exit 2; }
  [ -f "$ROOT_DIR/NOTICE" ] || { echo "NOTICE not found: $ROOT_DIR/NOTICE" >&2; exit 2; }
  WEB_STAGE="$(mktemp -d "${TMPDIR:-/tmp}/autobot-web-stage.XXXXXX")"
  cp -a "$WEB_DIR/." "$WEB_STAGE/"
  cp -f "$ROOT_DIR/LICENSE" "$ROOT_DIR/NOTICE" "$WEB_STAGE/"
  tar -czf "$WEB_ASSET" -C "$WEB_STAGE" .
  rm -rf "$WEB_STAGE"
  FILES+=("$WEB_ASSET")
  SUMS_LINES+=("$(sha256_file "$WEB_ASSET")  autobot-web-${VERSION}.tar.gz")
  printf '%s\n' "${SUMS_LINES[@]}" > "$SUMS_ASSET"
  FILES+=("$SUMS_ASSET")
fi

echo "== release assets =="
ls -l "${FILES[@]}"
if [ -f "$SUMS_ASSET" ] && [ "$RUNTIME_ONLY" -eq 0 ]; then
  cat "$SUMS_ASSET"
fi

if [ "$DRY_RUN" -eq 1 ]; then
  echo "dry-run: not uploading"
  exit 0
fi

PY_TOKEN_ARGS=()
if [ -n "$TOKEN_ENV" ]; then
  PY_TOKEN_ARGS=(--token-env "$TOKEN_ENV")
else
  PY_TOKEN_ARGS=(--token-file "$TOKEN_FILE")
fi

python3 - "$REPO" "$RELEASE_ID" "$TAG" "$WAIT_RELEASE" "${PY_TOKEN_ARGS[@]}" "${PY_MODE_ARGS[@]}" -- "${FILES[@]}" <<'PY'
import hashlib
import json
import os
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

args = sys.argv[1:]
repo, release_id, tag, wait_seconds = args[0], args[1], args[2], int(args[3] or 0)
idx = 4
token_file = None
token_env = None
runtime_only = False
while idx < len(args) and args[idx] != '--':
    if args[idx] == '--token-file':
        token_file = args[idx + 1]
        idx += 2
    elif args[idx] == '--token-env':
        token_env = args[idx + 1]
        idx += 2
    elif args[idx] == '--runtime-only':
        runtime_only = True
        idx += 1
    else:
        idx += 1
files = args[idx + 1:]

if token_env:
    token = os.environ.get(token_env, '').strip()
else:
    token = open(os.path.expanduser(token_file or ''), encoding='utf-8').read().strip()
if not token:
    raise SystemExit('empty token')

headers = {
    'Authorization': 'Bearer ' + token,
    'Accept': 'application/vnd.github+json',
    'X-GitHub-Api-Version': '2022-11-28',
}
api = f'https://api.github.com/repos/{repo}'


def request_raw(method, url, data=None, extra=None):
    h = dict(headers)
    if extra:
        h.update(extra)
    req = urllib.request.Request(url, data=data, method=method, headers=h)
    try:
        with urllib.request.urlopen(req, timeout=180) as resp:
            return resp.status, resp.read()
    except urllib.error.HTTPError as err:
        detail = err.read().decode(errors='replace')[:500]
        raise SystemExit(f'{method} {url} failed: HTTP {err.code} {detail}')


def request(method, url, data=None, extra=None, allow_404=False):
    h = dict(headers)
    if extra:
        h.update(extra)
    req = urllib.request.Request(url, data=data, method=method, headers=h)
    try:
        with urllib.request.urlopen(req, timeout=180) as resp:
            body = resp.read()
            return resp.status, json.loads(body.decode() or '{}') if body else {}
    except urllib.error.HTTPError as err:
        if allow_404 and err.code == 404:
            return 404, {}
        detail = err.read().decode(errors='replace')[:500]
        raise SystemExit(f'{method} {url} failed: HTTP {err.code} {detail}')


if not release_id:
    deadline = time.time() + max(0, wait_seconds)
    while True:
        status, rel = request('GET', f'{api}/releases/tags/{urllib.parse.quote(tag)}', allow_404=True)
        if status == 200:
            break
        if time.time() >= deadline:
            raise SystemExit(f'release for tag {tag} not found after waiting {wait_seconds}s')
        print(f'waiting for release tag {tag} ...')
        time.sleep(10)
    release_id = str(rel['id'])
release_id = str(release_id)
status, rel = request('GET', f'{api}/releases/{release_id}')
print(f"release {rel.get('tag_name')} id={release_id}")

status, listing = request('GET', f'{api}/releases/{release_id}/assets?per_page=100')
rows = listing if isinstance(listing, list) else listing.get('assets', [])
existing = {row['name']: row for row in rows}

def upload_file(path):
    name = os.path.basename(path)
    size = os.path.getsize(path)
    with open(path, 'rb') as fh:
        data = fh.read()
    digest = 'sha256:' + hashlib.sha256(data).hexdigest()
    row = existing.get(name)
    if row and row.get('size') == size:
        remote_digest = row.get('digest') or ''
        if not remote_digest or remote_digest == digest:
            print(f'SKIP {name} already uploaded size={size}')
            return
        print(f'REPLACE {name} (same size, digest differs)')
    if row:
        request('DELETE', f"{api}/releases/assets/{row['id']}")
        print(f'DELETED {name} (id={row["id"]})')
        existing.pop(name, None)
    upload_url = f"https://uploads.github.com/repos/{repo}/releases/{release_id}/assets?name={urllib.parse.quote(name)}"
    status, asset = request('POST', upload_url, data=data, extra={'Content-Type': 'application/octet-stream'})
    print(f"UPLOADED {asset.get('name')} id={asset.get('id')} size={asset.get('size')} state={asset.get('state')}")


for path in files:
    upload_file(path)

if runtime_only:
    sums_row = existing.get('SHA256SUMS.txt')
    entries = {}
    order = []
    if sums_row:
        status, raw = request_raw('GET', sums_row['url'], extra={'Accept': 'application/octet-stream'})
        for line in raw.decode('utf-8', errors='replace').splitlines():
            if not line.strip():
                continue
            parts = line.split(None, 1)
            if len(parts) != 2:
                continue
            h, name = parts[0], parts[1].strip()
            if name not in entries:
                order.append(name)
            entries[name] = h
    for path in files:
        name = os.path.basename(path)
        with open(path, 'rb') as fh:
            entries[name] = hashlib.sha256(fh.read()).hexdigest()
        if name not in order:
            order.append(name)
    sums_path = os.path.join(os.path.dirname(files[0]), 'SHA256SUMS.txt')
    with open(sums_path, 'w', encoding='utf-8') as fh:
        for name in order:
            fh.write(f'{entries[name]}  {name}\n')
    print('merged SHA256SUMS.txt:', order)
    upload_file(sums_path)

status, final = request('GET', f'{api}/releases/{release_id}/assets?per_page=100')
rows = final if isinstance(final, list) else final.get('assets', [])
print('assets:', [(row['name'], row['size']) for row in rows])
PY
