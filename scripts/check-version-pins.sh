#!/usr/bin/env bash
# 版本钉一致性检查（CI / 本地门禁，只读，不依赖 jq）。
#
# 校验项：
#   1. 6 个 package.json 的 version 与根 package.json 一致；
#   2. packages/agent/package.json 的 optionalDependencies["@auto-ai/agent-linux-x64"]
#      同时等于 packages/agent-linux-x64/package.json 的 version 与当前版本；
#   3. bun.lock 的 workspace version 与 @auto-ai/agent-linux-x64 钉版与当前版本一致；
#   4. apps/runtime/Cargo.toml 与 Cargo.lock（autoai-runtime）版本一致；
#   5. apps/mobile/pubspec.yaml 的 version 前缀为当前版本（X.Y.Z+N）；
#   6. apps/server/cmd/desk-worker/main.go 的 workerVersion 一致；
#   7. Dockerfile 的 ARG RUNTIME_VERSION 默认值与 docker-compose.yml 的
#      AUTOBOT_RUNTIME_VERSION 默认值一致（本地 compose 构建内置 runtime 版本）；
#   8. 旧版本号（同一发布线的上一个 tag）不得残留在非测试文件中；
#      仅允许测试夹具（*_test.go / *.test.ts / *.test.tsx）。
#
# 版本号格式：`X.Y.Z`（v0.2.x 稳定线）或 `X.Y.Z-alpha.N`（v2 预发布线，semver 预发布后缀）。
# 发布线隔离：v2 版本只与 `v2.*` tag 比较旧版本号，v0.2.x 只与 `v0.*` 比较；
# 预发布线的 CHANGELOG（`CHANGELOG-v2.md`）与 `docs/` 允许出现历史版本号（发布说明/迁移文档需要引用）。
set -u

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
cd "${ROOT_DIR}" || exit 1

FAIL=0
pass() { echo "PASS  $*"; }
fail() { echo "FAIL  $*" >&2; FAIL=1; }

json_version() {
  sed -nE 's/^[[:space:]]*"version"[[:space:]]*:[[:space:]]*"([^"]+)".*/\1/p' "$1" | head -1
}

VER="$(json_version package.json)"
if [ -z "${VER}" ] || ! printf '%s' "${VER}" | grep -qE '^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z]+(\.[0-9A-Za-z]+)*)?$'; then
  fail "根 package.json 缺少合法 version（got: ${VER:-<empty>}；允许 X.Y.Z 或 X.Y.Z-alpha.N）"
  echo "== check-version-pins: FAIL ==" >&2
  exit 1
fi
case "${VER}" in
  2.*) pass "当前版本 ${VER}（来自根 package.json；v2 预发布线）" ;;
  *)   pass "当前版本 ${VER}（来自根 package.json；v0.2.x 稳定线）" ;;
esac

# 1) 6 个 package.json
for f in package.json apps/web/package.json packages/agent/package.json \
  packages/agent-linux-x64/package.json packages/plugin-sdk/package.json packages/plugin-contract/package.json; do
  v="$(json_version "${f}")"
  if [ "${v}" = "${VER}" ]; then
    pass "${f} version=${v}"
  else
    fail "${f} version=${v:-<empty>} != ${VER}"
  fi
done

# 2) optionalDependencies @auto-ai/agent-linux-x64 与 agent-linux-x64 包版本一致
AGENT_LINUX_VER="$(json_version packages/agent-linux-x64/package.json)"
OPT_LINUX="$(sed -nE 's/.*"@auto-ai\/agent-linux-x64"[[:space:]]*:[[:space:]]*"([^"]+)".*/\1/p' packages/agent/package.json | head -1)"
if [ -z "${OPT_LINUX}" ]; then
  fail "packages/agent/package.json 缺少 optionalDependencies[\"@auto-ai/agent-linux-x64\"]"
elif [ "${OPT_LINUX}" != "${AGENT_LINUX_VER}" ] || [ "${OPT_LINUX}" != "${VER}" ]; then
  fail "packages/agent/package.json optionalDependencies @auto-ai/agent-linux-x64=${OPT_LINUX}，期望 ${AGENT_LINUX_VER}（agent-linux-x64/package.json）/ ${VER}"
else
  pass "optionalDependencies @auto-ai/agent-linux-x64=${OPT_LINUX} 与 agent-linux-x64/package.json 一致"
fi

# 3) bun.lock
bun_opt="$(grep -oE '"@auto-ai/agent-linux-x64"[[:space:]]*:[[:space:]]*"[^"]+"' bun.lock | sed -E 's/.*"([^"]+)"$/\1/' | sort -u | tr '\n' ' ' | sed 's/ $//')"
if [ "${bun_opt}" = "${VER}" ]; then
  pass "bun.lock @auto-ai/agent-linux-x64=${VER}"
else
  fail "bun.lock @auto-ai/agent-linux-x64=${bun_opt:-<missing>} != ${VER}"
fi
bun_versions="$(grep -E '^[[:space:]]+"version"[[:space:]]*:' bun.lock | sed -E 's/.*"version"[[:space:]]*:[[:space:]]*"([^"]+)".*/\1/' | sort | uniq -c | tr '\n' ' ' | sed 's/ $//')"
if [ "${bun_versions}" = "      3 ${VER}" ]; then
  pass "bun.lock 3 处 workspace version 均为 ${VER}"
else
  fail "bun.lock workspace version 异常：${bun_versions:-<none>}（期望 3 处 ${VER}）"
fi

# 4) Cargo.toml / Cargo.lock
cargo_toml="$(sed -nE 's/^version[[:space:]]*=[[:space:]]*"([^"]+)".*/\1/p' apps/runtime/Cargo.toml | head -1)"
if [ "${cargo_toml}" = "${VER}" ]; then
  pass "Cargo.toml version=${cargo_toml}"
else
  fail "Cargo.toml version=${cargo_toml:-<empty>} != ${VER}"
fi
cargo_lock="$(awk '/^name = "autoai-runtime"$/{getline; if ($0 ~ /^version = /) {gsub(/"/, "", $3); print $3; exit}}' apps/runtime/Cargo.lock)"
if [ "${cargo_lock}" = "${VER}" ]; then
  pass "Cargo.lock autoai-runtime version=${cargo_lock}"
else
  fail "Cargo.lock autoai-runtime version=${cargo_lock:-<empty>} != ${VER}"
fi

# 5) pubspec（X.Y.Z+N）
if grep -qE "^version:[[:space:]]+${VER}\+[0-9]+$" apps/mobile/pubspec.yaml; then
  pass "pubspec.yaml version=$(sed -nE 's/^version:[[:space:]]*//p' apps/mobile/pubspec.yaml | head -1)"
else
  fail "pubspec.yaml version 未钉到 ${VER}+N（$(grep -m1 '^version:' apps/mobile/pubspec.yaml)）"
fi

# 6) desk-worker
if grep -qE "const workerVersion = \"${VER}\"" apps/server/cmd/desk-worker/main.go; then
  pass "desk-worker workerVersion=${VER}"
else
  fail "desk-worker workerVersion 未钉到 ${VER}"
fi

# 7) Dockerfile / docker-compose 内置 runtime 默认版本
df_ver="$(sed -nE 's/^ARG[[:space:]]+RUNTIME_VERSION=([^[:space:]]+).*/\1/p' Dockerfile | head -1)"
if [ "${df_ver}" = "${VER}" ]; then
  pass "Dockerfile ARG RUNTIME_VERSION=${df_ver}"
else
  fail "Dockerfile ARG RUNTIME_VERSION=${df_ver:-<empty>} != ${VER}"
fi
dc_ver="$(sed -nE 's/.*AUTOBOT_RUNTIME_VERSION:-([^}]+)\}.*/\1/p' docker-compose.yml | head -1)"
if [ "${dc_ver}" = "${VER}" ]; then
  pass "docker-compose AUTOBOT_RUNTIME_VERSION 默认值=${dc_ver}"
else
  fail "docker-compose AUTOBOT_RUNTIME_VERSION 默认值=${dc_ver:-<empty>} != ${VER}"
fi

# 8) 旧版本号（同一发布线的上一个 tag）不得残留在非测试文件中
#    v2 预发布线只与 v2.* tag 比较，v0.2.x 只与 v0.* 比较（跨线版本号不构成"残留"）。
case "${VER}" in
  2.*) TAG_GLOB='v2.*'; EXCLUDES=(':!CHANGELOG.md' ':!CHANGELOG-v2.md' ':!docs/*') ;;
  *)   TAG_GLOB='v0.*'; EXCLUDES=(':!CHANGELOG.md') ;;
esac
PREV="$(git tag --list "${TAG_GLOB}" --sort=-v:refname | sed 's/^v//' | grep -vx "${VER}" | head -1)"
if [ -z "${PREV}" ]; then
  pass "无历史 ${TAG_GLOB} tag，跳过旧版本号扫描"
else
  allowed=0
  disallowed=0
  while IFS= read -r line; do
    [ -z "${line}" ] && continue
    path="${line%%:*}"
    case "${path}" in
      *_test.go|*.test.ts|*.test.tsx) allowed=$((allowed + 1)) ;;
      *)
        disallowed=$((disallowed + 1))
        [ "${disallowed}" -le 10 ] && echo "  leftover ${PREV}: ${line}" >&2
        ;;
    esac
  done <<EOF
$(git grep -nF "${PREV}" -- "${EXCLUDES[@]}" 2>/dev/null || true)
EOF
  if [ "${disallowed}" -eq 0 ]; then
    pass "旧版本号 ${PREV} 仅命中测试夹具 ${allowed} 处（非测试文件 0 处）"
  else
    fail "旧版本号 ${PREV} 仍残留于非测试文件 ${disallowed} 处（仅允许测试夹具）"
  fi
fi

if [ "${FAIL}" -ne 0 ]; then
  echo "== check-version-pins: FAIL ==" >&2
  exit 1
fi
echo "== check-version-pins: PASS =="
