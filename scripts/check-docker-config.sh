#!/usr/bin/env bash
# 静态校验 Docker 构建配置与 CI 工具链版本一致（无需 docker daemon）。
# 校验项：
#   1. Dockerfile 不声明 `# syntax=` 前端指令（受限镜像站会因前端镜像元数据校验失败而卡住）
#   2. Dockerfile webbuild 阶段 COPY scripts（build:web 需要 scripts/build-web.ts）
#   3. Dockerfile 的 oven/bun 版本 == package.json packageManager == ci.yml/release-assets.yml 的 bun-version
#   4. Dockerfile 用 AUTOBOT_BUILD_WEB_SKIP_INSTALL=1 调 build:web（根 workspace 已安装依赖）
#   5. docker-image.yml 的权限、GITHUB_TOKEN 登录与三个 tag
#   6. 自托管文档是否给出可直接复制的 GHCR 拉取命令（中英）
#   7. Dockerfile 是否内置 runtime（RUNTIME_VERSION / runtime-artifacts / arm64 映射 / docker/runtime 上下文 / libasound2 依赖 / 入口补 machine-id）
#   8. docker-image.yml 是否多架构（linux/amd64,linux/arm64 + arm runner + runtime 制品下载），且关闭 buildx provenance（index 不含 unknown/unknown）
#   9. GHCR 校验脚本可执行且语法正确（manifest 必须带 OCI Accept 头，并断言无 unknown 平台）
#  10. 自托管文档中英是否写明 OCI Accept 头与「index 只应含 amd64/arm64」
#  11. 有 docker compose 时校验 compose 文件语法（docker-compose.yml / docker-compose.ghcr.yml）
#  12. 根 docker-compose.ghcr.yml 与 docs/examples/compose.ghcr.yml 为同源副本（默认 v0.2.100、关键字段一致、两文件无 build）
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

fail=0
pass() { echo "PASS  $*"; }
bad() { echo "FAIL  $*" >&2; fail=1; }

# 1) 无 # syntax=
if grep -qE '^[[:space:]]*#[[:space:]]*syntax=' Dockerfile; then
  bad "Dockerfile 仍声明 # syntax= 前端指令"
else
  pass "Dockerfile 无 # syntax= 前端指令"
fi

# 2) COPY scripts scripts
if grep -qE '^COPY[[:space:]]+scripts[[:space:]]+scripts[[:space:]]*$' Dockerfile; then
  pass "Dockerfile 含 COPY scripts scripts"
else
  bad "Dockerfile 缺少 COPY scripts scripts"
fi

# 3) bun 版本一致
docker_bun="$(sed -nE 's/^FROM[[:space:]]+(--platform=[^[:space:]]+[[:space:]]+)?oven\/bun:([0-9][0-9A-Za-z._-]*)[[:space:]]+AS[[:space:]]+webbuild.*/\2/p' Dockerfile | head -1)"
pkg_bun="$(sed -nE 's/.*"packageManager"[[:space:]]*:[[:space:]]*"bun@([^"]+)".*/\1/p' package.json | head -1)"
ci_buns="$(grep -hE '^[[:space:]]*bun-version:' .github/workflows/ci.yml .github/workflows/release-assets.yml | sed -E 's/.*bun-version:[[:space:]]*//' | tr -d '\r' | sort -u)"
if [ -z "$docker_bun" ]; then
  bad "Dockerfile 未找到 FROM oven/bun:<ver> AS webbuild"
elif [ "$docker_bun" != "$pkg_bun" ]; then
  bad "Dockerfile bun=$docker_bun 与 package.json packageManager=$pkg_bun 不一致"
else
  mismatch=0
  while IFS= read -r v; do
    [ -z "$v" ] && continue
    if [ "$v" != "$docker_bun" ]; then
      bad "workflow bun-version=$v 与 Dockerfile=$docker_bun 不一致"
      mismatch=1
    fi
  done <<< "$ci_buns"
  [ "$mismatch" -eq 0 ] && pass "bun 版本一致：Dockerfile=$docker_bun packageManager=$pkg_bun CI=$(echo "$ci_buns" | tr '\n' ' ' | sed 's/ $//')"
fi

# 4) Dockerfile 跳过内层 install
if grep -qE 'AUTOBOT_BUILD_WEB_SKIP_INSTALL=1[[:space:]]+bun[[:space:]]+run[[:space:]]+build:web' Dockerfile; then
  pass "Dockerfile 以 AUTOBOT_BUILD_WEB_SKIP_INSTALL=1 调用 build:web"
else
  bad "Dockerfile 未以 AUTOBOT_BUILD_WEB_SKIP_INSTALL=1 调用 build:web"
fi

# 5) GHCR 镜像发布工作流（docker-image.yml）关键约束：权限、登录用内置 GITHUB_TOKEN、推送三个 tag
IMAGE_WF=".github/workflows/docker-image.yml"
if [ ! -f "$IMAGE_WF" ]; then
  bad "缺少 $IMAGE_WF（GitHub Release 需发布容器镜像）"
else
  missing=0
  grep -qE '^[[:space:]]+packages:[[:space:]]+write' "$IMAGE_WF" || { bad "$IMAGE_WF 未声明 packages: write"; missing=1; }
  grep -qE '^[[:space:]]+contents:[[:space:]]+write' "$IMAGE_WF" || { bad "$IMAGE_WF 未声明 contents: write（上传镜像归档到 Release）"; missing=1; }
  grep -qE 'password:[[:space:]]*\$\{\{[[:space:]]*secrets\.GITHUB_TOKEN[[:space:]]*\}\}' "$IMAGE_WF" || { bad "$IMAGE_WF 未用 secrets.GITHUB_TOKEN 登录 registry"; missing=1; }
  grep -q 'ghcr.io/\${{ github.repository }}:\${{ steps.meta.outputs.tag }}' "$IMAGE_WF" || { bad "$IMAGE_WF 未推送 vX.Y.Z tag"; missing=1; }
  grep -q 'ghcr.io/\${{ github.repository }}:\${{ steps.meta.outputs.version }}' "$IMAGE_WF" || { bad "$IMAGE_WF 未推送 X.Y.Z tag"; missing=1; }
  grep -q 'ghcr.io/\${{ github.repository }}:latest' "$IMAGE_WF" || { bad "$IMAGE_WF 未推送 latest tag"; missing=1; }
  [ "$missing" -eq 0 ] && pass "docker-image.yml 权限（packages/contents write）、GITHUB_TOKEN 登录与 vX.Y.Z/X.Y.Z/latest 三 tag 齐备"
fi

# 6) 自托管文档必须给出可直接复制的 GHCR 拉取命令（中英各一份）
for doc in docs/self-hosting.md docs/self-hosting.en.md; do
  if [ ! -f "$doc" ]; then
    bad "缺少 $doc"
  elif grep -q 'docker pull ghcr.io/songzhang-coder/autobot' "$doc"; then
    pass "$doc 含 GHCR 拉取命令"
  else
    bad "$doc 未给出 docker pull ghcr.io/songzhang-coder/autobot（用户按文档可直接复制）"
  fi
done

# 7) Dockerfile 内置 runtime（开箱即用）
missing=0
grep -qE '^ARG[[:space:]]+RUNTIME_VERSION=' Dockerfile || { bad "Dockerfile 缺少 ARG RUNTIME_VERSION（内置 runtime 版本）"; missing=1; }
grep -q '/app/.ws-agents/runtime-artifacts' Dockerfile || { bad "Dockerfile 未把 runtime 放到 /app/.ws-agents/runtime-artifacts"; missing=1; }
grep -q 'arm64) PLATFORM=linux-arm64' Dockerfile || { bad "Dockerfile 未映射 arm64 → linux-arm64 制品"; missing=1; }
grep -q 'COPY docker/runtime/ /tmp/runtime-local/' Dockerfile || { bad "Dockerfile 未 COPY docker/runtime/ 本地制品目录"; missing=1; }
grep -qE 'apt-get[[:space:]]+install.*libasound2' Dockerfile || { bad "Dockerfile 未安装 libasound2（内置 runtime 二进制的 ALSA 依赖，缺失时 runtime 起不来）"; missing=1; }
[ -x docker/entrypoint.sh ] || { bad "docker/entrypoint.sh 缺失或不可执行（容器补 machine-id）"; missing=1; }
grep -q 'COPY docker/entrypoint.sh /usr/local/bin/autobot-entrypoint' Dockerfile || { bad "Dockerfile 未安装 docker/entrypoint.sh"; missing=1; }
grep -qE '^ENTRYPOINT[[:space:]]+\["/usr/local/bin/autobot-entrypoint"\]' Dockerfile || { bad "Dockerfile 未设置 entrypoint（容器内缺 machine-id 会导致 runtime 起不来）"; missing=1; }
[ "$missing" -eq 0 ] && pass "Dockerfile 内置 runtime（RUNTIME_VERSION、runtime-artifacts、arm64 映射、docker/runtime 上下文、libasound2、入口补 machine-id）"

# 8) docker-image.yml 多架构与 runtime 制品
missing=0
grep -q 'platforms: linux/amd64,linux/arm64' "$IMAGE_WF" || { bad "$IMAGE_WF 未构建 linux/amd64,linux/arm64 多架构"; missing=1; }
grep -q 'runs-on: ubuntu-22.04-arm' "$IMAGE_WF" || { bad "$IMAGE_WF 未使用 ubuntu-22.04-arm 原生构建 arm64 runtime"; missing=1; }
grep -q 'name: runtime-\${{ matrix.platform }}' "$IMAGE_WF" || { bad "$IMAGE_WF 未上传各平台 runtime 制品"; missing=1; }
grep -qE 'download-artifact@v(4|8)\b' "$IMAGE_WF" || { bad "$IMAGE_WF 未下载 runtime 制品到 docker/runtime"; missing=1; }
grep -qE 'download-artifact@v(4|8)\b' .github/workflows/release-assets.yml || { bad ".github/workflows/release-assets.yml 未下载构建产物"; missing=1; }
grep -qE '^[[:space:]]+provenance:[[:space:]]+false' "$IMAGE_WF" || { bad "$IMAGE_WF 未设置 provenance: false（index 会含 unknown/unknown 附属 manifest）"; missing=1; }
[ "$missing" -eq 0 ] && pass "docker-image.yml 多架构（amd64/arm64 + arm64 原生 runtime + 制品注入 + provenance: false）"

# 9) GHCR 校验脚本（manifest 必须带 OCI Accept 头）
missing=0
for script in scripts/check-ghcr-image.sh scripts/fetch-runtime-for-docker.sh; do
  if [ ! -f "$script" ]; then
    bad "缺少 $script"
    missing=1
  elif [ ! -x "$script" ]; then
    bad "$script 不可执行"
    missing=1
  elif ! bash -n "$script"; then
    bad "$script 语法错误"
    missing=1
  fi
done
grep -q 'application/vnd.oci.image.index.v1+json' scripts/check-ghcr-image.sh || { bad "scripts/check-ghcr-image.sh 未带 OCI image index Accept 头"; missing=1; }
grep -q "unknown/unknown\|无 unknown 平台" scripts/check-ghcr-image.sh || { bad "scripts/check-ghcr-image.sh 未断言无 unknown 平台"; missing=1; }
[ "$missing" -eq 0 ] && pass "GHCR 校验脚本可执行且带 OCI Accept 头、断言无 unknown 平台（check-ghcr-image.sh / fetch-runtime-for-docker.sh）"

# 10) 文档写明 OCI Accept 头（只带 docker v2 会 404）
for doc in docs/self-hosting.md docs/self-hosting.en.md; do
  if grep -q 'application/vnd.oci.image.index.v1+json' "$doc"; then
    pass "$doc 写明 GHCR manifest 需带 OCI Accept 头"
  else
    bad "$doc 未写明 GHCR manifest 的 OCI Accept 头（只带 docker v2 会 404）"
  fi
done

# 11) compose 语法（docker 可用时；只做客户端 config 解析，不启动容器）
if command -v docker >/dev/null 2>&1 && docker compose version >/dev/null 2>&1; then
  for compose_file in docker-compose.yml docker-compose.ghcr.yml; do
    if [ ! -f "$compose_file" ]; then
      bad "缺少 $compose_file"
    elif docker compose -f "$compose_file" config >/dev/null 2>&1; then
      pass "docker compose -f $compose_file config 通过"
    else
      bad "docker compose -f $compose_file config 失败"
    fi
  done
else
  echo "SKIP  docker compose 不可用（跳过 compose 语法校验）"
fi

# 12) P99-1：docs/examples/compose.ghcr.yml 与根 docker-compose.ghcr.yml 同源（只拉镜像，默认稳定版 v0.2.100）
GHCR_COMPOSE="docker-compose.ghcr.yml"
EXAMPLES_COMPOSE="docs/examples/compose.ghcr.yml"
missing=0
for f in "$GHCR_COMPOSE" "$EXAMPLES_COMPOSE"; do
  [ -f "$f" ] || { bad "缺少 $f（GHCR Compose 入口/同源副本）"; missing=1; }
done
if [ "$missing" -eq 0 ]; then
  cmp -s "$GHCR_COMPOSE" "$EXAMPLES_COMPOSE" || { bad "$EXAMPLES_COMPOSE 与 $GHCR_COMPOSE 内容不一致（应为同源副本）"; missing=1; }
  for needle in 'ghcr.io/songzhang-coder/autobot:${AUTOBOT_VERSION:-v0.2.100}' '${AUTOBOT_PORT:-8765}:8765' 'DATABASE_URL: postgres://autoai:autoai-dev@db:5432/autoai?sslmode=disable' 'WS_LOCAL_LOGIN: "1"' '本机体验' 'pg_isready -U autoai -d autoai' 'curl -fsS http://127.0.0.1:8765/healthz' 'pgdata:/var/lib/postgresql/data' 'LOG_LEVEL: info'; do
    grep -qF "$needle" "$GHCR_COMPOSE" || { bad "$GHCR_COMPOSE 缺少关键字段：$needle"; missing=1; }
    grep -qF "$needle" "$EXAMPLES_COMPOSE" || { bad "$EXAMPLES_COMPOSE 缺少关键字段：$needle"; missing=1; }
  done
  for f in "$GHCR_COMPOSE" "$EXAMPLES_COMPOSE"; do
    if grep -qE '^[[:space:]]+build:' "$f"; then
      bad "$f 不应含 build:（只拉镜像）"
      missing=1
    fi
  done
  [ "$missing" -eq 0 ] && pass "$EXAMPLES_COMPOSE 与 $GHCR_COMPOSE 同源（默认 tag v0.2.100、端口/环境变量/卷/健康检查一致、无 build）"
fi

echo "== check-docker-config: fail=$fail =="
exit "$fail"
