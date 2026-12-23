# autobot 一体化镜像：多阶段构建 Web 工作台 + Go 网关 + 内置 linux runtime（PostgreSQL 由 compose 提供）。
# 不声明 `# syntax=` 前端指令：本文件未使用 BuildKit 专属语法，受限/内网镜像站下可避免拉取前端镜像元数据失败。
# 构建工具链版本需与 CI pin 一致（ci.yml / release-assets.yml 的 bun-version 与 package.json packageManager）。
#
# 多架构：buildx 传 --platform linux/amd64,linux/arm64 即可。
#   - Web / Go 构建阶段固定 --platform=$BUILDPLATFORM，用 GOOS/GOARCH 交叉编译，QEMU 只用于最终 debian 阶段；
#   - runtime 制品按目标架构放入 /app/.ws-agents/runtime-artifacts/（linux-x64 / linux-arm64）。
# 制品来源（按顺序）：
#   1) 构建上下文 docker/runtime/<platform>/autoai-runtime-<platform>[.json]（离线/可复现；脚本 scripts/fetch-runtime-for-docker.sh 可拉取）；
#   2) 缺省时从 GitHub Release 下载 autoai-runtime-<platform> 与同名 .json，并用清单里的 sha256 校验。
# 镜像内置 runtime 后，`docker run` 即可在「本机环境」新建会话，无需再执行 bun run build:runtime / 手工安装。

ARG RUNTIME_VERSION=2.0.0-alpha.6
ARG RUNTIME_BASE_URL=https://github.com/songzhang-coder/autobot/releases/download

FROM --platform=$BUILDPLATFORM oven/bun:1.4.5 AS webbuild
WORKDIR /src
COPY package.json bun.lock bunfig.toml tsconfig.json ./
COPY packages packages
COPY apps/web/package.json apps/web/
RUN bun install --frozen-lockfile
COPY scripts scripts
COPY apps/web apps/web
# 根 workspace 已安装全部依赖，容器内跳过 build-web.ts 的 apps/web 内层 bun install。
RUN AUTOBOT_BUILD_WEB_SKIP_INSTALL=1 bun run build:web

FROM --platform=$BUILDPLATFORM golang:1.26 AS serverbuild
ARG TARGETOS
ARG TARGETARCH
WORKDIR /src/apps/server
COPY apps/server/go.mod apps/server/go.sum ./
RUN go mod download
COPY apps/server ./
RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64} \
    go build -trimpath -ldflags "-s -w" -o /out/agent-go ./cmd/agent

FROM debian:bookworm-slim AS runtime
ARG TARGETARCH
# RUNTIME_VERSION 同时用于下载路径与清单版本校验（CI 传发布版本号）。
ARG RUNTIME_VERSION
ARG RUNTIME_BASE_URL
# 1 = 必须内置 runtime（CI 用，缺制品直接失败）；0 = 离线本地构建时允许降级为「不含 runtime」并打印提示。
ARG RUNTIME_REQUIRED=0
# libasound2：内置 runtime 二进制的动态依赖（ALSA），缺失时 runtime 无法启动。
RUN apt-get update \
  && apt-get install -y --no-install-recommends ca-certificates curl coreutils libasound2 \
  && rm -rf /var/lib/apt/lists/*
WORKDIR /app
COPY --from=serverbuild /out/agent-go /app/dist/server/agent-go
COPY --from=webbuild /src/dist/web /app/dist/web
# 分发物许可文书：LICENSE (MIT) 与 NOTICE（第三方署名/声明），随运行镜像分发。
COPY LICENSE NOTICE /app/
# 可选的本地制品（离线构建）；git 里只有 .gitkeep，CI/本地脚本会把对应架构的二进制放进该目录。
COPY docker/runtime/ /tmp/runtime-local/
RUN set -eux; \
    case "$TARGETARCH" in \
      amd64) PLATFORM=linux-x64 ;; \
      arm64) PLATFORM=linux-arm64 ;; \
      *) echo "unsupported TARGETARCH=$TARGETARCH (supported: amd64, arm64)" >&2; exit 1 ;; \
    esac; \
    ARTIFACT_DIR=/app/.ws-agents/runtime-artifacts; \
    BIN="autoai-runtime-${PLATFORM}"; \
    MANIFEST="$ARTIFACT_DIR/${BIN}.json"; \
    mkdir -p "$ARTIFACT_DIR"; \
    HAVE_RUNTIME=0; \
    if [ -f "/tmp/runtime-local/${PLATFORM}/${BIN}" ]; then \
      cp "/tmp/runtime-local/${PLATFORM}/${BIN}" "$ARTIFACT_DIR/${BIN}"; \
      if [ -f "/tmp/runtime-local/${PLATFORM}/${BIN}.json" ]; then \
        cp "/tmp/runtime-local/${PLATFORM}/${BIN}.json" "$MANIFEST"; \
      fi; \
      HAVE_RUNTIME=1; \
    else \
      BASE="${RUNTIME_BASE_URL%/}/v${RUNTIME_VERSION}"; \
      if curl -fsSL --retry 3 --retry-delay 2 -o "$ARTIFACT_DIR/${BIN}" "${BASE}/${BIN}" \
         && curl -fsSL --retry 3 --retry-delay 2 -o "$MANIFEST" "${BASE}/${BIN}.json"; then \
        HAVE_RUNTIME=1; \
      elif [ "$RUNTIME_REQUIRED" = "1" ]; then \
        echo "无法获取 runtime 制品 ${BASE}/${BIN}，且 RUNTIME_REQUIRED=1" >&2; \
        exit 1; \
      else \
        echo "WARN  未能下载 runtime 制品 ${BASE}/${BIN}（离线/版本未发布？），镜像将不含内置 runtime。" >&2; \
        echo "WARN  可执行 scripts/fetch-runtime-for-docker.sh --version <版本> 预置 docker/runtime/<platform>/ 后重建，或构建后在该机器上 bun run build:runtime。" >&2; \
        rm -f "$ARTIFACT_DIR/${BIN}" "$MANIFEST"; \
      fi; \
    fi; \
    if [ "$HAVE_RUNTIME" = "1" ]; then \
      chmod +x "$ARTIFACT_DIR/${BIN}"; \
      if [ ! -f "$MANIFEST" ]; then \
        echo "missing runtime manifest $MANIFEST (download/copy it next to the binary)" >&2; \
        exit 1; \
      fi; \
      SHA="$(sed -n 's/.*"sha256": *"\([0-9a-f]\{64\}\)".*/\1/p' "$MANIFEST" | head -1)"; \
      MANIFEST_VERSION="$(sed -n 's/.*"version": *"\([^"]*\)".*/\1/p' "$MANIFEST" | head -1)"; \
      if [ -z "$SHA" ]; then echo "no sha256 in $MANIFEST" >&2; exit 1; fi; \
      if [ -n "$RUNTIME_VERSION" ] && [ "$MANIFEST_VERSION" != "$RUNTIME_VERSION" ]; then \
        echo "runtime manifest version $MANIFEST_VERSION != image RUNTIME_VERSION $RUNTIME_VERSION" >&2; \
        exit 1; \
      fi; \
      echo "$SHA  $ARTIFACT_DIR/${BIN}" | sha256sum -c -; \
    fi; \
        rm -rf /tmp/runtime-local; \
    ls -l "$ARTIFACT_DIR"
# 容器没有 systemd，/etc/machine-id 往往缺失；入口脚本补齐它，让「添加本机」的 runtime 能算出 deviceId。
COPY docker/entrypoint.sh /usr/local/bin/autobot-entrypoint
RUN chmod +x /usr/local/bin/autobot-entrypoint
ENV WS_STATIC_DIR=/app/dist/web \
    WS_AGENTS_ROOT=/app/.ws-agents \
    WS_PORT=8765 \
    WS_LISTEN=0.0.0.0 \
    AUTOAI_RUNTIME_ARTIFACTS=/app/.ws-agents/runtime-artifacts
EXPOSE 8765
ENTRYPOINT ["/usr/local/bin/autobot-entrypoint"]
CMD ["/app/dist/server/agent-go"]
