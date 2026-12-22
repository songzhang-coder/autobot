# WS v2-node 协议（网关 ↔ runtime）

本协议是 v2 分支新增的**控制面**通道 `/ws/v2/node`，用于网关向 runtime 下发 bot 分配/配置、模型服务商凭据加密载荷，以及 runtime 在线接收 `turn.prompt` 并回传 `turn.event`。浏览器使用的 v4 协议（`docs/ws-v4-protocol.md`）与 v1 执行面 `/ws/device` 均**不变**；runtime 仍可用 `/ws/device` 提供远控执行面（M3-D8：`/ws/v2/node` 由网关环境变量 `WS_V2_NODE=1` 开启，默认关闭）。

- 协议主版本：`v = 2`（信封字段 `v`）
- 单帧上限：`1048576` 字节（1 MiB，按 UTF-8 编码后 JSON 字节数）
- 共享 fixtures：`docs/v2-node-fixtures/*.json`（18 个；Go 与 Rust 两侧测试读取同一目录解码对比）
- 双端实现：Go `apps/server/internal/common/v2proto/envelope.go`；Rust `apps/runtime/src/v2bot/protocol.rs`

## 1. 信封

```json
{
  "v": 2,
  "type": "node.hello",
  "id": "00000000-0000-4000-8000-000000000001",
  "ts": "2026-12-21T15:00:00Z",
  "nodeId": "rt-6c2112a44e224a4e",
  "botId": "bot-1",
  "sessionId": "s-1",
  "seq": 12,
  "ack": false,
  "idempotencyKey": "bot-1:s-1:0001",
  "data": {}
}
```

| 字段 | 必填 | 说明 |
|---|---|---|
| `v` | 是 | 协议主版本，必须为 `2`；否则 `unsupported_version` |
| `type` | 是 | 消息类型（见 §2 白名单）；未知类型 **整帧拒绝** `unknown_type` |
| `id` | 是 | 消息唯一 id（UUID）；1–128 字符、不含空白 |
| `ts` | 是 | 发送时间，RFC3339（UTC，`Z` 或带偏移） |
| `nodeId` | 是 | 节点标识：直接复用 runtime 稳定 `deviceId`（`rt-` + sha256 前 16 hex）。1–128 字符、不含空白 |
| `botId` | 可选 | 与某个 bot 相关的消息必带 |
| `sessionId` | 可选 | 与某会话相关的消息必带 |
| `seq` | 可选 | 同方向/同业务流的单调序号（`>= 0`）；负数 `invalid_seq` |
| `ack` | 可选 | 仅需要显式确认的帧使用；默认 `false`（编码时 `false` 不输出） |
| `idempotencyKey` | 可选 | 业务幂等键（见 §8） |
| `data` | 是 | JSON **对象**（不能是数组/null/字符串）；缺失或非对象 `invalid_data` |

## 2. 消息类型（白名单）

| 方向 | `type` | 用途 | `data` 关键字段 |
|---|---|---|---|
| runtime→gw | `node.hello` | 首帧注册：协议版本、节点版本、能力、bot 列表、续传游标 | `protocolVersion`, `nodeVersion`, `platform`, `capabilities[]`, `bots[]`, `resumeCursor{botId,lastAckedOutboxId}` |
| runtime→gw | `node.heartbeat` | 心跳/续租（默认 20s） | `lastSeenAt?` |
| gw→runtime | `node.welcome` | 协商成功：心跳间隔、能力交集、限流、已分配 bot | `protocolVersion`, `heartbeatSec`, `features[]`, `maxFrameBytes`, `rateLimitPerSec`, `assignedBots[]` |
| gw→runtime | `node.reject` | 拒绝握手/鉴权失败 | `reason`, `supportedVersions[]`, `message` |
| gw→runtime | `bot.assign` | 把 bot 分配给该节点（整包配置） | `botId`, `configVersion`, `bot{name,enabled,model,wakeText,wakeCron[],tools,context}` |
| gw→runtime | `bot.revoke` | 撤销 bot 分配 | `botId`, `reason` |
| gw→runtime | `bot.config` | bot 配置增量（`configVersion` 严格递增） | `botId`, `configVersion`, `patch{}` |
| gw→runtime | `provider.config` | 下发模型服务商配置与加密凭据 | `providerId`, `configVersion`, `protocol`, `baseUrl`, `model`, `authScheme`, `sealed{apiKey,authToken}`, `keyVersion` |
| gw→runtime | `provider.revoke` | 撤销服务商配置 | `providerId`, `reason` |
| gw→runtime | `turn.prompt` | 在线触发一轮模型执行 | `botId`, `sessionId?`, `text`, `trigger`, `idempotencyKey` |
| gw→runtime | `turn.cancel` | 取消进行中的 turn | `botId`, `sessionId`, `runId` |
| gw→runtime | `wake.control` | 暂停/恢复 bot 或按 `wakeId` 重跑（R10；当前白名单共 27 种） | `botId`, `action`（`pause`/`resume`/`rerun`）, `reason?`, `wakeId?` |
| gw→runtime | `permission.response` | 人工权限答复（M4.4：浏览器确认后由网关转发） | `requestId`, `decision`（`allow`/`deny`）, `by?` |
| runtime→gw | `turn.event` | turn 过程事件（对齐 v4 item 生命周期与 terminal） | `eventId`, `runId`, `seq`, `kind`, `type`, `data{}` |
| runtime→gw | `permission.request` | `ask` 策略下需浏览器确认的权限请求（M4.4；只读工具直放） | `requestId`, `tool`, `argv?`, `reason?`, `expiresAt?`, `runId?` |
| runtime→gw | `bot.state` | bot 运行态 | `botId`, `state`, `nextWakeAt?`, `lastWakeAt?`, `retryCount`, `configVersion` |
| runtime→gw | `schedule.report` | 本地计划展示（不覆盖本地调度） | `botId`, `nextWakeAt?`, `retryCount`, `sleepUntil?` |
| runtime→gw | `sync.push` | 离线 outbox 批量上送 | `botId`, `cursor`, `events[{eventId,type,seq,payload}]` |
| runtime→gw | `sync.pull` | 拉取网关侧缺失事件区间（M4.5：runtime 发起，按 `botSeq` 升序分页） | `botId`, `afterSeq`, `limit`（缺省 50，clamp 1..100） |
| gw→runtime | `sync.pull.result` | `sync.pull` 的应答：本页事件、游标与是否还有下一页（M4.5） | `botId`, `afterSeq`, `events[{eventId,type,seq,botSeq,payload}]`, `cursor`, `hasMore`, `supported` |
| 双向 | `sync.ack` | 游标确认（单调） | `botId`, `cursor`, `ackedIds[]` |
| gw→runtime | `memory.request` | 网关代理 Web 记忆页的读写请求（R9；live-only，按 `requestId` 关联） | `requestId`, `botId`, `action`（`list\|search\|add\|update\|forget`）, `layer?`, `key?`, `content?`, `id?`, `query?`, `limit?` |
| runtime→gw | `memory.response` | `memory.request` 的应答（R9；live-only，不进 outbox） | `requestId`, `ok`, `action?`, `items?`, `item?`, `forgotten?`, `error?{code,message}` |
| gw→runtime | `wake.history.request` | 任务历史查询（R11；live-only，按 `requestId` 关联） | `requestId`, `botId`, `status?`, `queueStatus?`, `limit?` |
| runtime→gw | `wake.history.response` | `wake.history.request` 的应答（R11；live-only，不进 outbox） | `requestId`, `ok`, `botId?`, `paused?`, `pausedAt?`, `nextWakeAt?`, `runs?[]`, `queue?[]`, `counts?`, `error?{code,message}` |
| 双向 | `ping` / `pong` | 保活 | `nonce?` |

当前白名单共 **27** 种（M4.5 冻结时 22 种 + R9 `memory.request`/`memory.response` 2 种 + R10 `wake.control` 1 种 + R11 `wake.history.request`/`wake.history.response` 2 种）。

## 3. 能力协商

- `CAPABILITIES`（规范顺序）：`bot.host`、`bot.offline`、`provider.push`、`channel.relay`、`session.sync`。
- `bot.host` 为必须能力；协商结果 = 双方都支持且在能力表内的项，按规范顺序输出；缺少 `bot.host` 返回 `missing_capability`（握手阶段回 `node.reject`）。
- 未知能力位被忽略（便于前向兼容）。
- **M4.7 决策（`channel.relay`）**：能力位保留在 `CAPABILITIES` 白名单中，但双端默认都不启用——网关 `ServerCapabilities` 默认仍是 `bot.host`/`provider.push`/`session.sync`，runtime `v2bot.node.features` 默认同（`docs/v2-node-fixtures/hello_ok.json` 不变）。渠道 ingress relay（M4.7，见 `docs/v2.md` §18 与 `docs/v2-node.md` §8.6）完全由网关侧实现，不依赖 runtime 新增能力，`v=2` 与消息类型 22 种均不变；需要协商该位可在后续版本把 `channel.relay` 加进两侧默认 features，协议无需改动（R9 新增记忆代理两型后白名单为 24 种，见 §2 与 §17）。

## 4. 校验规则与错误码

| 错误码 | 触发条件 |
|---|---|
| `frame_too_large` | 原始字节数 > 1 MiB |
| `invalid_json` | 非法 JSON / 根不是对象 |
| `unsupported_version` | `v` 缺失或 != 2 |
| `unknown_type` | `type` 不在白名单 |
| `missing_id` | `id` 缺失或空白 |
| `missing_node_id` | `nodeId` 缺失或空白 |
| `invalid_field` | `id`/`nodeId` 超长或含空白；`seq`/`ack`/可选字符串类型错误；1–128 字符限制 |
| `invalid_data` | `data` 缺失、为 null、不是 JSON 对象 |
| `invalid_ts` | `ts` 缺失或非 RFC3339 |
| `invalid_seq` | `seq < 0` |
| `missing_capability` | 能力协商缺少 `bot.host` |

- 错误对象仅包含错误码与字段名，不包含任何凭据/密文。
- 脱敏辅助 `Redact`：敏感键（`apiKey`/`authToken`/`token`/`key`/`secret`/`password`/`authorization`，忽略大小写与 `_`/`-`）下的值若不是以 `nv1:` 开头则替换为 `"***"`；`nv1:` 密文保留以便排障；非敏感字段原样。两侧实现与测试一致（`RedactValue`/`RedactEnvelope`、`redact_value`/`Envelope::redacted`）。

## 5. 连接与鉴权

- 端点：`GET /ws/v2/node`（WebSocket，子协议无额外要求），仅在网关 `WS_V2_NODE=1` 时注册；未开启返回 404。
- 鉴权：`Authorization: Bearer <node_token>`，或首帧 `node.hello.data.auth`；`node_token` 明文只在签发 API 响应出现一次，网关库内只存 `SHA-256(token)` 与 `token_prefix`（前 8 字符）。日志/审计只记前缀。
- 握手：连接建立后 10s 内必须发 `node.hello`，否则服务端关闭；网关校验 `protocolVersion == 2`：
  - 成功 → `node.welcome`（`heartbeatSec=20`、`features[]`、`maxFrameBytes=1048576`、`rateLimitPerSec=50`、`assignedBots[]`）；
  - 版本不支持 → `node.reject{reason:"unsupported_version",supportedVersions:[2]}` 后关闭；token 无效在 HTTP Upgrade 前返回 401。
- 心跳：runtime 每 20s 发 `node.heartbeat`；网关 60s 未收到心跳断开。任一方可发 `ping`，对端回 `pong`。
- 单节点单连接：同一 `nodeId` 新连接建立时，网关踢掉旧连接（close code `4001`，reason `replaced`）；服务端映射以新连接为准。
- 关闭码约定（应用层）：`4001 replaced`、`4002 auth_revoked`、`4003 unsupported_version`、`4004 heartbeat_timeout`。

## 6. bot 分配与配置

- `nodeId` 复用 runtime `deviceId`（`rt-<16hex>`）；`runtime_nodes.id` 为 UUID（M3-D4）。
- `bot.assign.data`：`{botId, configVersion, bot{name,enabled,model,wakeText,wakeCron:[{id,expr,tz,text}],tools:{allowWrite,allowListDir,allowStat,exec:{enabled,allow,timeoutSec?,maxOutputBytes?,path?}},context:{maxChars,toolResultChars,memoryMaxChars,titleMaxChars}}}`；字段与 runtime 本地 v2bot 配置一致。
- `bot.config.data`：`{botId, configVersion, patch{...}}`；`configVersion` 必须严格递增，旧版本 runtime 忽略并回 `bot.state` 标记。
- `bot.revoke.data`：`{botId, reason}`；runtime 停止该 bot 调度但保留会话/消息。
- 租约（M3-D5）：心跳 20s、租约 90s；节点离线超租约后网关允许重新指派；runtime 对 `source='gateway'` 的 bot 在租约过期后暂停调度，本地 `source='local'` bot 不受影响。

## 7. 模型凭据加密载荷（`provider.config`）

- 格式（M3-D3 定稿）：`nv1:<base64(12B random nonce)>:<base64(ciphertext||16B tag)>`，算法 AES-256-GCM。
- 会话密钥派生：`HKDF-SHA256(ikm=rawNodeToken, salt=nodeId, info="autobot-v2-node-session-v1")` → 32 字节 key；仅存于网关连接内存（不落库、不写日志），断线即丢，重连重新派生。
- AAD：`node:<nodeId>:provider:<providerId>:<field>`（`field` 为 `apiKey` 或 `authToken`）。
- `provider.config.data`：`{providerId, configVersion, protocol:"openai-chat", baseUrl, model, authScheme:"bearer", sealed:{apiKey:"nv1:…",authToken:"nv1:…"}, keyVersion}`；`authToken` 为空时字段可省略。
- runtime 本地存储：`providers` 表只存 `nv1:` 密文 + 非敏感元数据（protocol/baseUrl/model/providerId）；解锁密钥由 node token 再派生 `HKDF(token, info="autobot-v2-provider-v1")`；token 不写 DB。
- 禁止输出：明文 key/token、任何 `nv1:` 密文不得进入日志、status、outbox、audit、dump（协议帧与本地加密列除外）。
- 离线兜底（D2）：无 node 连接或未收到 provider 下发时，runtime 使用本地 `llm.apiKey`/`apiKeyEnv`；两者并存时 gateway provider 优先（按 bot.model 匹配，匹配不到回退本地）。

## 8. turn 与事件

- `turn.prompt.data`：`{botId, sessionId?, text, trigger:"web", idempotencyKey}`；`idempotencyKey` 规则：`<botId>:<sessionId>:<uuid>`（外部渠道可用渠道消息 id），网关 `node_outbox` 唯一约束 `(node_id, idempotency_key)`，runtime `processed_prompts` 去重。**`trigger` 取值（M4.7）**：`web`（默认，浏览器/调试端点）/ `channel`（渠道 ingress relay）；字段是语义标记，runtime 仍按既有方式解析 `botId/sessionId/text/idempotencyKey`（未知/新增字段宽松忽略），因此新增 `channel` 取值不改 runtime 与 fixture schema。
- M4.7 渠道 ingress relay：`bot.owner_node_id != ''` 的助手收到 `POST /api/channel/ingress` 时，网关写 PG `v2_channel_messages`（迁移 `073_v2_channel_relay.sql`，`channel_message_id="<channel>:<attrs.messageId 或 uuid>"`、`idempotency_key="im:<channel>:<botId>:<messageId>"`，重复入站同键直接返回既有 runId、不重复触发），以 `trigger:"channel"` 下发 `turn.prompt`（节点离线则留在 `node_outbox` 等重连补发）；`turn.terminal{status:"ok"}` 时网关取最后一个 `item.completed`（`data.message.role=="assistant"` 的非空文本）构造既有 v4 `channel.reply{kind:"text",text,sessionId,botId,runId,channelType?}` 推浏览器/IM 并写 out 行 `replied`；`terminal.status != ok` 推 `channel.reply{kind:"error",text:"执行失败",code:<白名单化 reason>}`（不含内部栈/密钥）并写 `failed`；入站超 `WS_V2_CHANNEL_TIMEOUT_SEC`（默认 600）由 sweeper 置 `expired` 并推 `channel.reply{kind:"error",text:"执行超时",code:"timeout"}`。回复去重由 out 行唯一约束与入站状态机保证。
- `turn.event.data`：`{eventId, runId, seq, kind, type, data}`，`kind ∈ snapshot|delta|terminal`，`type` 取 v4 事件名（`item.started`/`item.delta`/`item.completed`/`turn.terminal`/`permission.request` 等），`eventId`/`runId`/`seq` 与 v4 同语义（M4 翻译层可直接映射）；信封 `seq` 镜像同一 run 的序号。
- 断线期间 `turn.event` 写入 runtime 本地 `outbox`（`eventId` 为业务键），重连后 `sync.push` 批量上送，网关按 `eventId` 去重并回 `sync.ack{cursor}`，runtime `mark_sent`。
- 丢失语义：超限时只保 terminal 事件，中间 delta 允许丢弃（delta 投影与回放口径见 `docs/v2.md` §12）。
- M3 本地权限策略（M3-D6）：runtime 按 `v2bot.node.permissionPolicy` 本地决策并立即回 `permission.response` 占位帧（`{requestId, tool, decision, policy, placeholder:true}`，不执行工具、不等待浏览器）；取值 `deny`（默认，全部拒绝）/ `readonly`（仅 `read_file`/`list_dir`/`stat` 放行）/ `allow`（全部放行）。
- M4.4 `ask` 策略（方向修正）：`permission.request` 统一 **runtime→gw**、`permission.response` 统一 **gw→runtime**；`ask` 下只读工具（`read_file`/`list_dir`/`stat`）直接放行，`write_file`/`exec` 在工具执行前发 `permission.request{requestId, tool, argv?, reason, expiresAt?, runId?}`（`argv` 对 `write_file` 只含路径、不含 content；`expiresAt` 为 RFC3339，默认 `permissionTimeoutSec=60`，clamp 5–600）并由工具执行门阻塞等待。网关把该请求落 PG `v2_node_permission_requests`（迁移 `071_node_permission_requests.sql`）并推送浏览器 v4 信封 `permission.request`（`requestId/toolName/title/description/input{argv}/expiresAt/runId`，live-only 不落 `session_events`）；浏览器回 `permission.response{requestId,behavior}`（经既有控制消息入口）命中待决时网关回节点 `permission.response{requestId,decision,by}`，未命中则走原会话 backend。超时（网关心跳扫描或答复时发现已过期）一律 `deny`（`by="timeout"`）、浏览器未连接立即 `deny`（`by="no_browser"`）、取消/断线释放等待；拒绝/超时/取消只产生工具错误文本（`ERROR: permission denied|permission timeout|permission cancelled`），**不执行工具**。非 `ask` 策略保持 M3 行为（本地即时决策、不拦截工具执行）。
- M3 runtime 上送路径：`turn.event` 一律先写入本地 `outbox`（`type='turn.event'`，`eventId` 为唯一业务键），由 `sync.push` 批量上送；`:memory:` 测试库同步执行，文件库在独立线程用第二个 SQLite 连接执行，`turn.cancel` 可置位取消令牌（terminal `status:"cancelled"`）。
- M4.1 网关持久化（PG 迁移 `070_v2_node_events.sql`）：直发 `turn.event` 与 `sync.push` 共用 `ingestTurnEvent`，写入 `v2_node_events`（主日志，`event_id` 主键 + `UNIQUE(bot_id,bot_seq)`）与 `v2_node_sessions` / `v2_node_bot_cursor`；`bot_seq` 由 `v2_node_bot_cursor` 行锁串行分配，重复 `eventId` 只返回 duplicate（跨网关重启仍成立）且不消耗 `bot_seq`；同 `(bot_id, run_id)` 的 `seq` 必须大于库内 `MAX(seq)`，否则 `seq_out_of_order` 拒绝。
- 规范化 `payload_json`：`{eventId,runId,seq,kind,type,sessionId,data}`（`data` 为 runtime `turn.event.data.data` 原样；`botSeq` 为表列，回放 API 输出）；`session_events` 投影 `id="v2:"+eventId`、`session_id` 同网关会话、`event_type=type`、`payload` 额外加 `v2:true`/`botId`/`nodeId`，`ON CONFLICT (id) DO NOTHING`。
- M4.2 live-only 投影：投影只写非 delta 事件（`item.started`/`item.completed`/`turn.terminal` 等，`kind<>"delta"`）；`item.delta`（`kind="delta"`）只经 WS 实时推给浏览器、不落 `session_events`（回放只读非 delta 聚合结果），`v2_node_events` 仍保存全量（含 delta）。
- M4.2 `turn.prompt.data.runId`：网关派发时生成 `gw-<uuid>` 并写入 outbox 同一行（重投/重试 runId 不变），runtime 存在 `data.runId` 时直接采纳、缺省仍自行生成；浏览器 `abort` 只带 `sessionId`，网关从在途 `node_outbox`（`status='delivered' AND acked_at IS NULL`）或最新非 terminal 事件解析 runId 后发 `turn.cancel{runId}`。调用方（调试端点/外部渠道）可显式传 `runId`，不传由网关生成。
- 会话绑定：`POST /api/runtime/nodes/<ref>/prompt` 未传 `sessionId` 时用 `bot.SessionID` 并确保 `sessions` 与 `v2_node_sessions` 行（标题回退 bot 名或「v2 会话 <时间>」）；事件未带 `sessionId`（如 `sync.push` 经 outbox 上送）时按以下顺序回退：事件正文 `data.sessionId` → 该节点该 bot 最新 `v2_node_sessions` 绑定 → `bots.session_id` → `"-"`。
- 回放 API：`GET /api/runtime/nodes/<ref>/events?botId=&sessionId=&afterSeq=<botSeq>&limit=<1..200>`（Web 鉴权；`sessionId`/`botId` 至少一个必填、非本人 404；返回 `{items:[{eventId,botSeq,runId,seq,kind,type,sessionId,data,createdAt}],nextSeq,hasMore}`）；既有 `GET /api/sessions/replay` 通过 `session_events` 投影读到同一批 `v2:` 事件。
- 审计仅保留元信息（`eventId/runId/seq/kind/type/botId/sessionId/via`），不写 `data` 正文或凭据；审计里的 `turn.event.duplicate` / `turn.event.rejected` 分别对应 DB 去重与乱序拒绝。

### 8.1 `turn.event` ↔ v4 信封映射（M4.2）

浏览器与节点共用同一批 v4 事件名；网关把已接受（非重复、非乱序）的 `turn.event` 原样映射成 v4 信封，
经既有会话连接推送（`internal/channel/node_bridge.go` → `pushV2Envelope`，只推不二次落库）：

| v4 字段 | 取值来源 | 说明 |
|---|---|---|
| `protocolVersion` | 常量 `4`（`wsx.ProtocolVersion`） | 与既有 v4 通道一致 |
| `eventId` | `turn.event.data.eventId` | 与 `v2_node_events.event_id` 同值，重复 eventId 不再推送 |
| `sessionId` | 网关会话 id（`sessions.id`） | 事件正文 `data.sessionId` 缺省时按绑定回退 |
| `runId` / `turnId` | `turn.event.data.runId` | 同一 run 的所有事件一致（`gw-<uuid>` 由网关下发） |
| `seq` | `v2_node_events.bot_seq` | 按 bot 单调递增（跨 run 连续），不是 run 内 `seq` |
| `kind` | `delta` → `kind="delta"`；其余 → `snapshot` | 与既有 v4 Kind 口径一致 |
| `type` | `turn.event.data.type` | `item.started`/`item.delta`/`item.completed`/`turn.terminal` 等 |
| `data` | `turn.event.data.data` | 原样透传，不做字段改写 |
| `ts` | 事件入库时间 `created_at` | UTC |

- 推送范围：`item.delta` 只推 WS；`item.started`/`item.completed`/`turn.terminal` 既推 WS 也投影
  `session_events`（浏览器刷新后从 `/api/sessions/replay` 读到聚合历史）。
- 节点离线时 `turn.prompt` 入 `node_outbox`，浏览器先收到 `turn.progress{phase:"queued"}`；节点重连补发
  事件后照常入库并推给仍在线的浏览器。
- 浏览器 `abort`：在线且命中在途 run → 转发 `turn.cancel` 并回 `turn.progress{phase:"cancelling"}`，
  终态为 `turn.terminal{status:"cancelled",reason:"cancelled"}`；节点离线/无在途 run → 只写审计并回
  `session.error{code:"v2_node_offline"}`。
- 入口错误码：空文本 `session.error{code:"invalid_prompt"}`、超 64 KiB `text_too_long`、bot 未分配节点
  `v2_not_assigned`、内部失败 `v2_prompt_failed`/`v2_cancel_failed`/`v2_route_failed`。

## 9. 同步与幂等

- `sync.push.data`：`{botId, cursor, events:[{eventId,type,seq,payload}]}`；网关按 PG `v2_node_events` 做 eventId 去重与同 run seq 单调校验（跨网关重启仍生效）后回 `sync.ack{cursor, ackedIds[], accepted, duplicate, rejected}`；重复 eventId 仍回 ack（幂等）且不消耗 `bot_seq`。
- `node.hello.data.resumeCursor`：`{botId, lastAckedOutboxId}`；网关不重复下发已 ack 区间。
- 去重保留窗口：runtime `processed_prompts` 默认保留 7 天（可配）；网关 `node_outbox` ack 后可清理。
- M3 runtime 游标口径：每批 `sync.push` 最多 50 条（按 outbox `id` 升序、按 `botId` 分组，事件携带 `outboxId`）；`sync.ack.ackedIds` 命中的行标 `sent` 并以其中最大 `outboxId` 单调推进 `node_cursor`（`MAX(...)`，不回退）；已发出未 ack 的事件 5s 后可重发（网关按 `eventId` 去重），连接断开时清空 in-flight 跟踪，重连后 `node.hello.data.resumeCursor` 带最新 `{botId,lastAckedOutboxId}` 并立即补发未 ack 区间。
- M4.5 `sync.pull` 方向修正（修 L10）：`sync.pull` 由 **runtime→gw** 发起，请求 `{botId, afterSeq, limit}`；网关 `ProcessSyncPull` 校验节点 owner 且 `bots.owner_node_id == 该节点`（否则回 `supported:false, reason:"forbidden"|"not_found", events:[], cursor:0, hasMore:false` 并写审计），命中后按 `v2_node_events.bot_seq ASC` 分页（`bot_seq > afterSeq`，limit 缺省 50、clamp 1..100），回 `sync.pull.result{botId, afterSeq, events, cursor, hasMore, supported}`，`cursor`=本页最大 `botSeq`（空页回 0、`hasMore:false`）；审计只记 `botId/afterSeq/returned`，不落事件正文。
- M4.5 runtime 拉取循环：`bot.assign` 应用后与每次重连 `node.hello` 成功后，对每个 gateway source bot 从本地 `synced_cursor` 发起 pull；单轮最多 `syncPullMaxPages` 页（默认 20，clamp 1..100），页间 50ms，`hasMore=false` 或达上限即停；`sync.ack.cursor` 口径为网关 `bot_seq`（runtime 仅记录在 `synced_cursor`，不用于 outbox 游标）。
- M4.5 应用规则：`synced_events` 按 `(bot_id, event_id)` 主键去重；若本地 `outbox` 已有同一 `eventId`（本节点产生的事件回灌）则跳过重建（`skipped_own`）；仅 `payload.type == "item.completed"` 且 `data.message.role ∈ {user, assistant}` 且 `content` 为字符串时，确保 `sessions` 行并 `INSERT messages(session_id, role, content, event_id)` 以部分唯一索引 `(session_id, event_id) WHERE event_id <> ''` 幂等写入；`item.started`/`item.delta`/`turn.terminal` 与 tool 事件只记 `synced_events`，**不重建 messages**（工具调用画面由事件回放读取）；`synced_cursor` 以 `MAX(...)` 单调推进，不回退。
- M4.5 中断恢复：`--v2-node` 启动时扫描 `processed_prompts.status='running'`（运行中写入 `run_id`，正常结束置 `done`/`failed`），置 `failed` 并经 outbox 补发 terminal `{status:"failed", reason:"interrupted", promptIdempotencyKey}`，重复调用幂等（返回 0）。

## 10. 共享 fixtures（`docs/v2-node-fixtures/`）

| 文件 | 消息类型 | 断言要点 |
|---|---|---|
| `hello_ok.json` | `node.hello` | `protocolVersion=2`、`capabilities[0]="bot.host"` |
| `welcome_ok.json` | `node.welcome` | `heartbeatSec=20` |
| `reject_version.json` | `node.reject` | `reason="unsupported_version"`、`supportedVersions=[2]` |
| `bot_assign.json` | `bot.assign` | `botId="bot-1"`、`configVersion=1`、`data.bot` 对象 |
| `bot_config.json` | `bot.config` | `configVersion=2`、`patch.model="mock-b2"` |
| `provider_config.json` | `provider.config` | `sealed.apiKey`/`authToken` 均为 `nv1:` 假密文 |
| `turn_prompt.json` | `turn.prompt` | 信封 `idempotencyKey="bot-1:s-1:0001"`、`data.trigger="web"`（M4.7 的 `trigger:"channel"` 复用同一 schema，不新增 fixture，fixtures 仍 14 个） |
| `turn_event_item.json` | `turn.event` | `seq=1`、`kind="delta"`、`eventId="evt-0001"` |
| `turn_terminal.json` | `turn.event` | `kind="terminal"`、`type="turn.terminal"` |
| `permission_request.json` | `permission.request` | `tool="exec"`、可选 `runId`/`expiresAt` |
| `permission_response.json` | `permission.response` | `requestId` 对应 request、`decision="allow"`、`by` |
| `sync_push.json` | `sync.push` | `events` 长度 2 |
| `sync_ack.json` | `sync.ack` | `cursor=2` |
| `sync_pull_result.json` | `sync.pull.result` | `botId="bot-1"`、`supported=true`、`events` 长度 2、`events[0].payload.type="item.completed"`、`hasMore=false` |
| `memory_request.json` | `memory.request` | `botId="bot-1"`、`requestId="mem-req-1"`、`action="add"`、`layer="profile"` |
| `memory_response.json` | `memory.response` | `requestId="mem-req-1"`、`ok=true`、`item.source="web"`、`item.provenance="gateway-web"` |
| `wake_history_request.json` | `wake.history.request` | `botId="bot-1"`、`requestId="wake-req-1"`、`status="failed"`、`limit=3` |
| `wake_history_response.json` | `wake.history.response` | `requestId` 回显、`ok=true`、`runs`/`queue` 各 1 条、`counts.failed=1` |

Go 测试：`cd apps/server && go test ./internal/common/v2proto -count=1`；Rust 测试：`cd apps/runtime && cargo test --features headless,v2-bot --test v2bot_protocol`。

## 11. 版本与变更

- `v` 是主版本硬切；不兼容改动递增主版本并在 `node.reject.supportedVersions` 协商。
- 能力位用于增量特性（未知能力忽略），避免频繁跳主版本。
- 本文件与 fixtures、Go/Rust 实现必须同 PR 更新；任一侧不一致由共享 fixtures 测试直接报红。

## 12. M3.6 实测冻结（2026-12-22，隔离环境 e2e）

以下取值来自 `scripts/v2-node-e2e.sh` 在隔离环境（临时 PG 15439/`agent_v2_e2e`、网关 18082、反向开关网关
18084、mock LLM 18083）的隔离实跑（首轮 `/home/autoai/v2-m3-evidence/run1`、复跑 `run2`，各 **74 项 PASS / 0 FAIL**；
此后 M4 各片在同一 e2e 脚本上追加断言，最终计数见 §16）；
未在本轮 e2e 逐条触发的约定单列在末尾，避免把「实现约定」写成「实测」。

| 项 | 实测冻结值 |
|---|---|
| 节点身份 | `nodeId=rt-3c93de16ecfa4abb`（`rt-`+sha256(machine-id)[:16]）；`runtime_nodes` 行 `status=online`、`protocol_version=2`、`platform=linux-x64` |
| token 存储 | PG `runtime_node_tokens.token_hash` == SHA-256(token)、`token_prefix` == 前 8 字符、`last_used_at` 更新；网关日志只出现 `tokenPrefix`（前 8 字符，每次签发不同：run1 `nt_KFe_n`、run2 `nt_Z8n3q`），不出现明文 token |
| `node.hello`→`node.welcome` | 能力交集 `[bot.host provider.push session.sync]`；`heartbeatSec=20`、`maxFrameBytes=1048576`、`rateLimitPerSec=50`（M3.6 时仅声明；**M4.6 已实现**服务端逐帧令牌桶，值同源 `WS_NODE_RATE_LIMIT_PER_SEC`，见 `docs/v2.md` §17 与 `docs/security-v2-node-review.md`） |
| `bot.assign`/`bot.config` | 本地 `bots` 行 `source='gateway'`、`name` 一致、`owner_node_id` 命中、`lease_expires_at` 非空；`config_version` 以网关响应为准（网关插入 1 → 分配自增后实测 **2**） |
| `provider.config` | 本地 `providers` 行 `protocol='openai-chat'`、`base_url` 指向 mock、`model` 保留下发值、`sealed_api_key` 为 `nv1:`（实测 85 字符）、`sealed_auth_token` 可空、`enabled=1`、`key_version=1`；网关 `node_audit` 记 `provider.push`（`detail->>providerId`、`mode=online`） |
| 模型调用 | `turn.prompt` 触发 runtime 调 mock LLM（`POST /v1/chat/completions`）时 **Authorization 为 provider 解密后的 key**（非本地兜底 key）；请求体 `model` 字段为 gateway 下发的 `LLM_PROVIDER_ID`（即 provider id），非 provider 行的 `model` 名（按 `resolve_llm_config_by_model` 的匹配口径） |
| `turn.prompt`→`turn.event` | 单轮实测 6 条事件（snapshot/delta/terminal），`seq` 1..6 连续、`eventId` 唯一；`turn.terminal.data` 含 `promptIdempotencyKey`、`status="ok"`；网关 `node_audit.event_type='turn.event'` 收到同集合并经 `node_outbox` ack（`status=acked`） |
| 幂等/重复 | 同一 `idempotencyKey` 二次 `POST /prompt` → `duplicate=true` 且不再调用模型；重连时网关补发 delivered-but-unacked 的 `turn.prompt` → runtime 回 `turn.terminal{status:"duplicate",reason:"already_processed"}`（同一 key 只有一个 `status="ok"` terminal） |
| 断线重连 | 停网关约 30s → runtime 自动重连（日志第二次 `v2 node connected`）；runtime 已发 `turn.event` 19 条 == 网关审计 19 条（`missing_in_gw=0 extra_in_gw=0 dup_in_rt=0`），`node_cursor` 6 → 19 单调推进；断线期间的慢 turn 与网关离线队列 `turn.prompt` 均补发完成（3 个 turn 全 `ok`） |
| 开关/鉴权错误 | `WS_V2_NODE` 未设时 `/ws/v2/node` 实测 **HTTP 404**，同网关 `/ws/device` 正常；坏 token 在 Upgrade 前实测 **HTTP 401** |
| 脱敏 | 证据目录（runtime DB 原始字节/日志/`--v2-status`/`--v2-check-config`/`node_audit detail`）扫描 token、provider key、本地兜底 key 明文与厂商密钥前缀：**0 命中**；`nv1:` 密文只出现在协议帧与本地加密列 |

**本次未逐条实测、按下文约定实现的项**（不得视为已验证）：`frame_too_large`、`invalid_json`、`unknown_type`、
`missing_id`、`missing_node_id`、`invalid_field`、`invalid_data`、`invalid_ts`、`invalid_seq`、`missing_capability`
由 Go/Rust 双端 fixtures 单测与 `v2proto` 包测试覆盖；close code `4001 replaced`、`4002 auth_revoked`、
`4003 unsupported_version`、`4004 heartbeat_timeout` 由 `internal/nodes` 单测覆盖，e2e 只实测了正常重连与开关/
坏 token，未强行制造踢连接/版本不匹配/心跳超时场景。`sync.pull` 在 M3 为占位，M4.5 已实现（见 §15 实测冻结）。

## 13. M4.1 实测冻结（2026-12-22，隔离环境 e2e）

取自 `scripts/v2-node-e2e.sh` 在隔离环境（临时 PG 15439/`agent_v2_e2e`、网关 18082、反向开关网关 18084、
mock LLM 18083）的实跑（`/home/autoai/v2-m41-evidence/e2e-run3`，**85 项 PASS / 0 FAIL**，含既有 M3 的
74 项回归与本节 M4.1 断言）：

| 项 | 实测冻结值 |
|---|---|
| 事件持久化 | 单轮 turn 后 `v2_node_events` 6 行（`bot_seq` 1..6 连续、`event_id` 唯一、`session_id=sess-e2e-1`）、`session_events` 投影 6 行（`id LIKE 'v2:%'`）且与主表一一对应 |
| 会话绑定 | `sessions` 行 `owner_user_id=local`、`bot_id=bot-e2e`；`v2_node_sessions` 行 `runtime_session_id=sess-e2e-1`、`node_id` 为该节点、`bot_id=bot-e2e`；`prompt` 未传 `sessionId` 时按 `bot.SessionID` 绑定 |
| 回放 API | `GET /api/runtime/nodes/<ref>/events?sessionId=sess-e2e-1&limit=100` 返回 6 条，`seq` 与 `botSeq` 均 1..6 连续、无跳号，`hasMore=false`，terminal 项 `data.status="ok"` |
| 会话历史 | `GET /api/sessions/replay?sessionId=sess-e2e-1&compact=0` 读到 6 条 `v2:` 事件（`source="db"`、`messageCount=6`、`envelopeCount=6`、`compact=false`，每条 `sessionId=sess-e2e-1`、`seq` 1..6） |
| 跨重启去重 | 停网关重启后以同一批事件重复 `sync.push` → `sync.ack` 实测 `{accepted:0, duplicate:19, rejected:0, cursor:19, ackedIds:[]}`；`v2_node_events` 行数与 `MAX(bot_seq)` 均不变；`node_audit` 的 `turn.event.duplicate` 计数等于重复事件数 |
| 脱敏 | 回放 API 响应、会话历史响应、网关日志、审计与证据目录扫描 `nt_`/`nv1:`/`sk-` 明文 **0 命中** |

## 14. M4.2 实测冻结（2026-12-22，隔离环境 e2e）

取自 `scripts/v2-node-e2e.sh` §11.2「浏览器等价 WS 客户端」段落（python3 标准库裸 WebSocket 握手 + 文本帧，
复用隔离网关 18082 本地登录 cookie 与同源 `Origin`）的实跑（`/home/autoai/v2-m42-evidence/e2e-run8`，
**102 项 PASS / 0 FAIL**，含既有 M3 74 项、M4.1 11 项与本节 M4.2 17 项）：

| 项 | 实测冻结值 |
|---|---|
| prompt 实时帧 | 单轮 prompt 收到 6 帧、`seq` 20..25 连续（= `bot_seq` 增量 +6）、`protocolVersion=4`、`runId=gw-<uuid>`（网关生成），类型 `item.started`×2 / `item.completed`×2 / `item.delta`×1 / `turn.terminal`×1，terminal `status=ok` |
| live-only 投影 | 该轮 `v2_node_events` 6 行（同一 runId）；`session_events` 投影 5 行（非 delta 5 = 投影 5，`item.delta` 投影 0） |
| 幂等 | 同一 `clientMsgId` 重复发送：mock LLM 请求计数不变（4 → 4）、新增帧 0、`node_audit` 的 `turn.prompt` 计数 = 1 |
| 重连历史 | 重连后 `/api/sessions/replay` 读到本次 terminal（`source="db"`、`status=ok`、同一 runId、无 delta）；投影行数 = 前值 16 + prompt 非 delta 5 + abort 非 delta 2 = 23 |
| abort | 慢 turn 的 `turn.cancel` 审计带正确 runId 且 `sent=true`；浏览器收到 `turn.progress{phase:"cancelling"}`；abort run 3 帧（`seq` 26..28 = +3），terminal `status=cancelled`/`reason=cancelled` 落 `v2_node_events` 并投影 |
| 模型调用 | 两次真实开口共 2 次模型调用；重复 prompt 0 次；abort 路径无 `v2_node_offline` 误报 |
| 脱敏 | 网关日志、审计、回放/历史响应与证据目录扫描 `nt_`/`nv1:`/`sk-` 明文 **0 命中**（假密钥为运行时生成，不落证据字面量） |

## 15. M4.5 实测冻结（2026-12-22，隔离环境 e2e）

取自 `scripts/v2-node-e2e.sh` §11.5「重建节点」段在隔离环境（临时 PG 15439/`agent_v2_e2e`、网关 18082、
反向开关网关 18084、mock LLM 18083；不触碰线上 18080/PG 14509/宿主 120）的实跑
（`/home/autoai/v2-m45-evidence/e2e-run2`，**174 项 PASS / 0 FAIL**，含既有 M3 74 项、M4.1 11 项、M4.2 17 项、
M4.3 与 M4.4 回归及本节 M4.5 断言）：

| 项 | 实测冻结值 |
|---|---|
| 协议与 fixtures | 消息类型 **22**（新增 `sync.pull.result`，direction gw→runtime；`sync.pull` 方向 runtime→gw）；`v=2` 不变；共享 fixtures **14**（新增 `docs/v2-node-fixtures/sync_pull_result.json`） |
| 网关分页 | `ProcessSyncPull` 按 `v2_node_events.bot_seq ASC` 分页（`limit` 缺省 50、clamp 1..100），`cursor` = 本页最大 `botSeq`、`hasMore` 准确；仅 owner 节点且 `bots.owner_node_id == 当前节点` 可拉，否则 `supported:false`、`reason:"forbidden"|"not_found"`、`events:[]`、`cursor:0`、`hasMore:false`，并写 `node_audit.event_type='sync.pull'`（仅 `botId/afterSeq/returned/reason`，不含正文） |
| runtime 本地库 | SQLite `SCHEMA_VERSION=8`：`synced_events`、`synced_cursor`、`messages.event_id`（+ `(session_id,event_id) WHERE event_id <> ''` 部分唯一索引）、`processed_prompts.status`/`run_id`；v7→v8 迁移有单测 |
| 重建节点 | 清空 runtime `dbPath`（保留 node token 与 machine-id）重启 → `node.hello`→`node.welcome` 恢复 online 且 nodeId 不变 → `provider-sync` 重推 → `provider.config` 写本地 `nv1:` 密文 → `bot.assign` 写本地 gateway bot → `sync.pull` 拉回历史：本地 `synced_events` **68 行** == 网关 `v2_node_events` **68 行**（eventId 集合 `diff=0`）、`synced_cursor=68` == 网关 `max(bot_seq)=68`、`turn.event` outbox **0 行** |
| 消息重建 | `messages` 重建 user **9** / assistant **12**（其中 `e2e-mock-reply-*` 8、`hello e2e marker` 1；总 23 行）；仅 `item.completed` 且 `message.role ∈ {user,assistant}` 且 `content` 为字符串写回，tool/terminal 事件不重建正文 |
| 上下文恢复 | 重建后新 prompt 的 mock LLM 请求体包含恢复出的历史 assistant 文本（`hist_assistant_count >= 1`）与用户 hello 文本（`hist_user_hello=true`，marker `after-rebuild-marker`） |
| 幂等与单调 | 新 turn 未把历史 eventId 重复写入 outbox 上送（旧事件命中 0）；网关 `turn.event.duplicate` 审计 19→19 不变；保留库重连触发增量 `sync.pull`，`synced_cursor` 68→74、`messages` 仍 23（自身 outbox 事件回灌不重建 messages）、游标单调不回退 |
| runtime 分页参数 | `syncPullMaxPages` 缺省 20（clamp 1–100），页间 50ms；`recover_interrupted_prompts` 在 `--v2-node` 启动时把 `running` prompt 置 `failed` 并经 outbox 补发 terminal（`reason:"interrupted"`） |
| 脱敏 | 证据目录扫描 token/provider key/本地兜底 key 明文与厂商密钥前缀 **0 命中**；`nv1:` 密文只出现在协议帧/本地加密列 |

**本次未在 e2e 逐条实测、由单测覆盖的项**：`TestSyncPullPaginationAndCursor`/`TestSyncPullRejectsForeignBot`/
`TestSyncPullAfterEventsAndAudit`（Go `internal/nodes/sync_pull_test.go`）、WS `sync.pull`→`sync.pull.result`
往返（`sync_test.go`）、Rust `tests/v2bot_node_pull.rs`（v7→v8 迁移、分页导入与上下文、跳过自身 outbox、
fixture、`recover_interrupted_prompts`）。e2e 未制造跨 20 页上限与 multipage `hasMore` 场景。

## 16. M4.8 实测冻结（2026-12-22，隔离环境 chaos）

取自 `scripts/v2-node-chaos.sh` 在隔离环境（临时 PG 15440/`agent_v2_chaos`、网关 18085、mock LLM 18086、
预留备用端口 18087；不触碰 e2e 端口段 15439/18082–18084，也不触碰线上 18080/PG 14509/宿主 120，不跑 Docker）的实跑。
脚本两种模式：`--smoke`（预算 180s、租约缩短为 5s，用于快速回归）与 `--full`（预算 1800s、租约 90s、整段断网 200s）；
`CHAOS_RUN_PHASE_SEC = CHAOS_DURATION_SEC - CHAOS_OUTAGE_SEC - CHAOS_TAIL_RESERVE_SEC`（默认 tail 余量 0，
即运行窗口覆盖完整预算）。证据目录 `chaos-<mode>-<run_id>/`（`summary.txt`、`assertions.log`、
`checks/`、网关/runtime/mock 日志）。

| 项 | 实测冻结值 |
|---|---|
| 最终 `--full` 运行 | `run_id=20261222-143141-1378030`、墙钟 **1848s**、运行段 1600s + 断网 200s、租约 90s；**134 PASS / 0 FAIL** |
| 最终 `--smoke` 运行 | `run_id=20261222-142729-1375933`、墙钟 **209s**、运行段 165s + 断网 15s、租约 5s；**103 PASS / 0 FAIL** |
| 长跑与故障注入 | full：prompt **172** 个（长跑段 160）、`kill -9` runtime **13** 次、`kill -9` 网关 **8** 次；网关累计事件 **1156** 行、`max(bot_seq)=1156` |
| 租约回收与重指派 | 断网 200s（> 租约 90s）后 `ReclaimExpiredLeases` 回收，bot 重指派到节点 B；旧节点重连后不再持有 bot，日志出现多次 `v2 node connected`（重启/重连 ≥ 3） |
| 离线队列与历史恢复 | 断网期间入站排队，恢复后 `turn.prompt` 补发完成；新节点 `sync.pull` 拉回历史并与网关事件集合一致 |
| SIGKILL 中途 turn | `recover_interrupted_prompts` 产出 `status:"failed"`、`reason:"interrupted"` 的 terminal；该 prompt 的 mock 调用次数 ≤ 1（不重复调模型副作用） |
| 终态与幂等 | 172 个已发 prompt 全部 settled，每个 key 恰一个有效终态（ok 171 / failed 1，`duplicate` 回执仅 `already_processed`）；A∩B∩C 执行集合不重复 |
| 事件与序号 | `v2_node_events` 无重复 `event_id`（1156/1156）；`bot_seq` 连续 1..1156 无重复；同 run `seq` 连续（runs=173） |
| 本地库一致性 | runtime A/B 均 `PRAGMA integrity_check=ok`；`processed_prompts` 无 `running` 残留、与 outbox/终态一致；outbox `turn.event` 全部 `sent` |
| 重放 | 网关重启后重放 `sync.push`：**accepted 0 / duplicate 1156 / rejected 0**，事件行数与 `max(bot_seq)` 不变 |
| 日志与脱敏 | 网关与两个 runtime 日志 0 `panic`/`FATAL`/`ERROR`（除白名单：注入故障的预期错误，full 运行标注 66 行）；日志只出现 `tokenPrefix`，`node_audit` 与证据目录扫描节点 token/provider key/本地兜底 key 明文与厂商密钥前缀 **0 命中** |
| 同批 e2e | `scripts/v2-node-e2e.sh` 最终一轮 **268 PASS / 0 FAIL**（M3 74 + M4.1–M4.7 各片追加，含 M4.6 限流/清理/过期 token 与 M4.7 渠道 relay） |

**本次未在 chaos 中覆盖的项**：真实公网丢包/跨机房分区、多节点集群调度与 HA、mTLS、Windows 跨平台 chaos
（均已在规划中留待 M5）；chaos 只做单网关 + 两节点（A/B）与一个重放节点，不作连接数上限压测。

## 17. R9 记忆代理（`memory.request` / `memory.response`）

Web 记忆页（`docs/v2.md` §29）不要求 runtime 监听入站 HTTP（D4）：浏览器 → 网关 REST → 既有 `/ws/v2/node` → runtime 本地 SQLite（`memories` 表 v10 引入，当前 schema v11）。

- **方向与关联**：`memory.request` 仅 gw→runtime（信封带 `botId` 与 `data.requestId`）；runtime 对每个非空 `requestId` 回恰好一帧 `memory.response`（`data.requestId` 回显），live-only 不写 outbox。网关按 `(nodeId, requestId)` 在内存等待表关联，默认超时 8 秒（超时 504），不改 PG 表/迁移。
- **`memory.request.data`**：`{requestId, botId, action, layer?, key?, content?, id?, query?, limit?}`；`action ∈ list|search|add|update|forget`。`limit` 缺省 50、上限 200。
- **`memory.response.data`**：成功 `{requestId, ok:true, action, items?|item?|forgotten?}`；失败 `{requestId, ok:false, action?, error:{code,message}}`，`code ∈ invalid_args|not_found|bot_not_found|forbidden|conflict|internal`。记忆条目的 JSON 字段：`id,botId,layer,key,content,source,provenance,createdAt,updatedAt,deletedAt`。
- **安全边界**：runtime 只接受已分配给本节点（`source="gateway"` 且 `owner_node_id == 自身 nodeId`）的 bot；其它节点/本地/不存在 bot 分别回 `forbidden`/`bot_not_found`。动作白名单与 layer 白名单（`profile|projects|episodic`）；内容 ≤ 65536 字符、key/query/id ≤ 200 字符；`source` 由 runtime 固定写入（Web 新建为 `web`、`provenance="gateway-web"`，编辑保留原来源），响应不带节点 token/密文。参数/长度校验与归属校验在网关侧同样先做一遍（HTTP 状态码：400 参数/长度/JSON 校验失败或 runtime `invalid_args`，403 runtime `forbidden`，404 节点或助手/记忆不存在或 runtime `not_found`/`bot_not_found`，409 助手未分配给该节点或 runtime `conflict`，502 runtime 其他错误，503 节点离线，504 超时，500 网关内部错误）。
- **失败与回滚**：节点离线 503、未超时未回 504；协议为新增消息类型，旧 runtime 不识别时网关超时/报错，不影响既有 22 种消息与 `v=2`；关闭 Web 入口（不点开记忆按钮）即无额外帧。
- **共享 fixtures**：新增 `docs/v2-node-fixtures/memory_request.json`、`memory_response.json`（fixtures **14 → 16**，白名单 **22 → 24**）；Go/Rust 双端 `TestFixturesDecode`/`p1_all_fixtures_decode_on_both_sides` 断言 16 个。

## 18. R11 任务历史（`wake.history.request` / `wake.history.response`）

Web 任务历史页（`docs/v2.md` §31）沿用 D4：浏览器 → 网关 REST → `/ws/v2/node` → runtime 本地 SQLite
（`wake_runs` / `wake_queue` / `bot_pauses`，schema v12），不要求 runtime 监听入站端口。

- **方向与关联**：`wake.history.request` 仅 gw→runtime（信封带 `botId` 与 `data.requestId`）；runtime 对每个非空
  `requestId` 回恰好一帧 `wake.history.response`（`data.requestId` 回显），live-only 不写 outbox；`requestId` 为空丢弃。
  网关按 `(nodeId, requestId)` 在内存等待表关联，默认超时 8 秒（超时 504），不改 PG 表/迁移。
- **`wake.history.request.data`**：`{requestId, botId, status?, queueStatus?, limit?}`；
  `status ∈ running|ok|failed|cancelled`，`queueStatus ∈ pending|paused|consumed|done|failed`，`limit` 缺省 50、上限 200。
- **`wake.history.response.data`**：成功 `{requestId, ok:true, botId, paused, pausedAt?, nextWakeAt?, runs[], queue[],
  counts:{runs,queue,failed}}`；失败 `{requestId, ok:false, error:{code,message}}`，
  `code ∈ invalid_args|bot_not_found|forbidden|internal`。
  run 字段：`wakeId,botId,sessionId,trigger,eventId,rerunOf,status,attempt,lastError,triggerText,scheduledAt,startedAt,finishedAt`；
  queue 字段：`queueId,botId,trigger,eventId,rerunOf,status,text,createdAt,consumedAt`。
- **返回顺序与截断**：run 最近优先（同秒按写入顺序倒序）取前 `limit` 条；`triggerText` ≤500 字符、`lastError` ≤4000 字符、
  队列 `text` ≤500 字符（含省略号，总长不超过上限）。`counts.failed` 按返回条目统计。
- **安全边界**：runtime 只接受已分配本节点（`source="gateway"` 且 `owner_node_id == 自身 nodeId`）的 bot；
  其它节点/本地/不存在 bot 分别回 `forbidden`/`bot_not_found`。响应不含节点 token、`nv1:` 密文或 API key。
- **HTTP 映射（网关侧）**：400 `invalid_args`、403 `forbidden`、404 `bot_not_found`/`not_found`、409 `conflict`、
  502 其它 runtime 错误、503 节点离线、504 超时、500 网关内部错误；文案中文并给下一步。
- **共享 fixtures**：新增 `docs/v2-node-fixtures/wake_history_request.json`、`wake_history_response.json`
  （fixtures **16 → 18**，白名单 **25 → 27**）；Go/Rust 双端 `TestFixturesDecode`/`p1_all_fixtures_decode_on_both_sides`
  断言 18 个。
