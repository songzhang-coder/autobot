# v2-node 部署与操作（M3 控制面）

本文说明 autobot v2 的网关 ↔ runtime 节点控制面（`/ws/v2/node`）的部署、配置、联调与排障。
协议字段与错误码以 [`docs/ws-v2-node-protocol.md`](ws-v2-node-protocol.md) 为准；安全评审结论见
[`docs/security-v2-node-review.md`](security-v2-node-review.md)；完整隔离验收脚本见 `scripts/v2-node-e2e.sh`。

## 1. 范围与组件

v2-node 是 v2 分支新增的**出站控制面**：runtime 主动连接网关的 `/ws/v2/node`，网关向 runtime 下发
bot 分配/配置、模型服务商（provider）与加密凭据、在线 `turn.prompt`；runtime 回传 `turn.event`、
`bot.state`、`sync.push` 等。浏览器 v4 协议（`/ws`）、旧执行面 `/ws/device` 与 v0.2.x 默认行为均**不变**。

| 组件 | 位置 | 说明 |
|---|---|---|
| 网关 WS 端点 | `GET /ws/v2/node` | 仅 `WS_V2_NODE=1` 时注册；未开启返回 404；默认关闭 |
| 网关管理 API | `/api/runtime/nodes`、`/api/runtime/nodes/<nodeRef>/...` | Web 登录 Cookie（`ws_auth`）鉴权；节点、令牌、分配、provider 重推、调试 prompt |
| 网关存储（PG） | `066_runtime_nodes.sql`、`067_runtime_node_tokens.sql`、`068_bot_node_assign.sql`、`069_node_outbox_audit.sql`、`070_v2_node_events.sql`、`071_node_permission_requests.sql`、`072_node_ops_indexes.sql`、`074_provider_key_rotation.sql` | `runtime_nodes` / `runtime_node_tokens` / `node_outbox` / `node_audit`；M4.1 `v2_node_sessions`/`v2_node_bot_cursor`/`v2_node_events`；M4.4 `v2_node_permission_requests`；M4.6 三个运维索引（`idx_node_outbox_status_acked`/`idx_node_audit_type_created`/`idx_node_audit_node_id_desc`）；`bots` 增加 `owner_node_id`/`lease_expires_at`/`config_version`；`llm_providers` 增加 `key_version`/`key_rotated_at`/`key_expires_at`（M5.4） |
| runtime 客户端 | `apps/runtime/src/v2bot/node/`（feature `v2-node`） | `--v2-node --config PATH` 前台常驻；只出站，不监听本地端口（D4） |
| runtime 本地库 | 同一 SQLite（schema v9） | `providers`（本地 `nv1:` 密文）、`processed_prompts`、`node_cursor`、`outbox`（`type='turn.event'`）、M4.5 `synced_events`/`synced_cursor` 与 `messages.event_id`；schema v9 增加 `providers.sealed_*_prev`/`key_version_prev`/`prev_valid_until`/`key_rotated_at`/`key_expires_at`（M5.4） |

## 2. 节点身份与 node token

- `nodeId` 复用 runtime 稳定设备号：`rt-` + `sha256(machine-id).hexdigest()[:16]`（19 字符小写）。
  Linux 依次读取 `$HOME/.config/autoai/machine-id`、`/etc/machine-id`、`/var/lib/dbus/machine-id`；
  macOS 取 `IOPlatformUUID`；Windows 取注册表 `MachineGuid`。算法见 `apps/runtime/src/device_id.rs`。
- node token 由网关签发，格式 `nt_` + 32 字节随机数的 base64url；**明文只在签发响应中出现一次**，
  网关库内只存 `SHA-256(token)` 与 `token_prefix`（前 8 字符，供日志/列表识别）。
- 节点引用 `<nodeRef>` 既可用 `runtime_nodes.id`（UUID）也可用 `node_id`（`rt-…`）。

签发（创建节点时同时签发首枚 token）：

```bash
# 先登录拿 ws_auth Cookie（仅本机调试；生产走正式登录）
curl -sS -c /tmp/autobot.cookie http://127.0.0.1:18080/api/auth/local/login -o /dev/null
curl -sS -b /tmp/autobot.cookie -H 'Content-Type: application/json' \
  -d '{"nodeId":"rt-0123456789abcdef","name":"office-mac"}' \
  http://127.0.0.1:18080/api/runtime/nodes
# → 201 {"ok":true,"data":{"node":{...,"id":"<uuid>","nodeId":"rt-...","online":false},
#        "token":{"id":"<tokenId>","token":"nt_...（仅此一次）","tokenPrefix":"nt_xxxxx",...}}}
```

把响应中的 `data.token.token` 写入 runtime 的 0600 文件（或交给环境变量），**不要打印/落日志**。

轮换、增发、吊销与删节点：

| 操作 | 请求 | 效果 |
|---|---|---|
| 轮换（推荐） | `POST /api/runtime/nodes/<ref>/tokens` `{"rotate":true}` | 吊销该节点全部活跃 token 并签发新 token；当前连接被踢（close `4002 auth_revoked`），runtime 用新 token 重连；runtime 本地 provider 密文由旧 token 派生密钥封装，请随后调用一次 `POST /api/runtime/nodes/<ref>/provider-sync` 用新 token 重推密文 |
| 增发（可选过期） | `POST /api/runtime/nodes/<ref>/tokens` `{}` 或 `{"expiresAt":"2027-01-01T00:00:00Z"}` | 新增一枚 token（旧 token 仍有效），适合灰度切换 |
| 吊销单枚 | `DELETE /api/runtime/nodes/<ref>/tokens/<tokenId>` | 标记 `revoked_at`；使用该 token 的连接被踢（`4002`） |
| 删除节点 | `DELETE /api/runtime/nodes/<ref>` | 级联删除 token，释放该节点名下 bot 绑定，并踢掉连接 |

`GET /api/runtime/nodes` 与 `GET /api/runtime/nodes/<ref>` 只返回 token 元数据（`id/nodeId/tokenPrefix/createdAt/lastUsedAt/revokedAt/expiresAt/rotatedFrom`），**永不返回 token 明文或哈希**。

## 3. 网关开关与环境变量

| 变量 | 默认 | 说明 |
|---|---|---|
| `WS_V2_NODE` | 关闭 | `1/true/yes/on` 时注册 `/ws/v2/node`；未开启时该路径 404，`/ws/device` 与其它路由不受影响 |
| `WS_NODE_HEARTBEAT_SEC` | `20` | 握手 `node.welcome.heartbeatSec` 与心跳超时基数（读超时 = 3×，最小 5s） |
| `WS_NODE_RATE_LIMIT_PER_SEC` | `50` | 每连接逐帧限流速率（帧/秒，令牌桶容量 `max(rate,10)`）；`<=0` 回退默认；超限回 `node.reject{code:"rate_limited",reason:"rate_limited"}` 并以 `1008` 关闭（§8.5） |
| `WS_NODE_OUTBOX_PRUNE_INTERVAL` | `6h` | 后台 outbox 清理间隔（Go duration，如 `6h`/`30m`；`<=0` 回退默认） |
| `WS_NODE_OUTBOX_RETENTION_DAYS` | `7` | outbox 保留天数：只删除 `acked` 与 `provider delivered` 且早于该窗口的行，`pending` 永不清理 |
| `WS_NODE_PERMISSION_SWEEP_SEC` | `5` | 权限请求过期扫描间隔（秒，`<=0` 回退默认），复用 M4.4 `ExpireNodePermissions` |
| `WS_NODE_TOKEN_SWEEP_SEC` | `300` | 过期 node token 扫描间隔（秒，`<=0` 回退默认）：置 `revoked_at` 并踢连接 `4002 auth_revoked` |
| `WS_NODE_KEY_SWEEP_SEC` | `3600` | 模型凭据到期扫描间隔（秒，`<=0` 回退默认）：`key_expires_at < now()+14d` 的 provider 给每个节点写 `node_audit{event_type:"provider.expiring"}`（含 `providerId/keyVersion/keyExpiresAt/daysLeft`），同 `(node, providerId, keyExpiresAt)` 不重复（M5.4 / S6） |
| `WS_NODE_LEASE_SEC` | `90` | bot 租约时长（秒，`<=0` 回退默认）：`bot.assign` 写入的 `lease_expires_at = now + LeaseSec`，过期后由 `ReclaimExpiredLeases` 回收并允许离线重指派（M4.8 新增，默认值与原常量 90s 一致；chaos 脚本用缩短值压缩验证时间） |
| `WS_V2_CHANNEL_TIMEOUT_SEC` | `600` | M4.7 渠道 ingress relay 入站待终态超时（秒，默认 600）；超时由后台 sweeper 把入站置 `expired` 并推 `channel.reply{kind:"error",text:"执行超时",code:"timeout"}`；`<=0` 回退默认 600 |
| `WS_LOCAL_LOGIN` | 关闭 | 仅本机调试用；开启后 `GET /api/auth/local/login` 免登；**对外部署必须关闭**并配置正式登录与 HTTPS `AUTH_PUBLIC_URL` |
| `AUTOBOT_SECRET_KEY` | 无 | 32 字节主密钥（base64/base64url/hex）；网关用它静态加密 PG 中的 `llm_providers` 凭据（`enc:v1:`）。未配置会告警并按明文兼容模式工作，仅限开发环境 |

灰度/回滚：先保持 `WS_V2_NODE` 关闭启动新版本网关（v2 模块不注册 `/ws/v2/node`，旧功能照常），
再设置 `WS_V2_NODE=1` 滚动开启；回滚只需关闭开关或把节点配置 `v2bot.node.enabled=false`（runtime 回到
本地 `source='local'` 调度与本地 `llm` 配置）。PG/SQLite 迁移只增表/列，回滚无需降级。

## 4. runtime 节点配置

在 runtime 的 JSON 配置（`--config PATH`）中增加 `v2bot.node`；`v2bot.enabled=true` 时 `v2bot.llm`
仍必填（作为离线兜底/本地模型，不随网关下发改变）。示例：

```json
{
  "v2bot": {
    "enabled": true,
    "dbPath": "~/.local/share/autobot/runtime-v2.db",
    "workspaceRoot": "/home/me/autobot-ws",
    "llm": {
      "baseUrl": "https://api.example.com/v1",
      "apiKeyEnv": "OPENAI_API_KEY",
      "model": "gpt-4o-mini"
    },
    "node": {
      "enabled": true,
      "url": "wss://gateway.example.com/ws/v2/node",
      "tokenFile": "~/.config/autobot/node.token",
      "protocolVersion": 2,
      "features": ["bot.host", "provider.push", "session.sync"],
      "heartbeatSec": 20,
      "reconnectMinMs": 1000,
      "reconnectMaxMs": 60000,
      "reportSchedule": true,
      "leaseGraceSec": 15,
      "permissionPolicy": "deny"
    }
  }
}
```

| 字段 | 默认 | 约束 / 说明 |
|---|---|---|
| `enabled` | `false` | 必须为 `true` 才能运行 `--v2-node`；`url` 须 `ws://` 或 `wss://` |
| `url` | — | 网关端点，例如 `ws://127.0.0.1:18082/ws/v2/node` 或 `wss://<domain>/ws/v2/node` |
| `tokenEnv` / `tokenFile` | `AUTOBOT_NODE_TOKEN` / 无 | **`tokenEnv` 优先**；都未配置或为空则 `--v2-node` 退出码 2。Unix 下 `tokenFile` 权限必须为 `0600`（其余位一律拒绝）；错误信息只含变量名/路径，不含 token |
| `protocolVersion` | `2` | 必须等于协议版本 `2` |
| `features` | `["bot.host","provider.push","session.sync"]` | 仅保留能力表白名单并去重；必须包含 `bot.host` |
| `heartbeatSec` | `20` | clamp 5–300；以 `node.welcome.heartbeatSec` 为准发心跳 |
| `reconnectMinMs` / `reconnectMaxMs` | `1000` / `60000` | clamp 100–60000 / 1000–600000 且 max≥min；指数退避 ±20% 抖动，收到 welcome 后重置 |
| `reportSchedule` | `true` | 是否上报 `schedule.report`（仅展示，不覆盖本地计划） |
| `leaseGraceSec` | `15` | gateway bot 租约到期后的本地宽限秒数（≤600） |
| `permissionPolicy` | `deny` | `deny` 全部拒绝 / `readonly` 仅 `read_file`/`list_dir`/`stat` 放行 / `allow` 全部放行（仅受控调试）/ `ask` 只读工具直放、`write_file`/`exec` 经网关转发浏览器确认（M4.4，见 §8.4）；非法值配置解析失败 |
| `permissionTimeoutSec` | `60` | 仅 `ask` 策略使用：浏览器权限确认等待秒数，clamp 5–600；超时一律 deny（`by="timeout"`） |
| `keyRotationGraceSec` | `3600` | 模型凭据轮转过渡期（秒），clamp 0–86400；轮转时上一版本地密文保留 `prev_valid_until = now + keyRotationGraceSec`，当前密文解不开且在过渡期内时回退旧 key 并告警（M5.4，见 §7） |
| `syncPullMaxPages` | `20` | 单轮 `sync.pull` 分页上限（M4.5），clamp 1–100；页间固定 50ms，`hasMore=false` 或达上限即停 |

`--v2-node` 启动命令（需以 `--features headless,v2-bot,v2-node` 构建）：

```bash
autoai-runtime --v2-node --config ~/.config/autobot/v2.json
# stderr 仅打印：v2-node starting nodeId=rt-... url=ws://... token=configured
```

相关只读命令：`--v2-check-config`（脱敏配置摘要，含 `node: enabled=... token=configured|missing`）、
`--v2-status [--json]`（`llm.providers` 只列已启用 provider id，`node` 摘要只含 `tokenConfigured`）、
`--v2-doctor`、`--v2-sessions`、`--v2-outbox status|dump|ack|prune`。所有输出均不包含 token/key 明文。

### 4.1 Windows 节点（R24 预验收）

Windows 与 Unix 共用同一份配置与同一套 CLI，差异集中在构建产物、路径、文件权限与锁语义：

| 项 | Windows 做法 |
|---|---|
| 获取可执行文件 | 从 `v2.0.0-alpha.*` Release 下载 `autoai-runtime-<版本>-windows-x64.exe`（v2 资产按 `v2-bot,v2-node` 特性构建）；或本机 `cargo build --release --manifest-path apps/runtime/Cargo.toml --features headless,v2-bot,v2-node`（需 MSVC 生成工具） |
| 运行 | `autoai-runtime.exe --v2-node --config %USERPROFILE%\.config\autobot\v2.json`（PowerShell/CMD）；`--v2-check-config` / `--v2-status --json` / `--v2-doctor` 与 Unix 用法一致 |
| 路径 | `dbPath` / `workspaceRoot` / `tokenFile` 用 Windows 绝对路径（`C:\Users\...`）或 `~/`、`~\`；`~/` 在 Windows 优先按 `USERPROFILE` 展开（Git Bash 的 `HOME=/c/Users/...` 不会被误当成「当前盘符下的路径」）。不要直接把 `/c/Users/...` 这类 MSYS 形态写进 JSON |
| 单进程锁 | `<dbPath>.lock` 用跨平台文件锁（Windows `LockFileEx`）：进程退出由内核释放；崩溃/断电残留的 `.lock` 文件**不再**阻塞下次启动（R24 前 Windows 走「独占创建」，残留会让 daemon 永久 `lock busy`）。`--v2-status` 的 `lockPresent` 与 doctor 的 `lock` 项只看文件是否存在，不取锁 |
| token 权限 | Windows 没有 Unix `0600` 位语义，`read_token` 不校验权限位（Unix 仍强制 0600，其余位一律拒绝）；用 ACL 收紧：`icacls "%USERPROFILE%\.config\autobot\node.token" /inheritance:r /grant:r "%USERNAME%:R"` |
| 沙箱 | Landlock 仅 Linux x86_64/aarch64。Windows 上 `tools.exec.sandbox.mode=auto` 在无 bwrap/docker 时按既有规则降级（未开 `allowUnsafe` 则拒绝执行）；需要隔离时用 Docker 桌面并把 mode 设为 `docker` |
| CI 覆盖 | `.github/workflows/v2-ci.yml` 的 `windows` job（`windows-latest`）：`cargo test --features headless,v2-bot,v2-node` + `--v2-init` / `--v2-check-config` / `--v2-status --json` 冒烟；`v2-node-e2e.sh` / chaos 需要临时 PostgreSQL 与端口，仍只在 Linux 本机执行 |

已知平台差异（**不承诺等价**）：`exec` 工具的 argv allowlist / PATH / `env_clear` 端到端用例只在 Unix 执行；Windows 上 `PATH` 取进程自身 PATH（可用 `tools.exec.path` 显式指定），可执行文件查找按 `PATHEXT` 补全扩展名（例如 `toolx` 匹配 `toolx.exe`），无扩展名的普通文件不视为可执行。以 Unix 为中心的真正端到端（e2e / chaos / PostgreSQL）目前不在 Windows 验收，Windows 侧只保证编译、单测/集成测试与 CLI 冒烟。

## 5. 握手、心跳与连接生命周期

- runtime 在 `Authorization: Bearer <node_token>` 头携带 token 连接；网关在 Upgrade 前校验，失败返回 HTTP 401。
- 首帧必须为 `node.hello`（10s 内）：`protocolVersion=2`、`platform`、`nodeVersion`、`capabilities`、
  `resumeCursor{botId,lastAckedOutboxId}`（有游标时）。成功后网关回 `node.welcome`，紧接着补发
  已分配 bot 的 `bot.assign` + `bot.config`、离线 provider 队列与未 ack 的 `turn.prompt`。
- 认证/版本错误在握手阶段返回 `node.reject`；关闭码：`4001 replaced`（同 nodeId 新连接顶掉旧连接）、
  `4002 auth_revoked`（token 被吊销/轮换/过期或节点删除）、`4003 unsupported_version`、`4004 heartbeat_timeout`、
  `1008 protocol_error`（非法帧/首帧错误等）、`1008 rate_limited`（超出逐帧限流，见 §8.5）。
- `4001/4002/4003` 为不可重试错误（runtime 退出）；网络断线/网关重启按退避自动重连，`welcome` 后重置退避。

## 6. bot 分配与配置

- 网关的 `bots` 表是权威来源；分配到节点后 `bots.owner_node_id`/`lease_expires_at` 更新，在线时立即下发
  `bot.assign`（整包）+ `bot.config`（patch），离线节点重连时全量补发。
- 分配/解除：`POST /api/runtime/nodes/<ref>/bots` `{"botId":"..."}` 或 `{"botIds":[...]}`；
  `GET /api/runtime/nodes/<ref>/bots` 列出；`DELETE /api/runtime/nodes/<ref>/bots/<botId>` 解除。
  同一 bot 同时只能属于一个节点且租约未过期；租约默认 90s，心跳/`bot.state` 续租，过期允许重指派。
- runtime 本地 `bots` 表：网关下发的行 `source='gateway'`，带 `owner_node_id`、`lease_expires_at`、
  `config_version`；本地配置写入的 `source='local'` 行永不被网关覆盖；`bot.config` 要求 `configVersion`
  严格递增，旧版本忽略；`bot.revoke` 停止调度但保留会话/消息。
- `bot.assign.bot.model` 来自网关 bot 会话的 `LLM_PROVIDER_ID` 覆盖值（`session_overrides`），用于匹配
  下发的 provider（见 §7）。

## 7. provider 下发与本地缓存

- 网关在 `llmconfig` 变更钩子（provider created/updated/deleted/default）与手动
  `POST /api/runtime/nodes/<ref>/provider-sync` 时，把「默认 provider + 该节点名下 bot 引用的 provider」
  下发给在线节点；节点离线时只把 `providerId` 等元信息入 `node_outbox(kind='provider.config')`，
  重连握手后用当前 token 现算密文补发。协议（`protocol`）目前仅支持 OpenAI 兼容（`openai-chat`）。
- 密文格式：`nv1:<base64(12B nonce)>:<base64(ciphertext||16B tag)>`（AES-256-GCM）。
  会话密钥 = `HKDF-SHA256(ikm=node_token, salt=nodeId, info="autobot-v2-node-session-v1")`，只在网关连接
  内存中派生存续；AAD = `node:<nodeId>:provider:<providerId>:<field>`（`apiKey`/`authToken`），防跨节点/跨字段重放。
- runtime 收到 `provider.config` 后用同一 token 派生密钥解密，再用本地密钥
  `HKDF-SHA256(token, info="autobot-v2-provider-v1")` 二次加密写入本地 `providers` 表（`nv1:` 密文 +
  `protocol`/`base_url`/`model`/版本/启用状态）；token 不写 DB。
- 调用模型时的选择顺序（D2）：bot 的 `model` 与本地 `providers.provider_id` 或 `providers.model` 匹配 →
  使用该 gateway provider 的 `base_url`/`model` 与解密后的 `apiKey`；匹配不到或未收到下发 → 回退本地
  `v2bot.llm` 配置。`provider.revoke` 仅把行标记 `enabled=0`（重复撤销幂等），之后调用返回错误或回退本地。
- 失败回退（O6b / R15）：`v2bot.llm.providerOrder` 为有序 provider id 列表。模型匹配到的 provider 失败后，
  按 `providerOrder` 继续尝试（保序去重）；网络错误/超时/HTTP 408/429/5xx/解析失败可回退，401/403 也回退
  （每个 provider 凭据独立），400/404/405/413/422 等其它 4xx 不回退。每次尝试写入 `ChatResponse.attempts`，
  链长 > 1 时打 `phase=llm-fallback` 日志（只含 provider id/outcome/耗时，不含 Key/密文）。
- 排障命令：`--v2-status --json` 的 `llm.providers` 列出已启用 provider id、`llm.providerOrder` 显示回退顺序；
  `--v2-check-config` / `--v2-doctor` 同样显示 `providerOrder`；均不调模型、不打印凭据。

### 7.1 模型凭据轮转（M5.4 / S6：手动轮转 + 到期告警）

设计口径：D1 手动轮转 + 到期告警（不自动轮转）、D2 轮转周期 90 天、D3 过渡期默认 1 小时
（`v2bot.keyRotationGraceSec`，clamp 0–86400）。

**手动轮转流程**（Web 登录态，二次确认）：

```bash
# 缺 confirm=true → 400 中文（提示二次确认），不落库、不下发
POST /api/runtime/nodes/<ref>/providers/<providerId>/rotate
{"confirm": true, "apiKey": "<新凭据，可省略=沿用原值重新封装>", "authToken": "<可选>"}
# → {"ok":true,"data":{"providerId":"...","keyVersion":2,"rotatedAt":"...Z","expiresAt":"...Z","mode":"online","pushed":true,"queued":false}}
```

1. 网关用当前 secretbox 主密钥重新封装凭据（AAD 不变）、`key_version+1`、`key_rotated_at=now`、
   `key_expires_at=now+90d`（`ProviderKeyValidity`）；未知 provider 返回 404，非 POST 返回 405。
2. 在线节点立即收到 `provider.config`（`keyVersion` 为新版本、`keyExpiresAt` 为 RFC3339 UTC）；
   离线节点入 `node_outbox`，重连后按当前 token 现算密文补发。响应只含元信息，不含任何凭据/密文。
3. 审计 `node_audit{event_type:"provider.rotate", detail:{providerId,keyVersion}}`。

**runtime 过渡期语义（schema v9）**：

- 收到更高 `keyVersion` 时，当前 `sealed_api_key`/`sealed_auth_token` 与旧 `key_version` 整体挪到
  `sealed_api_key_prev`/`sealed_auth_token_prev`/`key_version_prev`，并写
  `prev_valid_until = now + keyRotationGraceSec`；同一帧的 `keyExpiresAt` 写入 `key_expires_at`。
- 解密当前密文失败（例如网关重新封装后旧本地密钥/密文不匹配，或密文损坏）且 `now <= prev_valid_until`
  → 回退上一版旧 key，并打印一条 `phase=provider-fallback ... reason=current-key-undecryptable`
  结构化告警日志；过渡期过后不再回退，直接报错。
- 低于本地 `key_version`（或 `config_version`）的帧判 `stale` 忽略；完全相同帧重发幂等（`unchanged`），
  且不会清掉过渡期副本。普通配置更新（`keyVersion` 未变）保留既有过渡期副本。

**到期告警**：

- 网关后台 sweeper（`WS_NODE_KEY_SWEEP_SEC`，默认 3600s）：`key_expires_at < now()+14d` 为每个节点写
  `node_audit{event_type:"provider.expiring", detail:{providerId,keyVersion,keyExpiresAt,daysLeft}}`；
  同 `(node, providerId, keyExpiresAt)` 去重，不重复刷屏。
- runtime `--v2-doctor` 的 `credentialExpiry` 输出
  `providerKeys=[{"providerId":"...","keyVersion":2,"expiresInDays":10,"status":"WARN"}]`：
  剩余 <14 天 `WARN`、已过期 `EXPIRED`，两者都让该检查判 FAIL（doctor 退出码 1）；
  未设置到期时间为 `OK`（不告警），≥14 天为 `OK`。

**回滚**：轮转只增 `llm_providers` 列与 runtime `providers` 列，回滚无需降级 schema；
若新凭据不可用，直接再用旧凭据调用一次 rotate（`apiKey` 传旧值）即可产生新版本并覆盖；
runtime 过渡期内即使当前密文异常也会回退上一版，保证滚动升级窗口不中断。

## 8. 浏览器入口、turn 调试端点与事件

### 8.1 浏览器真实入口（M4.2，既有 `/ws`）

浏览器不需要任何 v2 专用入口：它照旧连网关的 v4 `/ws`（`/ws?userId=<uid>&channel=web`），
网关按 bot 的归属节点分流——`bots.owner_node_id <> ''` 的 bot 走 v2 节点，其余 bot **完全走原本地
backend 路径，行为不变**（不分配节点的 bot 不受本片影响）。

上行报文形状与 web 端一致（`apps/web/src/features/plugin-host/webHostRuntime.ts`）：

```jsonc
{"type":"prompt","sessionId":"sess-1","text":"检查待办并汇报"}                 // 可选 clientMsgId / clientMessageId
{"type":"abort","sessionId":"sess-1"}                                          // 可选 runId
```

- **prompt 派发**：网关把浏览器 prompt 翻成 `turn.prompt` 投给节点，`idempotencyKey` 固定为
  `<botId>:<sessionId>:<clientMsgId|uuid>`；网关同时生成 `runId="gw-<uuid>"` 写入 `turn.prompt.data.runId`
  并与该 outbox 行一起持久化（重投不变）。节点在线直接投递；节点离线则只写 `node_outbox` 等待重连补发，
  并立刻回 `turn.progress{phase:"queued"}`。
- **事件实时桥接**：节点回传的 `turn.event` 被映射为 v4 信封（`eventId`/`sessionId`/`runId`/`seq=bot_seq`/
  `type`/`data` 原样）推给仍连着的浏览器连接；`item.delta` 只推 WS 不落库，`item.started`/
  `item.completed`/`turn.terminal` 等非 delta 事件额外投影到 `session_events`（`id="v2:"+eventId`），
  刷新或重连后仍可从会话历史/`/api/sessions/replay` 读到。重复 `eventId` 不重复推送。字段映射表见
  [`ws-v2-node-protocol.md`](ws-v2-node-protocol.md) §8.1。
- **abort**：浏览器只带 `sessionId` 时，网关用 `ActiveNodeRun` 从在途 `node_outbox`
  （`status='delivered' AND acked_at IS NULL`）或最新非 terminal 事件解析出 runId，再向节点发
  `turn.cancel{runId}` 并回 `turn.progress{phase:"cancelling"}`；终态由节点回
  `turn.terminal{status:"cancelled",reason:"cancelled"}`。显式带 `runId` 时以报文为准。
  节点离线或没有在途 run 时：写 `node_audit`（`turn.cancel`，`sent=false`）并回
  `session.error{code:"v2_node_offline"}`。
- **入口错误码**（都是 `session.error` 帧，`code` 如下）：

  | code | 触发条件 |
  |---|---|
  | `invalid_prompt` | prompt `text` 为空或只有空白 |
  | `text_too_long` | prompt 文本超过 64 KiB（`maxTurnPromptBytes`） |
  | `v2_not_assigned` | bot 未分配节点 / 没有绑定会话节点 |
  | `v2_node_offline` | abort 时节点离线且无在途 run（已审计） |
  | `v2_prompt_failed` / `v2_cancel_failed` | 网关侧投递 outbox/转发失败（可重试） |
  | `v2_route_failed` | 会话→节点路由解析失败 |

- **幂等**：浏览器默认不带 `clientMsgId`，同一轮重复点击属于两次独立 prompt。需要幂等重试的自定义客户端
  请显式带 `clientMsgId`：同 `<botId>:<sessionId>:<clientMsgId>` 只会产生一个 turn（重复请求返回
  duplicate，不触发第二次模型调用）。

### 8.2 调试端点（internal）与事件

以下 `POST /api/runtime/nodes/<ref>/prompt`、`POST /api/runtime/nodes/<ref>/cancel` 与
`GET /api/runtime/nodes/<ref>/events` 均为**内部调试端点**（`internal`，Web 登录 Cookie 鉴权），
给联调/验收与排障用，不属于对外契约；浏览器请走 §8.1。M3 阶段浏览器入口未接入时曾用它们触发一轮执行：

```bash
# 在线直接投递（queued=false）；节点离线则写 node_outbox 等待重连补发（queued=true）
curl -sS -b /tmp/autobot.cookie -H 'Content-Type: application/json' \
  -d '{"botId":"bot-123","text":"检查待办并汇报","idempotencyKey":"bot-123:-:demo-1"}' \
  http://127.0.0.1:18080/api/runtime/nodes/<ref>/prompt
# → {"ok":true,"data":{"idempotencyKey":"...","queued":false}}

# 取消进行中的 run（转发 turn.cancel；不落 outbox）
curl -sS -b /tmp/autobot.cookie -H 'Content-Type: application/json' \
  -d '{"botId":"bot-123","runId":"<runId>"}' \
  http://127.0.0.1:18080/api/runtime/nodes/<ref>/cancel
```

- 幂等：`idempotencyKey` 缺省为 `<botId>:<sessionId|->:<uuid>`；`sessionId` 缺省取 `bots.session_id` 并绑定
  `sessions` / `v2_node_sessions` 行；网关 `node_outbox UNIQUE(node_id, idempotency_key)`，
  重复请求返回 `duplicate:true` 且不重发；runtime `processed_prompts` 去重，重复 `turn.prompt` 不重跑并回
  `turn.terminal{status:"duplicate",reason:"already_processed"}`。
- runtime 执行时 `turn.event` 一律先写本地 `outbox`（`type='turn.event'`，`eventId` 唯一），由 `sync.push`
  批量上送（≤50 条/批、5s 可重发）；网关按 `eventId` 去重、同 run `seq` 单调校验并回 `sync.ack`；
  terminal 事件带 `promptIdempotencyKey` 时网关把对应 `node_outbox` 行标 `acked`。
- 断线重连：runtime `node.hello.data.resumeCursor` 携带最新 `{botId,lastAckedOutboxId}`；网关补发未 ack 的
  `turn.prompt`（重发安全，靠 runtime 幂等去重）；runtime 清空 in-flight 跟踪并立即重送未 ack 事件。
- 事件持久化与回放（M4.1）：网关把直发 `turn.event` 与 `sync.push` 事件经 `ingestTurnEvent` 幂等写入
  `agent.v2_node_events`（`event_id` 唯一、`bot_seq` 按 bot 单调，重复 eventId 跨网关重启仍判 duplicate 且
  不消耗 `bot_seq`；同 run 的 `seq` 必须大于库内最大值否则拒绝）；每条 accepted 事件同时投影到
  `agent.session_events`（`id='v2:'+eventId`，payload 附 `v2:true/botId/nodeId`），会话行落
  `agent.sessions` 与 `agent.v2_node_sessions`。
  回放接口（Web 鉴权）：`GET /api/runtime/nodes/<ref>/events?botId=<id>&sessionId=<id>&afterSeq=<botSeq>&limit=<1..200>`
  → `{items:[{eventId,botSeq,runId,seq,kind,type,sessionId,data,createdAt}],nextSeq,hasMore}`；
  `botId` 与 `sessionId` 至少一个必填，非本人节点/会话返回 404；既有 `/api/sessions/replay` 通过
  `session_events` 投影可读到同一批 `v2:` 事件。
- 历史恢复（M4.5，`sync.pull`）：`bot.assign` 应用后与每次重连 `node.hello` 成功后，runtime 对每个 gateway bot
  从本地 `synced_cursor` 发 `sync.pull{botId,afterSeq,limit}`（direction runtime→gw，修 L10）；网关校验 owner 与
  `bots.owner_node_id` 后按 `bot_seq ASC` 分页回 `sync.pull.result{events,cursor,hasMore,supported}`（limit 缺省 50、
  clamp 1..100；非本节点 bot 回 `supported:false, reason:"forbidden"|"not_found"` 并写审计，不含正文）；runtime 单轮
  最多 `syncPullMaxPages` 页、页间 50ms，按 `(bot_id,event_id)` 记 `synced_events`；本地 outbox 已有同 `eventId` 的
  事件跳过重建；仅 `item.completed` 且 `message.role ∈ {user,assistant}` 且 `content` 为字符串时幂等写回
  `messages(session_id,event_id)`，tool/terminal 事件不重建消息。`--v2-node` 启动时把残留 `processed_prompts.status='running'`
  置 `failed` 并经 outbox 补发 terminal `{status:"failed",reason:"interrupted",promptIdempotencyKey}`。
- 观测（只读 SQL）：
  - 网关：`SELECT node_id,status,protocol_version FROM agent.runtime_nodes;`
    `SELECT event_type,detail FROM agent.node_audit ORDER BY id DESC LIMIT 50;`
    `SELECT kind,idempotency_key,status,acked_at FROM agent.node_outbox ORDER BY id DESC LIMIT 50;`
    `SELECT bot_id,count(*),max(bot_seq) FROM agent.v2_node_events GROUP BY bot_id;`
    `SELECT session_id,event_count FROM agent.sessions WHERE bot_id IS NOT NULL ORDER BY updated_at DESC LIMIT 20;`
    `SELECT session_id,node_id,bot_id,runtime_session_id,updated_at FROM agent.v2_node_sessions ORDER BY updated_at DESC LIMIT 20;`
  - runtime：`autoai-runtime --v2-outbox dump --status pending --config ...`；
    `autoai-runtime --v2-sessions --bot <id> --json --config ...`。
  - 审计 `detail` 只含元信息（`eventId/runId/seq/kind/type/botId/sessionId/idempotencyKey/providerId` 等），
    不含明文凭据或 `nv1:` 密文。

### 8.3 Web 节点管理页（M4.3）

不想敲 curl 时，直接用 Web 设置页管理节点：打开工作台左侧窄栏底部的「Runtime 节点」图标，
或深链 `/settings/nodes`（`WorkPage` 会直接弹出管理弹层）。

- **列表**：每个节点显示在线状态（`online` 取自网关内存连接表，断连后立即变离线）、已分配 bot 数、
  令牌前缀（只显示前缀，永不含明文）。离线节点会给出下一步：重新执行「添加本机」得到的安装命令。
- **创建节点**：填名称即可，nodeId 由前端生成 `rt-` + 16 位小写 hex（与网关校验一致）；创建成功后
  **明文令牌只在一次弹层里出现**，复制后关闭即清空内存状态（不写 localStorage / console / URL / 日志 / 审计）。
- **改名**：`PATCH /api/runtime/nodes/<ref>`，body `{name}`，去首尾空白后 1..64 个字符；仅 owner 可改。
- **令牌**：「签发新令牌（轮换）」会吊销该节点其余活跃令牌并返回新明文（同样只在一次弹层出现）；
  列表里的令牌可单独「吊销」。轮换后旧令牌立即 401，需要把新令牌写进本机 runtime 配置。
- **bot 归属与离线改派**：列出 `owner_node_id` 指向该节点的 bot，可「解除归属」；节点离线且名下有 bot 时，
  可选一个在线节点逐个「改派」（`POST /api/runtime/nodes/<target>/bots {botId}`），避免 bot 停摆。
- **审计**：`GET /api/runtime/nodes/<ref>/audit?limit=<1..200>&beforeId=&eventType=`，按 id 倒序分页
  （`nextBeforeId` 仅在本页满时返回，作为下一次 `beforeId`）；事件类型可过滤（`provider.push`/`turn.event`/
  `turn.prompt`/`node.hello`/`token.rotate`/`bot.assign`…）。`detail` 由服务端**读时脱敏**：敏感键
  （`token/secret/password/api_key/auth_token/authorization/nv1` 等，大小写不敏感）值替换为 `***`，
  单条字符串超过 512 字符截断并加 `…`，整条 `detail` 超过 4096 字节返回 `{"truncated":true,"preview":…}`，
  非法 JSON 返回 `{"raw":…}`——审计接口不会回显令牌明文或 `nv1:` 密文。
- **内部调试**：详情底部「内部调试」面板（明确标注仅供排障）直接 `POST /api/runtime/nodes/<ref>/prompt`
  下发一条 prompt，不进入普通聊天记录；普通对话请走 §8.1 的浏览器入口。

### 8.4 浏览器权限确认转发（M4.4，`ask` 策略）

`permissionPolicy="ask"` 时，runtime 的权限门在真正执行工具前向网关发起确认：

- **方向（L9 修正）**：`permission.request` 统一为 **runtime→gw**；`permission.response` 为 **gw→runtime**。
  `permission.request.data`：`{requestId, tool, argv?, reason?, expiresAt?, runId?}`；`permission.response.data`：
  `{requestId, decision:"allow"|"deny", by?}`。帧字段与 fixtures 见
  [`ws-v2-node-protocol.md`](ws-v2-node-protocol.md) §2/§8/§10。
- **直放与确认**：只读工具（`read_file`/`list_dir`/`stat`）直接放行，不发请求；`write_file`/`exec` 发
  `permission.request` 等待答复。`argv` 只含脱敏后的动作摘要（`exec` 截断 256 字符；`write_file` 只给目标
  路径，**不含写入内容**），且不含 token/凭据；`reason` 固定为 `ask policy requires browser confirmation`。
- **网关落库**：`apps/server/internal/nodes/permission.go` 把请求写入 `agent.v2_node_permission_requests`
  （迁移 `071_node_permission_requests.sql`，主键 `request_id`，状态 `pending`/`allowed`/`denied`/`expired`/
  `cancelled`，`expires_at` 缺省 `now+60s`、上限 600s），并记 `node_audit`（`permission.request`/`permission.denied`/
  `permission.response`/`permission.expired`/`permission.response.ignored`，detail 只含 `requestId/tool/decision/
  reason/by/sent`，**不写 `argv` 与任何凭据**）。
- **推浏览器**：网关通过 `channel.Manager.PushNodePermissionRequest` 复用既有 `pushEnvelope` 推 v4 帧
  `permission.request`（字段 `requestId/toolName/title/description/input{argv}/expiresAt/runId`，live-only，
  不落 `session_events`）。浏览器回 `permission.response`（既有控制消息，`sessionId/requestId/behavior`）时，
  `channel` 先走 `nodeBridge.RespondNodePermission`：命中 v2 待决则更新状态并回节点 `permission.response`；
  未命中继续走原本地 backend 路径。owner 隔离：非会话 owner 返回 `permission request forbidden`。
- **超时/离线一律拒绝**：网关心跳（及 `ExpireNodePermissions` 扫描）把 `expires_at <= now` 的待决置
  `expired` 并回 `permission.response{decision:"deny", by:"timeout"}`；推浏览器时无在线会话连接则立即
  `denied`（`by:"no_browser"`）；runtime 取消/断线释放等待（`permission cancelled` / 超时 `permission timeout`），
  runtime 在等待期间每 20ms 检查取消与超时，默认 60s（clamp 5–600，配置 `permissionTimeoutSec`）。
- **runtime 侧**：`apps/runtime/src/v2bot/node/permission.rs` 的 `PermissionGate` 管理待决表与 oneshot；
  `turn_handler.rs` 把 gate 挂到 `AgentLoopOpts.permission_gate`，工具执行前调用；`state.rs` 路由入站
  `permission.response` 并回出站 `permission.request`。工具被拒绝时给模型返回 `ERROR: permission denied`
  （超时为 `ERROR: permission timeout`，取消为 `ERROR: permission cancelled`），不执行工具。
- **非 `ask` 策略**：`deny`/`readonly`/`allow` 保持 M3 本地判定，不发权限帧。

### 8.5 运维与安全补强（M4.6）

- **逐帧限流**：每个 `/ws/v2/node` 连接在解码前先过令牌桶（`apps/server/internal/nodes/ratelimit.go`）：
  速率 `WS_NODE_RATE_LIMIT_PER_SEC`（默认 50 帧/秒）、容量 `max(rate,10)`、按经过时间补充，连接之间互不影响。
  超限时网关先回 `node.reject{code:"rate_limited",reason:"rate_limited",message:"rate limit exceeded"}`，
  写一条 `node.rate_limited` 审计（**每节点 30s 去重**，detail 只含 `nodeId` 与 `count`，不含帧内容），
    再以关闭码 `1008`（`rate_limited`）关闭连接。正常请求与心跳不会误伤；`node.hello` 首帧在握手阶段单独校验，不计入令牌桶。
  被限流后 runtime 会按退避重连（属于可重试错误），确认阈值是否被调得过低。
- **outbox 清理**：网关后台每 `WS_NODE_OUTBOX_PRUNE_INTERVAL`（默认 `6h`）执行一次 `PruneNodeOutbox`，
  只删除状态为 `acked` 或 `provider delivered` 且创建时间早于 `WS_NODE_OUTBOX_RETENTION_DAYS`（默认 7 天）的行；
  `pending`（未送达）**永不清理**。日志只记录删除数量，不输出 outbox 内容。
- **过期 token 吊销**：后台每 `WS_NODE_TOKEN_SWEEP_SEC`（默认 300s）把 `expires_at < now() AND revoked_at IS NULL`
  的 token 置 `revoked_at`，并对使用该 token 的连接发 `KickToken(..., 4002, "auth_revoked")`；之后该 token
  重连直接 401。`--v2-node` 遇到 4002 会退出，需要重新签发/更新令牌。
- **权限请求过期扫描**：后台每 `WS_NODE_PERMISSION_SWEEP_SEC`（默认 5s）把 `expires_at <= now` 的待决权限
  置 `expired` 并回 `permission.response{decision:"deny", by:"timeout"}`（复用 M4.4 语义）。
- **审计脱敏双做**：`node_audit.detail` 在**写库前**统一脱敏（敏感键 `token|secret|password|api_?key|auth_?token|
  authorization`，大小写不敏感，值替换为 `***`；任意字符串值以 `nv1:` 开头也替换为 `***`；单值超过 512 字符
  截断；整条序列化超过 4096 字节时改存 `{"truncated":true,"preview":"<前若干字符>"}`）；读取侧（§8.3 审计接口）
  仍保留同样的脱敏兜底，因此新旧数据都不会回显凭据。
- **索引（迁移 `072_node_ops_indexes.sql`）**：`idx_node_outbox_status_acked (status, acked_at)`、
  `idx_node_audit_type_created (event_type, created_at DESC)`、`idx_node_audit_node_id_desc (node_id, id DESC)`，
  只加索引、不改表结构；回滚无需降级。

### 8.6 渠道 ingress relay（M4.7）

外部聊天插件或任意渠道 ingress 对**归属 v2 节点**的助手（`bots.owner_node_id != ''`）发来的文本，经网关转
`turn.prompt` 到节点执行，最终回复以既有 `channel.reply` 推回会话连接（浏览器/IM 监听者）并物化 `bot_im_messages`。
本地助手（`owner_node_id` 为空）保持原有本地 backend 路径不变；`v=2`、消息类型 22 种、能力位协商都不变。

- **入口**：`POST /api/channel/ingress`（Web/Runner 鉴权）body `{channel,text,sessionId?,botId?,attrs?,plain?}`。
  `channel="web"|"mobile"` 为用户 UI 通道（不校验插件安装、不包装正文）；其它 channel 仍先经 `allowIngress`
  插件 `session.ingress` 授权。`IngressModule.ingest` 在 `wrapInbound` 之后检测助手归属：`bot.OwnerNodeID == ""`
  → 原本地 `EnqueuePrompt` 路径；非空 → relay。
- **PG 迁移 `073_v2_channel_relay.sql`**：`v2_channel_messages`（`channel_message_id` 主键、`channel_type`、`bot_id`、
  `session_id`、`node_id`、`idempotency_key` 唯一、`direction in|out`、`text`、`status accepted|replied|failed|expired`、
  `created_at`、`updated_at`）与索引 `idx_v2_channel_messages_session (session_id, created_at DESC)`；只增表/索引，
  `IF NOT EXISTS` 可重复执行。
- **入站与幂等**：`channel_message_id = "<channel>:<attrs.messageId 或 uuid>"`，
  `idempotency_key = "im:<channel>:<botId>:<messageId>"`（同时作为 `turn.prompt.idempotencyKey` 与 HTTP 响应
  `{ok:true,data:{runId:<idempotencyKey>}}`）。同一 `channel_message_id` 重复 POST 直接返回既有 runId，不再写
  `node_outbox`、不再调用模型。入站先写 `in` 行 `accepted`，再调 `PromptNodeBotWithTrigger(..., trigger="channel")`；
  节点在线直发并标 `delivered`，节点离线则 `node_outbox` 留 `pending` 等待重连补发。发送失败把入站置 `failed`。
- **出站聚合**：`Manager.relayNodeEvent` 在已接受的 `turn.event` 上聚合：`item.completed` 且
  `data.message.role=="assistant"` 的非空 `content` 取最后一条；`turn.terminal` 到达时按带 `promptIdempotencyKey`/
  `idempotencyKey` 的 `in` 行状态决定：
  - `status=="ok"` → 若没有可用 assistant 文本则回退固定提示「执行完成，但本轮没有可发送的文本回复」，
    写 `out` 行（`out:<channel_message_id>`、`idempotency_key + ":out"`）`replied`、把 `in` 行置 `replied`，
    推 `channel.reply{kind:"text",text,sessionId,botId,runId,channelType}`；
  - `status=="duplicate"` → 只把 `in` 行置 `replied`，不重复推回复；
  - 其它 → `code` 只保留 `[a-z0-9_-]{1,40}` 的安全串（其余回落 `failed`），推
    `channel.reply{kind:"error",text:"执行失败",code,sessionId,botId,runId,channelType}`（不含内部栈/凭据），
    写 `out`/`in` 行 `failed`。
  `channel.reply` 经既有 `pushChannelReply`（`pushEnvelope`）落 `session_events` 并同步物化 `bot_im_messages`
  （`MaterializeBotImFromEnvelope` 已覆盖 `channel.reply`，无需额外投影映射）；out 行唯一约束保证同一入站只推一次。
- **超时 sweeper**：`WS_V2_CHANNEL_TIMEOUT_SEC`（默认 600）控制后台 `runChannelRelaySweeper`；扫描
  `direction='in' AND status='accepted' AND created_at < now-timeout` 的行，置 `out`/`in` 行 `expired` 并推
  `channel.reply{kind:"error",text:"执行超时",code:"timeout"}`。节点离线导致 `node_outbox` 仍 `pending` 时，
  重连补发后若 Runtime 按 `processed_prompts`/幂等键完成仍会走正常出站；超时只会发生一次（状态机保证）。
- **限制/未做**：仅文本（附件/图片/语音等富媒体不支持）；真实 IM 插件（如 tuitui-bot）未在本片联调，隔离环境用
  `channel:"web"` 等价验证；跨通道广播/指令斜杠菜单不做；通道认证与插件安装校验保持原样。

## 9. 排障

| 现象 | 检查 | 处理 |
|---|---|---|
| `/ws/v2/node` 返回 404 | 网关未设置 `WS_V2_NODE=1` | 开启开关后重启网关；确认 `/healthz` 模块列表含 `nodes` |
| 连接返回 401 | node token 错误/已吊销/已过期；`nodeId` 与 token 所属节点不一致 | 重新签发或轮换 token，更新 runtime 的 `tokenFile`/`tokenEnv` |
| 连接被踢 `4001 replaced` | 同一 `nodeId` 有另一个 runtime 在线（单节点单连接） | 停掉重复实例；不同机器请确保 `machine-id` 不同 |
| 连接被踢 `4002 auth_revoked` | token 被轮换/吊销或节点被删除 | 用新 token 重连；`--v2-node` 遇到 4002 会退出，需重新启动 |
| 握手 `node.reject unsupported_version` / `4003` | 双端协议版本不一致 | 升级 runtime 到同一协议版本（v=2） |
| 节点一直 offline | 检查 runtime 日志 `v2-node starting` 是否出现；网关日志 `v2 node connected`；`runtime_nodes.status/last_seen_at` | 先确认网络/url/防火墙，再查 token 与握手日志 |
| `provider.config` 未生效 | `--v2-status --json` 的 `llm.providers` 是否含 provider id；网关 `provider-sync` 响应 `pushed/queued/skipped`；provider `protocol` 是否为 `openai` | 确认 bot 已分配到该节点、provider 为默认或被 bot 会话 `LLM_PROVIDER_ID` 引用；非 `openai` 协议会在 `skipped` 中 |
| turn 仍走本地兜底模型 | bot 的 `model` 与下发 provider 的 `provider_id`/`model` 是否匹配；`node_audit` 的 `provider.push` 是否有记录 | 在网关为 bot 会话设置 `LLM_PROVIDER_ID=<providerId>`（或让 bot.model 等于 provider.model），重新分配/`provider-sync` |
| `POST /prompt` 一直未完成 | 节点是否在线；`/provider-sync` 是否已被重连补发；runtime 是否成功调用模型 | 查看网关 `node_outbox.status`（pending=未送达、delivered=已发未终态、acked=完成）、runtime `--v2-outbox dump` 与日志 |
| 断线重连后出现 `duplicate` terminal | 正常：网关重发了 delivered-but-unacked 的 `turn.prompt`，runtime 幂等去重返回 `turn.terminal{status:"duplicate"}` | 无需处理；原 run 仍继续执行并回 `ok` terminal；同 `promptIdempotencyKey` 只会有一个 `ok` |
| `turn.event.duplicate` 审计增多 | runtime 重发未 ack 事件（正常重试）或同一事件被上送多次 | 属幂等忽略；若持续增长检查 runtime `node_cursor`/outbox 是否卡在 pending |
| runtime 拒绝启动：`needs v2bot.node.enabled=true` / 缺 token / 文件权限 | `--v2-check-config` 脱敏摘要；`stat -c %a <tokenFile>` 应为 `600` | 修正配置/权限；不要用 `chmod 644` 之类的权限 |
| 本地模型 DB 中出现明文 key | 扫描 `providers` 表与 DB 原始字节（测试/验收要求 0 命中） | 说明 token 缺失或配置错误；检查 `providers.sealed_*` 应为 `nv1:` 前缀，勿手工写入明文 |
| `ask` 策略下工具一直不执行 | 浏览器是否连接到对应会话（未连接时立即 deny，`by=no_browser`）；`SELECT request_id,status,decision,decided_by,expires_at FROM agent.v2_node_permission_requests ORDER BY created_at DESC LIMIT 20;`；runtime 日志是否 `permission timeout` | 打开会话后在确认框点允许/拒绝；超时（默认 60s，`permissionTimeoutSec`）会一律 deny；检查 `expires_at` 与网关/system 时区 |
| `permission.request` 被拒 `invalid_permission_request` | 帧是否缺 `requestId`/`tool` 或方向写反 | 按 §8.4 方向（runtime→gw request，gw→runtime response）发送；fixtures 见 `docs/v2-node-fixtures/` |
| 连接被踢 `1008 rate_limited` | 是否短时间突发大量帧（如批量 `sync.push` 未分批）；`node_audit` 的 `node.rate_limited` 计数 | 按 §8.5 调整 `WS_NODE_RATE_LIMIT_PER_SEC`（默认 50/s）；runtime 会自动退避重连 |
| Windows：`--v2-doctor` 的 `workspace` / `credentialExpiry` 带 `windows: ... skipped` | 正常：Windows 无 Unix `0600` 位语义，权限项由 ACL 控制 | 无需处理；按 §10 用 `icacls` 收紧 token 文件 ACL |
| Windows：启动报「另一个 v2 daemon 正持有 …」 | 是否已有 `--v2-node`/`--v2-daemon` 在跑（`Get-Process autoai-runtime`）；报错文本含 `.lock` 文件与创建时长 | 停掉重复实例；进程退出后锁由内核自动释放，残留 `.lock` 不阻塞（可直接重试；确认无实例后可删 `.lock`） |
| Windows：`~/` 配置路径解析到当前盘符下 | JSON 里写的是 Git Bash 的 `/c/Users/...`（MSYS 形态） | 改成 `C:\Users\...` 或 `~/`（Windows 优先按 `USERPROFILE` 展开），见 §4.1 |

## 10. 安全注意事项

- node token、provider apiKey/authToken、`AUTOBOT_SECRET_KEY` 一律不进日志、审计、`--v2-status`、CLI 输出与
  验收证据；网关日志只记录 token 前 8 字符前缀（`tokenPrefix`）。
- runtime 的 `tokenFile` 必须 `0600`（由 owner 独占），配置 JSON 建议 `0600`；Windows 无 0600 位语义，
  用 ACL 收紧（`icacls <tokenFile> /inheritance:r /grant:r "%USERNAME%:R"`）。不要把 token/key 写在命令行参数里
  （会进 shell history/`ps` argv），用 0600 文件或环境变量传入。
- `nv1:` 密文只允许出现在 `provider.config` 协议帧与本地 `providers.sealed_*` 列；`node_audit`/outbox/log
  不得出现密文或明文。
- 仅本机调试时才使用 `WS_LOCAL_LOGIN=1` 且 `WS_LISTEN=127.0.0.1`；对外部署必须关闭本地免登、启用正式登录与
  HTTPS（`AUTH_PUBLIC_URL=https://...`），并在前面加反向代理/防火墙。
- 需要隔离暴露时优先使用 wss + 反代；M5.3 / S1 起支持**节点 mTLS 与客户端证书**
  （网关 `WS_V2_NODE_TLS_MODE=off|optional|required`，默认 `off`；运行时 `v2bot.node.tls`），
  但 `required` 作为默认强制计划在 `v2.0.0` 前完成——在此之前 token 泄露仍可冒用节点，
  因此令牌需定期轮换、按节点单独吊销。配置/轮换见 [`v2.md`](v2.md) §21 与 [`v2-ops.md`](v2-ops.md) §7。
- 权限请求（M4.4）：`permission.request.argv` 只含动作摘要（`write_file` 不含内容、`exec` 截断 256 字符），
  审计/日志/证据不得写 `argv` 与 `permission.response` 的真实用户标识细节之外的凭据；浏览器确认框只对会话
owner 可见；超时/无浏览器/离线一律 deny。

## 11. 隔离端到端验收脚本

`scripts/v2-node-e2e.sh` 在完全隔离环境（独立 PostgreSQL 端口与临时库 `agent_v2_e2e`、独立网关
`127.0.0.1:18082`、另一反向开关网关 `18084`、loopback mock LLM、独立 HOME/dbPath/workspace）真实跑通：

1. 节点注册（`node.hello`→`node.welcome`、PG `runtime_nodes` 行、token SHA-256 命中）；
2. `bot.assign`/`bot.config` → 本地 `bots.source='gateway'`；
3. 加密 `provider.config` → 本地 `providers`（`nv1:` 密文、明文 0 命中）→ 用解密凭据调 mock LLM 成功；
4. `turn.prompt` → `turn.event`（eventId/seq/kind/type、网关审计与 runtime outbox 一致、幂等重复不重跑）；
5. 断线约 30s 后自动重连：断线期间慢 turn 继续 + 网关离线队列 prompt 重连补发，按游标续传无重复/无丢失；
6. 旧 runtime `/ws/device` 回归 + 反向开关（未设 `WS_V2_NODE` 时 `/ws/v2/node` 404、旧路径正常）；
7. M4.4 权限确认（`ask`）：runtime 发 `permission.request` → 浏览器收到 v4 `permission.request` → allow/deny 回传 →
   runtime 执行/拒绝工具；无浏览器连接时立即 deny；超时 deny（`by=timeout`）；
8. M4.5 重建节点：清空 runtime dbPath（保留 node token 与 nodeId）重启 → `sync.pull` 拉回历史 →
   `synced_events` 行数 == 网关 `v2_node_events` 行数、`messages` 重建 user/assistant 文本、新 prompt 的 mock LLM
   请求体包含历史 assistant 文本、不产生重复 outbox 上送、`synced_cursor` 单调；
9. M4.6 运维与安全：短间隔 env 起网关（清理/扫描秒级）→ outbox `acked` 旧行被清理而 `pending` 仍在；
9.5. M4.7 渠道 ingress relay：`POST /api/channel/ingress {channel:"web",botId,sessionId,text,attrs:{messageId}}` →
   v2 节点收到 `turn.prompt{trigger:"channel"}` → mock LLM 回复 → 会话事件/`bot_im_messages` 可见且 WS 监听者收到
   `channel.reply`；重复 POST 同 `messageId` 不重复调用 mock；节点离线入队、重连后补发并完成回复；mock 失败时推送
   `channel.reply{kind:"error",text:"执行失败"}`；`v2_channel_messages` in/out 行状态正确；
   `WS_NODE_RATE_LIMIT_PER_SEC=5` 下突发 >5 帧/秒收到 `1008 rate_limited`（且 `node.rate_limited` 审计一条）；
      签发 `expiresAt=now+4s` 的 token（`WS_NODE_TOKEN_SWEEP_SEC=2`）连上后等扫描 → 被 `4002 auth_revoked` 踢、DB `revoked_at` 非空、重连 401；
9.6. M5.3 / S1 节点 mTLS：`agent-go ca init/issue/show`（自签 CA、6 个 PEM、0600 权限、`status=OK`）→
   `WS_V2_NODE_TLS_MODE=required` 网关起独立 TLS 监听（默认 `127.0.0.1:18443`）→ 证书 nodeId 与 hello 不一致被拒
   （`node_mismatch` + 中文下一步 + `node_audit` 一条）→ 正确证书 `wss://` 上线且审计有 `sha256:` 指纹 →
   `--v2-doctor` 的 `credentialExpiry` 实测 `certNodeId`/`daysLeft`（`status=OK`）→ `required` 下非回环 `ws://`
   报 `insecure_transport`、缺 `certFile` 在配置护栏处被拒 → 切 `optional` 后仅配 CA（无客户端证书）仍可上线；
10. 证据目录扫描：0 命中 token/key 明文与厂商密钥前缀字面量。

```bash
# 先让工具链在 PATH（本机：source ~/.local/env.sh）
bash scripts/v2-node-e2e.sh
# 结果：退出码 0 = 全 PASS；日志与 summary.txt 在 E2E_EVIDENCE_DIR（默认 /tmp/v2-node-e2e-evidence-<run>）
# 可复用已构建二进制：E2E_SERVER_BIN=... E2E_RUNTIME_BIN=... bash scripts/v2-node-e2e.sh
```

脚本带 `trap` 收尾：停止全部临时进程、停止并删除临时 PG data dir（临时库随 datadir 一起删除），
再删除临时工作目录（除非 `E2E_KEEP_WORK=1`）。默认端口 15439/18082/18084/18083，若被占用会拒绝启动并退出 2。
**不要在任何真实/线上环境运行该脚本**；它只写入自己的临时目录与临时 PostgreSQL。

实测（2026-12-22 CST）：隔离执行首轮与复跑（证据 `/home/autoai/v2-m3-evidence/run1`、`run2`）均 **74 项 PASS / 0 FAIL**；
第二轮用于确认可重复执行（上一轮 `trap` 已清进程、临时 PG data dir 与临时库，端口 15439/18082/18083/18084
全部释放后再次启动成功）。实测冻结的协议字段/错误码/游标口径见 `docs/ws-v2-node-protocol.md` §12。

M5.3 增量实测（2026-12-22）：同一脚本累计 **334 项 PASS / 0 FAIL**（其中 M5.3 / S1 断言 30 条，
见 `docs/v2.md` §21.4）；脚本新增端口 `E2E_TLS_GATEWAY_PORT`（默认 18085）与 `E2E_TLS_PORT`（默认 18087）。

M5.4 增量实测（2026-12-22）：同一脚本继续追加 §11.4 M5.4 / S6 断言（缺 confirm 400、未知 provider 404、
非 POST 405、rotate 返回 keyVersion=2/online、PG 重新封装与审计、runtime 落库 prev 副本与 3600s 过渡期、
轮转后新 key 调 mock 成功、离线节点 rotate 入 outbox、`--v2-doctor` providerKeys WARN/EXPIRED/OK 三态），
全量结果见交付报告与 `v2-m54-evidence/06-e2e-run.log`。
