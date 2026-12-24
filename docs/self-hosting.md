# autobot 自助部署与长期运维

> 面向希望把 autobot 长期跑在自己服务器上的用户。读完你可以完成：环境变量配置 → systemd 托管 → Nginx HTTPS 反代（含 WebSocket）→ 备份/升级/回滚 → 上线自检。
> 相关文档：[5 分钟上手](quickstart.md)、[发布与部署清单](release-checklist.md)、[常见问题](faq.md)、[模型配置](llm-config.md)、[密钥加密设计](llm-providers-secrets.md)。

## 1. 组件与目录建议

| 组件 | 说明 | 建议路径 |
|---|---|---|
| Go 网关 `agent-go` | HTTP API + 静态前端 + `/ws` 实时通道 | `/opt/autobot/dist/server/agent-go` |
| 前端静态文件 | `bun run build:web` 产物 | `/opt/autobot/dist/web` |
| 数据目录 | 工作区、插件、会话工作目录 | `/var/lib/autobot/agents` |
| 下载目录 | 上传/下载临时文件 | `/var/lib/autobot/download` |
| env 文件 | 仅 root / 运行用户可读 | `/etc/autobot/gateway.env`（`chmod 600`，`chown autobot:autobot`） |
| 日志 | 由 systemd/journald 或启动重定向收集 | `journalctl -u autobot-gateway` |
| PostgreSQL | 独立服务，仅监听本机 | `127.0.0.1:5432` 或 `15432` |

> 原则：**网关与数据库尽量同机、数据库只监听 `127.0.0.1`**；对外只暴露 Nginx 的 443。
> Linux 宿主最低建议 **Ubuntu 22.04 / glibc ≥ 2.35**：官方 CI 预编译 runtime 在 ubuntu-22.04 构建；24.04 构建的 binary 需要 GLIBC_2.38/2.39，无法在 22.04 运行。

### 1.1 三条部署路径怎么选

| 路径 | 适合场景 | 入口 | 需要 |
|---|---|---|---|
| Docker Compose 一键部署 | 本机/内网试用，或服务器已装 Docker（不污染宿主工具链） | [§4.4](#44-docker-compose-一键部署) | Docker 24+ / Compose v2，能拉 `postgres:17-alpine`、`oven/bun:1.4.5`、`golang:1.26`、`debian:bookworm-slim` |
| GitHub Release 产物手动部署 | 服务器没有 Go/Bun/Rust 编译链，追求最小依赖 | [§4.5](#45-从-github-release-下载预编译产物可选) | `curl`、`tar`、`sha256sum`，glibc ≥ 2.35 |
| 预构建容器镜像（GHCR） | 已装 Docker、想跳过构建与依赖安装；或离线环境用 Release 附带的镜像 tar | [§4.6](#46-用预构建镜像部署ghcr) | Docker 24+，能访问 `ghcr.io`（离线则用 `autobot-image-<version>.tar.gz`） |
| 源码构建 + systemd | 需要改代码/定制，长期主服务 | [§3](#3-systemd-unit-示例) + [§5.2](#52-升级) | Bun ≥ 1.4.5、Go 1.26+、PostgreSQL 14+（构建 runtime 还要 Rust 1.96+ 与 ALSA 头） |

`./scripts/quickstart.sh` 用一条命令完成「源码构建 + 本地 PostgreSQL + 后台网关」，只用于本机开发与体验：默认监听 `127.0.0.1:8765` 且开启 `WS_LOCAL_LOGIN=1`，**不要直接当生产部署**。换端口用 `WS_PORT=18765 ./scripts/quickstart.sh`（优先于 `.env` 里的 `WS_PORT`）。

## 2. 环境变量参考

> 下表只列变量名、用途与占位示例，**不要把真实密钥写进仓库、Issue 或聊天**。示例中的 `<...>` 都需替换为你自己的值。
> 实际变量以 `apps/server` 代码为准；未列出的可选变量可按需查阅源码。env 文件建议 `chmod 600`。

### 基础与网络

| 变量 | 用途 | 默认/示例占位 |
|---|---|---|
| `WS_LISTEN` | 网关监听地址 | `127.0.0.1`（由 Nginx 反代时保持本机） |
| `WS_PORT` | 网关监听端口 | `18080` |
| `WS_STATIC_DIR` | 前端静态目录 | `/opt/autobot/dist/web` |
| `WS_AGENTS_ROOT` | 助手工作区根目录 | `/var/lib/autobot/agents` |
| `WS_DOWNLOAD_DIR` | 下载/临时文件目录 | `/var/lib/autobot/download` |
| `AUTOAI_RUNTIME_ARTIFACTS` | runtime 制品目录（覆盖默认相对路径） | `/opt/autobot/runtime-artifacts` |
| `AUTH_PUBLIC_URL` | 对外访问地址（登录回跳、绝对链接） | `https://autobot.example.com` |
| `AUTOAI_HTTP_ORIGIN` | 允许的 Web 来源（CORS/Origin） | `https://autobot.example.com` |
| `WS_TLS` / `WS_TLS_CERT` / `WS_TLS_KEY` | 网关自身终止 TLS（通常交给 Nginx，置 `0`） | `0` / `<cert-path>` / `<key-path>` |
| `LOG_LEVEL` | 日志级别 | `info` |
| `DATABASE_URL` | PostgreSQL 连接串 | `postgres://<user>:<password>@127.0.0.1:15432/<db>?sslmode=disable` |

### 安全与登录

| 变量 | 用途 | 默认/示例占位 |
|---|---|---|
| `WS_LOCAL_LOGIN` | 开启零配置本地登录（`/api/auth/local/login`）；**仅本机开发/体验，生产必须关闭** | `0`（生产建议不设或 `0`） |
| `AUTOBOT_SECRET_KEY` | 模型服务商密钥的静态加密主密钥（AES-256-GCM）；**务必与数据库分开备份** | `<32 字节随机主密钥>`（建议用 `openssl rand -base64 32` 生成） |
| `AUTOBOT_SECRET_KEY_VERSION` | 主密钥版本号，用于轮换 | `1` |
| `AUTOBOT_SECRET_KEYS` | 旧版主密钥列表（轮换过渡期解密用） | `<旧版本=旧密钥,...>`（按实现格式填写） |
| `GOOGLE_*` / `OIDC_*` | Google / OIDC 登录配置（详见 `docs/google-login.md`、`docs/sso-oidc.md`） | `<client-id>` / `<client-secret>` 等 |
| `GOOGLE_ALLOWED_DOMAINS` / `GOOGLE_ALLOWED_EMAILS` | 可选：Google 账号白名单（逗号分隔，空 = 不限制；不匹配返回 403） | `example.com,partner.org` |
| `WS_CLOUD_DESKTOP` | 平台云桌面开关，`0` 关闭（不 seed、不调 Docker）；未设 = 开启 | `0`（正式环境推荐） |

### 模型（LLM_*，可选；数据库默认模型优先）

| 变量 | 用途 | 默认/示例占位 |
|---|---|---|
| `LLM_PROVIDER` | 协议类型 | `openai`（兼容 OpenAI 的接口） |
| `LLM_BASE_URL` | 模型服务 Base URL | `https://llm.example.com/v1` |
| `LLM_MODEL` | 默认模型名 | `<model-name>` |
| `LLM_API_KEY` | 模型服务 API Key | `<api-key>` |
| `LLM_AUTH_TOKEN` | 以 Bearer Token 方式鉴权时的 token（与 `LLM_API_KEY` 二选一） | `<auth-token>` |

> **已移除会话归档与模型设置（改由部署配置模型）**：v0.2.94 起模型设置页（`/settings/models`）与 `/api/llm/*` 管理接口已移除，模型通过上面的 `LLM_*` 环境变量（改后需重启网关）或 llm 插件提供；已有部署库中的默认服务商行仍被只读优先解析。环境变量里的密钥只放在 env 文件，**不要写进命令行参数或日志**。

## 3. systemd unit 示例

把下面保存为 `/etc/systemd/system/autobot-gateway.service`（按需调整路径与用户）：

```ini
[Unit]
Description=autobot gateway
After=network-online.target postgresql.service
Wants=network-online.target

[Service]
Type=simple
User=autobot
Group=autobot
WorkingDirectory=/opt/autobot
EnvironmentFile=/etc/autobot/gateway.env
ExecStart=/opt/autobot/dist/server/agent-go
Restart=on-failure
RestartSec=5
TimeoutStopSec=20

# 最小权限建议
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=strict
ProtectHome=true
ReadWritePaths=/var/lib/autobot
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectControlGroups=true
RestrictSUIDSGID=true
LockPersonality=true
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX
UMask=0077

[Install]
WantedBy=multi-user.target
```

启用与查看日志：

```bash
sudo useradd --system --home /var/lib/autobot --shell /usr/sbin/nologin autobot
sudo install -d -o autobot -g autobot -m 750 /opt/autobot /var/lib/autobot
sudo install -m 600 -o root -g root /dev/null /etc/autobot/gateway.env   # 填入环境变量后保持 600
sudo chown autobot:autobot /etc/autobot/gateway.env
sudo systemctl daemon-reload
sudo systemctl enable --now autobot-gateway
journalctl -u autobot-gateway -f
```

说明：若 gateway 需要把日志写文件、或 runtime 需要访问其它目录，请把对应路径加入 `ReadWritePaths`；不要为了省事直接 `ProtectSystem=false`。

## 4. Nginx 反向代理 + WebSocket + HTTPS 示例

```nginx
# /etc/nginx/conf.d/autobot.conf
map $http_upgrade $connection_upgrade {
    default upgrade;
    ''      close;
}

server {
    listen 80;
    server_name autobot.example.com;
    return 301 https://$host$request_uri;
}

server {
    listen 443 ssl http2;
    server_name autobot.example.com;

    ssl_certificate     /etc/letsencrypt/live/autobot.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/autobot.example.com/privkey.pem;
    # 其它 TLS 参数按你的 Nginx 基线配置

    client_max_body_size 64m;

    location / {
        proxy_pass http://127.0.0.1:18080;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;

        # WebSocket（/ws 与 runtime 设备通道）
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection $connection_upgrade;
        proxy_read_timeout 3600s;
        proxy_send_timeout 3600s;
        proxy_buffering off;
    }
}
```

检查并重载：`sudo nginx -t && sudo systemctl reload nginx`。
若使用 Cloudflare 等 CDN，请确认其 WebSocket 超时设置足够长；登录 Cookie 需保持 `Secure`/同源，不要把 `AUTOAI_HTTP_ORIGIN` 配成与对外域名不一致的值。

## 4.4 Docker Compose 一键部署

仓库根目录自带 `docker-compose.yml`（网关 + PostgreSQL 17）与一体化 `Dockerfile`（多阶段构建 Web + Go 网关，运行镜像 `debian:bookworm-slim`）。要求 Docker 24+ / Compose v2。

```bash
git clone https://github.com/songzhang-coder/autobot.git
cd autobot
git checkout v0.2.95            # 建议锁定 tag；也可省略以用 main

# 起服务：首次会拉基础镜像并构建，约 10 分钟；默认映射到 http://127.0.0.1:8765/
AUTOBOT_PORT=8765 docker compose -p autobot up --build -d

# 等就绪
docker compose -p autobot ps                    # autobot 显示 Up (healthy)，db healthy
curl -fsS http://127.0.0.1:8765/healthz | head -c 200

# 首次登录：compose 默认 WS_LOCAL_LOGIN=1（仅体验用）
#   浏览器打开 http://127.0.0.1:8765/ ，点「本地登录」
```

常用操作：

```bash
docker compose -p autobot logs -f autobot         # 跟踪网关日志
docker compose -p autobot down                    # 停止（保留数据卷 pgdata）
docker compose -p autobot down -v                 # 停止并删除数据卷（数据不可恢复）
docker compose -p autobot ps --format '{{.Name}} {{.Status}}'
```

**端口与环境变量**

| 项 | 位置 | 说明 |
|---|---|---|
| 映射端口 | compose 的 `AUTOBOT_PORT` | 只影响宿主端口，容器内固定 `8765`；被占用时换 `18765` 等空闲端口 |
| 数据库 | compose 的 `db` 服务 | 用户/库 `autoai`，数据卷 `pgdata`；生产请改 `POSTGRES_PASSWORD` 并只在内网使用 |
| 静态/数据目录 | `WS_STATIC_DIR=/app/dist/web`、`WS_AGENTS_ROOT=/app/.ws-agents` | 助手工作区在容器内，长期使用请给 `/app/.ws-agents` 挂卷 |
| 本地登录 | `WS_LOCAL_LOGIN: "1"` | **生产改成 `0`**，改用 Google/OIDC（见 [§2](#2-环境变量参考)） |
| 对外地址 | `AUTH_PUBLIC_URL` | 改成实际域名，否则登录回跳会用 `localhost` |
| 模型 | `LLM_*` 注释块 | v0.2.94 起模型设置页已移除，模型由部署配置（`LLM_*`）或 llm 插件提供 |
| 密钥 | `AUTOBOT_SECRET_KEY` 等 | 通过 `.env`（compose 自动读取）或 `environment:` 注入，**不要写进命令行** |

**备份 / 升级 / 回滚**

```bash
# 备份数据库（容器内 pg_dump，输出到宿主当前目录）
docker compose -p autobot exec -T db pg_dump -U autoai -Fc autoai > autobot-$(date +%F).dump
# 备份工作区数据卷（可选）
docker run --rm -v autobot_agents:/data -v "$PWD":/backup alpine \
  tar -czf /backup/agents-$(date +%F).tar.gz -C /data .

# 升级：切到新 tag 后重建（数据卷保持）
git fetch --tags && git checkout v0.2.95
AUTOBOT_PORT=8765 docker compose -p autobot up --build -d
curl -fsS http://127.0.0.1:8765/healthz >/dev/null && echo upgrade-ok

# 回滚：切回旧 tag 重建；若数据库结构已变更，用上面的 dump 恢复
git checkout v0.2.23
AUTOBOT_PORT=8765 docker compose -p autobot up --build -d
# docker compose -p autobot exec -T db pg_restore -U autoai -d autoai --clean < autobot-2026-12-19.dump
```

> 已实测（P23/P24，2026-12-19）：在打包机（CentOS 7 + Docker）`git clone` v0.2.22 后一次 `up --build -d` 构建成功，`/healthz` 七模块 ok、首页 sha256 与 Release 一致、登录周期通过、容器日志 0 条 ERROR；用完 `down -v` + `rmi` 清理。报告见仓库外 `/home/autoai/autobot-p23-docker-report.md`、`/home/autoai/autobot-p24-docker-report.md`。
> 受限网络拉不到基础镜像时：先 `docker pull postgres:17-alpine oven/bun:1.4.5 golang:1.26 debian:bookworm-slim`，若镜像站 DNS 不通就换可用的 registry 前缀再构建。

**容器镜像已发布（GHCR）**：发布 tag 时 CI 的 `docker-image` 工作流会构建仓库 `Dockerfile` 并推送 `ghcr.io/songzhang-coder/autobot`（`vX.Y.Z` / `X.Y.Z` / `latest`，`linux/amd64` + `linux/arm64`，镜像内置对应架构 runtime），同时把 `autobot-image-<version>.tar.gz` 与 `.sha256` 附到同一个 Release；工作流使用内置 `GITHUB_TOKEN`（`permissions: contents: read, packages: write`），不依赖个人 PAT。部署方式见 §4.6。

## 4.5 从 GitHub Release 下载预编译产物（可选）

不想在本机编译时，可直接从 [GitHub Releases](https://github.com/songzhang-coder/autobot/releases) 下载对应版本：

```bash
VER=0.2.95
BASE="https://github.com/songzhang-coder/autobot/releases/download/v${VER}"

mkdir -p /opt/autobot/dist/server /opt/autobot/dist/web /opt/autobot/.ws-agents/runtime-artifacts
curl -fL -o /opt/autobot/dist/server/agent-go              "${BASE}/autobot-server-linux-x64"
curl -fL -o /opt/autobot/.ws-agents/runtime-artifacts/autoai-runtime-linux-x64 "${BASE}/autoai-runtime-linux-x64"
curl -fL -o /opt/autobot/.ws-agents/runtime-artifacts/autoai-runtime-linux-x64.json "${BASE}/autoai-runtime-linux-x64.json"
curl -fL -o /tmp/autobot-web.tar.gz                        "${BASE}/autobot-web-${VER}.tar.gz"
curl -fL -o /tmp/SHA256SUMS.txt                            "${BASE}/SHA256SUMS.txt"

# 校验（在下载目录执行）
sha256sum -c /tmp/SHA256SUMS.txt

# runtime 二进制与同名清单单独再核对一次（Linux；macOS 用 shasum -a 256）
exp=$(sed -n 's/.*"sha256" *: *"\([0-9a-f]*\)".*/\1/p' /opt/autobot/.ws-agents/runtime-artifacts/autoai-runtime-linux-x64.json)
got=$(sha256sum /opt/autobot/.ws-agents/runtime-artifacts/autoai-runtime-linux-x64 | awk '{print $1}')
[ "$exp" = "$got" ] && echo 'runtime SHA256 OK'

# 发布资产不带可执行位，必须显式 chmod（实测踩坑：漏掉会 Permission denied）
chmod +x /opt/autobot/dist/server/agent-go
tar -xzf /tmp/autobot-web.tar.gz -C /opt/autobot/dist/web
```

- **放哪里**：`autobot-server-linux-x64` → `dist/server/agent-go`（重命名并 `chmod +x`）；`autobot-web-<version>.tar.gz` 解包到 `dist/web/`（tar 根目录即 `index.html`/`assets/`）；`autoai-runtime-linux-x64` → `.ws-agents/runtime-artifacts/autoai-runtime-linux-x64`；同名 `.json` 是版本/哈希清单，放在二进制旁边，**建议保留**（`/api/runtime/version`、`scripts/smoke.sh` 依赖它；缺失时可用 `bun run build:runtime` 重新生成）。
- 运行时制品目录也可由 `AUTOAI_RUNTIME_ARTIFACTS` 指向其它路径，保持文件名不变即可。
- **arm64 服务器**：Release 同时提供 `autoai-runtime-linux-arm64`（+`.json`），把上面的 `linux-x64` 换成 `linux-arm64` 即可；但 `autobot-server-linux-x64` 与 web 包是 amd64 构建的产物，**arm64 服务器请走 §4.4 Compose 自建镜像或 §4.6 预构建镜像**（镜像内按目标架构编译 server 并内置对应 runtime）。
- 维护者发布说明：tag push/手动触发的 CI `release-assets` 工作流会以固定工具链（Go 1.26.12 / Bun 1.4.5 / Rust 1.96.0）构建并上传 server、web、**五个平台**的 runtime（linux-x64 / linux-arm64 在 ubuntu-22.04 / ubuntu-22.04-arm 上构建以保持 glibc 2.35 兼容；另有 darwin-x64、darwin-arm64、windows-x64，各带 `.json` 清单）与 SHA256SUMS；发布标准即 CI 构建产物，部署后执行 `scripts/verify-release-assets.sh --tag vX.Y.Z` 硬校验 Release 资产 sha 与部署文件一致（不一致即失败）。
- 启动后执行 `scripts/smoke.sh`（参数见 §5.2）确认 `/healthz`、`/` 哈希与 runtime 版本；`SHA256SUMS.txt` 由 Release 正文/资产提供，下载后务必先校验。
- **升级/回滚（制品方式）**：升级前先按 §5.1 备份数据库、`dist/` 与 `gateway.env`；把上面五件资产换成新版本号重新下载校验 → `systemctl stop` → 替换 `dist/server/agent-go`（同目录临时文件 + `mv` 原子替换）、解包 `dist/web`、替换 runtime 两件 → `systemctl start` → `scripts/smoke.sh`。回滚即重新下载旧版本号产物替换，并用备份恢复数据库（若 schema 已变更）。

## 4.6 用预构建镜像部署（GHCR）

发布 tag 时 CI 会构建并推送容器镜像（`linux/amd64` + `linux/arm64` 多架构 manifest，**镜像内已内置对应架构的 runtime 制品**），**不需要本机 Docker 构建**：

```bash
# 公开镜像可直接拉取；如果提示 unauthorized，见本节末尾「包可见性」
docker pull ghcr.io/songzhang-coder/autobot:0.2.95
# 记录实际 digest（升级/回滚时可用 digest 精确锁定）
docker image inspect ghcr.io/songzhang-coder/autobot:0.2.95 --format '{{index .RepoDigests 0}}'
# 校验 manifest 与平台（GHCR 返回 OCI image index；Accept 必须含 application/vnd.oci.image.index.v1+json，只带 docker v2 会 404）
bash scripts/check-ghcr-image.sh --tag 0.2.95 --expect-platforms linux/amd64,linux/arm64
```

> 镜像 index 只应包含 `linux/amd64` + `linux/arm64`；`check-ghcr-image.sh` 会额外断言 manifest 中不含 buildx provenance 的 `unknown/unknown` 附属项，出现即失败。

`docker compose` 直接引用镜像（不 build）：

```yaml
services:
  autobot:
    image: ghcr.io/songzhang-coder/autobot:0.2.95
```

或一次性 `docker run`（含 PostgreSQL，够本机/小团队验证用）：

```bash
docker network create autobot-net 2>/dev/null || true
docker run -d --name autobot-db --network autobot-net \
  -e POSTGRES_USER=autoai -e POSTGRES_PASSWORD=autoai-dev -e POSTGRES_DB=autoai \
  -v autobot_pgdata:/var/lib/postgresql/data postgres:17-alpine
docker run -d --name autobot --network autobot-net -p 8765:8765 \
  -e DATABASE_URL='postgres://autoai:autoai-dev@autobot-db:5432/autoai?sslmode=disable' \
  -e WS_STATIC_DIR=/app/dist/web -e WS_AGENTS_ROOT=/app/.ws-agents \
  -e WS_PORT=8765 -e WS_LISTEN=0.0.0.0 -e AUTH_PUBLIC_URL=http://localhost:8765 \
  -e WS_LOCAL_LOGIN=1 \
  -v autobot_agents:/app/.ws-agents \
  ghcr.io/songzhang-coder/autobot:0.2.95
curl -fsS http://127.0.0.1:8765/healthz
```

- **首次登录**：镜像默认不带 Google/OIDC 凭据；上面的 `docker run` 示例已带 `-e WS_LOCAL_LOGIN=1`（照抄即可打开 `http://127.0.0.1:8765/` 点「本地登录」，或直接访问 `/api/auth/local/login`）。**对外部署务必把 `WS_LOCAL_LOGIN` 改成 `0`** 并配置 `GOOGLE_CLIENT_*` 或 `SSO_OIDC_*`。用 compose 的话见 [§4.4](#44-docker-compose-一键部署) 或根目录的 `docker-compose.ghcr.yml`（`docs/examples/compose.ghcr.yml` 为同内容副本）。
- **内置 runtime（开箱即用）**：镜像已带 `linux-x64` / `linux-arm64` 的 `autoai-runtime` 与 `.json` 清单（位于 `/app/.ws-agents/runtime-artifacts/`），`docker run` 后 `/api/runtime/version` 直接返回版本，可在「本机环境」新建会话，**无需**再执行 `bun run build:runtime` 或手工放制品。amd64 与 arm64 机器分别使用对应架构镜像（arm64 服务器 / Apple Silicon 原生运行；在 amd64 上跑 arm64 需 QEMU）。
- **模型**：可加 `-e LLM_PROVIDER=openai -e LLM_MODEL=... -e LLM_BASE_URL=... -e LLM_API_KEY=...`（v0.2.94 起模型设置页已移除，模型由部署配置或 llm 插件提供；改后需重启网关）。
- **升级/回滚**：把两处 `0.2.95` 换成新版本号 → `docker pull` → 重建容器（compose 用 `up -d`）；回滚换回旧 tag（或旧 digest）。
- **离线/内网**：每个 Release 附带 `autobot-image-<version>.tar.gz`（`docker save` 产物）与 `.sha256`；`sha256sum -c autobot-image-<version>.tar.gz.sha256` 校验后 `docker load -i autobot-image-<version>.tar.gz`，镜像名同为 `ghcr.io/songzhang-coder/autobot:<version>`。
- **包可见性**：GHCR 包**首次推送默认为私有**，匿名 `docker pull` 会返回 401。维护者在 GitHub「Packages → autobot → Package settings」把可见性改为 **Public** 后即可匿名拉取；在改之前请 `docker login ghcr.io -u <user> --password-stdin`（PAT 需 `read:packages`）或使用上面的离线 tar。发布与拉取都不依赖个人 PAT 的 `packages:write`：CI 用仓库内置 `GITHUB_TOKEN` 推送。

## 5. 备份、升级与回滚

### 5.1 备份（建议每日定时）

```bash
# 1) 数据库（把 <...> 换成你的连接串）
pg_dump --format=custom --file="/var/backups/autobot/autobot-$(date +%F).dump" \
  "postgres://<user>:<password>@127.0.0.1:15432/<db>?sslmode=disable"

# 2) 工作区/数据目录（建议停写或做快照；至少包含 agents 与必要上传）
tar -czf "/var/backups/autobot/data-$(date +%F).tar.gz" -C /var/lib/autobot agents

# 3) 部署工件与配置
tar -czf "/var/backups/autobot/dist-$(date +%F).tar.gz" -C /opt/autobot dist
# gateway.env 建议离线加密保存，不要与数据库备份放在同一台机器
```

要点：**`AUTOBOT_SECRET_KEY` / 旧密钥必须与数据库备份分开妥善保管**；丢失主密钥将无法解密已保存的服务商 Key。

### 5.2 升级

1. 先看 [docs/release-checklist.md](release-checklist.md)，记录当前版本与哈希（`scripts/smoke.sh` 会核对）。
2. 备份（见 5.1），尤其是数据库与 `gateway.env`。
3. 拉取/下载新版本并构建（或从 GitHub Releases 获取制品）：
   ```bash
   git fetch --tags && git checkout vX.Y.Z
   bun install --frozen-lockfile
   bun run build:web && bun run build:server
   # 需要时可重建 runtime：bun run build:runtime
   ```
4. 按备份→停止服务→替换 `dist/web`、`dist/server/agent-go`、runtime 制品→启动的顺序切换：
   ```bash
   sudo systemctl stop autobot-gateway
   # 替换 /opt/autobot/dist/... 与 runtime 制品（保持目录内临时文件+mv 原子替换）
   sudo systemctl start autobot-gateway
   ```
5. 线上只读自检（不写库、不登录、不重启）：
   ```bash
   scripts/smoke.sh --base-url https://autobot.example.com \
     --static-dir /opt/autobot/dist/web \
     --server-file /opt/autobot/dist/server/agent-go \
     --runtime-file /opt/autobot/runtime-artifacts/autoai-runtime-linux-x64 \
     --log /var/log/autobot/gateway.log --pidfile /run/autobot/gateway.pid
   ```
      若目录固定（部署目录含 `gateway.pid`、`logs/gateway.log`），也可直接用 `scripts/smoke.sh --deploy-dir /opt/autoai-deploy`；未传参时脚本只会自动发现 quickstart 的 `.autobot/` 或同盘 `../autoai-deploy`，找不到会以退出码 2 报中文错误，避免误读仓库旧默认路径。
   脚本化消费可加 `--json`：stdout 只输出一个 JSON（`ok/pass/fail/skip/checks`），错误走 stderr，退出码语义不变。例如：
   ```bash
   scripts/smoke.sh --deploy-dir /opt/autoai-deploy --json | jq -e '.ok and .fail == 0'
   ```
6. 浏览器核对 `/plugin` 深链、登录/登出周期；已移除的 `/settings/models` 应返回 404。

### 5.3 回滚

1. `sudo systemctl stop autobot-gateway`。
2. 用升级前的备份恢复数据库（`pg_restore`）、`dist/` 与 runtime 制品；恢复 `gateway.env`（若变更过）。
3. `sudo systemctl start autobot-gateway`，再跑一次 `scripts/smoke.sh` 确认 `/healthz`、`/` 哈希与 runtime 版本回到旧版本。
4. 需要回退源码时切回旧 tag 或 `git revert` 后按 [release-checklist.md](release-checklist.md) 重新发布。

> 面向团队的完整正式环境清单（只开 Google 登录、关闭平台云桌面、Caddy 反代、备份与升级）见 [production.md](production.md)。

## 6. 安全提示

- **`WS_LOCAL_LOGIN=1` 只用于本机体验**：任何能访问端口的人都能以本地用户进入；生产请关闭并使用 Google/OIDC 或反代认证。
- **密钥只放 env 文件**：`chmod 600`，不要进入仓库、命令行参数、日志或 Issue；`AUTOBOT_SECRET_KEY(_VERSION)` 与数据库分开备份。
- **日志不落密钥**：网关默认不回显模型 Key（接口只返回 `hasApiKey` 等布尔值）；排查时也不要 `cat` 或分享 `gateway.env`。
- **设备票据保密**：添加本机生成的一次性安装命令包含设备令牌，泄露后请重新生成；在已运行 AutoAI runtime 的机器上安装时保留 `--no-restart`，避免停掉自身 runtime。
- **网络暴露面最小化**：PostgreSQL 仅监听 `127.0.0.1`；网关监听 `127.0.0.1` 由 Nginx 终止 TLS；只开放 80/443。
- **定期巡检**：`scripts/smoke.sh` + 查看 `journalctl -u autobot-gateway` 的 ERROR 行 + 检查备份可恢复性。

## 7. 常见部署问题

| 现象 | 可能原因 | 处理 |
|---|---|---|
| `docker compose up --build` 卡在拉镜像 / 报 DNS | 内网镜像站不可达，或镜像站没有该 tag | 先 `docker pull` 四个基础镜像；换可用 registry 前缀；构建时保留 `--build` 但不要加 `# syntax=` 前端指令（本仓库 Dockerfile 已移除） |
| 构建镜像时提示「未能下载 runtime 制品」/ 镜像里没有 runtime | 离线或内网，且 `docker/runtime/<platform>/` 未预置；该版本 Release 尚未发布 | 有网时先 `bash scripts/fetch-runtime-for-docker.sh --version <版本>` 预置 `docker/runtime/<platform>/`，或手工把 `autoai-runtime-<platform>` 与 `.json` 放进去；也可把 `RUNTIME_VERSION` 指到已发布版本。CI 构建始终内置制品（`RUNTIME_REQUIRED=1`，缺制品直接失败） |
| 容器起来但一直 `unhealthy` | 数据库未就绪、端口被占、`WS_STATIC_DIR` 指错 | `docker compose logs autobot`；确认 `db` healthy；容器内固定 8765，宿主端口用 `AUTOBOT_PORT` 改 |
| Release 产物启动报 `Permission denied` | 资产不带可执行位 | `chmod +x dist/server/agent-go`（§4.5 已写明） |
| 网关启动即退出并提示模型配置无效 | 未配置默认模型/Key，或占位 Key | 配置 `LLM_*` 后重启（v0.2.94 起模型设置页已移除）；占位 Key 会走到上游 401 |
| `/healthz` 非 200 | 数据库连不上、端口占用、静态目录不存在 | 看 `journalctl -u autobot-gateway` 或 `docker compose logs` 启动日志 |
| 页面 401 / 登录后立刻跳回登录页 | Nginx 未转发 Cookie，`AUTH_PUBLIC_URL`/`AUTOAI_HTTP_ORIGIN` 与域名不一致，生产仍开 `WS_LOCAL_LOGIN` 且用错入口 | 统一对外域名与 Origin；生产关 `WS_LOCAL_LOGIN`，用 Google/OIDC |
| WebSocket 频繁断连 | 反代缺 `Upgrade`/`Connection`，或 `proxy_read_timeout` 太短 | 按 §4 配置；CDN 也要放长超时 |
| 「添加本机」提示 runtime 制品缺失 | `runtime-artifacts` 里没有 `autoai-runtime-<os>-<arch>` 与 `.json` | 从 Release 下载两件放到制品目录，或 `bun run build:runtime`；弹窗显示「已就绪」后再生成安装命令 |
| 添加本机后设备一直离线 | 安装命令未在该机执行、出站被拦、票据过期，或 runtime 连接串用了 `http://` | 在目标机查 runtime 进程与日志；连接地址必须是 `ws://`（`http://` 会报 `URL scheme not supported`）；票据过期就重新生成 |
| 在已有 runtime 的机器上装完自身 runtime 被停 | 安装脚本重启了被其它服务管理的 runtime | 安装命令保留 `--no-restart` |
| 创建助手接口 400 `workspaceDevice is required` | 直接调 `POST /api/bots` 时缺工作环境字段 | UI 里用「新建助手」下拉选工作环境；脚本调用必须带 `title` 与 `workspaceDevice` |
| 容器日志时间是 UTC、与本地差 8 小时 | 运行镜像默认 `TZ=UTC` | 给服务加 `TZ=Asia/Shanghai` 环境变量后重启；网关日志本身不依赖时区做判断 |

更多问题见 [docs/faq.md](faq.md)。
