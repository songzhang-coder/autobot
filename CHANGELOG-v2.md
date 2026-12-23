# autobot v2 变更日志（v2 分支）

> 本文件只记录 **v2 预发布线**（`2.0.0-alpha.N`）。稳定线 `v0.2.x` 的变更见 main 分支的 [`CHANGELOG.md`](CHANGELOG.md)。
> 两个文件互相独立，避免 v2 与 v0.2.x 并行维护时的合并冲突。
> 在途变更临时放在 `## 未发布` 段，发布时归并进对应 `## [X.Y.Z]` 段。

## [2.0.0-alpha.7] - 2026-12-24

本版是**实测修正版**：把 R28「外部用户首次上手」演练发现的文档摩擦与 R29 定位的 daemon 日志计数/耗时口径问题随新资产发布。无协议/schema 破坏性变更（本地库 schemaVersion=12 与 alpha.6 相同）。

### 文档修正（R28 + R29）

- `docs/v2-quickstart.md` 三处实测摩擦修正：补 `mkdir -p ~/autobot-workspace`（否则 `--v2-doctor` workspace 项 FAIL）；
  说明模型取值优先级（`v2bot.bots[].model` 非空时优先于 `v2bot.llm.model`，`--v2-init --model X` 同时写入两处）；
  说明 `--v2-status --json` 空库（配置存在、db 未创建）`schemaVersion=0` 退出 0，配置文件不存在时退出码 1。
- 配置路径统一：`docs/v2.md`、`docs/v2-ops.md` 中的 `~/.autoai/v2.json` 示例全部改为 quickstart / v2-node 已用的
  `~/.config/autobot/v2.json`（`--v2-init`/`--v2-daemon` 等 v2 子命令要求显式 `--config PATH`）。

### daemon 日志计数与耗时口径修复（R29）

- `dur_ms`（文本）/ `durMs`（`--v2-log-json`）：改按真实毫秒计算（原为整秒差，不足 1 秒的唤醒恒显示 0）。
- `rounds`：改为实际 LLM 请求轮次（无工具调用的一次直接回复 = 1；1 次工具轮 + 最终回复 = 2）；
  `toolRounds` 上限改用独立 `tool_rounds` 计数，`tools`/`toolCalls` 语义不变。
- 新增 `apps/runtime/tests/v2bot_daemon_log.rs`（文本与 JSON 日志各一例）；`docs/v2-ops.md` 补充 `rounds`/`durMs`/`message` 语义。

### alpha.6 → alpha.7 升级注意点

- 配置、本地库（默认 `~/.local/share/autobot/runtime-v2.db`）与 `~/.config/autobot/` 保留，无需重新 `--v2-init`；
  启动时仅做只向前 schema 迁移（schemaVersion 仍为 12）。
- **alpha.6 的 runtime 资产仍输出旧日志口径**（`dur_ms=0 rounds=0`）；若依赖 daemon 日志排障/监控，请换用 alpha.7 资产。
- 升级步骤同「alpha 之间升级」：停旧 `--v2-daemon`/`--v2-node` → 备份本地库 → 替换二进制与同名 `.json` → 跑 `--v2-check-config`/`--v2-status`。

### 已知偏差与未做

- 与 alpha.6 相同：Windows mTLS 真实公网 CA 握手与 Windows 上的 `v2-node-e2e.sh`/chaos 未实测；
  `exec`/`env_clear` 仅 Unix；macOS 资产仅构建验证；双执行面合并/mTLS required/HA/metrics/IAM 仍未做；
  `v2-release-verify.yml` 在 `v2` 合入默认分支前面向 API 不可调度。
- alpha.6 的 tag run（`51378681051`）前两次因 GitHub 托管 macOS arm64 runner 容量排队被取消，第 3 次重跑 11/11 success；alpha.6 tag/Release 未移动。


## [2.0.0-alpha.6] - 2026-12-23

本版是**发布流水线修复版**：修复 alpha.5 tag 触发的 `v2-release` 中 `verify release` 步骤失败的问题（PR #86），
并附带 alpha 之间升级文档小修。无新功能、默认行为与 alpha.5 一致。

### 发布流水线修复（PR #86）

- 根因：`v2-release.yml` 的 `verify` job 中，`Verify runtime sidecar manifests` 步骤误包含了上一阶段末尾的
  `GITHUB_STEP_SUMMARY` 块，在 `set -u` 下引用未定义的 `OUT`/`STATUS_OUT` 报 `unbound variable`；
  alpha.5 的 tag run（`51225785770`）因此 10/11 success，仅 `verify release` failure（清单校验本身已 5/5 通过）。
- 修复：把 summary 块移回 `Verify runtime artifact v2 capabilities (linux-x64)` 步骤末尾；新增只读事后验收
  workflow `.github/workflows/v2-release-verify.yml`（`workflow_dispatch` 需 workflow 位于默认分支 `main`，
  当前从 `v2` 分支暂无法触发，属已知限制）。
- 说明：alpha.5 的 tag 未移动、Release 未改动，其 tag run 保持红色记录；**自 `v2.0.0-alpha.6` 起** tag 触发的
  `v2-release` 应 11/11 全 success。

### 文档小修

- `docs/v2-quickstart.md` 新增「alpha 之间升级」：停旧进程 → 备份本地库 → 替换 `autoai-runtime` 二进制与 `.json`
  → 保留 `~/.config/autobot/` 配置直接启动，无需重新 `--v2-init`；附回滚与校验提示。
- 修正 `docs/quickstart(.en).md` 与 `docs/v2-quickstart.md` 中「runtime 资产自哪个 alpha 起内置 v2 特性」的表述：
  应为自 `v2.0.0-alpha.4` 起（alpha.3 因仅 3/13 资产已弃用）。

### 已知偏差与未做

- 与 alpha.5 相同：Windows mTLS 真实公网 CA 握手与 Windows 上的 `v2-node-e2e.sh`/chaos 未实测；
  `exec`/`env_clear` 仅 Unix；macOS 资产仅构建验证；双执行面合并/mTLS required/HA/metrics/IAM 仍未做；
  `v2-release-verify.yml` 在 `v2` 合入默认分支前面向 API 不可调度。

## [2.0.0-alpha.5] - 2026-12-23

本版在 `v2.0.0-alpha.4` 基础上合入 **R25 多 bot 并发唤醒与单轮墙钟预算**，并带上 alpha.4 的发布修正
（R23b I0：Windows sidecar `.json` 生成缺陷 + `v2-release` 清单校验加固）。alpha.4 的 tag 与 Release 不回填、
不移动；**请使用 `v2.0.0-alpha.5`**。

### 多 bot 并发唤醒与单轮预算（R25）
- `daemon.concurrency`（默认 1，clamp 1..4）：调度器可并行唤醒多个 bot 的 wake run，单 bot 内仍串行；
  wake 幂等标识不变。
- `turnBudgetSec`（默认 0 = 不限，clamp 0..3600）：单轮墙钟预算到点后终止本轮并在 wake run 记录原因。
- 可观测：`--v2-status --json` 输出并发与预算配置，`--v2-check-config` 展示摘要；`docs/v2-ops.md` §18 补并发/预算说明、
  压测方法与实测数据。
- 新增 `tests/v2bot_concurrency.rs` 与 `scripts/v2-concurrency-bench.sh`；CI 侧并发时序断言改用 best-of-N 最小耗时，
  降低共享 runner 抖动导致的偶发失败。
- 验证：cargo 315 passed / 0 failed；`v2-node-e2e.sh` 444 passed / 0 failed（schemaVersion 断言跟到 12）。

### 发布修补（alpha.4 修正，R23b I0）
- 修复 `scripts/write-runtime-manifest.sh`：GNU coreutils 对含反斜杠文件名会在哈希前加 `\` 前缀
  （Windows runner 的 `D:\a\...` 路径），此前生成的 Windows `.json` 非法（`json.Unmarshal` 失败）；
  现在剥离前缀并强校验 64 位 hex，异常输出直接失败、不写产物。
- 新增 `scripts/verify-runtime-manifests.py`：逐份校验 5 平台 `.json` 合法且 version/clientKind/os/arch/size/sha256
  与资产一致；`v2-release` 的 `verify release` 增加下载全部 runtime 资产并运行该脚本，堵住「清单非法但 CI 全绿」。
- `v2.0.0-alpha.4` 的 Windows `.json` 与 `SHA256SUMS.txt` 已按同名替换修补（不移动 tag、不改 body）；本版起新产物自带该修正。

### 兼容性与升级
- 本地 SQLite schema 仍为 v12，无迁移；网关 PG 无新迁移（仍 `075_channel_im_trust.sql` / `076_v2_event_webhooks.sql`）。
- 默认并发仍为 1（与 alpha.4 行为一致），`turnBudgetSec=0` 不限时；提高并发需显式配置并自评资源。
- 安全默认值不变：`permissionPolicy=deny`、`exec` 关闭、`tools.memory.enabled=false`、mTLS 仍 `optional`；
  `WS_LOCAL_LOGIN=1` 仅限本机调试，对外部署必须关闭并配置正式登录与 HTTPS。
- 发布线隔离：本版只在 `v2` 与 `v2.0.0-alpha.5` 预发布/镜像 tag 生效，不改 main、不推 `latest` 镜像。

### 已知偏差与未做
- Windows mTLS 真实公网 CA 握手、Windows 上的 `v2-node-e2e.sh`/chaos 仍未实测；`exec` 实跑与 `env_clear`
  端到端用例仍 Unix-only；macOS 仅构建与 `--version` 校验。
- 未做：双执行面合并（仍保留 `/ws/device`）、mTLS `required`、HA/多实例、`/metrics` 新指标、企业 IAM、
  真实公网反向代理示例；R13 真实模型 Key 演示、R16 真实 IM 凭据联调仍未做。
- 并发默认 1：多 bot 并发收益需在真实负载下评估，不作为默认行为。

## [2.0.0-alpha.4] - 2026-12-23

本版是**发布修补版**：修复 Windows runtime 在 `v2-bot`/`v2-node` 特性下编译失败的问题（`std::os::fd::OwnedFd`
在非 Unix 平台不可用），并合入 R24 Windows 节点验收（`windows-latest` CI 编译 + 全量 Rust 测试 + CLI 冒烟）。
`v2.0.0-alpha.3` 因该编译失败只上传了 3/13 资产（server、web tar、SHA256SUMS），已弃用；**请改用 `v2.0.0-alpha.4`**，
它是 v2 首个 13 资产完整的预发布（server + web + 5 平台 runtime 及 `.json` + `SHA256SUMS.txt`）。
本地 SQLite schema 仍为 v12，无新迁移；`permissionPolicy` 仍默认 `deny`，`WS_V2_NODE` 仍默认关闭，不改 main 的 `v0.2.x` 发布链。

### Windows 节点验收与平台差异修复（R24）

- CI：`.github/workflows/v2-ci.yml` 新增 `windows` job（`windows-latest`）：`cargo test --features headless,v2-bot,v2-node`
  + `cargo build --release` + CLI 冒烟（`--v2-init` / `--v2-check-config` / `--v2-status --json`）；PR 与 push 均运行，
  合并后 run 全 6 job success（含 windows）。
- 沙箱：`apps/runtime/src/v2bot/sandbox.rs` 引入平台别名 `#[cfg(unix)] pub type LandlockFd = std::os::fd::OwnedFd;` /
  非 Unix 为 `()`，`prepare_landlock` 按 Linux x86_64/aarch64 门控；Windows 上 Landlock 不可用时按既有规则降级/拒绝。
- 锁：`scheduler.rs` 统一用跨平台 `File::try_lock`（Windows 走 `LockFileEx`，进程退出由内核释放，残留 `.lock`
  不再阻塞下次启动）；失败文案给出原因与处理建议。
- status / doctor：Windows 分支说明（`PLATFORM_PERM_NOTE` / `LOCK_RELEASE_NOTE`），token 权限在非 Unix 平台跳过
  mode 检查并在 doctor/audit 标注；doctor 平台项在 Windows 不判 FAIL。
- 路径与查找：`home_dir()` 在 Windows 优先 `USERPROFILE`（避免 Git Bash MSYS 的 `HOME=/c/...` 误解析）；
  `find_executable` 按 `PATHEXT` 补全并校验扩展名（无扩展名普通文件不视为可执行）；token 权限改用 ACL 收紧
  （`icacls "%USERPROFILE%\.config\autobot\node.token" /inheritance:r /grant:r "%USERNAME%:R"`，见 `docs/v2-node.md` §4.1）。
- 文档与测试：`docs/v2-node.md` §4.1 与 `docs/v2-ops.md` 补 Windows 路径/锁/排障；新增 `tests/v2bot_windows.rs`，
  并对既有平台相关用例按平台条件断言（`v2bot_audit` / `v2bot_node_tls` / `v2bot_sandbox` / `v2bot_status`）。

### 发布修补

- 修复 `v2.0.0-alpha.3` 的 `v2-release` 失败根因：`runtime (windows-x64)` 编译报
  `E0433`：cannot find `fd` in `os`（`prepare_landlock` 签名使用 Unix-only `std::os::fd::OwnedFd`），
  导致 `upload runtime assets` / `image (multi-arch)` / `verify release` 被跳过。
- `v2.0.0-alpha.4` 为 v2 首个 **13 资产完整预发布**：`autobot-server-linux-x64`、`autobot-web-2.0.0-alpha.4.tar.gz`、
  5 平台 runtime（`linux-x64` / `linux-arm64` / `darwin-x64` / `darwin-arm64` / `windows-x64.exe`）各带 `.json` 清单、
  `SHA256SUMS.txt`（12 行）；镜像只推 `ghcr.io/songzhang-coder/autobot:v2.0.0-alpha.4`（amd64 + arm64，不推 `latest`）。
- `v2.0.0-alpha.3` 的 tag 与 Release 保持原样（仅 3 资产、已弃用，不补资产、不移动 tag）。

### 兼容性与升级

- 本地 SQLite schema 仍为 **v12**，无新迁移；从 alpha.3 升级只替换 runtime 二进制与 web 资产，配置与库兼容。
- 网关 PG 无新迁移（仍为 `075_channel_im_trust.sql` / `076_v2_event_webhooks.sql`）。
- 安全默认值不变：`permissionPolicy=deny`、`exec` 关闭、`tools.memory.enabled=false`、mTLS 仍 `optional`；
  `WS_LOCAL_LOGIN=1` 仅限本机调试，对外部署必须关闭并配置正式登录与 HTTPS。
- 发布线隔离：本版只在 `v2` 与 `v2.0.0-alpha.4` 预发布/镜像 tag 生效，不改 main、不推 `latest` 镜像。

### 已知偏差与未做

- R13 真实演示录屏未做：缺可用的模型 Key，本版不编造演示内容。
- R16 真实 IM 联调未做：缺企业微信/Telegram 凭据与公网 HTTPS 回调；仅交付 mock 与通道骨架。
- Windows 节点主路径已由 `windows-latest` CI 验收（编译 + 全量 Rust 测试 + CLI 冒烟，见 `docs/v2-node.md` §4.1），
  但 **Windows mTLS 真实公网 CA 握手未实测**；`v2-node-e2e.sh` / chaos（需 PostgreSQL 与端口）仍只在 Linux 验收，
  `exec` 实际执行与 `env_clear` 端到端用例仍为 Unix-only；macOS 也仅做构建与 `--version` 校验。
- `v2.0.0-alpha.3` 资产不完整（3/13）已在 Release/文档标注弃用；`/releases/latest` 仍指向 main 的 `v0.2.91`。
- 未做：双执行面合并（仍保留 `/ws/device`）、mTLS `required` 强制、HA/多实例、`/metrics` 新指标、
  企业 IAM、真实公网反向代理示例。

## [2.0.0-alpha.3] - 2026-12-23

本版把 `v2.0.0-alpha.2` 之后的 R1–R22 切片归并发布：新增第一方 IM 骨架、三层记忆与 Web 记忆页、
签名 webhook 与唤醒控制、任务历史页、模板与试运行预览、安全审计与红队 CI、exec 沙箱与审批 UI、
token 用量/费用/预算、provider 失败回退与 Ollama/vLLM 接入、备份/恢复与升级 runbook、doctor 自检等。
**runtime 资产自本版起内置 `v2-bot`/`v2-node` 特性**（alpha.2 资产不含），下载即可跑常驻 bot 与节点通道。
本地 SQLite schema 升到 v12；网关 PG 只做增量迁移（`075_channel_im_trust.sql`、`076_v2_event_webhooks.sql`），
`WS_V2_NODE` 仍默认关闭，`permissionPolicy` 仍默认 `deny`，不改 main 的 `v0.2.x` 发布链。

### O1a 首次上手降级（R1）

- `scripts/quickstart.sh` 在 PATH 找不到 `cargo` 时不再直接失败：跳过 runtime 构建，网关/Web 照常启动，
  并打印从 GitHub Release 下载 `autoai-runtime-<平台>` + `.json` 清单的两文件命令与 SHA256 校验步骤；
  `--no-runtime` 显式跳过；「添加本机」需要 runtime 时再补，不影响先跑通网关。
- 修复 quickstart 文档中 `sed` 提取 SHA256 的转义（`\1`），macOS/Linux 复制命令可直接执行。
- 文档：`docs/quickstart.md` / `docs/quickstart.en.md` 补「没有 Rust 也能先跑」与 runtime 补装路径。

### O2a 第一方 IM（Telegram/mock）通道骨架（R12）

- 网关新增 IM 通道信任链（迁移 `075_channel_im_trust.sql`）：配对码、白名单、每用户/每会话限流、
  入站幂等（`update_id`）与审计；新增 `/api/channel/im/{inbound,pair,reply,...}` 接口与配置。
- 新增纯标准库 mock Telegram Bot API（`scripts/mock-im/mock_telegram.py`）与 listen 形态通道插件骨架
  （`scripts/mock-im/telegram_channel_plugin.py`）：长轮询 `getUpdates` → `inbound` → `channel.reply` → `sendMessage`，
  无真实 Token 也能端到端验证。
- 文档：`docs/v2.md` §25（组件/命令/配对与白名单/审计与隐私口径）。
- 未做：真实 Telegram / 企业微信联调（缺 Token 与公网 HTTPS 回调），本版只交付 mock 与骨架。

### O3a 三层记忆存储（R6）

- 本地 SQLite schema v10：新增 `memories`（`profile` / `projects` / `episodic` 三层，`deleted_at` 软删、
  同 key 活记忆唯一）与 `memories_fts`（FTS5 trigram，触发器同步），支持中文检索。
- 新增 `--v2-memory list|search|add|forget|export|stats` 只读/写入 CLI（按 `--bot`/`--layer` 过滤、`--json`）。
- 文档：`docs/v2-ops.md` §12（表结构、中文检索、回滚）。

### O3b 记忆注入分层与写入确认（R8）

- `memories` 接入 system 提示：profile 常驻、projects 按唤醒文本/workspace 关键词命中、episodic 检索 top-k；
  每条带 `id/layer/key/source/updatedAt` 标注，已忘记不注入；遗留 `MEMORY.md` 与 DB 块共享 `memoryMaxChars` 总预算。
- 新增 `memory_add` / `memory_forget` agent 工具，默认不暴露（`tools.memory.enabled=false`）；启用后写入默认
  `ask`，复用浏览器确认门，批准才落库，拒绝/超时/无通道均不写入；确认请求不带记忆正文。
- 文档：`docs/v2.md` §26、`docs/v2-ops.md` §13（预算、确认策略与排障）。

### O3c Web 记忆页与网关记忆代理（R9）

- Web 新增「助手记忆」页：查看/编辑/搜索/新建/忘记，按层过滤；浏览器只访问网关 REST，runtime 不监听入站 HTTP。
- 网关复用 `/ws/v2/node` 代理到 runtime 本地 SQLite：协议新增 live-only `memory.request` / `memory.response`
  （白名单 22→24，共享 fixtures 14→16），`action ∈ list|search|add|update|forget`，limit 默认 50/上限 200。
- 鉴权沿用 Cookie 会话 + 节点/助手归属校验；不改 PG 表、不写 outbox、不打印记忆正文到日志。
- 文档：`docs/v2.md` §29；I0 修正 `docs/ws-v2-node-protocol.md` §17 记忆代理 HTTP 状态映射。

### O4a 签名 webhook 入口与唤醒控制（R10）

- 网关新增迁移 `076_v2_event_webhooks.sql`：`bot_event_hooks`（加密 secret、窗口秒数、每分钟上限、enabled）、
  `bot_event_deliveries`（`UNIQUE(bot_id,event_id)` 幂等）、`bot_event_replays`（重放指纹与清理）。
- 新增签名事件入口：外部事件校验 HMAC/时间窗/速率后转 `turn.prompt{trigger:"event"}` 下发节点；
  runtime 本地 `wake_runs` 增 `trigger`/`event_id` 等列（schema v12）。
- 新增唤醒控制：`wake.control` 协议帧与 CLI（暂停/恢复/重跑/队列查看），`--v2-status` 与 Web 可见暂停态。
- 文档：`docs/v2.md` §30；本切片不接公网域名/反代与真实 GitHub/IMAP 凭据，不提供 Web 管理页。

### O4b Web 任务历史页与失败通知（R11）

- 网关新增 live-only `wake.history.request` / `wake.history.response`，REST
  `GET /api/runtime/nodes/{ref}/wake-history?botId=&status=&queueStatus=&limit=`（节点/助手归属校验、节点在线）。
- Web 新增「任务历史」页：run 状态、触发来源、耗时、错误摘要、队列与暂停/重跑操作；失败时弹 Toast 通知。
- I0：移除 `/tasks` 旧重定向、保留任务历史页路由；修正文档中的 403/404/409、去重键、通知条数与 wake.get 表述。
- 未做：真实 IM 通知发送（依赖 O2 真实凭据），本版只做站内 Toast。

### O5a 分级安全审计（R3）

- 新增 `--v2-security-audit [--json]`：只读检查配置/权限/凭据/网络暴露等项，输出 PASS/WARN/FAIL 与中文修法；
  退出码 0=无 FAIL、1=有 FAIL、2=配置错误，可进 CI 与发布前自查。
- 文档：`docs/v2.md`（安全审计章节）与 `docs/v2-ops.md`。

### O5b 提示注入红队用例（R4）

- 新增 O5b 提示注入语料与离线 runner（`scripts/v2-redteam*`、用例集），覆盖工具越权、密钥套取、
  角色劫持等场景，输出可复核的通过/失败明细；不依赖外部模型与凭据。

### O5c 红队用例进 v2-ci（R5）

- `.github/workflows/v2-ci.yml` 新增 `redteam` job：跑 O5b 用例集，并断言负对照退出码 101，防止用例被静默跳过；
  与 runtime/go/web job 并行，失败即阻断。

### O5d exec 沙箱三选与审批 UI 强化（R20）

- `v2bot.tools.exec.sandbox` 新增 `mode=off|auto|bwrap|landlock|docker`（默认 `off`，`allowUnsafe=false`）：
  请求的沙箱不可用时默认拒绝 exec，显式 `allowUnsafe=true` 才降级并每次返回中文告警；`auto` 按可用性探测。
- 新增沙箱探测、三命令联动与文档（`docs/v2-ops.md` §15）；不改 `permissionPolicy` 默认值（仍 `deny`）。
- Web 工具审批卡片强化：工具名、脱敏参数摘要、风险级别、状态与倒计时；批准/拒绝/超时语义不变。
- 文档：`docs/v2.md` §28。

### O6a token 用量、费用估算与预算暂停（R14）

- runtime 新增 `llm_usage` 表（schema v11）：每次模型调用记录 provider/model/输入输出 token/cached token；
  按配置价格表估算费用（micro-USD），默认价格表为空、不编造服务商价格。
- 新增日/月 token 或费用预算；超限暂停唤醒（`wake_runs.status=paused`，中文原因），下一周期自动恢复；
  新增只读 `--v2-usage [--bot] [--json] [--day N|--month N]` 汇总用量、费用与预算使用率。
- 文档：`docs/v2.md` §27、`docs/v2-ops.md` §14（价格表格式、预算配置与口径）。

### O6b provider 失败回退与 Ollama/vLLM 接入（R15）

- `v2bot.llm.providerOrder` 定义 provider 回退顺序：主选（模型匹配/显式 provider）失败后按序尝试；
  网络/DNS/TLS/超时/408/429/5xx/401/403/解析失败可回退，其它 4xx 立即失败，config 错误跳到下一个。
- `ChatResponse.attempts` 留痕（provider/outcome/eligible/durationMs，无凭据），链长 >1 时 stderr 输出
  `phase=llm-fallback`；`llm_usage.provider_id` 记最终 provider；`--v2-check-config`/`--v2-status`/`--v2-doctor`
  汇总 `providerOrder`。
- Web 设置页新增 Ollama / vLLM 预设（只填协议/baseUrl/示例模型名，不填密钥）；`docs/llm-config.md` 增三步接入、
  回退分类与排障；`docs/v2-node.md` §7 同步。

### O7a 内置助手模板（R7）

- 新增 3 个内置模板（每日简报 / 网页价格监测 / GitHub 值守）与只读 `GET /api/bot-templates`；
  模板字段、所需工具权限与能力边界有文档说明（`docs/templates.md`）。
- Web「从模板开始」可一键预填助手；不隐式授权工具，权限仍按用户选择。

### O7b 模板试运行预览与真实故事（R19）

- 模板弹窗新增「试运行预览」：确定性 mock 输出，不调用模型、不写库、不创建助手，便于先看效果。
- README 中英补 3 个真实使用故事；文档明确 mock 与真实运行的差别。

### O8a 备份/恢复演练（R2）

- 新增 `scripts/v2-backup-restore-drill.sh`：备份本地 SQLite、workspace 与 runtime 制品清单，按步骤恢复并断言；
  实测 RTO 写入 `docs/v2-ops.md`（备份/恢复章节）。
- 文档：备份范围、保留策略、恢复步骤与回滚口径。

### O8b 一键自检与告警模板（R17）

- 新增用户侧 `scripts/doctor.sh`：检查网关健康、runtime/节点状态、配置权限、磁盘与关键进程，输出中文结论。
- 新增告警规则模板（Prometheus/日志关键字），配套 `--v2-doctor` 的 8 项离线自检；
  文档：`docs/v2-ops.md`（doctor 与告警）。

### O8c 升级 runbook（R18）

- 新增 `docs/v2-upgrade-runbook.md`：版本识别、升级前备份、PG/SQLite 迁移顺序、灰度与观察窗口、
  回滚（二进制回退 + 备份恢复）与演练记录；覆盖 `WS_V2_NODE` 开关与租约注意事项。

### 发布与文档（R21 / R22）

- R21：`scripts/publish-runtime-artifact.sh` 新增 `AUTOAI_RUNTIME_FEATURES` 覆盖；`v2-release` 的 5 平台 runtime
  以 `headless,...,v2-bot,v2-node` 构建（Linux 另含 `x11`/`linux-audio`，macOS/Windows 保留 `audio`），
  verify job 下载 linux-x64 runtime 断言 `--version` 与 `--v2-status --json`（空库 `schemaVersion=0`、rc=0）。
- R22：修正 `docs/quickstart*` 的 alpha 资产口径（5 平台 runtime，以 Release 清单为准），新增
  `docs/v2-quickstart.md`（本地 `--v2-daemon` 与网关 `--v2-node` 两条路径、建 bot/定时唤醒、排障与 alpha 边界），
  README 中英首屏补 v2 试用入口。

### 兼容性与升级

- 本地 SQLite：v10（记忆）→ v11（用量）→ v12（任务触发/事件），只向前迁移、失败回滚；只读子命令不建库、不迁移。
- 网关 PG：新增 `075_channel_im_trust.sql`、`076_v2_event_webhooks.sql`，只增表/索引，无破坏性列变更；
  `WS_V2_NODE` 默认关闭，关闭时 `/ws/v2/node` 404，旧 `/ws/device` 与浏览器 `/ws` 不受影响。
- 安全默认值不变：`permissionPolicy=deny`、`exec` 关闭、`tools.memory.enabled=false`、mTLS 仍 `optional`；
  `WS_LOCAL_LOGIN=1` 仅限本机调试，对外部署必须关闭并配置正式登录与 HTTPS。
- 发布线隔离：本版只在 `v2` 与 `v2.0.0-alpha.3` 预发布/镜像 tag 生效，不改 main、不推 `latest` 镜像。

### 已知偏差与未做

- R13 真实演示录屏未做：缺可用的模型 Key，本版不编造演示内容。
- R16 真实 IM 联调未做：缺企业微信/Telegram 凭据与公网 HTTPS 回调；仅交付 mock 与通道骨架。
- R24 Windows 节点验收尚未做：Windows runtime 资产本版按 `v2-bot,v2-node` 特性构建，但节点主路径未在
  `windows-latest` 实测；macOS 同样只做构建与 `--version` 校验，端到端验收以 Linux 为准。
- 未做：双执行面合并（仍保留 `/ws/device`）、mTLS `required` 强制、HA/多实例、`/metrics` 新指标、
  企业 IAM、真实公网反向代理示例。
- 文档中 `2.0.0-alpha.2` 仅作为历史版本/发布记录引用；升级以 `docs/v2-upgrade-runbook.md` 为准。

## [2.0.0-alpha.2] - 2026-12-22

本版为 v2 首个完整 M5 预发布：在 M5.1 版本号与发布流水线基础上，合入 M5.3 节点 mTLS、M5.4 模型凭据轮转、M5.5 老数据迁移、M5.6 默认值翻转与灰度、M5.7 连接上限/弱网注入与双执行面收敛文档。

M5 首批：把 v2 分支的版本号与发布流水线切到 `2.0.0-alpha.N` 口径，并补上 v2 专用发布工作流。

- **版本号统一**：`2.0.0-alpha.2`（6 个 `package.json`、`apps/runtime/Cargo.toml` + `Cargo.lock`、`bun.lock`、
  `apps/mobile/pubspec.yaml`（`+76`）、`apps/server/cmd/desk-worker/main.go` 的 `workerVersion`、
  `Dockerfile` 的 `ARG RUNTIME_VERSION`、`docker-compose.yml` 的 `AUTOBOT_RUNTIME_VERSION` 默认值）；
  文档与示例（`docs/quickstart*`、`docs/self-hosting*`、`docs/roadmap.md`、`docs/demo.md`、README 中英、
  issue 模板、协议 fixture `docs/v2-node-fixtures/hello_ok.json`）同步到 v2 口径。
- **版本钉脚本支持 semver 预发布**（`scripts/check-version-pins.sh`）：版本正则接受 `X.Y.Z-alpha.N`；
  旧版本号扫描按发布线隔离（v2 只与 `v2.*` tag 比较、v0.2.x 只与 `v0.*` 比较），
  预发布线的 `CHANGELOG-v2.md` 与 `docs/` 允许出现历史版本号。
- **新增 v2 发布流水线**（`.github/workflows/v2-release.yml`）：push tag `v2.*` 时构建
  server（linux-amd64）+ web tar + 5 平台 runtime + `SHA256SUMS.txt`，创建 **pre-release**
  （`prerelease: true`）并上传资产；容器镜像只推 `ghcr.io/songzhang-coder/autobot:v2.0.0-alpha.N`
  （**不推 `latest`**、不推 `0.2.x` 类标签）。`workflow_dispatch` 为干跑：只构建与打包，不建 Release、不推镜像。
  `verify` job 断言 prerelease 状态、资产数 ≥ 13 且 13 个必需资产名逐个存在（v2 不产出 image `tar.gz`/`.sha256`，
  比 main 的 15 件少 2）。
- **v2-ci 增加 workflow YAML 校验**：`.github/workflows/*.yml` 全部用 `js-yaml` 解析，避免 YAML 语法错误静默失效。
- **文档**：`docs/v2.md` 新增「版本与发布」小节（版本方案、tag 规则、发布链隔离、回滚口径）。
- **文档修正**（承接 M4 收口核对）：`docs/ws-v2-node-protocol.md` 三处 `§` 交叉引用改为带文件名的正确指向
  （PR #43 已合并）。

### M5.7 / M5-B9 连接上限 + 弱网注入（S10）与双执行面收敛（S11）

- **连接上限（S10-D1）**：`apps/server/internal/nodes` 新增每节点/每实例名额表
  （`NewHubWithLimits`/`TryRegister`，默认每节点 4、每实例 1000，环境变量
  `WS_V2_NODE_MAX_CONNS_PER_NODE` / `WS_V2_NODE_MAX_CONNS_TOTAL`，未设/非正整数回退默认）；
  超限回 `node.reject{code:"too_many_connections"}` 并关闭 `1008`，断开或新连接替换旧连接后释放名额；
  与逐帧令牌桶互不冲突。
- **runtime 退避**：`apps/runtime/src/v2bot/node/client.rs` 将 `too_many_connections` 视为可重试
  （非致命），使用专用指数退避（封顶 60 秒）与中文错误文本，token 不进入事件/日志。
- **弱网注入（S10-D2）**：新增零 sudo 零依赖的用户态 TCP 代理 `scripts/netem-proxy.py`
  （`--delay/--loss/--jitter/--retransmit/--stats-file/--self-test`；“丢包”为延迟后按序补发，字节流完整）；
  `scripts/v2-node-chaos.sh` 新增 `--netem <percent>`（可带 `--netem-delay/--netem-jitter/--netem-retransmit`）
  并在收尾断言代理统计；CI 只做 `bash -n`（S10-D3 不作为 PR 阻断）。
- **测试**：Go `hub_test.go`（默认上限、释放名额、总量上限、非正数回退、拒绝帧 `1008`）与
  `config_test.go` `TestV2NodeConnLimitEnv`；Rust `tests/v2bot_node_limits.rs`（CL1–CL3 错误分类/中文文本/
  退避序列/封顶 60s）；`scripts/v2-node-e2e.sh` 新增连接上限拒绝与释放、netem 自测与代理基本路径断言。
- **文档（S11-D1/D2）**：新增 `docs/v2-execution-planes.md`（两套执行面对照、v1 `runtime.exec` →
  v2 `turn.prompt` + 工具映射、何时仍需 `/ws/device`）；`docs/v2.md` 新增 §24（v2.0 不删
  `/ws/device`、v2.1 再评估合并、新功能只写 v2 面）。
- **未做**：双执行面合并（S11-D2）、远控/终端/桌面数据面迁入 v2 面、`tc` 内核级 netem、连接上限持久化
  配额（纯内存名额表，重连会短暂占两条）。

### M5.6 / S8 默认值翻转与灰度

- **开关**（`apps/server/internal/common/features/features.go`）：新增 `BotHost()` 读 `WS_BOT_HOST`
  （`gateway|runtime`），默认 `gateway`；非法值回退 `gateway` 并 warn 一次（中文）。
- **灰度**（新 `apps/server/internal/nodes/gray.go`）：`ShouldRouteToRuntime(botID, userID)` 按
  `sha256(botID) 前 8 字节 % 100` 稳定分桶 + `WS_V2_GRAY_BOTS` / `WS_V2_GRAY_USERS` 白名单
  （用户只做白名单）；percent 越界/非法值 clamp 并 warn；`BotBucket()` 可单测。
- **接线**（`apps/server/internal/channel`）：IM / 渠道 ingress 的 relay 判定（未命中回落本地，
  不写 `v2_channel_messages`/`node_outbox`）、本地 `ExecutePrompt` 的 wake/dream/web 触发走
  `turn.prompt`（trigger=`wake|dream|web`）；命中 runtime 且 bot 已绑节点时网关不再跑常驻 bot 生命周期
  （`botEternalEligible=false`），避免同一 bot 双跑；节点侧仍靠 M4 租约 + `configVersion` 兜底。
- **回滚**：新 `scripts/v2-gray-rollback.sh`（`--env-file` 必填；`--assert` 断言 env 值、旧路径
  `/healthz`、`session_events` 计数不回退、RTO < 60s，可 `--restart-cmd` 重启）。
- **文档**：`docs/v2.md` 新增 §23（默认值、灰度维度与判定顺序、观察窗口 48h/7 天、回滚流程、
  S8-D3 不双写口径）。
- **测试**：`features_test.go` 的 `TestBotHostSwitch`、`gray_test.go` 的 `TestGrayRouting`（分桶边界、
  白/名单、非法值）、`v2_route_test.go` 新增 5 个通道层用例（默认回落、0% 回落、bot 白名单、
  wake 触发走节点、gateway host 保持本地）；`scripts/v2-node-e2e.sh` 补 M5.6 断言
  （默认值 / 分桶边界 / bot 白名单 / 非法值 / 回滚脚本含 RTO 与计数断言）。
- **未做**：双写（S8-D3 明确不做）、按用户分桶、灰度名单持久化（纯环境变量、零迁移）、
  v2 切 main 默认值（门槛写在 §23，本切片不动 main）。

### M5.5 / S7 老数据迁移（PG → runtime 本地 SQLite）

- **导出**（新 `scripts/v2-export-from-pg.sh`）：`--dsn/--out [--bot]`，全程
  `BEGIN; SET TRANSACTION READ ONLY; … COMMIT;`（另 `SET LOCAL jit = off`，规避缺 `llvmjit.so` 的发行版
  在大表 COPY 时中途报错），输出 `{kind:"bot"|"session"|"event"}` JSONL 与 `<out>.summary.json`
  （`bots/sessions/events/invalid/lines/fileBytes/elapsedMs/readOnly`），文件 0600；
  `eventId` 去掉 `v2:` 投影前缀，`botSeq` 关联 `agent.v2_node_events`（旧事件为 0）。
- **导入**（runtime 新 `--v2-import --from <jsonl> [--dry-run] [--bot ID] [--config PATH]`）：
  `v2bot/migrate.rs`（约 630 行）单 `BEGIN IMMEDIATE` 事务，事件按 `(session_id,event_id)` 幂等
  （`INSERT OR IGNORE` + `synced_events`），消息 500 条一批、每 1000 行打进度，失败整体回滚，
  单条消息超 1 MB 截断并计数；报告一行
  `import: dryRun=… lines=… filtered=… bots=… sessions=… events=… skippedEvents=… messages=… truncatedMessages=… integrity=ok`，
  `--dry-run` 只解析校验、不创建本地库；错误信息中文并带行号。
- **本地库 API**（`v2bot/db.rs`）：新增 `ImportMessageRow`/`insert_messages_batch(_tx)`（`Immediate` 事务
  批量插入）与 `integrity_check()`（`PRAGMA integrity_check`）。
- **测试**：`tests/v2bot_migrate.rs` M1–M6（空库导入计数与 synced_events、重复导入幂等、
  超长消息截断、非法 JSONL 回滚并报行号、`--dry-run` 无副作用、`--v2-status` 计数与 `--bot` 过滤）。
- **演练**：新 `scripts/v2-migration-drill.sh`（隔离 PG `127.0.0.1:15441` + 临时网关
  `127.0.0.1:18087`：合成 1000 bots / 10000 sessions / 500000 events → 导出 → 导入 → 计数与
  `integrity_check` 断言 → 节点回连后 `/api/sessions/replay` 与本地消息逐条一致 → `rto.json`；
  `--rollback` 分支验证 `WS_V2_NODE=0` 时 `/ws/v2/node` 404、本地登录 302、`/api/auth/me localLogin=true`）。
  实测（debug 构建）：导出 12.3s / 导入 90.6s（50 万事件、25 万消息），27 项断言全 PASS。
- **文档**：新 `docs/v2-migration.md`（范围 S7-D1、检查清单、导出/导入字段口径、校验、
  S7-D2 无双写的切换与回滚、S7-D3 分批规模口径、实测 RTO、常见错误、演练脚本）；
  `docs/v2.md` 新增 §22；`scripts/v2-node-e2e.sh` 补 M5.5 断言。
- **未做**：双写 / 增量追平（S7-D2 明确不做）、导入期间在线 daemon 并发迁移、PG 侧数据回灌删除、
  超过 100 万事件的单 bot 一次性导入（按 §7 分批）。

### M5.4 / S6 模型凭据轮转（手动轮转 + 到期告警）

- **网关**（`apps/server/internal/nodes`）：新增 `POST /api/runtime/nodes/<ref>/providers/<id>/rotate`
  （Web 鉴权 + `confirm=true` 二次确认，缺 `confirm` 返回 400 中文）；`RotateProviderKey` 用当前
  secretbox 主密钥重新封装凭据（或采用传入的新 `apiKey`/`authToken`），`key_version+1`、
  `key_rotated_at=now`、`key_expires_at=now+90d`（S6-D2），在线直推 `provider.config`（带新
  `keyVersion`/`keyExpiresAt` RFC3339）、离线入 `node_outbox`，写 `node_audit{provider.rotate}`。
- **到期告警**：新迁移 `074_provider_key_rotation.sql`（`llm_providers` 只加 `key_version`/
  `key_rotated_at`/`key_expires_at` 列）；`WS_NODE_KEY_SWEEP_SEC`（默认 3600s）后台 sweeper 对
  `key_expires_at < now()+14d` 的 provider 写 `node_audit{provider.expiring}`（同 node/provider/到期时刻去重）。
- **runtime**（`v2bot`，schema v9）：`providers` 增加 `sealed_api_key_prev`/`sealed_auth_token_prev`/
  `key_version_prev`/`prev_valid_until`/`key_rotated_at`/`key_expires_at`；新 `config.keyRotationGraceSec`
  （默认 3600，clamp 0–86400，S6-D3）；轮转时旧密文保留一个版本，当前密文解密失败且在过渡期内回退旧 key
  并打 `phase=provider-fallback` 告警日志；低 `keyVersion` 帧判 `stale`，同版本重发幂等且不清过渡期副本。
- **doctor**：`--v2-doctor credentialExpiry` 输出 `providerKeys=[{providerId,keyVersion,expiresInDays,status}]`，
  剩余 <14 天 `WARN`、已过期 `EXPIRED` 均判 FAIL，未设置到期时间/≥14 天 `OK`。
- **测试**：Go `internal/nodes/provider_rotate_test.go`（`TestProviderRotate*`/`TestKeyExpiry*`，先红后绿）；
  Rust `tests/v2bot_provider.rs`（R1–R5，先红后绿）；`scripts/v2-node-e2e.sh` 新增 §11.4 M5.4 断言。
- **文档**：`docs/v2-node.md` §1/§3/§4/§7.1（轮转流程、过渡期语义、到期告警、回滚）。
- **未做**：自动轮转/定时强制轮转、凭据吊销后立即踢正在进行的 turn（沿用下一轮调用生效）。

### M5.3 / S1 节点 mTLS 与客户端证书

- **网关**（`apps/server/internal/nodes`）：新增 `mtls.go` 与独立 TLS 监听（只挂 `/ws/v2/node`，默认
  `127.0.0.1:18443`）；`WS_V2_NODE_TLS_MODE=off|optional|required`（默认 `off`，无 TLS 路径保持兼容）。
  `required` 下无客户端证书返回 `403 client_certificate_required`，证书 nodeId 与 `hello.nodeId` 不一致返回
  `node_mismatch`；两者都写 `node_audit`（`node.tls_rejected`），通过后写含 `sha256:` 指纹的 `node.tls_identity`。
- **自签 CA 工具**：新增 `ca.go` + `agent-go ca init|show|issue`（ECDSA P-256，CA 10 年、叶子默认 90 天
  `--days` 可改、产物 0600、`show` 输出 `nodeId/notAfter/daysLeft/status=OK|WARN|EXPIRED`，14 天告警）。
  同时支持运维自备 CA（网关 `WS_V2_NODE_TLS_CLIENT_CA_FILE`，runtime `node.tls.caFile`）。
- **runtime**：`v2bot.node.tls`（`mode/caFile/certFile/keyFile/serverName`，env 前缀 `AUTOBOT_V2_NODE_TLS_*`），
  新增 `src/v2bot/node/tls.rs` 用 rustls 校验 CA 并支持客户端证书；`required` 下非回环 `ws://` 报
  `insecure_transport`；`--v2-doctor` 的 `credentialExpiry` 从「不可测」改为实测证书到期
  （`certNodeId`/`daysLeft`/`status`，剩余 <14 天或已过期判 FAIL）。
- **测试**：Go `internal/nodes/mtls_test.go`（M1–M7，自签夹具全离线）；Rust `tests/v2bot_node_tls.rs`（T1–T6）；
  `scripts/v2-node-e2e.sh` 新增 §11.3 mTLS 小节（required 上线 / node_mismatch / 指纹审计 / insecure_transport /
  缺证书护栏 / optional 仅 CA 灰度），全脚本 **334 PASS / 0 FAIL**（M5.3 断言 30 条）。
- **文档**：`docs/v2.md` §21（协议与两条 CA 路径）、`docs/v2-ops.md` §7（运维/轮换/错误码）与
  `--v2-doctor credentialExpiry` 口径、`docs/security-v2-node-review.md` §9、`docs/v2-node.md` §10/§11 同步更新。
- **未做**：证书自动轮换、CRL/OCSP 吊销、热加载、Windows 证书存储导入；`required` 作为默认强制计划在
  `v2.0.0` 前完成。

### 已知偏差

- `v2.0.0-alpha.1` 发布（2026-12-22）时仓库版本号仍是 `0.2.81`（v2 分支自 `ca2a196` 分叉后未跟进 main 的
  `0.2.9x`）。**已发布的 tag 与 Release 资产不回填**，`v2.0.0-alpha.2` 起使用 `2.0.0-alpha.N` 口径。
- v2 预发布不适用于生产：mTLS、Windows 节点、网关 HA、真实 IM 联调等仍在 M5 后续切片（见
  `/home/autoai/autobot-v2-slice-m5.md` 的 S1–S11）。

## [2.0.0-alpha.1] - 2026-12-22

v2 第二版第一个预发布：bot 能力迁到 runtime（`/ws/v2/node` 控制面 + 本地调度/工具/上下文），
网关退为「调度面 + Web 入口面」。M1–M4 全量交付（最小唤醒闭环、本地库与调度、outbox、工具与权限、
会话上下文、可观测性、事件持久化与回放、浏览器入口桥接、节点管理页、权限确认转发、`sync.pull`、
运维与安全补强、渠道 ingress relay、chaos 总验收与文档冻结）。

- CI：隔离 chaos `--full` 134 PASS / 1848s、`--smoke` 103 PASS / 209s；隔离 e2e 268 PASS / 0 FAIL。
- 已知限制（留 M5）：mTLS、Windows 跨平台验收、多节点 HA、真实 IM 插件联调与富媒体、事件归档与审计导出、
  凭据自动轮换、更多模型协议。
- 说明：本版发布时仓库版本号仍为 `0.2.81`（见上一节「已知偏差」）。
