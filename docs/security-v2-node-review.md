# v2-node 安全评审记录（M3）

- 评审对象：v2 分支 M3 控制面（`apps/server/internal/nodes`、`apps/runtime/src/v2bot/node/*`、
  `crypto.rs`、`provider_store.rs`、`docs/ws-v2-node-protocol.md`、迁移 066–069）
- 评审日期：2026-12-22（M3.6 收口；M4 各片增量见 §8）
- 结论：**未发现阻断性（High/Critical）问题**；中低风险项与未做项在 §5/§6 如实列出。M4 收口时（M4.8）已做限流、审计截断/脱敏、过期 token 吊销、事件持久化、`sync.pull`、权限确认转发与渠道 relay；mTLS、Windows 跨平台验收、多节点 HA/跨机房分区留待 M5（§8）。
- 关联文档：[`v2-node.md`](v2-node.md)（部署与操作）、[`ws-v2-node-protocol.md`](ws-v2-node-protocol.md)（协议冻结）。

## 1. 资产与威胁模型

需要保护的凭据与敏感数据：

| 资产 | 位置 | 保护目标 |
|---|---|---|
| node token（`nt_…`） | 网关仅在签发响应出现一次；runtime 在 0600 文件 / 环境变量；连接时走 `Authorization: Bearer` | 不可从库/日志/状态/证据还原；泄露后可被冒用为节点 |
| provider `apiKey` / `authToken` | 网关 PG `llm_providers`（`AUTOBOT_SECRET_KEY` → `enc:v1:`）；网关→runtime `provider.config`（`nv1:` 会话密钥密文）；runtime 本地 `providers`（本地密钥二次加密 `nv1:`） | 传输与静止均不出现明文；日志/审计/status/outbox/dump 不泄露 |
| 网关主密钥 `AUTOBOT_SECRET_KEY` | 进程环境变量（网关） | 不打印、不进仓库/证据 |
| 会话密钥 / 本地 provider 密钥 | 仅进程内存 / 由 token 派生 | 不落盘、不写 DB、断线丢弃 |
| `node_audit` / `node_outbox` | 网关 PG | 仅元信息；禁止明文凭据与 `nv1:` 密文 |
| 运维/验收证据 | 日志、`--v2-status`、`--v2-check-config`、`--v2-outbox dump`、`scripts/v2-node-e2e.sh` 产物 | 0 命中 token/key 明文 |

假设与边界：网关以合法入口（HTTPS/反代）对外；宿主机与进程内存不被攻击者控制；runtime 所在主机
的磁盘被攻破时，token 文件与本地 DB 同机可读不在本层防护范围内（见 §5 残余风险）。

## 2. 认证与令牌生命周期

- **生成**：`newTokenSecret` 使用 `crypto/rand` 32 字节随机数 → `nt_` + base64url（无 padding），
  总熵 256 bit；无默认/固定 token。
- **存储**：`runtime_node_tokens` 仅存 `token_hash = SHA-256(token)`（hex）与 `token_prefix`（前 8 字符）。
  校验时按 hash 查询并用 `subtle.ConstantTimeCompare` 复核；不存明文、不存可逆密文。
  明文只在 `POST /api/runtime/nodes`（创建）与 `POST …/tokens`（增发/轮换）响应中出现一次；
  列表/详情接口只返回元数据（`id/nodeId/tokenPrefix/createdAt/lastUsedAt/revokedAt/expiresAt/rotatedFrom`）。
- **过期与吊销**：`expires_at`（可选 RFC3339）到期即拒绝；`DELETE /tokens/<id>` 写 `revoked_at`；
  吊销/轮换/删节点会通过 `Hub.KickToken`/`Hub.Kick` 断开受影响连接（close `4002 auth_revoked`）。
  `rotate=true` 先吊销该节点全部活跃 token 再签发新 token，并记录 `rotated_from`。
- **传输**：`Authorization: Bearer <token>`（优先）或首帧 `node.hello.data.auth`；token 无效/吊销/过期
  在 WebSocket Upgrade 之前返回 HTTP 401（不回显原因与 token）；WS 握手阶段再校验 `nodeId` 与 token
  所属节点一致，不一致 `node.reject node_id_mismatch` 并关闭。
- **单节点单连接**：同 `nodeId` 新连接登记后踢掉旧连接（`4001 replaced`），避免连接歧义与双写。
- **日志**：网关只记录 `tokenPrefix`（前 8 字符）与 token id/节点元数据；`crypto.go`/`store.go`
  错误信息不包含 token、明文凭据或密文；runtime 的 token 读取错误只含变量名/路径。
- 文件权限：runtime `tokenFile` 在 Unix 上要求 mode 无 group/other 位（`mode & 0o077 == 0`，即 0600/0400），
  否则拒绝启动；`tokenEnv` 优先于 `tokenFile`；token 不进 argv（`--v2-node` 只接收 `--config PATH`）。

## 3. 传输加密载荷（`provider.config`）

- **会话密钥**：连接建立后网关用原始 token 经
  `HKDF-SHA256(ikm=raw_node_token, salt=nodeId, info="autobot-v2-node-session-v1")` 派生 32 字节
  AES-256-GCM 密钥，保存在 `hubEntry.sessionKey`（进程内存，随连接释放）；不写 PG、不写日志；
  重连重新派生。runtime 侧对偶实现 `derive_node_session_key`。
- **密文格式**：`nv1:<base64(12B 随机 nonce)>:<base64(ciphertext || 16B tag)>`；`apiKey`/`authToken`
  分别用独立随机 nonce 封装；空明文不生成密文（空字符串）。
- **AAD 防重放/跨域**：`node:<nodeId>:provider:<providerId>:<field>`（`field ∈ apiKey|authToken`）。
  绑定节点、provider 与字段：把 A 节点的帧重放到 B 节点、或把 apiKey 密文挪到 authToken，均会在 GCM
  认证失败；篡改 nonce/密文/tag 同样失败。错误信息统一为 `sealed payload authentication failed` 等，
  不包含密文/密钥/明文。
- **本地再加密**：runtime 用 `HKDF-SHA256(ikm=token, salt="", info="autobot-v2-provider-v1")` 派生本地密钥，
  AAD=`local:provider:<providerId>:<field>`，把解密后的凭据再次以 `nv1:` 密文写入 `providers.sealed_*`；
  `protocol/base_url/model` 等非敏感元数据明文存储；token 不写 DB；缺少 token 时返回固定文案
  `provider 未解锁`。`provider.revoke` 仅置 `enabled=0`，解密入口对禁用项拒绝。
- **网关静态加密**：`llm_providers.api_key/auth_token` 通过 `secretbox` 用 `AUTOBOT_SECRET_KEY`
  （32 字节，base64/base64url/hex）以 AES-256-GCM 存为 `enc:v1:`；未配置主密钥时沿用历史明文兼容并
  打印告警（仅开发环境允许，生产必须配置）。
- **幂等与版本**：`provider.config` 同 `configVersion` + 同 `keyVersion` + 同元数据 + 密文明文一致才视为
  `Unchanged`；低版本 `Stale` 忽略；避免重放旧版本降级凭据。

## 4. 日志 / 状态 / 审计 / outbox 白名单

- **网关审计** `node_audit.detail` 只写元信息：`provider.push`（`providerId/protocol/keyVersion/mode`）、
  `turn.prompt`（`botId/sessionId/idempotencyKey/mode`）、`turn.prompt.ack`、`turn.event`
  （`eventId/runId/seq/kind/type/botId/sessionId`）、`turn.event.duplicate`/`turn.event.rejected`、
  `sync.event.rejected`、`permission.request`/`permission.denied`/`permission.response`/`permission.expired`/
  `permission.response.ignored`（M4.4：`requestId/tool/decision/reason/by/sent/expiresAt` 等元信息，**不写 `argv`**）、
  `provider.revoke`、`sync.pull`。**不写** apiKey/authToken 明文、`nv1:` 密文、prompt 正文或模型回复正文。
- **网关离线队列** `node_outbox`：`turn.prompt` 只存 `botId/text/trigger/sessionId/idempotencyKey`（无凭据）；
  `provider.config` 只存 `providerId/protocol/model/configVersion/keyVersion` 元信息，密文在重连补发时
  用当前 token 现算，不落库；`idempotencyKey` 唯一约束防重放。
- **网关日志**：连接日志只含 `nodeId/tokenPrefix/platform/version/features`；不打印帧内容。
- **runtime 日志**：`scheduler::redact_secret_text` 把 `sk-…`、`Bearer …`、`enc:v1:…` 替换为 `***`；
  node/turn/provider 的错误只含字段名/ID/截断原因，不含 prompt 正文、token、明文凭据或 `nv1:` 密文
  （`provider_store.rs` 的 `Debug` 对 `sealed_*`/凭据字段输出 `<redacted>`）。
- **`--v2-status`（JSON/文本）**：`llm` 只报 `baseUrl/model/apiKeyConfigured/providers[]`（provider id 列表）；
  `node` 只报 `configured/enabled/url/nodeId/tokenConfigured/heartbeatSec/protocolVersion`；
  不输出 key/token/密文。
- **`--v2-check-config`**：输出脱敏摘要，`node ... token=configured|missing`；不打印 token。
- **outbox dump / `--v2-outbox dump`**：导出 `turn.event` 载荷（可能含会话文本，不含任何模型凭据或 node token）；
  `provider` 凭据不入 outbox payload。

## 5. 测试覆盖（假密钥 / 负向 / 扫描）

| 层次 | 覆盖内容 | 位置 |
|---|---|---|
| Go 协议/握手 | 信封校验/错误码/fixture、并发/单连接/踢旧、角色/令牌/轮换/过期/吊销、401 前置、close code | `internal/nodes/module_test.go`、`ws_test.go`、`assign_test.go`、`assign_ws_test.go` |
| Go 加密 | HKDF/AES-GCM 向量、双端 fixture 一致、错 token / 错 AAD / 篡改密文拒绝、空明文、AAD 绑定 | `internal/nodes/crypto_test.go`（248 行） |
| Go provider 下发 | 在线加密推送、离线元信息入队、重连现算密文补发、hook 触发、撤销、`protocol` 不支持跳过、审计无密文 | `internal/nodes/provider_push_test.go` |
| Go turn/sync | 在线 `turn.prompt`→`turn.event`、离线入队/重连补发、幂等键重复不重发、seq 乱序拒绝、eventId 去重、ack 游标 | `internal/nodes/turn_test.go`、`sync_test.go` |
| Rust 握手/分配 | 内存双工、拒绝码、退避序列、token 文件 0600/缺 token、bot.assign/config/revoke 与本地 source 保护 | `tests/v2bot_node_handshake.rs`、`v2bot_node_assign.rs` |
| Rust 凭据 | P1 fixture 解密 + DB 原始字节搜明文 0 命中；P2 错 token/AAD/篡改拒绝；P3 revoke 幂等；P4 重发幂等/版本；P5 用解密 key 调 mock LLM；P6 status/debug 不含明文与 `nv1:` 密文 | `tests/v2bot_node_provider.rs` |
| Rust turn/sync | T1 fixture；T2 prompt→事件→outbox→sync.push→ack→游标；T3 幂等/未知 bot/非法帧；T4 cancel；T5 permission 四档（含 `ask`）；T6 会话内 sync/重发/hello 游标；timeout clamp 5–600 | `tests/v2bot_node_turn.rs` |
| Rust permission/ask | P1 ask 判定矩阵/非 ask 透传；P2 authorize 发 `permission.request`（argv 只含路径、不含内容与 token、deny/stats）；P3 浏览器 allow/deny 结论；P4 超时/取消一律 deny；P5 未知 response 忽略；P6 会话内 ask allow 执行工具 / ask deny 拦截（`ERROR: permission denied`） | `tests/v2bot_node_permission.rs` |
| Go permission | 待决落库/查询/owner 隔离/allow/deny/重复答复/超时 deny(`by=timeout`)/无浏览器立即 deny(`by=no_browser`)/入站 response 误发只审计/审计不含 argv | `internal/nodes/permission_test.go` |
| Go channel 权限转发 | 控制消息 `permission.response` 命中 v2 待决转交 nodes 并回节点；未命中走本地路径；浏览器推送信封字段（不含凭据）；无连接返回 delivered=false | `internal/channel/v2_permission_test.go` |
| Go 运维补强（M4.6） | 令牌桶（注入时钟第 51 帧拒/1s 恢复/连接隔离）、ws 集成超限 `node.reject rate_limited`+`1008`+审计一条、outbox 清理（旧 acked 删/新鲜 acked 与 pending 留/provider delivered 超期删）、审计脱敏截断、过期 token 扫描 `4002` 踢 + 重连 401 + `revoked_at` 非空 | `internal/nodes/ratelimit_test.go`、`outbox_test.go`、`audit_test.go`、`store_test.go` |
| 隔离端到端 | 真实 PG/网关/runtime/mock：注册→分配→provider 解密调 LLM→turn→断线 30s 重连续传→旧 `/ws/device`→反向开关；证据目录扫描 0 命中 token/key 明文与厂商密钥前缀 | `scripts/v2-node-e2e.sh`（M3.6，证据 `/home/autoai/v2-m3-evidence/`） |

以上测试全部使用假密钥/loopback mock，不访问外网、不读真实凭据。

## 6. 残余风险与未做项（如实记录）

| 项 | 状态 | 说明 / 后续 |
|---|---|---|
| mTLS（双向 TLS） | **已实现（M5.3 / S1）** | 网关可选独立 TLS 监听（只挂 `/ws/v2/node`，默认 `127.0.0.1:18443`）：`WS_V2_NODE_TLS_MODE=off\|optional\|required`（默认 `off`，无 TLS 路径完全兼容）；`required` 下无客户端证书 `403 client_certificate_required`，证书 nodeId 与 `hello.nodeId` 不一致 `node_mismatch` 并写 `node.tls_rejected` 审计，通过后写含 `sha256:` 指纹的 `node.tls_identity`。CA 两条路径：内置自签（`agent-go ca init\|issue\|show`；CA 10 年、叶子默认 90 天、剩 <14 天 `--v2-doctor` 判 FAIL）或运维自备 CA（`caFile`/`certFile`/`keyFile`）。runtime 用 rustls 校验 CA，错误映射中文下一步。**残余**：未做证书自动轮换、CRL/OCSP 吊销、热加载、Windows 证书存储导入；`required` 强制切换计划在 `v2.0.0` 前 |
| 服务端逐帧限流 | **已实现（M4.6）** | 每连接令牌桶（`apps/server/internal/nodes/ratelimit.go`）：速率 `WS_NODE_RATE_LIMIT_PER_SEC`（默认 50 帧/秒）、容量 `max(rate,10)`、可注入时钟；超限回 `node.reject{code:"rate_limited",reason:"rate_limited"}` 并以 `1008` 关闭，`node.rate_limited` 审计每节点 30s 一条（只含 `nodeId`/`count`）。未做：每节点连接数上限（当前仍为单节点单连接 `4001 replaced`） |
| token 轮换自动化 | 手工 | 提供 API（轮换/吊销/过期），未做自动轮换或提前提醒；**M4.6 已补过期 token 后台吊销**（`WS_NODE_TOKEN_SWEEP_SEC`，默认 300s 置 `revoked_at` 并 `4002` 踢连接），建议运维仍周期轮换 |
| Windows 文件权限/锁差异 | 已知差异 | `tokenFile` 的 0600 权限校验仅 `#[cfg(unix)]`；Windows 依赖用户目录 ACL，未做等价的权限拒绝，也未在 Windows 实机跑 `--v2-node` 端到端；本地 SQLite 锁/单实例语义与 Unix 一致但未做跨平台验收 |
| 本地 DB 静止保护范围 | 部分 | SQLite 仅对 `providers.sealed_*` 列做应用层加密；token 文件与 DB 同机可读即可解锁（防的是 DB 备份/拷贝泄漏，不防主机被攻陷）。建议 token 放独立权限目录、磁盘加密 |
| 本地兜底 `llm.apiKey` | 明文配置 | D2 兜底路径的本地 key 仍在 runtime JSON 配置中（设计如此）；建议用 `apiKeyEnv` 或 0600 配置文件，生产优先走 gateway provider |
| 未设置 `AUTOBOT_SECRET_KEY` 的网关 | 兼容模式告警 | 未配置主密钥时 `llm_providers` 凭据按明文兼容保存（既有行为）；生产部署必须配置 32 字节主密钥 |
| 浏览器 v4 ↔ v2 翻译 / Web 管理 UI | 已完成（M4.2/M4.3/M4.4） | M4.2 已接浏览器真实入口 `/ws` 实时桥接；M4.3 新增 Web 节点管理页（`/settings/nodes`，列表/详情、一次性 token 弹层、改名、签发/轮换/吊销、bot 离线改派、审计分页与读时脱敏、调试面板）；M4.4 把 `ask` 权限确认经网关推浏览器并接收答复（`permission.response` 仍走既有 v4 控制消息，未单独新增权限管理页） |
| IM/渠道接入 | 已接 ingress relay（M4.7） | 对归属 v2 节点的助手，`POST /api/channel/ingress` 经网关转 `turn.prompt{trigger:"channel"}` 并由 `channel.reply` 回流（`v2_channel_messages`，迁移 073）；仅文本、仅 ingress 通道认证，未接真实 IM 插件联调、富媒体与斜杠命令（M5） |
| `sync.pull` | **已实现（M4.5）** | runtime→gw `sync.pull` / gw→runtime `sync.pull.result` 分页拉取（仅 owner 节点、`bot_seq` 游标、`hasMore`），runtime SQLite v8 重建 `synced_events`/`messages` 且幂等不重复上送；未做跨 20 页上限的实测（单测 clamp） |
| `turn.event` 持久化/回放 | **已完成（M4.1）** | `v2_node_events`/`v2_node_sessions`（迁移 070）+ 回放 API + `session_events` 投影；直发与 `sync.push` 共用落库去重，跨网关重启重复 `sync.push` 全部 duplicate 且不消耗 `bot_seq`；事件保留期自动清理留 M5 |
| `permissionPolicy=allow` | 受控调试 | 全部放行仅用于受控调试；`exec` 工具本身也不是安全沙箱（M2 已注明），生产默认 `deny`/`readonly` |
| `permissionPolicy=ask` 的确认面 | 已实现（M4.4） | 只读工具直放，`write_file`/`exec` 需会话 owner 浏览器确认；`argv` 不含写入内容/token/凭据，审计不落 `argv`；超时（默认 60s，clamp 5–600）、无浏览器、断线、取消一律 deny；待决行落 PG `v2_node_permission_requests`（迁移 071，重启不丢，超时扫描置 `expired`）。残余：确认只保证「有人点允许」，不提供命令逐字展示之外的沙箱隔离，`exec` 仍非安全沙箱；未新增独立权限管理前端页 |
| 审计 detail 容量 | **已缓解（M4.6）** | 写侧统一脱敏 + 截断（敏感键值→`***`、`nv1:` 字符串→`***`、单值 >512 字符截断、整条 >4096 字节存 `{"truncated":true,"preview":…}`），读侧保留同样脱敏兜底 |
| 调试端点 CSRF/同源 | 继承现有 | `/api/runtime/nodes/*` 与既有 Web API 同一 Cookie 鉴权；`/ws/v2/node` 为机器对机器无 Cookie，仍受 `SameOrigin` Upgrade 校验（非浏览器客户端无 Origin） |

## 7. 评审发现与处置

| # | 级别 | 发现 | 处置 |
|---|---|---|---|
| 1 | 低 | `node.welcome.rateLimitPerSec` 仅声明、未在服务端强制执行 | **已修复（M4.6）**：服务端逐帧令牌桶 + `rate_limited` 拒绝 + `1008` 关闭 + 30s 去重审计；`rateLimitPerSec` 与 `WS_NODE_RATE_LIMIT_PER_SEC` 同源 |
| 2 | 低 | Windows 下 `tokenFile` 0600 校验不生效 | 文档注明；继续用用户目录 + 文件 ACL；跨平台验收待补 |
| 3 | 低 | 未配置 `AUTOBOT_SECRET_KEY` 时 PG provider 凭据退化为明文兼容模式 | 启动日志有告警；生产部署文档（`v2-node.md` §3）与本节明确要求配置主密钥 |
| 4 | 信息 | 网关日志包含 token 前 8 字符前缀 | 设计如此（便于排障、无法据此还原 token）；证据扫描仅按完整 token 匹配，前缀可见 |
| 5 | 信息 | `turn.event.duplicate`/duplicate terminal 属预期幂等行为 | e2e 与协议文档已说明；不视为缺陷 |

本轮未修改产品代码（M3.6 仅新增验收脚本、文档与 CI 语法检查），无安全缺陷修复项；
隔离端到端验收（`scripts/v2-node-e2e.sh`）与证据扫描 0 命中作为本评审的实测支撑。

## 8. M4 收口增量（M4.8 文档冻结）

- **已收敛**：逐帧限流（M4.6，评审发现 #1 已修复）、outbox 保留期清理、权限请求过期扫描、过期 token 后台吊销、
  审计写侧脱敏截断（M4.6）、`turn.event` 持久化/回放（M4.1）、浏览器真实入口（M4.2）、节点管理页（M4.3）、
  `ask` 权限确认转发（M4.4）、`sync.pull` 历史恢复（M4.5）、渠道 ingress relay（M4.7）。
- **M4.8 故障注入验收**：新增 `scripts/v2-node-chaos.sh`（隔离环境，独立 chaos 端口段 15440/18085–18087），
  在长跑 + 周期性 `kill -9` runtime/网关 + 整段断网（停网关 > 租约×2）下实测：租约回收与离线重指派、
  离线队列 `turn.prompt` 补发、新节点 `sync.pull` 历史、旧节点重连不再持有 bot、SIGKILL 中途 turn 经
  `recover_interrupted_prompts` 产出 `status:"failed", reason:"interrupted"` 且不重复调模型、每 prompt 恰一个终态、
  事件去重与序号连续、runtime 库 `integrity_check=ok`、网关重启重放 `sync.push` 全 duplicate、
  日志 0 未白名单 panic/FATAL/ERROR、证据凭据扫描 0 命中。实测值见 `docs/ws-v2-node-protocol.md` §16。
- **仍留 M5（不纳入 M4 判据）**：mTLS / 客户端证书（当前节点身份仅 Bearer token，生产必须 `wss://`）、
  Windows `tokenFile` 0600 等价与跨平台 e2e/chaos、token 自动轮换调度与到期提醒、多节点集群调度/HA、
  跨机房/公网丢包注入、事件保留期压缩归档、真实 IM 插件联调与富媒体、每节点连接数上限。
- 本片未改产品代码（仅 chaos 脚本、`WS_NODE_LEASE_SEC` 可配置化与文档/CI 语法检查）；chaos 证据目录
  `/home/autoai/v2-m4-evidence/chaos-*/` 扫描 token/provider key/本地兜底 key 明文与厂商密钥前缀 **0 命中**。

## 9. M5.3 增量（S1 节点 mTLS 与客户端证书）

- **网关**：`apps/server/internal/nodes/mtls.go` 新建，独立 `net.Listen` + `tls.NewListener` + 只挂 `/ws/v2/node`
  的 mux，默认 `127.0.0.1:18443`；`off` 不监听（保持 v0.2.x/既有 v2 行为），`optional` 用
  `tls.VerifyClientCertIfGiven`，`required` 用 `tls.RequireAndVerifyClientCert`。证书 nodeId 提取顺序
  SAN URI（`spiffe://autobot/node/<id>`、`urn:autobot:node:<id>`）→ SAN DNS（`rt-*`）→ CN（`rt-*`）。
- **审计**：`node.tls_rejected`（`code=client_certificate_required|certificate_invalid|node_mismatch`）与
  `node.tls_identity`（`fingerprint=sha256:<DER hex>`、`subject`）只写元数据，**不含**证书 PEM 与私钥。
- **自签 CA**：`apps/server/internal/nodes/ca.go`，ECDSA P-256；CA 默认 10 年、叶子默认 90 天
  （`--days` 可改）；`agent-go ca init|show|issue` 产物权限 0600（`ca-key.pem`/`*-key.pem`），
  `ca show` 输出 `subject/nodeId/notAfter/daysLeft/status=OK|WARN|EXPIRED`（14 天阈值）。
- **runtime**：`src/v2bot/node/tls.rs` 用 rustls 0.23（`aws_lc_rs` provider）+ `x509-parser` 0.16 解析到期；
  `guard_transport` 在 `required` 下拒绝非回环 `ws://`（`insecure_transport`）；`optional` 允许只配 `caFile`
  不带客户端证书（灰度）；`status.rs` 的 `--v2-doctor credentialExpiry` 从「不可测」改为实测
  （`certNodeId`/`daysLeft`/`status`），到期或剩余 <14 天判 FAIL。
- **验收**：Go `internal/nodes/mtls_test.go`（M1–M7，自签夹具全离线）；Rust `tests/v2bot_node_tls.rs`（T1–T6，
  含 `--v2-doctor` 过期/有效两态）；`scripts/v2-node-e2e.sh` §11.3 在真实 PG/网关/runtime/mock 上实测
  `required` 上线、`node_mismatch` 拒绝与审计、`sha256:` 指纹审计、`insecure_transport`、缺证书护栏、
  `optional` 仅 CA 上线（本轮 334 PASS / 0 FAIL，其中 M5.3 断言 30 条）。
- **未做**（如实记录）：真实公网 CA / 企业 PKI 联调、Windows 证书存储、证书热加载与自动轮换、
  CRL/OCSP 吊销检查、网关侧证书 CRL 分发；`WS_V2_NODE_TLS_MODE=required` 作为默认值计划在 `v2.0.0` 前完成。
