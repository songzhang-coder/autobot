<h1 align="center">autobot</h1>

<p align="center">
  <strong>常驻的 bot：多个长期助手各管一摊，渠道消息与定时事件随时把它唤醒。</strong>
</p>

<p align="center">
  <a href="https://github.com/songzhang-coder/autobot/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/songzhang-coder/autobot/actions/workflows/ci.yml/badge.svg"></a>
  <a href="https://github.com/songzhang-coder/autobot/releases"><img alt="Release" src="https://img.shields.io/github/v/release/songzhang-coder/autobot?display_name=tag"></a>
  <a href="LICENSE"><img alt="License" src="https://img.shields.io/github/license/songzhang-coder/autobot"></a>
</p>

<p align="center">简体中文 · <a href="README.en.md">English</a> · <a href="docs/quickstart.md">5 分钟上手</a> · <a href="docs/v2-quickstart.md">v2 预发布试用</a> · <a href="docs/production.md">正式环境部署</a> · <a href="docs/roadmap.md">路线图</a> · <a href="docs/faq.md">FAQ</a> · <a href="docs/self-hosting.md">自托管</a></p>

> **最新动态**：v2 分支当前为预发布 `v2.0.0-alpha.5`（[Releases](https://github.com/songzhang-coder/autobot/releases)）；稳定线 `v0.2.x` 见 main。v2 预发布试用与 alpha 边界见 [docs/v2-quickstart.md](docs/v2-quickstart.md)（alpha 期，暂不建议直接用于生产）。

**autobot 是一组常驻的 bot（长期助手），不是「你问一句、它答一句」的一次性 agent。**

每个 bot 有自己的职责、主模型与子任务模型、工作环境和会话归属，还能单独绑定**通道**与**唤醒**来源：渠道消息（IM / 机器人插件等）、Web 与移动端对话、定时任务和到点跟进，都会把对应的 bot 唤醒，让它接着自己那摊活干。多个 bot 可以同时存在、各管一摊，互不串会话；所有会话、配置与数据都落在你自己的 PostgreSQL 与本地文件里（无遥测）。

**和普通 agent 有什么不同**

- **常驻，而不是一次性的**：bot 有状态、下次唤醒时间与周期唤醒；没人找时休眠，有消息或到点就醒来接着干（`bots.next_wake_at` / `wake_cron` / `wake_text`，见 `apps/server/internal/bots/life*.go` 与 `apps/server/internal/common/store/wake_cron.go`）。
- **一个 bot 一套归属**：职责（系统规则）、主模型与子任务模型、工作环境、会话都在 `POST /api/bots` 创建时确定，`GET /api/bots` 直接返回 `channelSlots` / `wakeSlots` / `nextWakeAt` / `wakeCron` 等字段。
- **多通道接入**：插件通过 `channelSlots` 提供通道插槽，bot 在 `channelSlots` 里绑定（`plugin/slotId`，多个 bot 可绑同一插槽）；外部消息经 `POST /api/channel/ingress` 投递给指定 bot 的会话（`botId`），Web 工作台与 Flutter 客户端是内置入口（见 [插件内核](docs/plugin-kernel.md)）。
- **可被事件唤醒**：`wakeSlots` 让插件把入站消息追加为唤醒词；`wakeCron` 是站立周期（5 段 cron，默认 `Asia/Shanghai`）；`nextWakeAt` 是一次性跟进；到点或收到唤醒后由 bot 自己开轮处理。
- **多个 bot 并存**：同一账号可建多个 bot，各自绑定不同的通道与唤醒来源、各用自己的模型与工作区；消息记录分别落在各自会话与本尊 IM 气泡里（`apps/server/internal/common/store/bot_im.go`）。

![autobot 工作台](docs/images/workbench-empty.png)

**30 秒了解 autobot**

- **常驻 bot 的运行底座**：Web 工作台 + Go 网关 + Rust 无头 runtime，`./scripts/quickstart.sh` 或 Docker 一条命令跑起来；bot 的会话、通道绑定与唤醒记录都在网关与 PostgreSQL 里（架构见 [docs/architecture.md](docs/architecture.md)）。
- **浏览器即工作台**：多会话、插件页签、模型设置、远程操作都在一个 Web UI 里，无需本地 IDE。
- **多模型、可自带 Key**：OpenAI / Anthropic / Cursor / Realtime 等协议；环境变量或 UI 配置均可，改默认模型热生效。UI 里保存的 API Key 用 AES-256-GCM 加密落库、不再回显明文，可随时切换或删除默认服务商（删错时会提示先把另一个设为默认）。
- **报错看得懂**：模型调用失败、输出为空、上下文超长、限流等中断会在对话里给出中文可读原因，而不是只显示 `model_error` 之类的原因码。
- **Agent 真的能动手**：Go AgentLoop 内置工具、技能、远程 MCP；配「本机 / SSH 工作环境」后可远程执行与操作页面。
- **数据自己掌握**：PostgreSQL + 本地文件，无遥测；登录支持 Google / 企业 OIDC / 本机开发登录。
- **一条命令起步**：`./scripts/quickstart.sh` 检查依赖、起数据库、构建并后台启动网关；也可以从 [GitHub Releases](https://github.com/songzhang-coder/autobot/releases) 下载预编译产物（server / web / runtime + `SHA256SUMS.txt` 校验）直接启动，使用 Docker Compose，或直接拉取预构建镜像 `docker pull ghcr.io/songzhang-coder/autobot:latest`（`linux/amd64` + `linux/arm64`，镜像内置 runtime，开箱即可新建会话；见 [§4.6](docs/self-hosting.md#46-用预构建镜像部署ghcr)）。
- **开源可改**：MIT 许可，server / web / runtime / Flutter 客户端同仓，CI 覆盖 Go、Web、Rust 与 Flutter。

> 第一次使用？直接看 **[5 分钟上手指南](docs/quickstart.md)**：起服务 → 配模型 → 添加本机 → 新建助手 → 发第一条消息。
>
> 想在左栏「从模板开始」里一键预填助手（每日简报 / 网页价格监测 / GitHub 值守）？模板字段、所需工具权限与能力边界见 **[docs/templates.md](docs/templates.md)**。弹窗里还能点 **「试运行预览」** 查看确定性 mock 输出（不调用模型、不写库、不创建助手）。

### 从模板开始：3 个真实故事

- **每日简报（`daily-briefing`）**：按模板建议周期 `0 9 * * *`（创建后用 `PATCH /api/bots/{id}` 设置 wakeCron）唤醒后，读取工作区里的 `AGENTS.md`、TODO 与最近记录，按「已完成 / 进行中 / 待办与风险」整理成三段中文简报，可选用 `write_file` 写入 `briefing.md`；不需要 `exec`。不发送 IM/Webhook 通知，`MEMORY.md` 需手工维护。详见 **[docs/templates.md](docs/templates.md)**。
- **网页价格监测（`price-watch`）**：按建议周期 `0 9,21 * * *` 用 `curl` 抓取监测清单里的商品页，把价格与涨跌写入工作区 `prices.md` 并在会话里说明；**需要先开启 `exec`**（runtime 配置 `tools.exec.enabled=true` 并 allow `curl`；exec 只接受 argv 数组、不是安全沙箱，节点 `permissionPolicy` 默认 deny 需改为 ask/allow）。抓取失败如实说明、不编造价格，不推送消息。详见 **[docs/templates.md](docs/templates.md)**。
- **GitHub 值守（`github-watch`）**：按建议周期 `0 9 * * 1-5` 轮询公开仓库的 issue / PR / 最近提交并汇总待办；**需要开启 `exec`（allow `curl`，可选 `git`）**并调整节点 `node.permissionPolicy`（默认 deny）。只适合公开仓库匿名 API（约 60 次/小时），模板不保存也不注入 Token，未实现 Webhook 事件触发，不发送 IM/Webhook 通知。详见 **[docs/templates.md](docs/templates.md)**。

---

## 快速开始

### 一键快速开始（推荐）

```bash
git clone https://github.com/songzhang-coder/autobot.git
cd autobot
./scripts/quickstart.sh
```

脚本会检查依赖（bun / go / PostgreSQL）、初始化 `.env`（已存在则不覆盖）、启动由脚本管理的本地开发 PostgreSQL、按需构建 web / server / runtime、后台启动网关并打印访问地址、本地登录与模型配置步骤。先用 `--dry-run` 可以只看将执行的步骤；`--no-runtime` 可跳过 runtime 制品构建；`--help` 查看全部选项。脚本只管理自己启动的进程（PID 文件与日志在 `.autobot/`），不会停止或修改其它服务。

只有需要「添加本机」时才必须准备 `autoai-runtime`：没有 Rust（cargo）时脚本**不会报错退出**，会自动跳过 runtime 构建并打印从 GitHub Release 下载 `autoai-runtime-<os>-<arch>` 与同名 `.json` 的校验命令（见[5 分钟上手](docs/quickstart.md#没有-rustcargo也能先跑)）。

### 手动安装（高级）

需要自行控制 PostgreSQL、构建产物或排查问题时，按下面的手动步骤操作：

```bash
git clone https://github.com/songzhang-coder/autobot.git
cd autobot
bun install
cp env.example .env          # 把 DATABASE_URL 改成你本机可用的连接串；WS_STATIC_DIR 由 env.example 设为 ./dist/web，网关必须有这个变量
createdb autoai              # 或按 DATABASE_URL 建库；createdb 不会创建 DATABASE_URL 里的角色和密码
bun run build:web
bun run build:server
set -a && source .env && set +a
./dist/server/agent-go
```

默认监听 8765 端口并绑定全部网卡，本机打开 `http://127.0.0.1:8765/`；WebSocket `/ws`。只想监听本机回环时设 `WS_LISTEN=127.0.0.1`。未配置 `GITLAB_*` 时网关与工作台即可运行；这时助手设置里仍有「商店」页签，但里面只提示「没有配置插件商店」，不能安装插件。本机/远程执行面为无头 `autoai-runtime`（还没有助手时，在「新建助手」弹窗点「添加本机」；已有助手时，打开该助手的设置 →「插件设置」→「远控」→「添加环境」→「添加本机」；SSH 主机在目标机上执行同一条安装命令）。

**登录：** 验收默认走 Google（`GOOGLE_CLIENT_*`，见 [docs/google-login.md](docs/google-login.md)）。企业 OIDC 为可选项（[docs/sso-oidc.md](docs/sso-oidc.md)）。本机无 Google 时可用本地登录：设置 `WS_LOCAL_LOGIN=1` 启动网关（启动时会自动创建/刷新 `local-dev` 开发会话并打印「仅限本机开发」警示），打开 `http://127.0.0.1:8765/`，登录页会出现 **本地登录（仅本机开发）**，点它即可进入工作台（也可以直接打开 `http://127.0.0.1:8765/api/auth/local/login`）。已登录工作台顶部会显示可关闭的黄色提示条「本机免登模式已开启（WS_LOCAL_LOGIN=1），仅限本机体验，请勿暴露公网或用于生产」。旧版本网关或需要显式刷新时，可手工执行：

```bash
psql "$DATABASE_URL" -c "INSERT INTO agent.web_sessions (token, user_id, provider, expires_at) VALUES ('local-dev', 'local', 'local', NOW() + INTERVAL '30 days') ON CONFLICT (token) DO UPDATE SET expires_at = EXCLUDED.expires_at;"
```

本地登录只用于本机开发，不要在对外服务上开启。

**模型：** 助手要回复消息，需要先配置一个模型；`env.example` 里的 `LLM_*` 默认都注释掉了。没有模型时，助手的第一轮会失败，提示「任务已中断：未配置模型…」。在 `.env` 中取消注释并填写下面几项，然后重启网关：

未配置默认模型时，输入框上方会常驻提示「尚未配置默认模型：现在发送会失败」并提供「去配置」直达「模型设置」；配好后提示会自动消失，无需刷新页面（首次引导卡片也会每 5 秒只读刷新模型状态）。如果 `LLM_*` 只填了一部分（例如写了 `LLM_PROVIDER` / `LLM_MODEL` 但没填 `LLM_BASE_URL`，或非 `cursor` 协议没有 `LLM_API_KEY` / `LLM_AUTH_TOKEN`，或协议、模型名无效），网关启动时会校验默认模型，打印 `default model config invalid` 并以 exit 1 退出；按提示补齐后重启即可。`LLM_*` 全都不填时网关可以正常启动，但助手首轮会报「未配置模型…」。`cursor` 协议不需要 `LLM_BASE_URL` 和 API Key。

```env
LLM_PROVIDER=openai          # 协议：openai / anthropic / cursor，或 realtime 类协议
LLM_MODEL=gpt-4o-mini        # 模型名
LLM_BASE_URL=https://api.openai.com/v1   # 接口地址；openai / anthropic 协议必填，cursor 不需要
LLM_API_KEY=                 # 该服务的 API 密钥
```

这组变量是网关的默认模型，会话没有单独选择模型服务商时使用。模型服务商也可以由插件商店里的 llm 插件（LLM Switch）提供，在助手设置的「主 bot 模型」中选择；未配置 `GITLAB_*` 时没有插件商店，用上面的环境变量即可。

**Cursor 基座：** Cursor CLI（`agent` / `cursor-agent`）需本机自行安装；未安装时仍可走 openai/anthropic 等 AgentLoop，仅 `cursor` 协议会话不可用。本仓库不附带 Cursor 二进制。详见 [docs/cursor-acp.md](docs/cursor-acp.md)。

**执行面：** 用 `bun run build:runtime` 构建无头 runtime（可选，用于本机或 SSH 执行主机）。它生成 `apps/runtime/target/release/autoai-runtime`，并复制到 `{WS_AGENTS_ROOT}/runtime-artifacts`（或 `AUTOAI_RUNTIME_ARTIFACTS`），命名为 `autoai-runtime-<os>-<arch>`。「添加本机」的安装命令从这个目录下载 runtime，所以使用前先运行 `bun run build:runtime`；在此之前下载返回 404，安装命令会停下并打印网关给出的原因（中文可操作提示，例如「未找到 linux/x64 的 runtime 制品…请执行 bun run build:runtime，或从 GitHub Release 下载该文件及同名 .json 放入 …」）。「添加本机」弹窗也会先只读检查制品：显示「正在检查 / 制品已就绪（含版本）/ 制品缺失」，缺失时直接给出构建或下载指引，制品就绪后才生成安装命令，避免复制命令后才发现 404。没有 Docker 时，运行 runtime 的本机就是可用的工作环境。无头 runtime 的安装、制品命名与解绑见 [docs/runtime-host.md](docs/runtime-host.md)。在本机已有 autobot 会话的 shell 里再起一个隔离 runtime 时，注意环境变量 `AUTOAI_CONFIG` / `AUTOAI_RUNTIME_URL` / `AUTOAI_RUNTIME_TOKEN` 会覆盖配置文件并可能顶掉宿主 workspace：请用独立 `HOME`（影响 `machine-id`）并用 `autoai-runtime --config <独立配置>`（或 `--no-env-overrides`）启动，显式 `--config` 会忽略继承的环境变量并打印 warning；也可用 `env -i` 清空环境。优先级为 `--config` > `AUTOAI_CONFIG` > `~/.autoai/config.json`。

**工作环境与 Docker：** 新建会话需要可用的工作环境。本机没有 Docker daemon（或缺少 `autoai/user-desktop:latest` 镜像）时，平台云桌面不可用，`POST /api/sessions` 会返回 400「工作环境不可用…Docker 不可用…可以改用『添加本机』」。此时请先在「新建助手」弹窗或助手设置 →「插件设置」→「远控」→「添加环境」里点「添加本机」，按安装命令注册并上线一台运行 `autoai-runtime` 的机器，再新建会话。

**安装脚本验证状态：** Linux 安装脚本有 14 个安装脚本单元测试（含 `--dry-run`、备份、精准停止、非交互 linger、启动存活校验与 glibc 预检断言）、静态审计与隔离验证；Windows / macOS 安装脚本目前仅有静态/文本断言单测，**真机安装与真实重启路径尚未验证**（暂记为未验证）。在共享机器上执行前请先阅读脚本头部说明，并先使用 `--dry-run` / `--no-restart` 确认行为。

变量全集见 [env.example](env.example)。贡献流程见 [CONTRIBUTING.md](CONTRIBUTING.md)。第三方组件见 [NOTICE](NOTICE)、[docs/licenses](docs/licenses/README.md)，按许可类型的速查摘要见 [docs/third-party-licenses.md](docs/third-party-licenses.md)。

---

## Docker 一键体验

需要 Docker 与 Docker Compose v2。两种方式任选：

```bash
# 方式一（推荐）：直接用 CI 发布好的镜像，不构建
docker pull ghcr.io/songzhang-coder/autobot:latest
# 方式二：本机构建（仓库自带多阶段 Dockerfile + docker-compose.yml）
docker compose up --build
```

`docker-compose.yml` 默认走 `build:`；想用镜像时把 `autobot` 服务的 `build:` 换成 `image: ghcr.io/songzhang-coder/autobot:latest` 即可（完整 `docker run` 示例、升级/回滚与离线 tar 见 [docs/self-hosting.md §4.6](docs/self-hosting.md#46-用预构建镜像部署ghcr)）。

```bash
docker compose up --build
# 打开 http://127.0.0.1:8765/（默认端口可用 AUTOBOT_PORT 修改）
# 本地体验登录：http://127.0.0.1:8765/api/auth/local/login
docker compose down        # 加 -v 同时删除数据卷
```

构建工具链与 CI 保持一致：`Dockerfile` 的 `oven/bun:<版本>` 与 `package.json` 的 `packageManager`、`.github/workflows` 里的 `bun-version` 相同（当前 1.4.5，`scripts/check-docker-config.sh` 与单测会校验）；容器内已在 workspace 根完成 `bun install`，`build:web` 通过 `AUTOBOT_BUILD_WEB_SKIP_INSTALL=1` 跳过内层安装。

`docker compose` 会为本地体验启用 `WS_LOCAL_LOGIN=1` 并自动创建 `local-dev` 登录态；**仅限本机体验，生产部署请关闭 `WS_LOCAL_LOGIN` 并配置 Google/OIDC 登录**。默认模型可在登录后打开「模型设置」配置，或通过 `.env`/compose 的 `LLM_*` 环境变量提供。容器内已内置对应架构的 `autoai-runtime`（`linux-x64` / `linux-arm64`），`docker run` 后即可在「本机环境」新建会话，无需再手工安装 runtime。

长期跑 Compose 的端口、环境变量、备份/升级/回滚与常见问题见 [docs/self-hosting.md §4.4 Docker Compose 一键部署](docs/self-hosting.md#44-docker-compose-一键部署)；预构建镜像（GHCR）与离线 tar 见 [§4.6](docs/self-hosting.md#46-用预构建镜像部署ghcr)。

---

## 截图

以下截图来自本机隔离部署的真实界面（独立端口 `8765` + 独立 PostgreSQL 数据目录、`WS_LOCAL_LOGIN=1`，无助手与可用工作环境时的空状态；未展示 AI 对话；2026-12-19 在 v0.2.23 的隔离实例上重拍）：

| 登录页 | 工作台空状态 | 新建助手弹窗 |
|---|---|---|
| ![登录页](docs/images/login.png) | ![工作台空状态](docs/images/workbench-empty.png) | ![新建助手](docs/images/new-assistant.png) |

| 三步首次引导 | 模型设置 | 添加服务商 |
|---|---|---|
| ![三步首次引导](docs/images/onboarding.png) | ![模型设置](docs/images/model-settings.png) | ![添加服务商](docs/images/model-provider-form.png) |

可复现的本机步骤与预期输出见 [docs/demo.md](docs/demo.md)；组件拓扑与数据流见 [docs/architecture.md](docs/architecture.md)。

---

## 目录

- [截图](#截图)
- [简介](#简介)
- [模型提供商](#模型提供商)
- [环境要求](#环境要求)
- [构建](#构建)
- [运行](#运行)
- [测试](#测试)
- [演示（docs/demo.md）](docs/demo.md)
- [项目结构](#项目结构)
- [技术栈](#技术栈)
- [路线图](#路线图)
- [贡献](#贡献)
- [许可证](#许可证)

---

## 简介

autobot 是以 **Go WebSocket 网关**（`agent-go`）为核心的 Agent 运行时：前端通过 `/ws` 连接会话；openai/anthropic 等走进程内 **AgentLoop**，cursor 协议走 **Cursor ACP**。

本仓库特点：

- **无遥测上报**：OpenTelemetry / GrowthBook / Sentry 等出站链路已剔除或桩实现
- **可配置护栏**：可按部署需求调整系统提示与权限策略
- **双基座**：AgentLoop（内置工具 + skills + 远程 MCP）与 Cursor ACP

---

## 模型提供商

用网关环境变量 `LLM_PROVIDER`、`LLM_MODEL`、`LLM_BASE_URL`、`LLM_API_KEY`（可选 `LLM_AUTH_TOKEN`）配置默认模型，见[快速开始](#快速开始)。配置了插件商店时，也可以用 llm 插件（LLM Switch）添加服务商，再在助手设置的「主 bot 模型」中选择；选中后由网关写入会话的 `LLM_*`。

也可以由设置页/后端 API 管理数据库默认模型（`/api/llm/providers`、`/api/llm/status`）；数据库默认模型优先于网关环境变量 `LLM_*`，切换后无需重启网关即热生效。「添加服务商」表单顶部提供 OpenAI 兼容 / DeepSeek / Anthropic / 自定义 快捷预设（只填协议、Base URL 与建议模型名，不填 Key、不自动保存）。登录后打开任意助手的「助手设置」→「模型」页即可配置（也可直接访问 `/settings/models` 深链）。密钥只在保存时写入，列表与状态接口不回显明文；默认服务商卡片带「当前默认」标记，要删除时需要先把另一个设为默认（唯一的默认服务商删除会清空默认并提示）。API 约定与安全边界见 [docs/llm-config.md](docs/llm-config.md)，静态加密设计见 [docs/llm-providers-secrets.md](docs/llm-providers-secrets.md)。

模型调用失败时，对话里会追加一条可读的中文说明（例如未配置模型、上游连接失败、输出为空、上下文超长、限流），保留原始原因码便于排查；同一错误不会重复插入。

### Cursor ACP 基座

协议类型选 `cursor` 时，由 Go 直连 `agent acp`。详见 [docs/cursor-acp.md](docs/cursor-acp.md)。

---

## 环境要求

**维护者（源码构建）**

- [Bun](https://bun.sh) >= 1.4.5（构建脚本与前端）
- Go 1.26+（与 `apps/server/go.mod` 一致）
- Rust 1.96+（仅编 `autoai-runtime` 时需要；`cargo` 在 PATH。`Cargo.lock` 锁定的依赖要求 1.96，低于此版本会报依赖不支持当前 rustc）
- Linux 上编 runtime 还需要 C 编译器、C++ 编译器（`g++`，依赖 `openh264-sys2` 需要 C++ 工具链）、`pkg-config` 和 ALSA 开发头文件（Debian/Ubuntu：`build-essential pkg-config libasound2-dev`），以及 `libstdc++-11-dev`（或对应的 libstdc++ 开发包）、`linux-libc-dev`；运行时需要 `libasound.so.2`。缺任一依赖会出现 `cargo build` exit 101 或链接失败
- Linux 运行 `autoai-runtime` 需要 **glibc ≥ 2.35**（例如 Ubuntu 22.04+ / Debian 12+ / RHEL 9+）；Release 预编译 runtime 在 Ubuntu 22.04 构建，24.04 产物需要 GLIBC_2.38/2.39，不能用于 22.04 宿主。CentOS 7 等 glibc 2.17 的系统当前不支持。安装脚本在下载前会预检 glibc，低于要求时会给出明确错误并退出，不会继续下载
- PostgreSQL 14+（Go 服务持久化层；首次启动自动迁移）

### PostgreSQL 配置

Go 服务使用 PostgreSQL 作为唯一持久化后端（`agent` + `taskindex` 两个 schema）：

```env
DATABASE_URL=postgres://autoai:change-me@127.0.0.1:5432/autoai?sslmode=disable
```

示例里的角色 `autoai` 和密码 `change-me` 是占位值，需要先在 PostgreSQL 里建好对应角色，或改成已有角色。

或使用拆分变量：`PG_HOST`、`PG_PORT`、`PG_USER`、`PG_PASSWORD`、`PG_DATABASE`、`PG_SSLMODE`。

数据库相关测试需设置 `TEST_DATABASE_URL` 或 `DATABASE_URL`。

---

## 构建

```bash
git clone https://github.com/songzhang-coder/autobot.git
cd autobot
bun install
```

| 命令 | 产物 | 说明 |
|---|---|---|
| `bun run build:web` | `dist/web/` | Web 工作台 |
| `bun run build:server` | `dist/server/agent-go` | 本机平台网关二进制 |
| `bun run build:runtime` | `apps/runtime/target/release/autoai-runtime` | 无头执行端（再拷到 `AUTOAI_RUNTIME_ARTIFACTS`） |

`build:web` 与 `build:server` 的产物落在 `dist/` 下；`build:runtime` 的产物在 `apps/runtime/target/release/`，并复制到制品目录。网关按 `WS_STATIC_DIR` 读前端静态目录；配置模板见 `apps/server/internal/install/env.example`。

将跨平台 runtime 二进制放到 `{WS_AGENTS_ROOT}/runtime-artifacts/`（或 `AUTOAI_RUNTIME_ARTIFACTS`），命名 `autoai-runtime-{os}-{arch}`（Windows 加 `.exe`，Android 为 `autoai-runtime-android-arm64`），供安装脚本下载。当前平台一键产出：`bun run build:runtime`。Android 交叉编译：`scripts/build-runtime-android.sh`。

从 Release 直接下载 `autoai-runtime-<os>-<arch>` 与同名 `.json` 时，先核对二进制 SHA256（期望值取 `.json` 的 `sha256` 字段；与「添加本机」弹窗给出的整段下载+校验命令一致）：

```bash
exp=$(sed -n 's/.*"sha256" *: *"\([0-9a-f]*\)".*/\1/p' autoai-runtime-linux-x64.json)
got=$(sha256sum autoai-runtime-linux-x64 | awk '{print $1}')
[ "$exp" = "$got" ] && echo 'SHA256 OK'
```

macOS 用 `shasum -a 256` 替代 `sha256sum`；Windows PowerShell 用 `(Get-Content .\autoai-runtime-windows-x64.exe.json | ConvertFrom-Json).sha256` 与 `(Get-FileHash .\autoai-runtime-windows-x64.exe -Algorithm SHA256).Hash.ToLower()` 比较。

**云桌面镜像（可选）：** 本仓库不发布云桌面镜像，也没有可拉取的镜像仓库。网关创建 Ubuntu 云桌面时使用本机 Docker 里的 `autoai/user-desktop:latest`；没有这个镜像时，创建会失败并提示改用「添加本机」。需要 Ubuntu 云桌面时，在运行网关 Docker 的那台 amd64 Linux 机器上、仓库根目录执行：

```bash
bash scripts/build-user-desktop.sh --local
```

它用本机 Docker 在 `ubuntu:22.04` 容器里编译 `apps/runtime`（不要求本机安装 Rust），再用 `images/user-desktop/Dockerfile` 构建镜像。镜像只留在这台机器上，脚本不会推送。原来的远程构建方式不变：`DEPLOY_HOST=deploy.example.com bash scripts/build-user-desktop.sh` 经 SSH 在远端机器上构建。

银河麒麟 V10 云桌面镜像 `autoai/kylin-desktop:latest` 是另一条可选路径，仓库里的文件不足以单独构建它：需要自行取得银河麒麟桌面版 ISO，脚本从 ISO 导入根文件系统。构建经 SSH 在 `DEPLOY_HOST` 指定、装有 Docker 的机器上进行：

```bash
DEPLOY_HOST=deploy.example.com KYLIN_ISO=~/Downloads/Kylin-Desktop-V10-SP1-2503-HWE-Release-20250430-X86_64.iso bash scripts/build-kylin-desktop.sh
```

相关文件在 `images/kylin-desktop/`。不构建任何云桌面镜像时，用「添加本机」接入一台运行 autoai-runtime 的机器即可，不影响本机/SSH runtime。

---

## 运行

```bash
# Go 网关二进制
./dist/server/agent-go

# 或源码直接跑（仍在仓库根目录执行）。go -C 会把工作目录切到 apps/server，
# 所以把 env.example 里的相对路径改成绝对路径，否则 WS_STATIC_DIR=./dist/web 会指向 apps/server/dist/web 而启动失败
WS_STATIC_DIR="$PWD/dist/web" WS_AGENTS_ROOT="$PWD/.ws-agents" go -C apps/server run ./cmd/agent
```

### 健康检查

真实的健康检查路由是 `GET /healthz`，返回 `{"ok":true,"data":{"modules":[...]}}`（如 `auth`、`bots`、`session`、`runtimepkg`）。`/api/version`、`/api/health` 不是该服务的路由，会返回 404。`GET /api/runtime/version` 在尚未放入 runtime 制品时返回 `ok:true` 且 `version` 为空字符串，属于正常现象，以 `ok` 为准。

### 常用环境变量

| 变量 | 说明 |
|---|---|
| `WS_PORT` | 监听端口，默认 8765 |
| `WS_LISTEN` | 监听的主机 / IP；留空绑定全部网卡，设为 `127.0.0.1` 则只监听本机回环 |
| `WS_STATIC_DIR` | 前端静态目录（开发时指向 `dist/web`） |
| `WS_AGENTS_ROOT` | Agent 数据（默认当前目录下的 `.ws-agents`） |
| `DATABASE_URL` | PostgreSQL 连接串 |
| `WS_LOCAL_LOGIN` | `1` 时开放本地 token 登录（联调） |
| `GOOGLE_CLIENT_*` / `SSO_OIDC_*` | 见 [env.example](env.example) |

### 空机验收（Google 登录 · 无 GitLab / 无 Cursor CLI / 不配 SSO）

1. Google Cloud Console 建 OAuth 客户端（Web），授权回调：`{AUTH_PUBLIC_URL}/api/auth/google/callback`
2. `createdb autoai`，`cp env.example .env`，填：
   - `DATABASE_URL`
   - `AUTH_PUBLIC_URL`（浏览器实际访问的源，如 `https://autoai.example.com` 或本机 `http://127.0.0.1:8765`）
   - `GOOGLE_CLIENT_ID` / `GOOGLE_CLIENT_SECRET`
   - `GOOGLE_REDIRECT_URL`（与 Console 回调完全一致；本机可省略，默认用 `PublicOrigin`）
   - **不要**设 `SSO_OIDC_*`（登录页只出现 Google）
3. `bun install && bun run build:web && bun run build:server && bun run build:runtime`
4. `set -a && source .env && set +a && ./dist/server/agent-go`
5. 打开站点 → Google 登录 → 进工作台；`GET /api/auth/providers` 应含 `google`、无企业 SSO；`GET /healthz` 返回 `ok:true`
6. 还没有助手时，在「新建助手」弹窗点「添加本机」；已有助手时，打开该助手的设置 →「插件设置」→「远控」→「添加环境」→「添加本机」→ 按安装命令跑 runtime → 设备上线
7. 无 Docker daemon 时，第 6 步注册的本机 runtime 就是新建会话所需的工作环境；未注册 runtime 前 `POST /api/sessions` 会返回 400「工作环境不可用…Docker 不可用…」

---

## 测试

```bash
# Go 网关（数据库相关测试需要 TEST_DATABASE_URL 或 DATABASE_URL；未设置时这些用例会跳过）
cd apps/server && go test ./... -count=1

# Web 工作台单元测试（bun:test）
cd apps/web && bun test

# 无头 runtime（Rust）
cargo test --manifest-path apps/runtime/Cargo.toml --features headless
cargo check --manifest-path apps/runtime/Cargo.toml --locked --features headless

# Flutter 移动端
cd apps/mobile && flutter pub get && flutter test
```

前端单测已做时区无关处理，可直接用系统默认时区运行；如需与 CI 一致的 UTC 环境，可用 `TZ=UTC bun test`。

CI 配置在 `.github/workflows/`：

- `ci.yml`：gitleaks 密钥扫描、Go（`gofmt` / `go vet` / `go test ./... -count=1`，连接临时 PostgreSQL 并检查数据库用例未被跳过 / `build:server`）、Web（`bun test` / `build:web`）、Rust runtime（`cargo check --features headless` / `cargo test --features headless`）。
- `flutter.yml`：修改 `apps/mobile/**` 时运行 `flutter pub get`、`flutter test` 与 `flutter build apk --debug`。

---

## 项目结构

组件拓扑、数据流与目录映射见 [docs/architecture.md](docs/architecture.md)（含 Mermaid 架构图）。

```
apps/server/cmd/agent/     # Go 网关入口
apps/server/internal/
  agentloop/               # 进程内 AgentLoop（openai/anthropic）
  channel/                 # WS / Channel / Cursor 同步
  runner/                  # Cursor ACP 与 ACP 传输
apps/web/                  # 工作台前端（唯一 UI）
apps/runtime/              # 无头执行端 autoai-runtime
.plugins/                  # 插件仓库的本地克隆（git 忽略）
packages/agent/            # RPM 安装布局里的启动器（源码运行请直接用 agent-go，见该目录 README）
scripts/                   # 构建脚本（build:web / build:server / build:runtime）
```

---

## 技术栈

| | |
|---|---|
| **运行时** | Go 网关二进制（分发）/ Bun（前端与构建脚本） |
| **语言** | Go、TypeScript（前端） |
| **协议** | WebSocket、远程 MCP、Cursor ACP |
| **UI** | React（工作台） |
| **API** | 用户配置的 openai / anthropic / cursor 等服务商 |

---

## 路线图

5 分钟上手指南见 [docs/quickstart.md](docs/quickstart.md)；公开路线图与当前进展见 [docs/roadmap.md](docs/roadmap.md)；常见问题见 [docs/faq.md](docs/faq.md)；面向团队的正式环境清单（只开 Google 登录、关闭平台云桌面、Caddy 反代与备份升级）见 [docs/production.md](docs/production.md)；长期自助部署见 [docs/self-hosting.md](docs/self-hosting.md)（先看 §1.1「三条部署路径怎么选」：Docker Compose 一键部署 §4.4、Release 预编译产物手动部署 §4.5、预构建镜像（GHCR）§4.6、源码 + systemd §3/§5.2；含 Nginx+HTTPS、备份升级回滚与 §7 常见部署问题）；部署/发布流程与回滚见 [docs/release-checklist.md](docs/release-checklist.md)（部署后可用 `scripts/smoke.sh` 做只读自检）；对外发布介绍见 [docs/launch.md](docs/launch.md)；模型服务商密钥静态加密设计见 [docs/llm-providers-secrets.md](docs/llm-providers-secrets.md)。

---

## 贡献

见 [CONTRIBUTING.md](CONTRIBUTING.md) 与 [.github/ISSUE_TEMPLATE](.github/ISSUE_TEMPLATE)；Pull Request 请按 [.github/PULL_REQUEST_TEMPLATE.md](.github/PULL_REQUEST_TEMPLATE.md) 填写。安全问题请通过 [SECURITY.md](SECURITY.md)（GitHub Security Advisory）私下披露。行为准则见 [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md)。

---

## 许可证

见 [LICENSE](LICENSE)（MIT）。第三方组件与许可证汇总清单见 [NOTICE](NOTICE) 与 [docs/licenses/third-party-inventory.md](docs/licenses/third-party-inventory.md)，只想快速看许可类型时读 [docs/third-party-licenses.md](docs/third-party-licenses.md)；H.264/AVC、WebRTC 专利与出口/加密合规声明见 [NOTICE](NOTICE) 与 [docs/licenses/README.md](docs/licenses/README.md)。
