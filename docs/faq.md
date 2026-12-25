# autobot 常见问题（FAQ） / Frequently Asked Questions

> 中文在前，English below。若这里没有你的问题，欢迎在 GitHub Issues 提问：<https://github.com/songzhang-coder/autobot/issues>。

## 中文

### 1. 登录与安全

**Q：`WS_LOCAL_LOGIN=1` 是什么？能用在外网吗？**
A：它开启零配置本地登录（`/api/auth/local/login`），仅用于**本机开发/体验**。开启后任何能访问该网关端口的人都能直接以 `local` 身份进入工作台，所以**不要在生产或公网环境开启**。**对外部署必须关闭 `WS_LOCAL_LOGIN`**（不设置或设为 `0`），并设置 `AUTH_PUBLIC_URL` 为外部可访问地址（如 `https://autobot.example.com`，用于回调与页面链接）。生产环境请使用 Google OAuth（见 `docs/google-login.md`），或经反向代理加认证。页面在开启本机登录时会显示黄色提示条，告诉你当前处于免登模式。

**Q：登出后再点本机登录为什么还能进？**
A：v0.2.7 起，启用 `WS_LOCAL_LOGIN=1` 时登录接口会幂等重建本地开发会话（`local-dev`），登出清掉后再次访问 `/api/auth/local/login` 会重新签发 30 天会话。若要彻底关闭本机登录，请移除该环境变量并重启网关（此时接口返回 404）。

**Q：登录后接口仍返回 401？**
A：确认浏览器带上了 `ws_auth` Cookie、网关与页面同源，且反向代理没有剥掉 Cookie / WebSocket 升级头。直接访问 `GET /api/auth/me` 可判断登录态。

**Q：为什么数据库里 `web_sessions` 有 1 行、`users` 却是 0？**
A：这是预期结果，不是统计 bug。`agent.web_sessions` 记录的是**浏览器登录态**：开启 `WS_LOCAL_LOGIN=1` 时，网关会幂等写入 `token='local-dev'`、`user_id='local'` 一行；登出（`/api/auth/logout`）删掉它，再次 `/api/auth/local/login` 时重建，所以它会在 0/1 之间波动（1 只表示「当前有人登录着」）。`agent.users` 是**账号表**，只有 Google / 企业 OIDC 首次登录才会写入（`apps/server/internal/auth/users.go` 的 `loginUser → insertUserIfAbsent`），本机开发登录是合成身份 `local`，不会写 `users`。判断「有没有真人用过」看 `users` 与登录日志；判断「现在是否在线」看 `web_sessions`。

### 2. 模型配置与密钥加密

> **已移除会话归档与模型设置（改由部署配置模型）**：v0.2.94 起代码里彻底删除了会话归档与模型设置（`/settings/models`、`/api/llm/providers`、`/api/llm/status`、`/api/sessions/archive` 均不再提供）；已有部署库中的归档会话与默认服务商行保留为只读遗留（不删表、不写 DROP）。

**Q：没有配置模型会怎样？**
A：助手会返回结构化的 `session.error`（提示未配置模型），不会静默失败。配置方式：
1. 环境变量：`LLM_PROVIDER`、`LLM_BASE_URL`、`LLM_MODEL`、`LLM_API_KEY`（与 `LLM_AUTH_TOKEN`）；
2. 或通过插件商店的 llm 插件（LLM Switch）添加服务商，再在助手设置的「主 bot 模型」中选择。

**Q：数据库里的旧默认服务商和 `LLM_*` 谁优先？**
A：已有部署库里若存在历史写入的数据库默认服务商行，运行路径仍只读优先解析它，其次才是环境变量 `LLM_*`；v0.2.94 起已移除模型设置页与写接口，不能再通过页面或 API 修改数据库默认服务商，请改用 `LLM_*` 或 llm 插件。

**Q：密钥会回显或落日志吗？**
A：API 响应只返回 `hasApiKey` / `hasAuthToken` 布尔值，不回显明文；密钥写入数据库前用 AES-256-GCM 加密（主密钥由 `AUTOBOT_SECRET_KEY` 提供，支持 `AUTOBOT_SECRET_KEY_VERSION` / `AUTOBOT_SECRET_KEYS` 多版本轮换）。注意：**备份数据库时要同时妥善保管主密钥**，否则密文无法解密；丢失主密钥无法恢复已保存的 key。

**Q：模型连通性怎么验证？**
A：用环境变量配置好 `LLM_*` 并重启网关后直接发一条消息验证；失败时对话里会追加中文下一步说明。

**Q：调用模型报 401/403 或连接失败，先改哪里？**
A：401/403 先核对部署配置的 `LLM_API_KEY` / `LLM_BASE_URL` 与模型权限；404 检查 Base URL 是否带 `/v1` 以及模型名；超时/域名解析失败检查网络与代理；TLS 证书错误需确认服务商证书或网关信任链。原始错误仍保留在同一行，便于对照服务商文档。

### 3. 添加本机与 runtime

**Q：为什么新建助手必须选「工作环境」？**
A：助手通过 runtime 在工作环境里执行命令、读写文件。创建助手时如果还没有可用工作环境，设置弹窗的「工作环境」分区会提示「还没有可用的工作环境」，并给出「添加本机」按钮（启用云桌面时还有「新建 Ubuntu 云桌面」）：点「添加本机」会按 Windows / macOS / Linux 列好安装命令，复制到目标机执行即可。

**Q：生成的安装命令里带 `--no-restart`，是什么意思？**
A：它会避免安装脚本停止本机已有、且由其它配置管理的 runtime / 服务。**特别注意**：在已经承载 autobot 云桌面或其它 runtime 的机器上，直接执行脚本可能停掉自己的 runtime 导致远程会话断开；请优先使用 `--no-restart`，或把 runtime 安装到独立环境。命令里的 token 相当于设备票据，**不要贴到公开聊天/工单里**，泄露后请重新生成。

**Q：不想跑安装脚本，能手动起 runtime 吗？**
A：可以。准备好配置 JSON（包含 `url`、`token`、`workspaceRoot`），以环境变量 `AUTOAI_CONFIG=/path/to/config.json` 直接启动 runtime 二进制即可连上网关。本仓库的隔离端到端测试就是这样启动的。

**Q：runtime 制品从哪里来？**
A：源码构建在仓库根执行 `bun run build:runtime`（需要 Rust 工具链与 ALSA 开发包），产物输出到 `.ws-agents/runtime-artifacts/`（`autoai-runtime-<os>-<arch>` 与同名 `.json` 清单）；网关通过 `WS_AGENTS_ROOT` / `AUTOAI_RUNTIME_ARTIFACTS` 找到它。也可以从 GitHub Releases 下载对应版本制品。

**Q：「添加本机」后一直显示离线 / 如何确认设备已上线？**
A：点「添加本机」后，弹窗会按 Windows / macOS / Linux 分别列出安装命令（每行带「复制」按钮），把命令复制到**目标机器**完整执行，等 runtime 连上网关后回到弹窗点「刷新」，在线设备就会出现在工作环境下拉框里。弹窗本身不做自动倒计时检测；页面后台的工作环境就绪检查仍会定时轮询 `GET /api/runtime/terminals`（每 5 秒一次；新用户后台创建云桌面期间每 2 秒一次）。若长时间未上线：确认命令已在**目标机器**完整执行（不是本机终端复制了一半）；看目标机 runtime 日志是否能连到网关（`/ws/device`）；检查防火墙/代理出站；确认设备票据未过期（过期请重新点「添加本机」生成新命令）；同一台机器已运行其它 autobot runtime 时，安装命令请保留 `--no-restart`，避免抢占或停掉既有进程。也可以在「工作环境/远控」列表手动点刷新查看 `online` 状态。

**Q：Release 里的几个文件分别下哪个、放哪里？**
A：下载 `autobot-server-linux-x64`、`autobot-web-<version>.tar.gz`、`autoai-runtime-linux-x64`（建议连同 `autoai-runtime-linux-x64.json` 清单）与 `SHA256SUMS.txt`。先在同目录执行 `sha256sum -c SHA256SUMS.txt` 校验；然后 server 重命名为 `dist/server/agent-go` 并 `chmod +x`，web 解包到 `dist/web/`，runtime 二进制与同名 `.json` 一起放到 `.ws-agents/runtime-artifacts/`。完整命令见 [quickstart.md](quickstart.md) 方式 D 与 [self-hosting.md](self-hosting.md#45-从-github-release-下载预编译产物可选)。

**Q：为什么某个 Release 里只有 server/web，没有 runtime？**
A：CI 的 `release-assets` 工作流（tag push 或手动 `workflow_dispatch`）只负责构建并上传 server、web 与 SHA256SUMS；Linux runtime 需要在维护者本机用 `bun run build:runtime` 构建后，用 `scripts/upload-release-assets.sh --version <ver> --tag <tag>` 幂等补传（会自动刷新 SHA256SUMS 把 runtime 与清单纳入校验）。若你看到缺少 runtime，可能该版本尚未补传，可以本地构建或等待维护者补齐。

**Q：校验失败或下载到旧版本怎么办？**
A：先确认 `VER` 与 URL 中的 tag 一致（例如 `v0.2.15` 对应 `autobot-web-0.2.15.tar.gz`），重新下载覆盖同名文件后再 `sha256sum -c SHA256SUMS.txt`；仍失败请检查代理/CDN 缓存或从 GitHub Release 页面手工下载。部署后运行 `scripts/smoke.sh`，若 runtime 版本/哈希与本地不一致会直接 FAIL。

**Q：新版 runtime 的 `version` 从哪读？**
A：`GET /api/runtime/version?os=linux&arch=x64` 会读取当前制品清单里的版本号；不带参数时返回 `ok:true` 且 `version` 为空，属正常现象。

### 4. Docker 与一键脚本

**Q：Docker Compose 能直接体验吗？**
A：可以，但定位是**本机体验**：`docker compose up --build` 会构建 web + 网关镜像并启动 PostgreSQL 17；`docker-compose.yml` 演示用 `WS_LOCAL_LOGIN=1`，**只适合本机体验，不要暴露公网**。镜像内置 runtime（`linux/amd64` 与 `linux/arm64` 对应 `autoai-runtime-linux-x64` / `autoai-runtime-linux-arm64`），`docker run` 后 `/api/runtime/version` 直接返回版本，可在「本机环境」直接新建会话，无需再执行 `bun run build:runtime` 或手工放制品。CI 只做 `docker compose config` 静态校验，正式使用前请在自己环境跑一次构建。

**Q：`scripts/quickstart.sh` 会不会影响机器上已有的服务？**
A：不会全局 `pkill`/`systemctl stop`。它只管理自己在 `.autobot/` 下记录的进程（本地 PostgreSQL、网关），日志与 PID 都在该目录；已有 `.env` 不会被覆盖。可用 `--dry-run` 先看它会做什么。

### 5. 常见错误排查

| 现象 | 可能原因 | 处理 |
|---|---|---|
| 打开 `/` 是登录页 | 未登录，或 `WS_LOCAL_LOGIN` 未开且未配 Google 登录 | 访问 `/api/auth/local/login`（仅本机），或配置 Google 登录 |
| 接口 401 | 没带 `ws_auth` Cookie / 代理剥离 Cookie | 确认同源与代理头；`/api/auth/me` 自检 |
| `session.error` 提示未配置模型 | 无 `LLM_*` 且数据库无默认服务商 | 在部署配置（`.env`）中配 `LLM_*` 后重启网关 |
| `/api/version` 或 `/api/health` 404 | 这些路径不存在 | 用 `GET /healthz`；runtime 版本用 `/api/runtime/version?os=…&arch=…` |
| `/settings/models` 或 `/api/llm/status` 返回 404 | v0.2.94+ 已移除模型设置 | 预期行为：模型改由部署配置（`LLM_*`）或 llm 插件提供 |
| 新建助手报 400（缺 workspaceDevice） | 没有在线工作环境 | 先「添加本机」并等 runtime 上线 |
| runtime 一直离线 | token 失效、网络/代理不通、`AUTOAI_CONFIG` 路径错误 | 看 runtime 日志；重新生成设备票据；确认 `url` 指向 `/ws/device` |
| 端口被占用 | 18080/8765/15432 已被其它进程使用 | 改 `WS_PORT` / `AUTOBOT_PORT` / `DATABASE_URL` 端口 |
| 数据库连不上 | PostgreSQL 未启动或连接串错误 | 检查 `DATABASE_URL`；`psql` 手工连通后再启动网关 |
| 保存的 key 解密失败 | 主密钥变更或未设置 | 恢复原 `AUTOBOT_SECRET_KEY`（或旧版本密钥列入 `AUTOBOT_SECRET_KEYS`）后用迁移工具重加密 |
| 云桌机群面板「添加节点 / 排水并迁移 / 退役节点 / 拉取镜像」失败 | 登录态失效、无管理权限、节点状态变化、加入令牌过期，或网关未启用云桌机群存储 | 面板会按原因给出中文下一步：401 重新登录、403 联系管理员、节点未知或已退役先点「刷新」、加入令牌过期重新点「添加节点」、提示 `node store unavailable` 时检查网关是否启用云桌机群存储；其它 5xx 稍后重试并查看网关日志 `logs/gateway.log` |
| 聊天气泡里的 `@workspace` 图片/视频/音频预览加载失败 | 文件被移动或删除、登录态失效、没有工作区权限，或网关/网络暂时不可用 | 预览会回退成文件卡片并在下方显示原因与下一步：404 刷新会话或让发送方重新发送，401 重新登录后重试，403 确认工作区权限，超时/网络错误检查网关后重试，5xx 稍后重试 |

---

## English

### 1. Login and security

**Q: What is `WS_LOCAL_LOGIN=1`? Can I use it on a public server?**
A: It enables zero-config local login (`/api/auth/local/login`) for **local development and demos only**. Anyone who can reach the gateway port can enter the workbench as `local`, so **never enable it in production or on the public internet**. **For any externally reachable deployment, disable `WS_LOCAL_LOGIN`** (unset or `0`) and set `AUTH_PUBLIC_URL` to the externally reachable address (for example `https://autobot.example.com`) so callbacks and page links use it. Use Google OAuth (see `docs/google-login.md`) or an authenticating reverse proxy instead. The UI shows a yellow notice while local login is enabled.

**Q: Why can I log in again right after logging out?**
A: Since v0.2.7, local login idempotently recreates the `local-dev` session when `WS_LOCAL_LOGIN=1` is set. Remove the variable and restart the gateway to disable it completely (the endpoint then returns 404).

**Q: API calls still return 401 after login?**
A: Make sure the `ws_auth` cookie is sent, the UI and gateway share an origin, and your proxy forwards cookies and WebSocket upgrade headers. `GET /api/auth/me` is a quick check.

**Q: Why does the database show 1 row in `web_sessions` but 0 in `users`?**
A: That is expected, not a bug. `agent.web_sessions` tracks **browser login state**: with `WS_LOCAL_LOGIN=1` the gateway idempotently writes one row with `token='local-dev'`, `user_id='local'`; `/api/auth/logout` deletes it and `/api/auth/local/login` recreates it, so it flips between 0 and 1 (1 only means "someone is logged in right now"). `agent.users` is the **account table**, written only on the first Google / enterprise OIDC login (`loginUser → insertUserIfAbsent` in `apps/server/internal/auth/users.go`); local dev login uses the synthetic `local` identity and never writes `users`. Use `users` (plus login logs) to tell whether real people have used the instance, and `web_sessions` to tell whether someone is online right now.

### 2. Model configuration and secret encryption

> **Session archive and model settings removed (models are configured by deployment config)**: as of v0.2.94 the code no longer ships session archiving or the model settings page (`/settings/models`, `/api/llm/providers`, `/api/llm/status`, `/api/sessions/archive` are gone). Existing archived sessions and default-provider rows in deployed databases stay as read-only legacy data (no drops, no destructive migration).

**Q: What happens if no model is configured?**
A: The assistant returns a structured `session.error` saying no model is configured (it fails loudly, not silently). Configure it via:
1. Environment: `LLM_PROVIDER`, `LLM_BASE_URL`, `LLM_MODEL`, `LLM_API_KEY` (or `LLM_AUTH_TOKEN`); or
2. The llm plugin (LLM Switch) from the plugin store, then pick it under "主 bot 模型" in the assistant settings.

**Q: Which wins, an existing DB default provider or `LLM_*`?**
A: If a deployed database still holds a legacy default-provider row, the read-only runtime path prefers it over `LLM_*`; since v0.2.94 the page and write APIs are gone, so configure models through `LLM_*` or the llm plugin instead.

**Q: Are API keys echoed back or logged?**
A: Responses only expose `hasApiKey` / `hasAuthToken` booleans. Secrets are encrypted at rest with AES-256-GCM before hitting the database, using a master key from `AUTOBOT_SECRET_KEY` (with `AUTOBOT_SECRET_KEY_VERSION` / `AUTOBOT_SECRET_KEYS` for rotation). **Back up the master key together with your database** — losing it means stored keys cannot be decrypted.

**Q: How do I verify connectivity?**
A: Configure `LLM_*` in the deployment config, restart the gateway, and send a message; failures append a Chinese next-step hint in the conversation.

**Q: Model calls fail with 401/403 or connection errors — what should I check first?**
A: For 401/403 check `LLM_API_KEY` / `LLM_BASE_URL` and model permissions in your deployment config; for 404 check whether the Base URL includes `/v1` and whether the model name is valid; for timeouts/DNS failures check network and proxy; for TLS certificate errors verify the provider certificate or the gateway trust chain. The raw error stays on the same row for cross-checking provider docs.

### 3. Adding a machine and the runtime

**Q: Why does creating an assistant require a workspace?**
A: Assistants execute commands and edit files through the runtime inside a workspace. When you create an assistant and no workspace is available yet, the "Workspace" section of the settings dialog says "No workspace available yet" and offers an "Add this machine" button (plus "New Ubuntu cloud desktop" when cloud desktops are enabled): clicking "Add this machine" lists install commands for each platform to copy and run on the target machine.

**Q: What does `--no-restart` in the install command do?**
A: It prevents the installer from stopping existing runtime/service processes managed by another config. **Important:** on a machine that already hosts an autobot workspace/runtime, running the installer without care may stop your own runtime and drop your remote session. Prefer `--no-restart` or a dedicated environment. The token in the command is a device ticket — **do not paste it into public chats or tickets**; regenerate it if leaked.

**Q: Can I start the runtime manually instead of running the installer?**
A: Yes. Write a JSON config with `url`, `token`, and `workspaceRoot`, then launch the runtime binary with `AUTOAI_CONFIG=/path/to/config.json`. Our isolated end-to-end test starts it exactly this way.

**Q: Where do runtime artifacts come from?**
A: Run `bun run build:runtime` at the repo root (requires a Rust toolchain and ALSA dev packages). It writes `autoai-runtime-<os>-<arch>` plus a matching `.json` manifest under `.ws-agents/runtime-artifacts/`, which the gateway locates via `WS_AGENTS_ROOT` / `AUTOAI_RUNTIME_ARTIFACTS`. You can also download artifacts from GitHub Releases.

**Q: After clicking "Add this machine", the device stays offline — how do I confirm it came online?**
A: After clicking "Add this machine", the dialog lists install commands for Windows, macOS and Linux (each with a copy button); run the command to completion **on the target machine**, then come back and click "Refresh": once the runtime connects to the gateway, the workspace dropdown lists the online device so you can select it. The dialog does not run a countdown check itself; the page still polls `GET /api/runtime/terminals` in the background (every 5 seconds, or every 2 seconds while a new user's cloud desktop is being seeded). If it never comes online: make sure the command actually ran to completion **on the target machine** (not half-copied into a local terminal); check the runtime log there for a successful connection to `/ws/device`; verify outbound firewall/proxy rules; regenerate the command if the device ticket expired; and keep `--no-restart` when another autobot runtime already runs on that machine. You can also refresh the workspace/remote list to inspect the `online` flag manually.

**Q: Which files in a Release should I download, and where do they go?**
A: Download `autobot-server-linux-x64`, `autobot-web-<version>.tar.gz`, `autoai-runtime-linux-x64` (plus the `autoai-runtime-linux-x64.json` manifest) and `SHA256SUMS.txt`. Verify first with `sha256sum -c SHA256SUMS.txt`; then rename the server to `dist/server/agent-go` and `chmod +x`, extract web into `dist/web/`, and place the runtime binary together with its `.json` manifest in `.ws-agents/runtime-artifacts/`. Full commands are in Option D of [quickstart.en.md](quickstart.en.md) and in [self-hosting.en.md](self-hosting.en.md#45-downloading-prebuilt-artifacts-from-github-releases-optional).

**Q: Why does a Release only contain server/web and no runtime?**
A: The CI `release-assets` workflow (tag push or manual `workflow_dispatch`) builds and uploads only the server, web bundle and SHA256SUMS. The Linux runtime is built locally by a maintainer with `bun run build:runtime` and uploaded idempotently via `scripts/upload-release-assets.sh --version <ver> --tag <tag>`, which also refreshes SHA256SUMS to include runtime and manifest. If a release is missing the runtime, it may not have been supplemented yet — build locally or wait for the maintainer.

**Q: Verification fails or I downloaded the wrong version — what now?**
A: Make sure `VER` matches the tag in the URL (for example `v0.2.15` → `autobot-web-0.2.15.tar.gz`), re-download over the same filename and run `sha256sum -c SHA256SUMS.txt` again; if it still fails, check proxy/CDN cache or download manually from the GitHub Release page. After deploying, run `scripts/smoke.sh`: it FAILs if the runtime version/hash does not match the local artifact.

**Q: Where does `/api/runtime/version` read the version from?**
A: `GET /api/runtime/version?os=linux&arch=x64` reads the version from the artifact manifest. Without query parameters it returns `ok:true` with an empty `version`, which is expected.

### 4. Docker and quickstart

**Q: Can I use Docker Compose directly?**
A: Yes, for **local evaluation**: `docker compose up --build` builds web + gateway images and starts PostgreSQL 17. The bundled `docker-compose.yml` enables `WS_LOCAL_LOGIN=1` for demos — **do not expose it publicly**. The image bundles the runtime for its architecture (`linux/amd64` → `autoai-runtime-linux-x64`, `linux/arm64` → `autoai-runtime-linux-arm64`), so `/api/runtime/version` reports a version right away and you can create sessions in the local environment without running `bun run build:runtime`. CI validates the file with `docker compose config` only, so do a real build in your own environment before relying on it.

**Q: Does `scripts/quickstart.sh` touch my existing services?**
A: No global `pkill` or `systemctl stop`. It only manages the processes it records under `.autobot/` (local PostgreSQL, gateway); PID files and logs stay there, and an existing `.env` is never overwritten. Use `--dry-run` to preview.

### 5. Troubleshooting

| Symptom | Likely cause | Fix |
|---|---|---|
| `/` shows the login page | Not logged in, or `WS_LOCAL_LOGIN` disabled without Google login | Open `/api/auth/local/login` (local only) or configure Google login |
| API returns 401 | Missing `ws_auth` cookie / proxy strips cookies | Check origin and proxy headers; verify with `/api/auth/me` |
| `session.error` says no model configured | No `LLM_*` and no DB default provider | Set `LLM_*` in the deployment config (`.env`) and restart the gateway |
| `/api/version` or `/api/health` returns 404 | Those routes do not exist | Use `GET /healthz`; runtime version via `/api/runtime/version?os=…&arch=…` |
| `/settings/models` or `/api/llm/status` returns 404 | Model settings were removed in v0.2.94 | Expected: models come from deployment config (`LLM_*`) or the llm plugin |
| Creating an assistant returns 400 (missing workspaceDevice) | No online workspace | Add your machine and wait for the runtime to come online |
| Runtime stays offline | Expired ticket, blocked network/proxy, wrong `AUTOAI_CONFIG` | Check runtime logs; regenerate the device ticket; ensure `url` points to `/ws/device` |
| Port already in use | 18080/8765/15432 taken | Change `WS_PORT` / `AUTOBOT_PORT` / `DATABASE_URL` port |
| Database connection refused | PostgreSQL not running or wrong DSN | Check `DATABASE_URL`; verify with `psql` before starting the gateway |
| Stored key cannot be decrypted | Master key changed/missing | Restore the original `AUTOBOT_SECRET_KEY` (or list old keys in `AUTOBOT_SECRET_KEYS`) and re-encrypt with the migration tool |
| Cloud-desktop fleet panel actions (Add node / Drain and migrate / Retire node / Pull image) fail | Session expired, missing admin permission, node state changed, expired join token, or cloud-desktop fleet storage not enabled on the gateway | The panel shows a localized next step per cause: 401 → sign in again, 403 → contact an administrator, unknown or retired node → click Refresh, expired join token → click Add node again, `node store unavailable` → check that cloud-desktop fleet storage is enabled; for other 5xx errors retry later and inspect `logs/gateway.log` |
| Inline `@workspace` image/video/audio preview fails | File moved or deleted, session expired, missing workspace permission, or gateway/network unavailable | The preview falls back to a file card and shows the cause plus next step below it: 404 → refresh the session or ask the sender to resend, 401 → sign in again, 403 → check workspace permissions, timeout/network → check the gateway and retry, 5xx → retry later |
