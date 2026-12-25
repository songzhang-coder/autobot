# autobot 5 分钟上手指南

目标：从零到「在浏览器里给助手发一条消息并收到回复」，**大约 5 分钟**。

> 需要 Bun ≥ 1.4.5、Go 1.26+、PostgreSQL 14+（`scripts/quickstart.sh` 会检查前两者与数据库）。构建本机 runtime 还需要 Rust 1.96+ 与 ALSA 开发头（见 [README](../README.md#环境要求)）。

## 0. 准备

```bash
git clone https://github.com/songzhang-coder/autobot.git
cd autobot
```

## 1. 起服务（选一种）

### 方式 A：一键脚本（推荐）

```bash
./scripts/quickstart.sh
```

脚本会：检查依赖 → 初始化 `.env`（已存在则不覆盖）→ 启动脚本自管的本地 PostgreSQL → 按需构建 web / server / runtime → 后台启动网关，并在结尾打印访问地址与下一步。

- 只想看会做什么：`./scripts/quickstart.sh --dry-run`
- 暂时不构建 runtime：`--no-runtime`（后续可在本机重新执行 `bun run build:runtime`）
- 全部选项：`--help`

> 脚本只管理自己启动的进程（PID / 日志在 `.autobot/`），不会停止或修改其它服务。**不要**在共享机器上执行会停掉既有 runtime 的安装脚本。

#### 没有 Rust（cargo）也能先跑

`quickstart.sh` 在 PATH 里找不到 `cargo` 时**不会直接报错退出**：它会跳过 `autoai-runtime` 构建（网关与 Web 工作台照常起来），并打印从 GitHub Release 下载预编译 runtime 的两文件命令与 SHA256 校验命令。只有「添加本机」需要 runtime，所以先跑通网关、之后再补 runtime 也来得及。

```bash
# 网关与 Web 先跑起来（没有 cargo 时脚本会自己走到这一步）
./scripts/quickstart.sh

# 或显式跳过 runtime 构建
./scripts/quickstart.sh --no-runtime

# 稍后补 runtime：下载与当前网关同版本的两文件（版本取仓库 package.json 的 version）
VER=$(sed -n 's/^[[:space:]]*"version": *"\([^"]*\)".*/\1/p' package.json | head -n 1)
BASE="https://github.com/songzhang-coder/autobot/releases/download/v${VER}"
mkdir -p .ws-agents/runtime-artifacts && cd .ws-agents/runtime-artifacts
curl -fsSLO "${BASE}/autoai-runtime-linux-x64"
curl -fsSLO "${BASE}/autoai-runtime-linux-x64.json"

# 校验（macOS 用 shasum -a 256）
exp=$(sed -n 's/.*"sha256" *: *"\([0-9a-f]*\)".*/\1/p' autoai-runtime-linux-x64.json)
got=$(sha256sum autoai-runtime-linux-x64 | awk '{print $1}')
[ "$exp" = "$got" ] && echo 'SHA256 OK'
chmod +x autoai-runtime-linux-x64
./autoai-runtime-linux-x64 --version   # 验证可执行
```

> 稳定版 Release 的资产含 5 平台 runtime（`linux-x64` / `linux-arm64` / `darwin-x64` / `darwin-arm64` / `windows-x64.exe`，各带 `.json` 清单；以 [Release 资产清单](https://github.com/songzhang-coder/autobot/releases) 为准）。若某次 Release 的 `curl` 返回 404，说明该次未附对应平台资产：此时安装 Rust 1.96+ 后重跑 `./scripts/quickstart.sh` 本机编译，或先 `--no-runtime` 在「添加环境」里用另一台机器 / SSH 环境。没有 runtime 时「添加本机」会 404，这是预期行为，不代表网关不可用。

### 方式 B：Docker Compose

```bash
docker compose up --build
```

已有预构建镜像时可不构建（默认稳定版 v0.2.102，`linux/amd64` + `linux/arm64`，镜像内置 runtime）：

```bash
docker compose -f docker-compose.ghcr.yml up -d
# 覆盖镜像 tag（跟随最新发布或固定版本）
AUTOBOT_VERSION=latest docker compose -f docker-compose.ghcr.yml up -d
```

`docker-compose.ghcr.yml` 与 `docs/examples/compose.ghcr.yml` 为同内容副本（同源），只拉镜像不本地构建；详见 [self-hosting.md §4.6 用预构建镜像部署（GHCR）](self-hosting.md#46-用预构建镜像部署ghcr)。

打开 `http://127.0.0.1:8765/`。Compose 里的 `WS_LOCAL_LOGIN=1` 仅用于本机体验，**不要**把该配置暴露到公网或用于生产。

构建工具链与 CI 对齐：`Dockerfile` 的 `oven/bun:<版本>` 与 `package.json` 的 `packageManager`、workflow 的 `bun-version` 必须一致（当前 1.4.5），可用 `bash scripts/check-docker-config.sh` 自检；容器内已做 workspace 级 `bun install`，`build:web` 通过 `AUTOBOT_BUILD_WEB_SKIP_INSTALL=1` 跳过内层安装。

长期跑 Compose 的端口、环境变量、备份/升级/回滚与常见问题见 [self-hosting.md §4.4 Docker Compose 一键部署](self-hosting.md#44-docker-compose-一键部署)：宿主机端口用 `AUTOBOT_PORT` 改（容器内固定 8765），生产环境关掉 `WS_LOCAL_LOGIN`。

### 方式 C：手动

```bash
bun install
cp env.example .env          # 按需修改 DATABASE_URL 与 LLM_*
createdb autoai
bun run build:web
bun run build:server
bun run build:runtime        # 需要「添加本机」时
set -a && source .env && set +a
./dist/server/agent-go       # 默认 8765
```

### 方式 D：下载预编译产物（Release，约 1 分钟）

不想本地编译时可从 [GitHub Releases](https://github.com/songzhang-coder/autobot/releases) 直接下载当前版本 `vX.Y.Z` 的产物：

```bash
VER=0.2.102
BASE="https://github.com/songzhang-coder/autobot/releases/download/v${VER}"
curl -fL -O "${BASE}/SHA256SUMS.txt"
curl -fL -O "${BASE}/autobot-server-linux-x64"
curl -fL -O "${BASE}/autobot-web-${VER}.tar.gz"
curl -fL -O "${BASE}/autoai-runtime-linux-x64"
curl -fL -O "${BASE}/autoai-runtime-linux-x64.json"
sha256sum -c SHA256SUMS.txt               # 先校验，全部 OK 再继续

# runtime 二进制与同名 .json 再核对一次（Linux；macOS 用 shasum -a 256）
exp=$(sed -n 's/.*"sha256" *: *"\([0-9a-f]*\)".*/\1/p' autoai-runtime-linux-x64.json)
got=$(sha256sum autoai-runtime-linux-x64 | awk '{print $1}')
[ "$exp" = "$got" ] && echo 'runtime SHA256 OK'

mkdir -p dist/server dist/web .ws-agents/runtime-artifacts
mv autobot-server-linux-x64 dist/server/agent-go && chmod +x dist/server/agent-go
tar -xzf "autobot-web-${VER}.tar.gz" -C dist/web
mv autoai-runtime-linux-x64 .ws-agents/runtime-artifacts/autoai-runtime-linux-x64
mv autoai-runtime-linux-x64.json .ws-agents/runtime-artifacts/autoai-runtime-linux-x64.json
```

然后按「方式 C」准备 `.env` 并启动 `./dist/server/agent-go`（默认 8765），后续登录/模型/添加本机步骤相同。详细放置说明与校验见 [self-hosting.md](self-hosting.md#45-从-github-release-下载预编译产物可选)。

## 2. 登录

浏览器打开 `http://127.0.0.1:8765/`。

![登录页（本地登录）](images/login.png)

- 本机开发：`.env` 里设 `WS_LOCAL_LOGIN=1` 后重启网关，登录页会出现 **本地登录（仅本机开发）**；也可以直接访问 `/api/auth/local/login`。
- 团队/生产：配置 Google（`GOOGLE_CLIENT_*`，见 [google-login.md](google-login.md)）或企业 OIDC（见 [sso-oidc.md](sso-oidc.md)）。

登出后再次本地登录也可直接进入——网关会幂等重建 `local-dev` 会话，无需重启（v0.2.7 起）。

## 3. 配置模型（约 1 分钟）

> **已移除会话归档与模型设置（改由部署配置模型）**：v0.2.94 起不再有模型设置页（`/settings/models`）与 `/api/llm/providers`、`/api/llm/status`；模型改由部署配置（`LLM_*` 环境变量）或 llm 插件提供。

助手要回复消息，必须先有可用模型：

**环境变量**：在 `.env` 中填写 `LLM_PROVIDER`、`LLM_MODEL`、`LLM_BASE_URL`、`LLM_API_KEY`（`cursor` 协议不需要 Base URL / Key），然后重启网关。

- 也可以配置插件商店后用 llm 插件（LLM Switch）添加服务商，再在助手设置的「主 bot 模型」中选择。
- 完全没有模型时，输入框上方会出现「尚未配置默认模型：现在发送会失败」提示条，首轮也会提示「未配置模型…」；在部署配置中补好 `LLM_*` 并重启网关后提示条自动消失。

## 4. 添加本机工作环境（约 1 分钟）

Agent 需要一台能执行命令的机器（本机或 SSH 主机）：

![新建助手弹窗点「添加本机」：工作环境区域列出 Windows / macOS / Linux 安装命令（一次性令牌已打码为 token=<redacted>）](images/add-local-workspace.png)

1. 在空工作台点 **「新建助手」**，在弹窗的工作环境区域点 **「添加本机」**（已有助手时：助手设置 →「插件设置」→「远控」→「添加环境」→「添加本机」，或在助手设置 →「工作环境」里添加）。弹窗会先只读检查当前平台的 runtime 制品，显示「正在检查 / 已就绪（含版本）/ 缺失」；缺失时先按提示运行 `bun run build:runtime`，或从 [GitHub Release](https://github.com/songzhang-coder/autobot/releases) 下载 `autoai-runtime-<os>-<arch>` 与同名 `.json` 放到制品目录，制品就绪后才会生成安装命令。
2. 在**目标机器**上执行页面给出的安装命令（Linux / macOS / Windows 各有对应命令）。若该机器已装有被其它服务管理的 runtime，命令里请保留 `--no-restart`，避免中断既有运行。
3. 在目标机执行生成的安装命令后，回到「新建助手」弹窗点「刷新」，工作环境下拉框出现该设备并显示在线后即可完成新建。
4. 等待该机器显示「在线 / 工作区可用」；一直离线时见 [常见问题](#常见问题) 与 [faq.md](faq.md)。

## 5. 新建助手并发送第一条消息（约 1 分钟）

1. 空工作台点「新建助手」。
2. 选择刚添加的工作环境，填写名称/岗位职责（可留默认），模型选择默认服务商。
3. 打开该助手，输入一句话（例如「用三句话介绍你自己」）发送。
4. 首次回合会创建会话并调用模型；看到流式回复即表示整条链路打通。

## 常见问题

| 现象 | 处理 |
|---|---|
| 助手回复「未配置模型」 | 回到第 3 步配置服务商或 `LLM_*`；环境变量需重启网关。 |
| 登录页没有「本地登录」 | `.env` 里 `WS_LOCAL_LOGIN=1` 后重启网关；生产环境请改用 Google/OIDC。 |
| 「添加本机」后环境一直离线 | 在目标机检查 runtime 进程与网络出站，确认安装命令在该机器完整执行、未被防火墙拦截，票据过期则重新生成安装命令；上线后在工作环境下拉框点「刷新」。 |
| 端口 8765 被占用 | 设 `AUTOBOT_PORT`（Docker）或 `WS_LISTEN`/端口相关 env；或先释放端口。 |
| 构建 runtime 失败 | 检查 Rust ≥ 1.96、`build-essential`、`pkg-config`、`libasound2-dev`；运行预编译 runtime 需 glibc ≥ 2.35（Ubuntu 22.04+）。 |
| 「添加本机」提示 runtime 制品缺失 | 先在仓库根执行 `bun run build:runtime`（生成 `autoai-runtime-<os>-<arch>` 与 `.json`），或从 GitHub Release 下载同名两文件放入 `{WS_AGENTS_ROOT}/runtime-artifacts`；弹窗显示「已就绪」后重新点「添加本机」。 |

## 下一步

- 模型与密钥（历史说明，已移除页面/接口）：[llm-config.md](llm-config.md)、[llm-providers-secrets.md](llm-providers-secrets.md)
- 架构与协议：[architecture.md](architecture.md)、[ws-v4-protocol.md](ws-v4-protocol.md)
- 运行时与远程执行：[runtime-host.md](runtime-host.md)、[remote-control-v2.md](remote-control-v2.md)
- 路线图与参与方式：[roadmap.md](roadmap.md)、[CONTRIBUTING.md](../CONTRIBUTING.md)
- 发布/部署自检：[release-checklist.md](release-checklist.md)、`scripts/smoke.sh`（只读检查网关与制品一致性）
- 长期自助部署：[self-hosting.md](self-hosting.md)（先看 §1.1「三条部署路径怎么选」：Docker Compose 一键部署 §4.4、Release 产物手动部署 §4.5、预构建镜像（GHCR）§4.6、源码 + systemd §3/§5.2；含环境变量、Nginx+HTTPS、备份与升级/回滚、§7 常见部署问题）
