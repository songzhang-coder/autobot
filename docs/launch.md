# autobot v0.2.103 版本介绍（公开稿，中英对照）

> 面向社区与外部渠道的公开介绍稿，**本批只落盘，未对外发布**。所有链接指向本仓库（<https://github.com/songzhang-coder/autobot>）。
> 版本口径：当前稳定版 **v0.2.103**（`main` 线与 Release / GHCR 镜像）。

## 中文

**autobot 是一组常驻的 bot（长期助手），也是一套把 Agent 工作环境搬回自己手里的 MIT 开源自托管方案。** 核心是 Go WebSocket 网关、React Web 工作台与 Rust 无头运行时 `autoai-runtime`，支持 OpenAI/Anthropic 兼容 AgentLoop、Cursor ACP、远程 MCP/插件，以及本机 / SSH / 云桌面执行环境；出站遥测已移除或桩化，模型 Key 由部署配置掌握。

### 当前稳定版 v0.2.103 要点

- **模型由部署配置提供**：v0.2.94 起移除「模型设置」页（`/settings/models`、`/api/llm/providers`、`/api/llm/status`）与「会话归档」功能；模型统一由部署配置的 `LLM_*` 环境变量或 llm 插件提供，已有数据库中的默认服务商行只读兼容保留。
- **报错看得懂**：对话中的 `turn.terminal` 错误（`model_error` / `empty_output` / `prompt_too_long` / `rate_limited`）以及工作环境（`/api/runtime/devices*`）、终端、插件、助手唤醒、安装脚本等失败路径会给出中文原因与下一步，并保留原因码或 HTTP 状态。
- **添加本机先自检**：「添加本机」前只读检查对应平台的 runtime 制品（`GET /api/runtime/version?os=…&arch=…`），缺失时给出可操作的构建或下载指引，而不是一条注定 404 的命令。
- **多种部署入口**：一键脚本 `./scripts/quickstart.sh`；Docker 本机构建 `docker compose up --build`；或直接拉取预构建镜像 `docker compose -f docker-compose.ghcr.yml up -d`（默认稳定版 v0.2.103，`linux/amd64` + `linux/arm64`，镜像内置 runtime，可用 `AUTOBOT_VERSION` 覆盖 tag；`docs/examples/compose.ghcr.yml` 为同内容副本）。Release 同时提供 5 平台 runtime 与离线镜像 tar。
- **合规材料齐全**：MIT 许可、NOTICE、Contributor Covenant 2.1 行为准则、按许可类型的第三方摘要（[third-party-licenses.md](third-party-licenses.md)）与逐包清单（[licenses/third-party-inventory.md](licenses/third-party-inventory.md)），以及 PR/Issue 模板与安全披露流程。
- **前端守卫**：插件宿主工作台新增 SSR 渲染冒烟测试与 React hook 顺序静态守卫（提前 return 后不得再调用 hook）；助手设置弹窗拆为 hook、模型分区与底部操作区，行为与导出保持不变。
- **界面截图**：仓库内 [docs/images](../docs/images) 提供登录页、空工作台、新建助手弹窗与「添加本机」工作环境区域四张真实界面截图（2026-12-25 在本地隔离实例上用当前 main 代码（v0.2.103 发布前）重拍，为空状态；添加本机截图里的一次性安装令牌已打码为 `token=<redacted>`）；**演示录屏 / GIF 尚未制作**，本稿不伪造截图或数据。

### 已知边界（如实说明，不夸大）

- 未做 / 不承诺：HA 多实例、公网隧道或托管反向代理、真实 IM 通道自动通知（企业微信 / Telegram 凭据联调）、企业 IAM 全场景、云桌面镜像发布（仓库不发布云桌面镜像）、演示录屏与对外自动化推广。
- 安全默认：Docker 示例里的 `WS_LOCAL_LOGIN=1` **仅限本机体验**，对外部署必须关闭并配置 Google/OIDC。
- 开源维护不提供生产 SLA；升级前请按 [self-hosting.md](self-hosting.md) 备份并验证。

### 快速开始

```bash
git clone https://github.com/songzhang-coder/autobot.git
cd autobot
./scripts/quickstart.sh
```

或 Docker（预构建镜像，默认稳定版 v0.2.103，访问 `http://127.0.0.1:8765/`）：

```bash
docker compose -f docker-compose.ghcr.yml up -d
```

本机构建：`docker compose up --build`。更多见 [quickstart.md](quickstart.md)、[self-hosting.md](self-hosting.md)、[faq.md](faq.md)。

## English

**autobot is a set of resident bots (long-lived assistants) and an MIT-licensed, self-hosted agent workspace that keeps the execution environment under your control.** At its core are a Go WebSocket gateway, a React web workbench, and the Rust headless runtime `autoai-runtime`. It supports OpenAI/Anthropic-compatible AgentLoop and Cursor ACP backends, remote MCP/plugins, and local / SSH / cloud-desktop execution environments; outbound telemetry is removed or stubbed, and model keys are supplied by your deployment configuration.

### Current stable release: v0.2.103 highlights

- **Models come from deployment configuration**: since v0.2.94 the model-settings page (`/settings/models`, `/api/llm/providers`, `/api/llm/status`) and session archiving are removed. Models are configured through `LLM_*` environment variables or the llm plugin; an existing database default provider row is kept for read-only compatibility.
- **Readable failures**: `turn.terminal` errors in the conversation (`model_error` / `empty_output` / `prompt_too_long` / `rate_limited`) plus workspace (`/api/runtime/devices*`), terminal, plugin, bot-wake and install-script failures explain the cause and next step in Chinese, keeping the reason code or HTTP status.
- **Local-machine preflight**: "Add local machine" first performs a read-only check for the current platform runtime artifact (`GET /api/runtime/version?os=…&arch=…`) and shows actionable build or download guidance instead of a command bound to fail with 404.
- **Multiple deployment paths**: one-command `./scripts/quickstart.sh`; local Docker build `docker compose up --build`; or pull the prebuilt image with `docker compose -f docker-compose.ghcr.yml up -d` (defaults to stable v0.2.103, `linux/amd64` + `linux/arm64`, runtime baked in; override the tag with `AUTOBOT_VERSION`; `docs/examples/compose.ghcr.yml` is an identical copy). Releases also ship runtime assets for five platforms and an offline image archive.
- **Compliance material**: MIT license, NOTICE, the Contributor Covenant 2.1 code of conduct, a license-type summary ([third-party-licenses.md](third-party-licenses.md)) and per-package inventory ([licenses/third-party-inventory.md](licenses/third-party-inventory.md)), plus PR/Issue templates and a security disclosure path.
- **Frontend guardrails**: the plugin-host UI now has an SSR render smoke test and a static React hooks-order guard (no hook calls after an early return), and the assistant settings modal is split into a hook, model section and footer.
- **UI screenshots**: [docs/images](../docs/images) contains four screenshots of the real UI (login, empty workbench, new-assistant dialog, and the add-local-machine workspace section with per-OS install commands and its one-time token redacted; re-captured on 2026-12-25 on a local isolated instance running the main code just before the v0.2.103 release, in the empty state with no assistant and no usable workspace); **no demo screen recording or GIF has been produced yet**, and this document does not fabricate screenshots or data.

### Known boundaries (stated plainly, no overclaiming)

- Not done / not promised: HA multi-instance, public tunnel or managed reverse proxy, automatic notifications over real IM channels (WeCom / Telegram credential integration), full enterprise IAM scenarios, a published cloud-desktop image (the repo does not publish one), demo recording, or automated external promotion.
- Safe defaults: `WS_LOCAL_LOGIN=1` in the Docker examples is **for local evaluation only**; public deployments must disable it and configure Google/OIDC.
- Open-source maintenance comes with no production SLA; back up and verify per [self-hosting.md](self-hosting.md) before upgrading.

### Quick start

```bash
git clone https://github.com/songzhang-coder/autobot.git
cd autobot
./scripts/quickstart.sh
```

Or with Docker (prebuilt image, default stable v0.2.103, then open `http://127.0.0.1:8765/`):

```bash
docker compose -f docker-compose.ghcr.yml up -d
```

Local build: `docker compose up --build`. See [quickstart.md](quickstart.md), [self-hosting.md](self-hosting.md) and [faq.md](faq.md) for details.

Repo: <https://github.com/songzhang-coder/autobot>
