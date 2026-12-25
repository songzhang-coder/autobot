# autobot 快速上手 / Demo

本文给出可在本机复现的最小演示步骤与预期输出；命令以网关默认端口 `8765` 为例（如使用其它端口，如本机隔离部署的 `18080`，替换端口即可）。

> 说明：本仓库不附带云桌面镜像，也没有有效模型 API Key。下面的步骤覆盖登录、工作台界面、健康检查、添加本机 runtime、新建会话、消息链路与 PTY 数据面；**AI 回复内容需要你在网关环境中配置有效的 `LLM_API_KEY` 后才会出现**，未配置时模型调用会返回上游 401（见第 5 节）。

## 1. 启动网关并检查健康

按 [README](../README.md#快速开始) 构建并启动网关后，检查：

```bash
curl -sS http://127.0.0.1:8765/healthz
```

预期（HTTP 200，模块顺序可能变化）：

```json
{"data":{"modules":[{"name":"auth","ok":true},{"name":"bots","ok":true},{"name":"session","ok":true},{"name":"runtimepkg","ok":true},{"name":"runtime","ok":true},{"name":"channel","ok":true}]},"ok":true}
```

真实健康检查路由是 `/healthz`；`/api/version`、`/api/health` 不存在（404）。`/api/runtime/version` 需要带 `?os=linux&arch=x64` 才会读取 runtime 制品并返回 `version`（本仓库 v0.2.103 为 `0.2.103`）；无参数时返回 `ok:true` 且 `version` 为空字符串，属正常现象。

## 2. 本地开发登录（仅本机）

按 README 的「登录」步骤写入一条 `agent.web_sessions` 登录态，并以 `WS_LOCAL_LOGIN=1` 启动网关。打开 `http://127.0.0.1:8765/` 会看到登录页截图中的「本地登录（仅本机开发）」按钮：

```bash
curl -sS -i -c /tmp/autoai-cookies.txt http://127.0.0.1:8765/api/auth/local/login
```

预期：`HTTP/1.1 302 Found`、`Location: /`，响应设置 `ws_auth` Cookie；随后：

```bash
curl -sS -b /tmp/autoai-cookies.txt http://127.0.0.1:8765/api/auth/me
```

预期：`{"data":{"user":{"id":"local","name":"local","provider":"local","user":"local"}},"ok":true}`。

> 本地登录只用于本机开发，不要在对外服务上开启。

登录后若还没有助手，工作台显示「先给助手选工作环境」与「新建助手」入口（见「截图」章节）；点「新建助手」会打开弹窗，需要选择可用工作环境。

## 3. 没有 Docker 时：添加本机 runtime

没有 Docker daemon（或缺少 `autoai/user-desktop:latest` 镜像）时，弹窗的「工作环境」区域会显示「还没有可用的工作环境…添加本机并在目标机执行安装命令，或新建云桌面（需要 Docker）；上线后点『刷新』再选择」，并提供「添加本机」「新建 Ubuntu 云桌面」「刷新」按钮。

点「添加本机」时会先做一次只读预检（`GET /api/runtime/version?os=<os>&arch=<arch>`）：如果网关缺少当前平台的 runtime 制品，界面会直接给出指引（`bun run build:runtime`，或把 Release 的 `autoai-runtime-<os>-<arch>` 与同名 `.json` 放到 `.ws-agents/runtime-artifacts/`），不会先发设备票据、让你复制一条注定下载 404 的安装命令。

1. 先在网关机器构建 runtime 制品：

   ```bash
   bun run build:runtime
   ```

   它生成当前平台的 `autoai-runtime` 并复制到 `{WS_AGENTS_ROOT}/runtime-artifacts`（或 `AUTOAI_RUNTIME_ARTIFACTS`），例如 `autoai-runtime-linux-x64` 与同名 `.json` 清单（`version` 为 `0.2.103`）。

2. 在界面点「添加本机」，按提示复制安装命令到目标机执行（命令包含一次性 token，请勿公开分享）。Linux 安装脚本支持经 `bash -s --` 传入 `--dry-run`（只打印检测结果与目标路径，不下载不写入）、`--no-restart`（只更新二进制与配置，不停/不重启旧 runtime）和 `--config PATH`（独立配置文件路径）：

   ```bash
   # 将 <安装命令> 替换为界面给出的命令；共享机器上建议先用 dry-run 确认
   curl -kfsSL "http://<网关>/api/runtime/install.sh?userId=<用户>&token=<一次性令牌>" | bash -s -- --dry-run
   ```

   安装脚本不会执行全局 `systemctl --user stop` 或全局 `pkill`；它按 pidfile 精确停止与配置匹配的旧进程，覆盖前备份为 `*.bak.<时间戳>`。

3. runtime 上线后，工作台点「刷新」即可在「目标环境」里选择该机器；也可以查询 API：

   ```bash
   curl -sS -b /tmp/autoai-cookies.txt http://127.0.0.1:8765/api/runtime/terminals
   ```

   预期包含 `online:true`、`workspaceOk:true` 的终端条目（例如 `id: "rt-..."`）。设备 ID 由机器标识计算，不再使用全局 `userId=local` 的宿主 runtime 启动第二个实例，以免互相顶号。

## 4. 新建会话与 PTY 数据面

在工作台完成「新建助手」并选择环境后，创建会话。也可以用 HTTP API 验证：

```bash
curl -sS -b /tmp/autoai-cookies.txt -H 'Content-Type: application/json' \
  -d '{"firstPrompt":"hello"}' http://127.0.0.1:8765/api/sessions
```

- 有在线 runtime 作为工作环境时，预期返回 `ok:true` 和 `sessionId`，会话自动绑定该工作环境设备。
- 无 Docker 且没有注册在线 runtime 时，`POST /api/sessions` 返回 HTTP 400「工作环境不可用…Docker 不可用…可以改用『添加本机』」；先按第 3 节添加本机即可。

runtime 数据面 PTY 往返（把 `<deviceId>` 换成 `/api/runtime/terminals` 返回的 id）：

```bash
# 打开 PTY（返回 data.id）
curl -sS -b /tmp/autoai-cookies.txt -H 'Content-Type: application/json' \
  -d '{"deviceId":"<deviceId>","argv":["/bin/sh","-c","echo DEMO_OK; pwd"],"cwd":"/workspace"}' \
  http://127.0.0.1:8765/api/runtime/pty
# 关闭 PTY（把 <ptyId> 换成上一步返回的 data.id）
curl -sS -b /tmp/autoai-cookies.txt -X DELETE http://127.0.0.1:8765/api/runtime/pty/<ptyId>
```

预期：打开返回 `{"data":{"deviceId":"...","id":"...","online":true},"ok":true}`，关闭返回 `{"data":{"ok":true},"ok":true}`。

## 5. 对话链路与已知限制

WebSocket 入口为 `/ws?channel=web&userId=<用户>&sessionId=<会话>`。发送 `{"type":"prompt","sessionId":"<会话>","text":"请只回复：DEMO_OK"}` 后，预期事件顺序为：

`turn.progress`（`loading_context` → 连接工作环境 → 就绪工作环境 → `calling_model`）→ 用户消息与助手回复（配置有效模型 Key 时）→ `turn.terminal`。

**已知限制（如实说明）**：本仓库当前未配置真实模型 Key；未配置 `LLM_API_KEY` / `LLM_AUTH_TOKEN` 时，默认模型校验会在网关启动时直接报 `default model config invalid` 并退出；若填入占位 Key，则消息链路会走到上游并收到 `llm http 401`，随后 `turn.terminal` 为 `status:"failed","reason":"model_error"`。工作台会把这类中断显示成可读的中文说明（未配置模型 / 上游连接失败 / 输出为空 / 上下文超长 / 限流），并保留 `reason` 便于排查；同一条错误不会重复插入。要在本地看到真实 AI 回复，请在网关环境变量中配置有效的 `LLM_PROVIDER` / `LLM_MODEL` / `LLM_BASE_URL` / `LLM_API_KEY`（或 `LLM_AUTH_TOKEN`）后重启网关。本文没有伪造或声称已验证 AI 回复内容。

## 6. 截图

以下截图来自本机**隔离部署**的真实界面（独立端口与独立 PostgreSQL 数据目录，`WS_LOCAL_LOGIN=1`，没有助手与可用工作环境时的空状态；**未展示 AI 对话**；添加本机截图里的一次性安装令牌已打码为 `token=<redacted>`；2026-12-25 在本地隔离实例上用当前 main 代码（v0.2.103 发布前）重拍）：

| 登录页 | 工作台空状态 |
|---|---|
| ![登录页](images/login.png) | ![工作台空状态](images/workbench-empty.png) |

| 新建助手弹窗 | 添加本机（新建助手 → 工作环境 → 添加本机） |
|---|---|
| ![新建助手](images/new-assistant.png) | ![添加本机工作环境](images/add-local-workspace.png) |

整页截图（登录/工作台/新建助手/添加本机）为 1440×900 PNG；已检查不包含 token/密钥/内网信息（添加本机截图中的一次性安装令牌已打码）。**已移除会话归档与模型设置（改由部署配置模型）**：v0.2.94 起首登引导卡片与模型设置页已删除，`docs/images/` 中 `onboarding.png`、`model-settings.png`、`model-provider-form.png` 仅作历史留档。

截图对应的真实界面要素（可用它核对文档是否过期）：

- 登录页：未配置 Google/OIDC 时只有「本地登录」入口，不展示任何账号；
- 工作台空状态：助手列表与「新建助手」入口（无助手且无可用工作环境时显示「先给助手选工作环境」；历史截图中的三步引导卡片已在 v0.2.94 移除）；
- 新建助手弹窗：工作环境是**必选**下拉框（无可用设备时显示「必选：选择工作环境」），旁边是「添加本机 / 新建 Ubuntu 云桌面 / 刷新」；
- 新建助手弹窗里点「添加本机」时先**只读检查 runtime 制品**，显示「已就绪（含版本）」或缺失提示，制品缺失时不会生成安装命令；
- 添加本机（`docs/images/add-local-workspace.png`）：点「添加本机」后在工作环境区域列出 Windows / macOS / Linux 三行安装命令与「复制」按钮，底部提示执行后点「刷新」；截图里的一次性令牌已打码为 `token=<redacted>`，地址为本地回环 `127.0.0.1`。

## English summary

This demo covers the real, reproducible local flow: `GET /healthz` health check; local development login with `WS_LOCAL_LOGIN=1`; adding a local machine runtime via the install command (`bun run build:runtime`, with installer `--dry-run` / `--no-restart` / `--config` flags); creating a session and exercising the runtime PTY data plane over HTTP; and the `/ws` prompt flow. Screenshots in [docs/images](images/) come from a fresh isolated deployment (gateway on port 8765, its own PostgreSQL data directory, no assistants and no usable workspace device) and show the real login page, empty workbench, new-assistant dialog and the add-local-machine workspace section with per-OS install commands (the one-time token is redacted; the old first-run onboarding card and model settings screenshots are kept as historical archives); session archive and model settings were removed in v0.2.94 and models are configured by deployment config; no AI conversation is shown. Real AI replies require a valid `LLM_API_KEY` / `LLM_AUTH_TOKEN` — without one, model calls stop at upstream HTTP 401, which is a documented limitation rather than a verified success.