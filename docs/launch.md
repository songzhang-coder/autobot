# autobot v0.2.20 发布介绍（公开版）

> 面向社区与外部渠道的公开介绍稿。所有链接指向公开仓库 <https://github.com/songzhang-coder/autobot>。

## 中文

**autobot 是把 Agent 工作环境搬回你自己手里的开源自托管方案。** 以 Go WebSocket 网关（`agent-go`）为核心，配套 React Web 工作台与 Rust 无头执行端 `autoai-runtime`，支持 OpenAI/Anthropic 兼容 AgentLoop、Cursor ACP、远程 MCP/插件与本机/SSH/云桌面执行环境；出站遥测已移除或桩化，模型 Key 由你自己掌握。

### v0.2.20 亮点

- **模型配置**：模型通过部署配置的 `LLM_*` 环境变量或 llm 插件提供（v0.2.94 起已移除会话归档与模型设置，改由部署配置模型）。
- **报错看得懂**：`turn.terminal` 的 `model_error` / `empty_output` / `prompt_too_long` / `rate_limited` 在对话里给出可读中文原因并保留原因码，重复错误不重复插入。
- **添加本机先自检**：点「添加本机」前只读检查对应平台 runtime 制品（`GET /api/runtime/version?os=…&arch=…`），缺失时直接给可操作指引（`bun run build:runtime` 或放好 Release 制品），不再让人复制一条注定 404 的命令。
- **CI 更稳**：runtime 制品由 GitHub Actions 在 ubuntu-22.04 构建（glibc 2.35），Release 5 个资产全部来自 CI；Flutter CI 加缓存与重试，降低镜像 502 导致的失败。
- **首登 Onboarding / Docker Compose / quickstart**：三步引导、`docker compose up --build`、`scripts/quickstart.sh` 一条命令起步保持可用。
- **公开合规材料**：MIT 许可、NOTICE、完整行为准则（Contributor Covenant 2.1）、按许可类型的第三方摘要（`docs/third-party-licenses.md`）与逐包清单（`docs/licenses/third-party-inventory.md`），以及 PR/Issue 模板与安全披露流程；UI 截图见 `docs/images/`。

### 快速开始

```bash
git clone https://github.com/songzhang-coder/autobot.git
cd autobot
./scripts/quickstart.sh
```

或 Docker：`docker compose up --build`（访问 `http://127.0.0.1:8765/`）。

## English

**autobot is an MIT-licensed, self-hosted agent workspace** built around a Go WebSocket gateway, a React workbench, and a Rust headless runtime. It supports OpenAI/Anthropic-compatible AgentLoop and Cursor ACP backends, remote MCP/plugins, and local/SSH/cloud-desktop execution environments, with telemetry removed or stubbed and your own model keys kept under your control.

### v0.2.20 highlights

- **Smoother model setup**: the Models settings manage providers end to end (create/edit/delete, switch the default, test connectivity); a database default overrides `LLM_*` without a restart, and keys are encrypted at rest with AES-256-GCM and never returned by the list/status APIs.
- **Deleting the default provider no longer traps you**: with multiple providers the UI tells you to set another one as default first, while the sole default can be deleted and simply clears the selection (`configured:false`).
- **Readable failures**: `turn.terminal` errors such as `model_error` / `empty_output` / `prompt_too_long` / `rate_limited` are explained in the conversation (with the reason code kept) and are not inserted twice.
- **Local-machine preflight**: "Add local machine" first performs a read-only check for the current platform runtime artifact (`GET /api/runtime/version?os=…&arch=…`) and shows actionable guidance (`bun run build:runtime`, or drop the Release artifact in place) instead of a command that is bound to fail.
- **More reliable CI**: release runtime artifacts are built by GitHub Actions on ubuntu-22.04 (glibc 2.35) and all five Release assets come from CI; Flutter CI adds caching and retries to ride out transient mirror 502s.
- **Onboarding, Docker Compose and quickstart** stay available: three-step first-run card, `docker compose up --build`, and `scripts/quickstart.sh`.
- **Public compliance material**: MIT license, NOTICE, the full Contributor Covenant 2.1 code of conduct, a license-type summary (`docs/third-party-licenses.md`) plus the per-package inventory (`docs/licenses/third-party-inventory.md`), PR/Issue templates and a security disclosure path; UI screenshots live in `docs/images/`.

### Quick start

```bash
git clone https://github.com/songzhang-coder/autobot.git
cd autobot
./scripts/quickstart.sh
```

Or with Docker: `docker compose up --build` and open `http://127.0.0.1:8765/`.

Repo: https://github.com/songzhang-coder/autobot
