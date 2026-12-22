# autobot v2 运维与诊断（M2.6）

> 适用于 `v2` 分支、`v2-bot` feature 构建的 runtime。命令都不连接网关、不监听端口（D4），
> 也不读写 PostgreSQL；除 `--v2-daemon`/`--v2-selftest` 外都是只读/离线检查。

## 1. 常用命令速查

| 命令 | 用途 | 退出码 |
|---|---|---|
| `autoai-runtime --v2-status [--json] [--config PATH]` | 只读运行态摘要（DB/ bots / outbox / 最近唤醒 / 锁 / 配置摘要） | 0 可读；1 配置或 DB 错误 |
| `autoai-runtime --v2-metrics [--config PATH]` | 输出 Prometheus 0.0.4 文本指标（只读 DB，不建库） | 0 可读；1 配置或 DB 错误 |
| `autoai-runtime --v2-doctor [--config PATH]` | 离线自检（配置、DB、workspace、curl、LLM、锁、凭据到期（含 mTLS 证书 14 天告警）、outbox 积压） | 0 全 PASS；1 有 FAIL |
| `autoai-runtime --v2-security-audit [--json] [--config PATH]` | 分级安全检查（只读；7 项 PASS/WARN/FAIL + 中文问题与修法；不改默认行为） | 0 无 FAIL；1 有 FAIL；2 配置错误 |
| `autoai-runtime --v2-selftest --config PATH` | 本地端到端自检（真实调模型一次；需要可用的 OpenAI 兼容端点） | 0 ok；1 失败 |
| `autoai-runtime --v2-daemon --config PATH` | 前台常驻：同步 bots → 单进程锁 → 孤儿恢复 → 定时调度 | 0 正常；2 锁被占用 |
| `autoai-runtime --v2-outbox status\|dump\|ack\|prune --config PATH` | 离线发件箱运维 | 0/1/2 |
| `autoai-runtime --v2-sessions [--bot ID] [--json] [--config PATH]` | 会话列表（只读 DB，不建库） | 0/1/2 |
| `--v2-log-json`（可与其他 v2 命令同用） | 唤醒日志输出单行 JSON（等价 `v2bot.logJson=true`） | — |

## 2. `--v2-status`

只读连接（`SQLITE_OPEN_READ_ONLY` + `PRAGMA query_only=ON`），不启动调度、**不取锁**、不写 DB；
daemon 持锁运行中也可读（WAL 模式）。

`--json` 输出字段：

```json
{
  "schemaVersion": 5,
  "dbPath": "/home/me/.local/share/autobot/runtime-v2.db",
  "configSource": "/home/me/.autoai/v2.json",
  "counts": {"sessions": 1, "messages": 2, "outbox": 3, "wakeRuns": 1, "bots": 1},
  "bots": [
    {"botId": "my-bot", "name": "常驻助手", "enabled": true, "source": "local",
     "nextWakeAt": 1797814800, "nextRetryAt": null, "retryCount": 0,
     "sleepUntil": null, "lastWakeAt": 1797814740}
  ],
  "outboxByStatus": {"pending": 3, "sent": 0, "failed": 0},
  "nextWakeAt": 1797814800,
  "recentWakeRuns": [
    {"wakeId": "my-bot:1797814740", "botId": "my-bot", "sessionId": "s-...",
     "trigger": "cron", "status": "ok", "attempt": 1,
     "startedAt": 1797814740, "finishedAt": 1797814741, "lastError": null}
  ],
  "lockPresent": true,
  "llm": {"baseUrl": "https://api.example.com/v1", "model": "gpt-4o-mini", "apiKeyConfigured": true}
}
```

- `nextWakeAt`：所有**启用** bot 的 `sleepUntil`/`nextRetryAt`/`nextWakeAt` 中最早的非空值（无则 `null`）。
- `recentWakeRuns`：最近 10 条，按 `startedAt` 降序（同秒按写入倒序）。
- `lockPresent`：`<dbPath>.lock` 是否存在（Unix 上 flock 随进程退出释放，文件可能保留）。
- 密钥安全：只输出 `apiKeyConfigured` 布尔值，不输出 `apiKey`、token、`sk-`、`enc:v1:`。
- DB 文件不存在：`schemaVersion=0` 的空摘要、退出 0，**不会创建库/目录**。
- DB 是旧 schema：stderr 提示需迁移（先跑 `--v2-daemon` 或 `--v2-selftest`），退出 1。

## 3. `--v2-doctor`

逐项输出 `[PASS] name: detail` 或 `[FAIL] name: detail`，最后一行 `doctor: N passed, M failed`：

| 检查项 | 判定 |
|---|---|
| `config` | `--config` 文件可解析且含合法 `v2bot` 块（缺失/非法/缺 `llm.model` → FAIL） |
| `db` | DB 存在时只读打开并断言 `schemaVersion == 当前迁移版本`（5）；文件不存在视为「尚未初始化」PASS；不会创建/迁移 DB |
| `workspace` | `workspaceRoot` 是目录且可写（创建并删除临时文件 `.autobot-doctor-*.tmp`） |
| `curl` | 执行 `curl --version` 退出码为 0（缺失/失败 → FAIL；Windows 用 `curl.exe` 由 PATH 解析） |
| `llm` | `llm.baseUrl` 为 `http(s)://` 且主机非空、`llm.model` 非空（不实际调用模型） |
| `lock` | 只读检查 `<dbPath>.lock` 是否存在（信息项；**不取锁**） |
| `credentialExpiry` | 凭据到期检查：节点 token 是不透明随机串、provider key 只存密文（均无到期元数据，只计数）；**mTLS 客户端证书（M5.3 / S1 起）实测**：`node.tls.mode=off` 输出 `mtls=off` 并 PASS；`optional` 未配 `certFile` 输出 `mtls=optional (certFile not configured; token-only)` 并 PASS；`required` 未配 `certFile` FAIL（`certificate_required`）；配了 `certFile` 则解析 PEM 输出 `mtls=<mode> certNodeId=<id> daysLeft=<n> ... status=OK\|WARN\|EXPIRED`，`daysLeft < 14`（或已过期）FAIL、证书不可读 FAIL |
| `outboxBacklog` | 只读统计本地 outbox：`pending <= 100` PASS；`pending > 100` FAIL（与 §6 告警规则同阈值 `OUTBOX_BACKLOG_THRESHOLD=100`）；DB 未初始化视为 0 |

全 PASS 退出 0；任一 FAIL 退出 1。配置解析失败时只输出 `[FAIL] config: <错误>` 并退出 1。
注意：以 root 运行时只读目录仍可能可写，`workspace` FAIL 用例在非 root 环境下更可靠。

## 4. `--v2-selftest` 与 JSON 日志

- `--v2-selftest --config PATH` 输出单行 JSON，M1 键保持兼容：
  `ok/dbPath/botId/sessionId/messages/outbox/wakeRuns/nextWakeAt/model/rounds/toolCalls`，
  M2.6 新增 `outboxPending`（`status='pending'` 的 outbox 条数）与 `lastWakeStatus`（最近一次 `wake_runs.status`）。
  `rounds`/`toolCalls` 来自真实 `RunReport.rounds_total/tool_calls_total`。
- JSON 日志：`--v2-log-json` 或配置 `"logJson": true` 时，唤醒调度日志写到 stderr，每行一个 JSON：

```json
{"attempt":1,"bot":"my-bot","durMs":0,"errorCode":null,"level":"info","message":"cron","phase":"start","ts":"2026-12-21T14:00:00Z","wake":"my-bot:1797814740"}
```

  字段：`ts`（RFC3339 UTC）、`level`（`info|warn|error`）、`phase`（`start|done|skip|sleep|retry|error`）、
  `bot`、`wake`、`attempt`、`durMs`（整秒差，<=1 秒常为 0）、`errorCode`
  （`wake_failed|retry_exhausted|already_ran|null`）、`message`（截断 160 字符并脱敏）。
  `message` 中形如 `sk-…`、`Bearer …`、`enc:v1:…` 的词会被替换成 `***`。
  默认（`logJson=false` 且无 `--v2-log-json`）仍是 `ts=… bot=… wake=… phase=…` 文本格式。

## 5. 排障顺序（离线）

1. `--v2-doctor --config ...`：先看配置/DB/workspace/curl/LLM 是否 PASS；
2. `--v2-status --json --config ...`：看 `counts`、`outboxByStatus.pending`、`nextWakeAt`、`recentWakeRuns[].lastError`；
3. `--v2-outbox status --config ...` / `dump --status pending`：看积压与 `attempts` 分布；
4. 需要给自动化平台采集日志时加 `--v2-log-json`，按 `phase`/`errorCode`/`wake` 过滤。

以上命令都不需要网关、PG 或网络（`--v2-selftest` 需要可达的模型端点）。


## 6. 指标与告警（M5.2 / S5）

### 6.1 网关 `/metrics`（默认关闭）

- **默认不注册**：只有在显式设置 `WS_METRICS_TOKEN`（非空）时，才在网关主 mux 注册 `GET/HEAD /metrics`。
  未设置时该路径走静态/默认 404（**不会**意外暴露指标）。
- **鉴权**：`Authorization: Bearer <WS_METRICS_TOKEN>`（前缀大小写不敏感，token 用常量时间比较）；
  缺失或错误 → `401` + `WWW-Authenticate: Bearer realm="metrics"`；非 `GET/HEAD` → `405` + `Allow: GET, HEAD`。
- **仅本机/内网**：可选 `WS_METRICS_ADDR` 另起一个只挂 `/metrics` 的独立 listener（不影响主端口），
  例如 `127.0.0.1:19090`。安全口径：
  - 地址是 loopback（`127.0.0.1` / `localhost` / `::1`）时可不设 token（仅本机可访问）；
  - 非 loopback 地址必须同时设置 `WS_METRICS_TOKEN`，否则拒绝启动该 listener 并打印 warning；
  - 不要把 `/metrics` 反代到公网；主 mux 挂载方式始终要求 Bearer token。
- 响应头：`Content-Type: text/plain; version=0.0.4; charset=utf-8`、`Cache-Control: no-store`。
- 不引入 `prometheus/client_golang`，文本由 `apps/server/internal/nodes/metrics.go` 手写（零新依赖）。

### 6.2 网关指标清单（8 条，前缀 `autobot_v2_node_`）

| 指标 | 类型 | 标签 | 说明 / 基数控制 |
|---|---|---|---|
| `autobot_v2_node_connections` | gauge | `platform` | 当前在线节点数，按 `runtime_nodes.platform` 分组（空平台归 `unknown`，每平台一条，枚举基数可控） |
| `autobot_v2_node_turns_total` | counter | `status` | `terminal/turn.terminal` 事件按 status 计数；白名单 `ok/failed/cancelled/duplicate/timeout`，其余折为 `other`；0 也输出样本 |
| `autobot_v2_node_events_total` | counter | `kind`,`type` | `v2_node_events` 行数；`kind ∈ snapshot/delta/terminal`、`type ∈ item.started/item.delta/item.completed/turn.terminal`，未知折 `other`；4 个规范组合即使 0 也输出（序列连续） |
| `autobot_v2_node_event_lag_seconds` | gauge | `bot_id` | `now() - max(created_at)`；**只取最近 24h 有事件的 bot，按最新事件时间倒序 top‑20**（默认基数上限 20；无样本表示近 24h 无事件，不告警） |
| `autobot_v2_node_outbox_pending` | gauge | `status` | `node_outbox` 按状态计数，固定输出 `pending`/`delivered`（0 也输出） |
| `autobot_v2_node_rate_limited_total` | counter | — | 节点 WS 帧限流拒绝次数累计（进程内原子计数，重启归零） |
| `autobot_v2_node_permission_pending` | gauge | — | `v2_node_permission_requests` 中 `status='pending'` 条数 |
| `autobot_v2_node_relay_pending` | gauge | `status` | 渠道 ingress relay 待完成条数（`v2_channel_messages.direction='in' AND status='accepted'`，当前固定 `status="accepted"`） |

### 6.3 runtime `--v2-metrics` 指标（前缀 `autobot_v2_runtime_`，均为 gauge）

`--v2-metrics --config PATH` 把只读摘要渲染成 Prometheus 0.0.4 文本打印到 stdout（不监听端口，符合 D4；
可用 cron / systemd timer 落到 node_exporter textfile 目录）：

| 指标 | 标签 | 说明 |
|---|---|---|
| `autobot_v2_runtime_schema_version` | — | 本地 SQLite schemaVersion（库未初始化输出 0） |
| `autobot_v2_runtime_bots` | `enabled="true\|false"` | 配置中的本地 bot 数 |
| `autobot_v2_runtime_sessions` | — | 本地 sessions 数 |
| `autobot_v2_runtime_messages` | — | 本地 messages 数 |
| `autobot_v2_runtime_outbox_messages` | `status="pending\|sent\|failed"` | 本地 outbox 行数 |
| `autobot_v2_runtime_wake_runs` | — | wake_runs 行数 |
| `autobot_v2_runtime_next_wake_timestamp_seconds` | — | 最早下次唤醒 Unix 时间戳（无则 0） |
| `autobot_v2_runtime_lock_present` | — | `<dbPath>.lock` 是否存在（1/0） |

### 6.4 告警规则（4 条，PromQL 示例）

```yaml
groups:
  - name: autobot-v2-node
    rules:
      # 1) 节点连接掉线 > 5min：在线连接总数为 0 持续 5 分钟
      - alert: AutobotV2NodeOffline
        expr: sum(autobot_v2_node_connections) == 0
        for: 5m
        labels: { severity: critical }
        annotations:
          summary: "v2 节点全部离线超过 5 分钟"

      # 2) 事件延迟 > 60s：任一 bot 最新事件距今超过 60 秒（连续 1 分钟）
      - alert: AutobotV2EventLagHigh
        expr: autobot_v2_node_event_lag_seconds > 60
        for: 1m
        labels: { severity: warning }
        annotations:
          summary: "bot {{ $labels.bot_id }} 事件延迟 {{ $value }}s (>60s)"

      # 3) outbox pending > 100：网关未投递积压（持续 5 分钟）
      - alert: AutobotV2OutboxBacklog
        expr: sum(autobot_v2_node_outbox_pending{status="pending"}) > 100
        for: 5m
        labels: { severity: warning }
        annotations:
          summary: "节点 outbox pending 积压 {{ $value }} (>100)"

      # 4) 限流 > 10/min：1 分钟内限流拒绝增量超过 10（持续 1 分钟）
      - alert: AutobotV2RateLimitedHigh
        expr: sum(increase(autobot_v2_node_rate_limited_total[1m])) > 10
        for: 1m
        labels: { severity: warning }
        annotations:
          summary: "节点 WS 限流 {{ $value }}/min (>10/min)"
```

runtime 侧可用同样思路补本地积压告警：
`autobot_v2_runtime_outbox_messages{status="pending"} > 100`（与 `--v2-doctor outboxBacklog` 阈值一致）。

### 6.5 采集示例

```bash
# 主端口方式（需 WS_METRICS_TOKEN；值从服务端环境读取，不要写进 shell 历史）
curl -fsS -H "Authorization: Bearer $WS_METRICS_TOKEN" \
  http://127.0.0.1:18080/metrics | grep -c '^autobot_v2_node_'   # 期望 >= 8

# 独立 loopback listener 方式（未设 token 时仅本机可读）
curl -fsS http://127.0.0.1:19090/metrics | head

# Prometheus scrape 配置
# scrape_configs:
#   - job_name: autobot-v2-gateway
#     metrics_path: /metrics
#     scheme: http
#     bearer_token_file: /etc/prometheus/autobot-metrics-token   # 内容为 WS_METRICS_TOKEN，权限 0600
#     static_configs:
#       - targets: ['127.0.0.1:19090']

# runtime：由 systemd timer / cron 每分钟写入 textfile 供 node_exporter 读取
# * * * * * autoai-runtime --v2-metrics --config ~/.autoai/v2.json \
#   > /var/lib/node_exporter/textfile_collector/autobot_v2_runtime.prom.tmp && \
#   mv /var/lib/node_exporter/textfile_collector/autobot_v2_runtime.prom{.tmp,}
```

- 令牌/密钥不要打进日志或命令行发布物；`--v2-metrics` 与 `/metrics` 输出都不含 token、`apiKey`、`sk-`、`enc:v1:`。
- 抓取失败（401/404）先确认 `WS_METRICS_TOKEN` 是否在网关进程环境中设置，或改用本地 `--v2-metrics` 排查。

## 7. 节点 mTLS 运维（M5.3 / S1）

> 协议与配置字段的完整说明见 `docs/v2.md` §21；本节只讲运维动作。

### 7.1 两种 CA 来源

| 路径 | 适用 | 命令/配置 |
|---|---|---|
| A 内置自签 CA | 自建/内网、快速上线 | 网关侧 `agent-go ca init/issue/show`；runtime 侧 `node.tls.caFile` = `ca.pem`、`certFile` = `node-<id>.pem`、`keyFile` = `node-<id>-key.pem` |
| B 运维自备 CA（企业 PKI） | 已有统一签发流程 | 只把 CA 证书发给网关（`WS_V2_NODE_TLS_CLIENT_CA_FILE`）与 runtime（`node.tls.caFile`），证书由内部 PKI 签发 |

路径 A 的一次性动作（产物目录 `--dir` 建议 `0600` 权限、不要进 git）：

```bash
# 1) 生成 CA + 网关服务端证书（server-names 必须覆盖 runtime 实际连接的域名/IP）
agent-go ca init --dir /etc/autobot/tls --node-id rt-0123456789abcdef \
  --server-names autobot.internal,127.0.0.1
# 2) 给每个节点签发客户端证书（默认 90 天，可用 --days 调整）
agent-go ca issue --dir /etc/autobot/tls --node-id rt-0123456789abcdef
# 3) 查看到期情况（status=OK|WARN|EXPIRED）
agent-go ca show --dir /etc/autobot/tls
```

网关环境变量（`v2.0.0` 前默认 `off`，保留无 TLS 兼容）：

```bash
WS_V2_NODE_TLS_MODE=optional      # off | optional | required
WS_V2_NODE_TLS_CERT_FILE=/etc/autobot/tls/server.pem
WS_V2_NODE_TLS_KEY_FILE=/etc/autobot/tls/server-key.pem
WS_V2_NODE_TLS_CLIENT_CA_FILE=/etc/autobot/tls/ca.pem
WS_V2_NODE_TLS_LISTEN=127.0.0.1:18443   # 只挂 /ws/v2/node 的独立 TLS 端口
```

runtime 侧（`v2bot.node.tls`，env 覆盖前缀 `AUTOBOT_V2_NODE_TLS_*`）见 `docs/v2.md` §21.2；
节点地址必须改成 `wss://<网关 TLS 地址>/ws/v2/node`。

### 7.2 灰度与强制顺序

1. 网关 `optional` + runtime 只配 `caFile`（不配客户端证书）：先确认 wss 链路可用（此时仍是 token 鉴权）；
2. 逐个节点配 `certFile`/`keyFile`，观察网关日志 `node.tls_identity` 与 `node_audit` 的 `sha256:` 指纹；
3. 全部节点带证书后把网关切 `required`：无证书连接会得到 `403 client_certificate_required`，
   证书 nodeId 与 hello 不一致会得到 `node_mismatch` 并写审计 `node.tls_rejected`；
4. `v2.0.0` 前保留 `off`/`optional` 两种回退手段，切换失败可立即回退环境变量并重启网关。

### 7.3 轮换与到期

- 叶子证书默认 **90 天**，`--v2-doctor` 在剩余 **< 14 天** 时把 `credentialExpiry` 判 FAIL（`status=WARN`），
  已过期判 `status=EXPIRED`；`agent-go ca show` 给出同样的 `daysLeft`。
- 轮换：`agent-go ca issue --node-id <id> --days 90` 重新签发同名文件 → 覆盖 runtime 的 `certFile`/`keyFile`
  → 重启 runtime（当前不热加载）→ 用 `--v2-doctor` 确认 `status=OK`。
- CA 到期（默认 10 年）需要重新 `ca init` 并全量重签；**不要**把新旧 CA 混在同一 `caFile` 里长期共存。
- 未做（遗留）：自动轮换、CRL/OCSP 吊销检查、证书热加载、跨平台（Windows 证书存储）导入。

### 7.4 常见错误码

| 码 | 含义 | 处理 |
|---|---|---|
| `certificate_required` | 网关 `required` 但客户端没带证书 | runtime 配 `certFile`/`keyFile`，或网关临时回退 `optional` |
| `certificate_expired` | 客户端/服务端证书过期 | `agent-go ca show` 确认，重新 `ca issue` 并重启 runtime |
| `certificate_invalid` | CA 不匹配、证书无法解析、SNI/服务端名校验失败 | 检查两侧 `caFile` 是否同一 CA；服务端证书 `server-names` 是否覆盖连接地址 |
| `node_mismatch` | 证书里的 nodeId 与 `hello.nodeId` 不一致 | 确认签发时用的 `--node-id` 与该节点实际 `nodeId` 一致 |
| `insecure_transport` | `required` 下使用非回环 `ws://` 明文地址 | 改成 `wss://` |


## 8. `--v2-security-audit`（O5a / R3）

只读分级安全检查：读取配置 + stat 令牌/证书/工作区 + 少量环境变量（`WS_LOCAL_LOGIN` / `WS_V2_NODE`），
**不打开/创建 DB、不取锁、不写文件、不连网关、不调模型**，也**不会自动修改配置或默认行为**
（`permissionPolicy` 默认仍是 `deny`，`exec.enabled` 默认仍是 `false`；默认改 readonly 属后续单独 PR）。

用法：

```bash
autoai-runtime --v2-security-audit --config ~/.autoai/v2.json
autoai-runtime --v2-security-audit --json --config ~/.autoai/v2.json
```

输出格式：每项一行 `[PASS|WARN|FAIL] <检查项>（中文名）: 详情`；非 PASS 项紧跟两行
`问题：...` 与 `修法：...`（中文、可操作）。末行 `security-audit: N passed, M warn, K failed`。

退出码：`0` 没有 FAIL（允许 WARN）；`1` 至少一项 FAIL；`2` 配置缺失/无法解析（stderr 中文提示）。

### 8.1 检查项与修法

| 检查项 | 级别判定 | 常见问题与中文修法 |
|---|---|---|
| `tokenFilePermissions` | `node.tokenFile` 权限 0600 → PASS；仅属主但非 0600 → WARN；组/其他可访问、文件缺失或 `node.enabled=true` 却无令牌 → FAIL | 修法：`chmod 600 <tokenFile>`（属主为运行用户）；或改用环境变量 `AUTOBOT_NODE_TOKEN`；怀疑泄露时轮换节点令牌 |
| `execEnabled` | `tools.exec.enabled=false` → PASS；`true` → WARN | 修法：非必需设 `tools.exec.enabled=false`；必须开启时把 `tools.exec.allow` 收敛到最小命令集并配 `tools.exec.path`（exec 不是安全沙箱） |
| `permissionPolicy` | `readonly` / `ask` → PASS；`deny`（默认）→ WARN（只读也不可用）；`allow` → FAIL | 修法：只读可用设 `node.permissionPolicy="readonly"`；写/执行需审批设 `"ask"`；受控调试才短时用 `"allow"`。默认值本批不变 |
| `nodeChannel` | 离线（`node.enabled=false`）且 `WS_V2_NODE` 未开 → PASS；启用后 `ws://`、`tls.mode=off`、`optional` 缺证书、或 `WS_V2_NODE=0` 不一致 → WARN；`required` 缺 `caFile/certFile/keyFile` 或文件不存在 → FAIL | 修法：`url` 用 `wss://`，`node.tls.mode="required"` 并配置 `caFile/certFile/keyFile`（见 §7）；网关侧确认 `WS_V2_NODE=1` |
| `wsLocalLogin` | `WS_LOCAL_LOGIN` 未设置/0 → PASS；`1/true/yes/on` → FAIL | 修法：`unset WS_LOCAL_LOGIN` 并重启网关；生产改用 Google 登录 + `AUTH_PUBLIC_URL` + HTTPS（见 `docs/production.md` §2） |
| `workspaceWriteScope` | `allowWrite=false` 且工作区非根/家目录 → PASS；`allowWrite=true`，或目录对组/其他可写，或根/家目录 → WARN；`allowWrite=true` 且 `workspaceRoot` 为 `/` 或 `$HOME` → FAIL | 修法：不需要写文件设 `tools.allowWrite=false`；需要写时把 `workspaceRoot` 指向专用目录并 `chmod 700 <workspaceRoot>`，不要把家目录/源码根设为工作区 |
| `execPathAllowlist` | 设置了仅含绝对目录的 `tools.exec.path` → PASS；未设置（exec 关闭）→ WARN；路径含 `.`/空项/相对路径 → WARN（exec 关闭）或 FAIL（exec 开启）；exec 开启但未设置 → FAIL | 修法：设 `tools.exec.path="/usr/bin:/bin"`（仅可信绝对目录，勿含 `.`、空项或用户可写目录） |

**全默认配置**（默认 `permissionPolicy=deny`、`allowWrite=true`、`exec.enabled=false` 且未设 `exec.path`）
预期输出 **3 条 WARN**（`permissionPolicy`、`workspaceWriteScope`、`execPathAllowlist`），退出码 0；
按修法收紧后全部降级为 PASS（退出码 0）；存在 FAIL 时退出码 1。

### 8.2 `--json` 结构

```json
{
  "ok": false,
  "summary": {"pass": 3, "warn": 3, "fail": 1, "total": 7},
  "checks": [
    {
      "id": "wsLocalLogin",
      "title": "本机免登录 (WS_LOCAL_LOGIN)",
      "level": "FAIL",
      "detail": "WS_LOCAL_LOGIN=1 已启用",
      "problem": "...中文问题描述...",
      "fix": "...中文修法..."
    }
  ]
}
```

- `checks` 顺序固定：`tokenFilePermissions`、`execEnabled`、`permissionPolicy`、`nodeChannel`、`wsLocalLogin`、`workspaceWriteScope`、`execPathAllowlist`。
- `level` 取值仅 `PASS`/`WARN`/`FAIL`；`summary` 四键恒存在；PASS 项的 `problem`/`fix` 为空串（键仍存在）。
- 输出不含任何令牌、apiKey、`sk-`、`enc:v1:` 等凭据明文。
