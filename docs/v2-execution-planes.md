# 双执行面对照：v1 `/ws/device` 与 v2 `/ws/v2/node`（M5.7 / S11）

v2 分支同时存在两套「网关 ↔ runtime」WebSocket 执行面。本文只做对照与边界说明，不涉及删除或协议变更：

- **v1 执行面 `/ws/device`**（main 与 v2 共用，始终启用）：网关是模型与工具调用的决策方，runtime 只按
  `runtime.*` 请求执行（exec/fs/pty/computer/CDP/rc2/audio 等）。协议细节见
  [`docs/architecture.md`](architecture.md)、[`docs/runtime-host.md`](runtime-host.md)、
  [`docs/remote-control-v2.md`](remote-control-v2.md)。
- **v2 控制面 `/ws/v2/node`**（v2 新增，`WS_V2_NODE=1` 开启，默认关闭）：bot 的调度、模型循环、工具执行
  迁入 runtime，网关退为调度面 + 持久化 + Web 入口。协议细节见
  [`docs/ws-v2-node-protocol.md`](ws-v2-node-protocol.md)、[`docs/v2-node.md`](v2-node.md)。

**口径（S11-D1 / S11-D2）**：`v2.0` **不删** `/ws/device`，至少保留一个大版本；`v2.1` 再评估两面是否合并；
**新功能只写 v2 面**，v1 面只做兼容性修复；不改 `/ws` 浏览器 v4 协议与 `/ws/device` 既有消息语义。

## 1. 两套协议对照

| 维度 | v1 `/ws/device` | v2 `/ws/v2/node` |
|---|---|---|
| 端点 | `GET /ws/device`；远控/截图/音频另拨 `/ws/device/rc`、`/ws/device/live`、`/ws/device/audio` | `GET /ws/v2/node`（仅 `WS_V2_NODE=1` 注册，未开启 404；mTLS 可另开 `WS_V2_NODE_TLS_LISTEN`，默认 `127.0.0.1:18443`） |
| 角色 | 网关执行模型循环并下发 `runtime.*` 请求；runtime 是纯执行端 | runtime 本地跑 bot 调度/模型/工具循环；网关下发配置与 `turn.prompt`、接收 `turn.event` |
| 鉴权 | 用户设备令牌 `Authorization: Bearer <runtime_token>` + `?userId=`；首次 `device.register` 绑定自算的 `rt-<16hex>` 设备 | 节点令牌 `Authorization: Bearer <node_token>` 或首帧 `node.hello.data.auth`；库内只存 `SHA-256` 与 8 字符前缀；坏 token Upgrade 前 401；可选 mTLS（证书 nodeId 必须与 hello 一致） |
| 握手与连接 | `device.ready` → `device.register`（含 `capabilities`，网关据此挑选工具）/ `device.heartbeat`；无协议版本协商 | `node.hello`（10s 内）→ `node.welcome` / `node.reject`；`v=2` 硬校验；心跳 20s、租约 90s；单节点单连接，新连接替换旧连接（`4001 replaced`）；关闭码 `4001 replaced` / `4002 auth_revoked` / `4003 unsupported_version` / `4004 heartbeat_timeout` |
| 连接上限 | 无每节点/实例名额表（由设备令牌与在线注册表约束） | **M5.7 / S10**：每节点默认 **4**、每实例默认 **1000**（`WS_V2_NODE_MAX_CONNS_PER_NODE` / `WS_V2_NODE_MAX_CONNS_TOTAL`，未设/非正数回退默认）；超限回 `node.reject{code:"too_many_connections"}` 并以 `1008` 关闭，断开/替换后释放名额；runtime 收到该码按指数退避重连（封顶 60 秒），不视为致命错误 |
| 消息类型 | `device.register` / `device.heartbeat` / `device.ready` / `device.registered` / `device.error` + 网关下发的 `runtime.*` 请求与 runtime 回传的 `runtime.*.result`（如 `runtime.exec`、`runtime.fs.*`、`runtime.pty.*`、`runtime.computer.*`、`runtime.cdp.*`、`runtime.rc.*`、`runtime.audio.*`、`runtime.self_update`） | 27 种白名单消息：`node.hello/heartbeat/welcome/reject`、`bot.assign/revoke/config`、`provider.config/revoke`、`turn.prompt/cancel`、`wake.control`、`permission.request/response`、`turn.event`、`bot.state`、`schedule.report`、`sync.push/pull/pull.result/ack`、`memory.request/response`、`wake.history.request/response`、`ping/pong`；单帧 1 MiB；未知类型整帧拒绝 |
| 幂等 | 靠 `requestId` 关联单次请求；无业务幂等键、不做离线补发（请求失败/超时即报错） | `turn.prompt.data.idempotencyKey = <botId>:<sessionId>:<uuid>`（渠道为 `im:<channel>:<botId>:<messageId>`）；网关 `node_outbox` 唯一约束 `(node_id, idempotency_key)`，runtime `processed_prompts` 去重，重复 prompt 回 `turn.terminal{status:"duplicate"}` |
| 断线与离线 | runtime 离线则工具调用不可用；重连后重新登记 | 断线期间 `turn.event` 写本地 `outbox`，重连以 `sync.push` 批量上送 + `sync.ack`；`sync.pull/pull.result` 补拉缺失区间；`botSeq` 每 bot 单调分配；runtime 可脱机运行本地 bot（本地 SQLite），恢复后自动对账 |
| 权限 | 网关侧会话权限/人审决定是否下发 `runtime.*`；runtime 按请求执行 | 本地策略 `permissionPolicy`：`deny` / `readonly` / `allow` / `ask`；`ask` 下写文件/执行命令在工具执行前发 `permission.request`（runtime→gw），网关落 PG 并推浏览器 v4 `permission.request`，浏览器答复经 `permission.response`（gw→runtime）回传；超时/无浏览器/取消一律 `deny`，拒绝不执行工具；只读工具直放 |
| 事件与落库 | 网关 agentloop/ACP 产生的事件写 `session_events`，经 `/ws` v4 实时推浏览器 | `turn.event` 复用 v4 事件名与 `kind/seq`：`item.started`/`item.completed`/`turn.terminal` 等落 `v2_node_events`（主日志）并投影到 `session_events`（`id="v2:"+eventId`）；`item.delta` 只直播不落库；`/api/sessions/replay` 同源可读 |
| 模型与凭据 | 模型凭据只在网关（`agentloop` / ACP）；runtime 不接触模型密钥 | `provider.config` 下发模型配置与 `nv1:` 密文（AES-256-GCM，会话密钥 `HKDF(rawNodeToken, salt=nodeId)` 只驻连接内存、重连重派生）；runtime 本地二次加密存储；无下发时可用本地 `llm` 配置兜底 |
| 能力协商 | `device.register.capabilities` 仅上报可用工具 | `node.hello.capabilities` 与网关交集写 `node.welcome.features`；`bot.host` 必须，另有 `bot.offline`、`provider.push`、`channel.relay`、`session.sync` |
| 开关与默认 | 始终启用（v0.2.x 与 v2 共用） | `WS_V2_NODE` 默认关闭；`WS_BOT_HOST=gateway` / `runtime`（默认 `gateway`）+ `WS_V2_GRAY_*` 控制哪些 bot 走 v2 面（M5.6 / S8） |

## 2. 一轮对话的时序对照

**v1：网关执行模型循环，runtime 只执行工具**

```text
浏览器 /ws prompt
  → 网关 agentloop / ACP 调模型
  → 模型 tool_call
  → 网关经 /ws/device 下发 runtime.exec{requestId, argv, cwd, timeout…}
  → runtime 执行并回 runtime.exec.result{requestId, exitCode, stdout/stderr}
  → 网关写 session_events，继续下一轮模型
  → 浏览器 /ws 收 item.started / item.delta / item.completed / turn.terminal
```

**v2：网关只调度，runtime 本地执行整轮**

```text
浏览器 /ws prompt
  → 网关分流（bots.owner_node_id）→ 写 node_outbox（幂等键）→ /ws/v2/node 下发 turn.prompt
  → runtime 本地 v2bot：组装上下文（本地 SQLite 历史 + MEMORY.md 截断）
  → 本地调模型（provider.config 解密凭据或本地 llm 配置）
  → 本地执行工具（read_file / write_file / list_dir / stat / exec；ask 策略时先 permission.request）
  → 逐条回 turn.event（item.started / item.delta / item.completed / turn.terminal）
  → 网关写 v2_node_events + 投影 session_events，按 v4 信封实时推浏览器
  → 网关 sync.ack 游标；未送达事件留在 runtime outbox，重连后 sync.push 续传
```

两条路径对浏览器完全透明：`/ws` 与 v4 事件名/落库口径不变，浏览器只感知结果，不感知由哪一面执行。

## 3. v1 `runtime.exec` → v2 `turn.prompt` + 工具 的迁移映射

v1 的一轮对话是「网关调模型 → 模型要工具 → 网关发 `runtime.exec` → 结果回网关 → 下一轮模型」；
v2 把整条循环搬进 runtime：网关只发 `turn.prompt`，runtime 自己调模型并执行工具，再用 `turn.event`
回传对齐 v4 的事件流。

| v1（`/ws/device` + 网关 agentloop/ACP） | v2（`/ws/v2/node` + runtime v2bot） | 说明 |
|---|---|---|
| 浏览器 `/ws` `prompt` → 网关模型循环 | 浏览器 `/ws` `prompt`（M4.2 按 `bots.owner_node_id` 分流）→ 网关 `turn.prompt{botId,sessionId,runId,text,trigger,idempotencyKey}` | `trigger` 取 `web` / `wake` / `dream` / `channel`；网关生成 `runId="gw-<uuid>"` 随重投保持不变 |
| 网关调模型（OpenAI/Anthropic/ACP） | runtime 本地 v2bot agent 调 OpenAI 兼容 `/chat/completions` | 模型与凭据来自 `provider.config`（优先按 `bot.model` 匹配）或本地 `llm` 配置 |
| `runtime.exec{requestId, argv, …}` → `runtime.exec.result` | turn 内模型调用工具 `exec`（`tools.exec.enabled` 默认关闭；argv allowlist、workspace cwd、`env_clear` 仅 PATH、超时 kill、输出截断） | 不再有 `requestId`；同一次 turn 由 `runId` + `seq` 串联，权限与超时在 runtime 本地执行 |
| `runtime.fs.*`（读/写/列/stat） | 工具 `read_file` / `write_file` / `list_dir` / `stat` | 256 KiB 读写上限、写文件原子写+默认不覆盖、拒绝 symlink；`list_dir` depth 1–3、最多 500 项 |
| `runtime.pty.*`、`runtime.computer.*`、`runtime.cdp.*`、`runtime.rc.*`、`runtime.audio.*`、`runtime.desktop.ensure`、`runtime.chrome.ensure`、`runtime.self_update` | **仍留 v1 `/ws/device`** | 远控、终端、桌面、浏览器中继与自更新属数据面，本期不迁入 v2 控制面（v2.1 再评估） |
| 网关侧人审/权限 | `permissionPolicy` + `permission.request` / `permission.response`（`ask` 策略） | 浏览器交互仍走 v4 `permission.request`，网关只做转发与过期兜底 |
| 网关 `session_events` + `/ws` v4 事件流 | `turn.event`（v4 同名事件：`item.started`/`item.delta`/`item.completed`/`turn.terminal`/`permission.request`） | `v2_node_events` 全量，`session_events` 只投影非 delta（`id="v2:"+eventId`），回放口径与 v1 一致 |
| 请求失败/超时即时返回 | 断线入 outbox，重连 `sync.push` + `sync.ack`，缺失区间 `sync.pull` | 幂等键 + `processed_prompts` + `eventId` 去重保证「至少一次投递、至多一次执行」 |

## 4. 何时仍然必须走 `/ws/device`

1. **插件与宿主动作面**：插件内核（env / events / grants / executor）与插件动作仍在网关侧，动作进程经既有工作空间
   执行面调用 runtime；S11 不把插件执行迁到 v2 控制面。
2. **工作环境与数据面**：`device.register` 登记/心跳/令牌绑定、安装脚本、平台内置云桌面、`runtime.self_update`、
   `runtime.desktop.ensure`/`runtime.chrome.ensure`、载荷同步，以及 PTY、文件、桌面 `computer`、CDP `Browser*`、
   `rc2` 远控（`/ws/device/rc`、`/live`）与音频（`/ws/device/audio`）都只存在于 v1 面。
3. **老 runtime 与未开启 v2 开关的部署**：未启用 `v2-bot`/`v2-node` feature 或仍只连 `/ws/device` 的 runtime
   保持原行为；`WS_V2_NODE` 未设时 `/ws/v2/node` 返回 404，灰度开关不生效。
4. **双面并存**：同一台机器可以同时运行 v1 设备连接与 v2 节点连接（不同令牌与 URL：`/ws/device` 用设备令牌，
   `/ws/v2/node` 用 node token；runtime 以 `--features headless,v2-bot,v2-node` 构建，`--v2-node --config PATH`
   只建立 v2 连接，不监听入站端口）。两面共享 `rt-<16hex>` 设备身份，但注册表与令牌相互独立。

## 5. 收敛节奏

- **v2.0（本阶段）**：双执行面并存；`/ws/device` 不删、不改；v2 新能力（bot 分配、加密凭据、`turn.prompt`、
  离线 outbox、同步与权限转发）只落在 `/ws/v2/node`。
- **v2.1（评估）**：再评估是否将 PTY/桌面/远控等数据面迁入 v2 控制面或统一握手/鉴权；届时先出迁移文档与
  兼容矩阵，保留旧面至少一个大版本。
- **禁止项**：不为收敛而删除 `/ws/device` 或改动其消息语义；不让 v2 节点成为唯一执行路径（灰度可回滚到
  `WS_BOT_HOST=gateway`）；不在 `/ws/v2/node` 上透传插件内部凭据与模型密钥明文。

## 6. 验收命令与检查点

```bash
# v2 控制面与协议（Go/Rust 单元测试）
cd apps/server && go test ./internal/nodes -count=1
cd apps/runtime && cargo test --features headless,v2-bot,v2-node --test v2bot_node_limits
# 隔离端到端（含 /ws/device 回归、连接上限拒绝与释放、netem 用户态丢包代理基本路径）
bash scripts/v2-node-e2e.sh
# 弱网 chaos（用户态 TCP 代理，不需要 root/tc）
python3 scripts/netem-proxy.py --self-test
bash scripts/v2-node-chaos.sh --smoke --netem 5
```

- 连接上限：第 5 条同节点连接（或实例总数达 1000 后）应收到 `node.reject{code:"too_many_connections"}` 与
  WebSocket `1008` 关闭；旧连接断开会立刻释放名额，随后重连可完成 `node.welcome`。
- runtime 退避：`too_many_connections` 不触发致命退出，按 `min(配置上限, 60s)` 指数退避重连，
  日志与错误文本为中文，且 token 不进入事件/日志。
- 两面隔离：`WS_V2_NODE` 未设时 `/ws/v2/node` 404，`/ws/device` 行为不变；v1 设备令牌不能连 v2 面，
  v2 node token 也不能当作设备令牌使用。
