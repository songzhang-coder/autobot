# autobot v2 运维与诊断（M2.6）

> 适用于 `v2` 分支、`v2-bot` feature 构建的 runtime。命令都不连接网关、不监听端口（D4），
> 也不读写 PostgreSQL；除 `--v2-daemon`/`--v2-selftest` 外都是只读/离线检查。

## 1. 常用命令速查

| 命令 | 用途 | 退出码 |
|---|---|---|
| `autoai-runtime --v2-status [--json] [--config PATH]` | 只读运行态摘要（DB/ bots / outbox / 最近唤醒 / 锁 / 配置摘要） | 0 可读；1 配置或 DB 错误 |
| `autoai-runtime --v2-metrics [--config PATH]` | 输出 Prometheus 0.0.4 文本指标（只读 DB，不建库） | 0 可读；1 配置或 DB 错误 |
| `autoai-runtime --v2-doctor [--config PATH]` | 离线自检（配置、DB、workspace、curl、LLM、锁、凭据到期（含 mTLS 证书 14 天告警）、outbox 积压） | 0 全 PASS；1 有 FAIL |
| `autoai-runtime --v2-security-audit [--json] [--config PATH]` | 分级安全检查（只读；8 项 PASS/WARN/FAIL + 中文问题与修法；不改默认行为） | 0 无 FAIL；1 有 FAIL；2 配置错误 |
| `autoai-runtime --v2-selftest --config PATH` | 本地端到端自检（真实调模型一次；需要可用的 OpenAI 兼容端点） | 0 ok；1 失败 |
| `autoai-runtime --v2-daemon --config PATH` | 前台常驻：同步 bots → 单进程锁 → 孤儿恢复 → 定时调度 | 0 正常；2 锁被占用 |
| `autoai-runtime --v2-outbox status\|dump\|ack\|prune --config PATH` | 离线发件箱运维 | 0/1/2 |
| `autoai-runtime --v2-sessions [--bot ID] [--json] [--config PATH]` | 会话列表（只读 DB，不建库） | 0/1/2 |
| `autoai-runtime --v2-memory list\|search\|add\|forget\|export\|stats\|file [--bot ID] [--layer L] [--limit N] [--json] [--key K --content TEXT --source S --provenance P] --config PATH` | 三层记忆（profile / projects / episodic）的列出/检索/写入/忘记/导出，`stats` 预算/分层计数，`file` 只读查看工作区 `memoryFile` 状态（不建库不写文件） | 0/1/2 |
| `autoai-runtime --v2-usage [--bot ID] [--json] [--day N\|--month N] [--config PATH]` | token 用量 / 估算费用 / 预算使用率（只读 DB，不建库；N=向前偏移，0=今天/本月） | 0/1/2 |
| `autoai-runtime --v2-runs [--bot ID] [--json] [--limit N] --config PATH` | 列出 `wake_runs`（含 trigger/eventId/rerunOf） | 0/1/2 |
| `autoai-runtime --v2-events [--bot ID] [--status S] [--json] [--limit N] --config PATH` | 查看事件/重跑队列 `wake_queue` | 0/1/2 |
| `autoai-runtime --v2-pause --bot ID [--reason TEXT] --config PATH` | 暂停 bot（新事件入队、定时唤醒跳过） | 0/1/2 |
| `autoai-runtime --v2-resume --bot ID --config PATH` | 恢复 bot | 0/1/2 |
| `autoai-runtime --v2-rerun --wake-id ID --config PATH` | 按原 `trigger_text` 入队重跑 | 0/1/2 |
| `autoai-runtime --v2-wake-once --config PATH` | 单次执行到期唤醒 + 队列 drain | 0/1 |
| `--v2-log-json`（可与其他 v2 命令同用） | 唤醒日志输出单行 JSON（等价 `v2bot.logJson=true`） | — |

## 2. `--v2-status`

只读连接（`SQLITE_OPEN_READ_ONLY` + `PRAGMA query_only=ON`），不启动调度、**不取锁**、不写 DB；
daemon 持锁运行中也可读（WAL 模式）。

`--json` 输出字段：

```json
{
  "schemaVersion": 12,
  "dbPath": "/home/me/.local/share/autobot/runtime-v2.db",
  "configSource": "/home/me/.config/autobot/v2.json",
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
| `db` | DB 存在时只读打开并断言 `schemaVersion == 当前迁移版本`（12）；文件不存在视为「尚未初始化」PASS；不会创建/迁移 DB |
| `workspace` | `workspaceRoot` 是目录且可写（创建并删除临时文件 `.autobot-doctor-*.tmp`） |
| `curl` | 执行 `curl --version` 退出码为 0（缺失/失败 → FAIL；Windows 用 `curl.exe` 由 PATH 解析） |
| `llm` | `llm.baseUrl` 为 `http(s)://` 且主机非空、`llm.model` 非空（不实际调用模型） |
| `lock` | 只读检查 `<dbPath>.lock` 是否存在（信息项；**不取锁**；R24：Windows 用 `LockFileEx`，残留 `.lock` 不阻塞启动，detail 附带平台释放说明） |
| `credentialExpiry` | 凭据到期检查：节点 token 是不透明随机串、provider key 只存密文（均无到期元数据，只计数）；**mTLS 客户端证书（M5.3 / S1 起）实测**：`node.tls.mode=off` 输出 `mtls=off` 并 PASS；`optional` 未配 `certFile` 输出 `mtls=optional (certFile not configured; token-only)` 并 PASS；`required` 未配 `certFile` FAIL（`certificate_required`）；配了 `certFile` 则解析 PEM 输出 `mtls=<mode> certNodeId=<id> daysLeft=<n> ... status=OK\|WARN\|EXPIRED`，`daysLeft < 14`（或已过期）FAIL、证书不可读 FAIL |
| `outboxBacklog` | 只读统计本地 outbox：`pending <= 100` PASS；`pending > 100` FAIL（与 §6 告警规则同阈值 `OUTBOX_BACKLOG_THRESHOLD=100`）；DB 未初始化视为 0 |
| `sandbox` | O5d / R20：`tools.exec.enabled=false` → PASS（无需沙箱）；启用后按 `tools.exec.sandbox` 与只读探测裁决：沙箱就绪 → PASS；显式沙箱/`auto` 不可用且未 `allowUnsafe` → FAIL（`exec 已启用但沙箱不可用`）；`mode=off` 或 `allowUnsafe=true` 降级 → FAIL（无沙箱运行，详情含中文告警） |

全 PASS 退出 0；任一 FAIL 退出 1。配置解析失败时只输出 `[FAIL] config: <错误>` 并退出 1。
注意：以 root 运行时只读目录仍可能可写，`workspace` FAIL 用例在非 root 环境下更可靠。

## 4. `--v2-selftest` 与 JSON 日志

- `--v2-selftest --config PATH` 输出单行 JSON，M1 键保持兼容：
  `ok/dbPath/botId/sessionId/messages/outbox/wakeRuns/nextWakeAt/model/rounds/toolCalls`，
  M2.6 新增 `outboxPending`（`status='pending'` 的 outbox 条数）与 `lastWakeStatus`（最近一次 `wake_runs.status`）。
  `rounds`/`toolCalls` 来自真实 `RunReport.rounds_total/tool_calls_total`：
  `rounds` 为实际 LLM 请求轮次（无工具调用的一次直接回复=1；1 次工具轮 + 最终回复=2），`toolCalls` 为工具调用总数。
- JSON 日志：`--v2-log-json` 或配置 `"logJson": true` 时，唤醒调度日志写到 stderr，每行一个 JSON：

```json
{"attempt":1,"bot":"my-bot","durMs":0,"errorCode":null,"level":"info","message":"cron","phase":"start","ts":"2026-12-21T14:00:00Z","wake":"my-bot:1797814740"}
```

  字段：`ts`（RFC3339 UTC）、`level`（`info|warn|error`）、`phase`（`start|done|skip|sleep|retry|error`）、
  `bot`、`wake`、`attempt`、`durMs`（毫秒；`done`/`budget`/`error` 为实际耗时，`start`/`skip`/`sleep`/`retry` 等阶段为 0）、`errorCode`
  （`wake_failed|retry_exhausted|already_ran|null`）、`message`（截断 160 字符并脱敏；`done` 的文本日志尾部与 JSON `message` 为 `rounds=<LLM 请求轮次> tools=<工具调用数>`）。
  `message` 中形如 `sk-…`、`Bearer …`、`enc:v1:…` 的词会被替换成 `***`。
  默认（`logJson=false` 且无 `--v2-log-json`）仍是 `ts=… bot=… wake=… phase=…` 文本格式。

## 5. 排障顺序（离线）

1. `--v2-doctor --config ...`：先看配置/DB/workspace/curl/LLM 是否 PASS；
2. `--v2-status --json --config ...`：看 `counts`、`outboxByStatus.pending`、`nextWakeAt`、`recentWakeRuns[].lastError`；
3. `--v2-outbox status --config ...` / `dump --status pending`：看积压与 `attempts` 分布；
4. 需要给自动化平台采集日志时加 `--v2-log-json`，按 `phase`/`errorCode`/`wake` 过滤。

以上命令都不需要网关、PG 或网络（`--v2-selftest` 需要可达的模型端点）。

### 5.1 Windows 平台差异（R24）

- 可执行文件名是 `autoai-runtime.exe`；命令、输出与退出码与 Unix 一致。
- 单进程锁在 Windows 用 `LockFileEx`，进程退出由内核自动释放；崩溃/断电残留的 `.lock` 文件**不阻塞**下次启动（R24 修复，Unix `flock` 语义相同）。`--v2-status` 的 `lockPresent` 与 doctor 的 `lock` 项只判断 `<dbPath>.lock` 文件是否存在，不表示「锁被持有」。
- `tokenFile` 在 Windows 不校验 `0600` 位（由 ACL 控制）；`--v2-doctor` 的 `workspace` 与 `credentialExpiry` detail 会带 `windows: 文件权限由 ACL 控制，0600 校验 skipped` / `windows LockFileEx：进程退出自动释放，残留 .lock 文件不阻塞下次启动`，这是平台说明，不是 FAIL。
- `curl` 用 `curl.exe` 由 PATH 解析（Windows 10+ 自带）；`--v2-doctor` 的 `curl` 项判定与 Unix 相同。注意 Windows 的 CreateProcess 会搜索 `System32` 等系统目录，清空 `PATH` 不能隐藏系统自带 `curl.exe`（对应「PATH 移除 curl → FAIL」用例仅 Unix 断言）。
- 可执行文件查找（`exec` 工具 / 沙箱 plan）在 Windows 按 `PATHEXT`（缺省 `.COM;.EXE;.BAT;.CMD`）补全扩展名，无扩展名文件不视为可执行；Unix 仍按 `0o111` 权限位。
- 写 0600 的辅助动作（例如 curl 配置临时文件 chmod）在 Windows 跳过；`nv1:` 密文仍只落本地 DB，日志/审计不出现明文。
- CI 覆盖见 [`v2-node.md`](v2-node.md) §4.1：Windows job 跑编译 + 全量测试 + CLI 冒烟；依赖临时 PostgreSQL 的 e2e / chaos 脚本不在 Windows 执行。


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
# * * * * * autoai-runtime --v2-metrics --config ~/.config/autobot/v2.json \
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
autoai-runtime --v2-security-audit --config ~/.config/autobot/v2.json
autoai-runtime --v2-security-audit --json --config ~/.config/autobot/v2.json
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
| `execSandbox` | O5d / R20：`tools.exec.enabled=false` → PASS；`true` 且 `mode=off` → WARN；请求的沙箱不可用且未 `allowUnsafe` → FAIL（拒绝 exec）；可用性降级（`allowUnsafe=true`）→ WARN（中文告警）；沙箱就绪 → PASS | 修法：安装 `bwrap`、启用内核 Landlock（ABI ≥ 1）或启动 Docker 守护进程后设 `tools.exec.sandbox.mode="auto"`（按 bwrap → Landlock → Docker 只读探测，不拉镜像/不启容器）；确需无沙箱才设 `allowUnsafe=true` |

**全默认配置**（默认 `permissionPolicy=deny`、`allowWrite=true`、`exec.enabled=false` 且未设 `exec.path`）
预期输出 **3 条 WARN**（`permissionPolicy`、`workspaceWriteScope`、`execPathAllowlist`），退出码 0；
按修法收紧后全部降级为 PASS（退出码 0）；存在 FAIL 时退出码 1。

### 8.2 `--json` 结构

```json
{
  "ok": false,
  "summary": {"pass": 4, "warn": 3, "fail": 1, "total": 8},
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

- `checks` 顺序固定：`tokenFilePermissions`、`execEnabled`、`permissionPolicy`、`nodeChannel`、`wsLocalLogin`、`workspaceWriteScope`、`execPathAllowlist`、`execSandbox`。
- `level` 取值仅 `PASS`/`WARN`/`FAIL`；`summary` 四键恒存在；PASS 项的 `problem`/`fix` 为空串（键仍存在）。
- 输出不含任何令牌、apiKey、`sk-`、`enc:v1:` 等凭据明文。


## 9. 备份与恢复演练（R2 / O8a）

一句话：`scripts/v2-backup-restore-drill.sh` 把「备份 → 恢复到新实例 → 逐项校验 → 记录 RTO」跑成一条命令；
备份能不能用，以脚本退出码与 `restore-checks.txt` 为准，不看「备份文件存在」这种假象。

### 9.1 一条命令

```bash
source /home/autoai/.local/env.sh        # 把 PG 二进制与 cargo 加进 PATH（按你的环境替换）
bash scripts/v2-backup-restore-drill.sh  # 末行 [drill] RESULT pass=15 fail=0 即通过
```

- runtime 二进制默认现场 `cargo build --features headless,v2-bot --bin autoai-runtime`；
  已构建过可 `R2_RUNTIME_BIN=/path/to/autoai-runtime` 直接复用。
- 产物在 `R2_EVIDENCE_DIR`（默认 `/tmp/r2-drill-evidence-<run>`）：
  `manifest.json`（源端计数 + 工作区文件清单）、`restore-checks.txt`（逐项 PASS/FAIL + 失败原因）、
  `rto.json`（各阶段耗时与 RTO）、`drill.log`。
- `--keep` 保留工作目录与两个临时 PG 数据目录，便于排查；默认退出即清理。

### 9.2 备份什么、怎么恢复、断言什么

| 对象 | 备份方式 | 恢复方式 | 校验 |
|---|---|---|---|
| 网关 PG（`bots` / `sessions` / `session_events`） | `pg_dump --format=custom --compress=6`（只读快照事务） | `pg_restore --no-owner --no-privileges` 到新库 | 三张表计数与源端一致；`sessions` 无悬空 `bot_id` |
| runtime 本地库（SQLite） | 只读连接 + `Connection.backup()`（等价 `VACUUM INTO`，处理 WAL，不阻塞写） | 快照拷贝进新目录 | `PRAGMA integrity_check=ok`；`--v2-status --json` 的 `counts` 与 `schemaVersion` 与源端一致 |
| `WS_AGENTS_ROOT`（会话/工作区 + `runtime-artifacts`） | `tar -czf` | 解包到新目录 | 文件数、逐文件 sha256 与 `manifest.json` 的 `treeDigest` 全等 |

备份文件（`pg.dump` / `agents.tar.gz` / `runtime.sqlite`）一律 `chmod 600`：工作区与会话文本属敏感数据，
**`AUTOBOT_SECRET_KEY` 必须与备份分开保管**，否则恢复后服务商 Key 解不开。

### 9.3 隔离要求（硬性）

- 源端、恢复端各起一个**临时** PG：`127.0.0.1:15461` / `15462`，数据目录 `/tmp/r2-src-pgdata`、`/tmp/r2-dst-pgdata`；
- 端口只允许 `15xxx`：脚本对 `14509`（宿主 PG）、`15432`、`5432`、`18080`（线上网关）**直接拒绝**；
- 不跑 Docker、不连线上网关、不碰宿主 runtime；`--keep` 之外退出时停 PG 并删 `/tmp/r2-*`；
- 对**真实**备份源演练（全程只读）：`bash scripts/v2-backup-restore-drill.sh --dsn <DSN> --sqlite <runtime.db> --agents-root <WS_AGENTS_ROOT>`；
  `pg_dump` 走只读事务、SQLite 用只读连接，脚本只写 `$BACKUP` 与恢复目录。

### 9.4 实测 RTO（2026-12-23，Ubuntu 云桌面，合成数据）

同机、同一脚本、两种数据规模（`--bots/--sessions/--events`），数字取自各次 `rto.json` 的 `stagesMs`：

| 规模（bots/sessions/events） | 备份 pgDump · agentsTar · sqliteSnapshot → `backupMs` | 恢复 pgRestore · sqliteRestore · agentsExtract → `restoreMs` | 校验 `verify` | **RTO** | backup+restore+verify | 备份文件字节（dump/tar/sqlite） |
|---|---|---|---|---|---|---|
| 20 / 40 / 200 | 323 · 22 · 66 → **411 ms** | 131 · 63 · 16 → **210 ms** | 277 ms | **487 ms** | 898 ms | 8,820 / 66,337 / 163,840 |
| 200 / 2,000 / 50,000 | 499 · 23 · 180 → **702 ms** | 750 · 88 · 18 → **856 ms** | 576 ms | **1,432 ms** | 2,134 ms | 713,804 / 66,337 / 7,696,384 |

两次都是 `pass=15 fail=0`、退出码 0。结论：这个量级下恢复本身是**秒级**（大样本 1.4 s），
RTO 的实际瓶颈在「拿到备份文件」而不是「恢复」——要控的是备份窗口与备份文件的异地留存，不是恢复脚本。
数据量继续放大时按上表逐项看 `pgRestore` 与 SQLite 快照拷贝两项即可；
`exportFromPg` / `importToSqlite` 只在**换机重建** runtime 本库时才发生，不计入 RTO。

破坏场景（同日实测）：`broken-sqlite` → `pass=13 fail=2`、`broken-agents` → `pass=14 fail=1`，
退出码均为 **1**，失败项都带「原因」行（见 §9.6）——证明校验不是空转。

RTO 口径：**从备份文件就绪到恢复实例通过全部校验**（restore + verify），不含备份动作本身耗时。
备份耗时单独记在 `rto.json` 的 `backupMs`，便于推算「每日备份窗口 + 故障恢复」的总时长。

### 9.5 恢复后检查清单

1. 脚本末行 `[drill] RESULT ... fail=0`；`restore-checks.txt` 逐项 PASS（失败项会带「原因」一行）。
2. 换机恢复时先确认 `AUTOBOT_SECRET_KEY` 与备份同时可用，再启动网关（否则加密的服务商 Key 解不开）。
3. 对恢复库跑一次 `autoai-runtime --v2-status` 与 `--v2-doctor`，确认 `schemaVersion` 与网关版本匹配、无 FAIL。
4. 抽样打开一个会话，比对历史消息内容与备份前一致（脚本已比对计数与文件 sha256，内容抽样是人工兜底）。
5. 网关切到恢复实例前保留旧实例只读运行，确认新实例 `/healthz` 与登录周期正常后再切流量。

### 9.6 破坏场景（脚本自检，用来证明校验真的在起作用）

| 场景 | 命令 | 期望 |
|---|---|---|
| 快照损坏（截断 + 写坏文件头） | `bash scripts/v2-backup-restore-drill.sh --scenario broken-sqlite` | `FAIL ... integrity_check`、`FAIL ... --v2-status`，退出码 **1** |
| 工作区包缺文件（排除 `blob.bin`） | `bash scripts/v2-backup-restore-drill.sh --scenario broken-agents` | `FAIL ... 文件清单一致` 且「原因」里列出 `缺文件: [...]`，退出码 **1** |

两个场景都必须在演练阶段就「明确报错 + 非 0 退出」——只备份不校验，等于没有备份。

## 10. 用户侧一键自检与告警模板（O8b / R17）

前面 §2–§9 是分项工具（`--v2-status`、`--v2-doctor`、`--v2-security-audit`、备份演练）。
这一节把它们收成**用户自己就能跑**的一条命令，并给出配套的告警规则模板。

### 10.1 一条命令

```bash
bash scripts/doctor.sh                 # 人读输出（PASS/WARN/FAIL + 中文修法）
bash scripts/doctor.sh --json          # 机读：stdout 只有 JSON，便于接监控/值班机器人
bash scripts/doctor.sh --config ~/.autoai/config.json \
  --gateway-url http://127.0.0.1:8765 --metrics-token "$WS_METRICS_TOKEN"
```

- runtime 二进制查找顺序：`--runtime-bin` → `$WS_AGENTS_ROOT/runtime-artifacts/autoai-runtime-<os>-<arch>` → `PATH`；
  显式给了 `--runtime-bin` 就**不回退**（写错路径直接 FAIL，避免误用别的 runtime）。
- 只读：不写库、不取锁、不重启服务、不起临时服务；只发 GET 请求与读文件。
- 退出码：`0` 无 FAIL（允许 WARN）；`1` 至少一项 FAIL；`2` 用法/内部错误（缺 `curl`/`python3` 等）。

### 10.2 检查项与判据

| id | 检查 | PASS / WARN / FAIL |
|---|---|---|
| `runtime-bin` | runtime 是否可执行、版本 | PASS=找到；FAIL=找不到（给出制品下载指引） |
| `runtime-config` | 配置可解析且含 `v2bot` | PASS=可解析；WARN=文件不存在（尚未初始化）；FAIL=不是 JSON/缺块 |
| `runtime-doctor` | 调 `autoai-runtime --v2-doctor` | PASS=退出 0；FAIL=有 `[FAIL]`（原样带上摘要）；缺 runtime/配置则 WARN 跳过 |
| `runtime-schema` | 调 `--v2-status --json` 读 `schemaVersion` | PASS=可读且版本匹配；WARN=`schemaVersion=0` 未初始化；FAIL=旧库需迁移（提示先跑 `--v2-daemon`/`--v2-selftest`）或读取失败 |
| `node-token` | `node.tokenFile` 是否存在且权限 600 | PASS=600/400 或走 `tokenEnv` 或离线模式；WARN=离线时文件缺失；FAIL=权限过宽、或 `node.enabled=true` 却没令牌 |
| `gateway-healthz` | GET `/healthz` 并解析 `data.modules` | PASS=全 `ok:true`；FAIL=不可达/非 2xx/任一 `ok:false`（列出模块名） |
| `gateway-port` | `--gateway-url` 的端口 | PASS=可连且是本网关；FAIL=端口被其它进程占用；WARN=端口空闲（网关未启动） |
| `gateway-metrics` | 有令牌时 GET `/metrics` | PASS=200 且 ≥8 行 `autobot_v2_node_*`；WARN=未给令牌（默认关闭）/404/200 但行数不足；FAIL=401 或其它错误码 |

### 10.3 `--json` 结构

```json
{
  "ok": false,
  "checks": [
    {"id": "runtime-bin", "status": "FAIL", "message": "找不到可执行的 runtime（查过 …）",
     "fix": "把 Release 的 autoai-runtime-linux-x64（及 .json）放到 … 或用 --runtime-bin 指定"}
  ],
  "exitCode": 1
}
```

- `status` 仅 `PASS|WARN|FAIL`；`fix` 对 PASS 为空串；`checks` 顺序固定（上表 8 项，缺 runtime/配置时后续项记 WARN）。
- `exitCode` 与进程退出码一致（`ok=true` ⇔ `exitCode=0`），可直接用 `jq -e '.ok'` 判。
- 输出不含任何令牌、apiKey、`sk-`、`enc:v1:` 明文。

### 10.4 与其它分项工具的关系

| 想做的事 | 用哪个 |
|---|---|
| 只看 runtime 本身六项（配置/DB/workspace/curl/LLM/锁/凭据到期/outbox） | `autoai-runtime --v2-doctor`（§3） |
| 看安全项（令牌权限/exec/审批策略/节点通道/`WS_LOCAL_LOGIN`/工作区写范围/exec 白名单） | `autoai-runtime --v2-security-audit`（§8） |
| 确认备份**真能恢复**并测 RTO | `bash scripts/v2-backup-restore-drill.sh`（§9） |
| 一次性把 runtime + 网关 + 配置/schema/令牌/端口都过一遍 | `bash scripts/doctor.sh`（本节） |
| 持续告警 | [`docs/alert-rules.md`](alert-rules.md)（模板，不含通知通道配置） |

自检脚本自身的状态测试：`bash scripts/test-doctor.sh`——用临时目录 + 本地临时端口 stub 覆盖
「正常 / 缺 runtime 与令牌 / 端口被占用 / 旧 schema」四态，并校验 `--json` 可解析、退出码 0/1/2 正确、
运行后配置文件 sha256 不变且不产生 runtime 锁文件。

## 11. 升级 Runbook 入口（O8c / R18）

升级（v2.x 内部升级 / v0.2.x → v2 迁移 / 灰度切换 / 回滚）的完整步骤、命令与判据见
[`docs/v2-upgrade-runbook.md`](v2-upgrade-runbook.md)；本节只做入口与工具索引，不重复其正文。

| 阶段 | 主工具 / 文档 | 通过判据 |
|---|---|---|
| 升级前 | §9 `scripts/v2-backup-restore-drill.sh`、§10 `scripts/doctor.sh --json` | 备份 `fail=0`；自检 `ok=true`；记录版本/commit/`schemaVersion` |
| 迁移 | `scripts/v2-export-from-pg.sh`、`scripts/v2-migration-drill.sh`、[v2-migration.md](v2-migration.md) | 导出计数一致；`--v2-import` `integrity=ok` 且幂等；RTO 见 v2-migration §8 |
| 灰度 | `WS_V2_NODE=1` + `WS_BOT_HOST=runtime` + `WS_V2_GRAY_*`（[v2.md §23](v2.md#23-默认值翻转与灰度切换m56--s8)） | 1%→10%→50%→100% 每档 ≥48h；指标/告警见 §6，自检见 §10 |
| 回滚 | `scripts/v2-gray-rollback.sh --env-file <env> --assert ...`（§5.2）；彻底关闭 `WS_V2_NODE=0`（§5.3） | 配置拨回 + 重启后断言全 PASS；`session_events` 不回退、本地 SQLite 保留 |
| 升级后 | `scripts/doctor.sh`（§10）、`/healthz`、`/api/runtime/version`、`--v2-status --json` | `doctor.sh` 0 failed；`/healthz` 全 ok；`counts` 与导出 summary 一致 |

- 演练记录（R18，2026-12-23，隔离 PG/网关 + 合成数据）：备份 `pass=15 fail=0`、迁移 `pass=27 fail=0`
  （200 bots / 1000 sessions / 20000 events：导出 1,407 ms、导入 4,563 ms、导出→回连 12,723 ms）、
  一键回滚 `RTO=1s` 8 项 PASS、`WS_V2_NODE=0` 回滚 `pass=6 fail=0`；未演练项与证据见 runbook §7。

## 12. 记忆存储（O3a / R6）

> 适用于 schema v10 的 `v2` 分支；本轮只做存储层（写/查/删/导出 + CLI），**不改变**
> `context.rs` 的 `MEMORY.md` 注入，也不接 agent 工具或 Web 页面（留给 O3b）。

### 12.1 CLI 用法

```bash
# 写入（同 bot + 同 layer + 同非空 key 的活记忆会被覆盖，created_at 保持不变）
autoai-runtime --v2-memory add --bot bot-a --layer profile --key identity \
  --content "Alice 负责合成数据验收" --source cli --provenance r6 --config ~/.config/autobot/v2.json

# 列出（只读：DB 不存在输出 memories: 0 且不建库；支持 --bot / --layer / --limit / --json）
autoai-runtime --v2-memory list --bot bot-a --config ~/.config/autobot/v2.json
autoai-runtime --v2-memory list --layer episodic --json --config ~/.config/autobot/v2.json

# 检索（FTS5 + LIKE 混合；空检索词退出码 2）
autoai-runtime --v2-memory search 记忆 --config ~/.config/autobot/v2.json
autoai-runtime --v2-memory search "长期记忆" --json --config ~/.config/autobot/v2.json

# 忘记（软删：置 deleted_at 并从 FTS 索引移除；返回未找到时退出码 1）
autoai-runtime --v2-memory forget <id> --config ~/.config/autobot/v2.json

# 导出（默认 JSONL，一行一条；--json 输出数组；不含已忘记行）
autoai-runtime --v2-memory export --bot bot-a --config ~/.config/autobot/v2.json
autoai-runtime --v2-memory export --json --config ~/.config/autobot/v2.json
```

退出码：`0` 成功（只读子命令在库不存在时也返回 0 + 空结果）；`1` 运行失败（库 schema 低于 v10
且只读子命令拒绝自动迁移、`forget` 未命中）；`2` 参数/配置错误（非法动作、非法层、缺 `--content`
/`--bot`、检索词为空、配置缺少 `v2bot` 段）。

### 12.2 表结构与索引（schema v10）

`MIGRATION_V10_SQL`（见 `apps/runtime/src/v2bot/db.rs`）只新增对象、不改旧表：

- `memories(id TEXT PK, bot_id, layer CHECK(layer IN ('profile','projects','episodic')), key,
  content, source, provenance, created_at, updated_at, deleted_at)`：
  - `idx_memories_bot_layer (bot_id, layer, updated_at DESC)` 用于列表/检索排序；
  - 部分唯一索引 `idx_memories_live_key (bot_id, layer, key) WHERE deleted_at IS NULL AND key <> ''`
    保证「同 key 只有一条活记忆」，软删后的历史行保留且不阻塞新写入。
- `memories_fts`：FTS5 虚表（`content`, `key`, `mem_id UNINDEXED`, `tokenize='trigram'`）；
- 触发器 `memories_fts_ai` / `memories_fts_au` / `memories_fts_ad` 随 `memories` 的增/改/删同步
  FTS 行；软删（UPDATE `deleted_at`）会从 FTS 移除该行，`fts_rows` 与活记忆数保持一致。

### 12.3 中文检索策略

- 检索词长度 **≥ 3 字符**：FTS5 `MATCH` 短语字面量（trigram 分词支持中英文子串）+ `LIKE '%q%'`
  兜底在同一 SQL 里用 `rowid IN (...)` 合并去重（FTS 对 1–2 字中文无法切 trigram）。
- 检索词长度 **1–2 字符**（如「记忆」）：自动退化为 `LIKE '%q%'`（`%`、`_`、`\` 转义，
  `ESCAPE '\'`）。
- 检索词按 FTS5 短语字面量引用（`"` 双写），不会被当成 FTS 查询语法；`--json` 与导出均为
  camelCase 字段，文本输出带命中片段（两端截断加 `…`）。
- `memories_fts` 是普通 FTS5 表（非 external content）：`PRAGMA integrity_check` 为 `ok`，
  `--v2-memory add` 与只读子命令均不触碰旧表。

### 12.4 迁移与回滚口径

- 迁移只向前：`Db::open`（`add`/`forget`/`--v2-daemon`）会把 v9 升到 v10 并保留旧数据；
  只读子命令（`list`/`search`/`export`）走 `Db::open_readonly`，**不迁移也不建库**，
  遇到 v9 库时返回中文提示（含当前版本与目标版本）退出码 1。
- 回滚：升级前备份 SQLite 文件（`cp v2.sqlite v2.sqlite.bak-v9` 或备份脚本
  `scripts/v2-backup-restore-drill.sh`），需要回退旧版本时用备份文件重放覆盖即可
  （v9→v10 只新增 `memories`/`memories_fts`/索引/触发器，不改旧表；备份重放后旧库无记忆表、
  旧功能可读写）。集成测试 `tests/v2bot_memory.rs` 的 `m6_schema_v9_migrates_to_v10_and_backup_replay_keeps_data`
  覆盖「备份 → 迁移读旧数据 → 备份重放恢复 v9 且记忆表为空」。

## 13. 记忆注入分层与写入确认（O3b / R8）

§12 的记忆表（schema v10）从 R8 起接入 system 提示注入与 agent 工具写入。本章为 **v2-ops 最大章节号（§12）+1**，
与 `docs/v2.md` §26 对应（R12 并发合入把 §24 之后的章节占了 §25，本章顺延为 §26）；不升版本号、不打 tag、不改既有 CLI/JSON 键语义。

### 13.1 配置（`v2bot.context.*` 与 `v2bot.tools.memory`）

| 字段 | 默认 | 范围/说明 |
|---|---:|---|
| `context.memoryMaxChars` | 4000 | 0–1,000,000；**总注入预算**（DB 三层块 + 遗留 `MEMORY.md` 共用）；0=不注入 |
| `context.memoryProfileMaxChars` | 1600 | 0–1,000,000；profile 层（常驻）上限 |
| `context.memoryProjectsMaxChars` | 1200 | 0–1,000,000；projects 层（按需）上限 |
| `context.memoryEpisodicMaxChars` | 1200 | 0–1,000,000；episodic 层（检索 top-k）上限 |
| `context.memoryProjectsTopK` | 3 | 0–20；projects 层按关键词命中的最大条数（0=不注入 projects） |
| `context.memoryEpisodicTopK` | 3 | 0–20；episodic 层检索合并去重后的最大条数（0=不注入 episodic） |
| `tools.memory.enabled` | `false` | 是否向 agent 暴露 `memory_add` / `memory_forget`；缺省 false 保证默认工具清单不变 |
| `tools.memory.write` | `ask` | `ask\|allow\|deny`；`ask`=需浏览器确认，`allow`=直接落库，`deny`=不暴露且伪造调用被拒；非法值报中文配置错误（含字段名与合法值） |

缺省/缺字段回退旧行为：不写 `memory*` 时按上表默认值（profile 常驻、projects/episodic top-k=3）；
`v2bot.tools` 缺 `memory` 或整段缺省时 `enabled=false`、`write=ask`。

### 13.2 注入策略与预算（`context::build_memory_injection`）

- **总预算硬上限**：每次唤醒注入的 DB 分层块字符数 ≤ `memoryMaxChars`；遗留 `MEMORY.md`
  （`memoryFile`，只读，仍由 `build_system_prompt` 读取）使用**剩余预算**注入，二者合计 ≤ `memoryMaxChars`。
  统计口径：`MemoryInjectionSummary{budget_chars, db_chars, legacy_file_chars, total_chars, profile_count,
  projects_count, episodic_count, truncated, keywords}`，恒有 `total_chars = db_chars + legacy_file_chars ≤ budget_chars`。
- **profile（常驻）**：该 bot 全部活 profile 记忆（最新在上），受 `memoryProfileMaxChars` 与总预算约束。
- **projects（按需）**：仅当当前唤醒文本（`prompt_hint`）或 workspace 目录名提取出关键词时注入；
  按关键词命中数 → `updated_at` → `id` 排序，最多 `memoryProjectsTopK` 条；无关键词不注入。
  关键词来自唤醒文本与 workspace 目录名，按非字母数字切分、去停用词、≥2 字符、最多 8 个（小写）。
- **episodic（检索 top-k）**：用同一批关键词走 `memory::search`（FTS5 trigram + LIKE 兜底）合并去重，
  最多 `memoryEpisodicTopK` 条；无关键词不注入。
- **来源/时间标注**：每条注入行形如
  `- id=mem-… layer=profile key=identity source=cli updatedAt=2026-12-23T…: <正文>`（可选 `provenance=…`）；
  单行超预算时按剩余字符截断并加 `…`，绝不越过总预算。无命中时不输出空标题。
- **接口兼容**：`build_system_prompt(bot, cfg, now)` 旧签名保留（等价无 DB 分层注入、仅读 `MEMORY.md`）；
  `build_context_with_prompt(...)` / `build_system_prompt_with_memory_and_summary(...)` 供 agent 唤醒使用
  并把唤醒文本作为 `prompt_hint`；已忘记（`deleted_at` 非空）的记忆不参与注入。

### 13.3 写入确认（`memory_add` / `memory_forget`）

- 仅当 `tools.memory.enabled=true` 且 `write != deny` 时，`tool_specs(policy)` 才暴露这两个工具；
  执行入口 `tools::run_tool_with_memory(policy, name, args, env)` 每次调用**二次校验**策略（防模型伪造名字）。
- `write=ask`（默认）：必须经 `node/permission.rs` 的浏览器确认门——agent 把 memory 工具调用交给
  `PermissionGate::authorize_ask(...)`（强制走浏览器 `permission.request` 确认，不经节点侧白名单直通），
  用户批准后才落库；被拒/超时/无确认通道（如未连 v2-node 或本地 `--v2-selftest`）一律**不写入**，工具结果返回中文说明。
  确认请求里的 `args` 摘要只保留 `layer/key` 或 `id`/`layer+key`，**不发送记忆正文**（由 `permission_argv` 生成）。
- `write=allow`：无需确认直接落库（只对可信 bot 开启）。
- `write=deny`：不暴露工具；伪造调用返回 `tool memory_add is disabled (tools.memory.write=deny)`。
- 落库来源：agent 写入记为 `source=agent`（可带 `provenance`）；`memory_forget` 按 `id` 或 `layer+key` 软删，
  删除后立即不再注入。

### 13.4 CLI 与状态摘要（只新增键，不改既有键语义）

```bash
# 只读：库不存在输出 0 且不建库；schema 低于 v10 时按全 0 输出（不迁移）
autoai-runtime --v2-memory stats --config ~/.config/autobot/v2.json
autoai-runtime --v2-memory stats --json --config ~/.config/autobot/v2.json
```

- `--v2-memory stats --json` 键：`schemaVersion`、`budgetChars`、`profileMaxChars`、`projectsMaxChars`、
  `episodicMaxChars`、`projectsTopK`、`episodicTopK`、`toolsEnabled`、`writePolicy`、
  `layers{profile,projects,episodic}`、`total`、`totalChars`
  （`layers` 只数活记忆；不输出正文）。文本输出含 `budgetChars=…`、`layers: profile=… projects=… episodic=…`、`writePolicy=…`。
- `--v2-status` 新增 `memory{…同上 stats 键（不含 schemaVersion）}` 与文本行
  `memory: budgetChars=… profileMaxChars=… … toolsEnabled=… writePolicy=…`、`layers: profile=… projects=… episodic=… total=…`；
  既有 `schemaVersion/dbPath/counts/bots/outboxByStatus/recentWakeRuns/llm/node` 语义不变。
  注意 `--v2-status` 的 `schemaVersion` 仍是顶层 DB schema 版本；`--v2-memory stats` 的 `schemaVersion` 在库不存在时为 0。

### 13.5 验收与回滚

- 集成测试：`apps/runtime/tests/v2bot_memory_context.rs`（全离线 mock LLM）覆盖
  `r1` 总预算上限与来源/时间标注、`r2` 三层策略（默认值/常驻/按需/top-k）、`r3` 忘记后不注入 + allow 往返、
  `r4` ask 无 gate 拒绝且不落库、`r5` ask + 真实 PermissionGate 的批准/拒绝/超时、`r6` deny/默认回退/clamp/非法值、
  `r7` `--v2-memory stats` 与 `--v2-status` 记忆摘要（含只读不建库）。
- 回滚：本轮只新增配置项与工具（默认关闭/ask）、新增 CLI 子命令与输出键，schema 仍为 v10 未变；
  关闭 `tools.memory.enabled` 即回到无记忆工具的旧行为，注入预算可通过 `memoryMaxChars` 调小或设 0 关闭。

## 14. 用量统计、费用估算与预算暂停（O6a / R14）

v2 runtime 在每次模型调用完成后，把响应里的 `usage` 记录到本地 SQLite 表 `llm_usage`
（schema v11 迁移新增，旧库升级后 `PRAGMA integrity_check=ok`）。

- **记录字段**：`bot_id`、`provider_id`（本地直配为空时记为 `local`）、`model`、`in_tokens`
  （`prompt_tokens`）、`out_tokens`（`completion_tokens`）、`cached_tokens`
  （`prompt_tokens_details.cached_tokens`，缺失按 0）、`est_cost_micro`（可为 NULL，见下）、
  `created_at`（Unix 秒）。响应缺 `usage` 时不写行。
- **字段容错**：`prompt_tokens`/`input_tokens`、`completion_tokens`/`output_tokens` 均识别；
  缺失或非数字按 0；`cached_tokens` 缺失按 0，不会超过 `in_tokens`。
- **费用只做 token 估算、不编造价格**：价格表默认**为空**。未配置价格时 `est_cost_micro` 存 NULL，
  输出标记「未配置价格」，只统计 token。配置了 `v2bot.pricing` 后，**新产生**的调用才写入估算费用
  （历史行仍为 NULL，`unpricedRows` 会如实计数）。
- **价格单位**：`pricing.<model>.{inPer1M, outPer1M, cachedPer1M}` 的单位是 **USD / 1M tokens**；
  `est_cost_micro` 以 **micro-USD** 存储。换算：`in_tokens` 中未命中缓存的 token 乘 `inPer1M`、
  命中缓存的 token 乘 `cachedPer1M`（省略 `cachedPer1M` 时沿用 `inPer1M`）、`out_tokens` 乘
  `outPer1M`，结果四舍五入到整数 micro-USD（例如 1M 输入 token × `inPer1M=2.0` = `2_000_000` micro-USD）。
  `cached_tokens` 是 `prompt_tokens` 的子集，不会重复计费。模型名大小写/空白按 trim 后精确匹配。
- **预算配置**（`v2bot.budget`，0 或缺省 = 不限制，负值 clamp 为 0，上限 `1_000_000_000_000_000`）：

  ```json
  {
    "v2bot": {
      "budget": {
        "dailyTokens": 200000,
        "monthlyTokens": 5000000,
        "dailyMicros": 500000,
        "monthlyMicros": 10000000
      },
      "pricing": {
        "gpt-4o-mini": { "inPer1M": 0.15, "outPer1M": 0.6, "cachedPer1M": 0.075 },
        "deepseek-chat": { "inPer1M": 0.27, "outPer1M": 1.1 }
      }
    }
  }
  ```

  - token 预算按 `in_tokens + out_tokens` 计（`cached_tokens` 不重复计）；费用预算按非 NULL 的
    `est_cost_micro` 汇总。
  - 日/月窗口按 `v2bot.tzOffsetMinutes` 固定时区偏移切分（默认 0=UTC），用 `>=` 判断超限。
  - **超限暂停**：唤醒在调用模型**之前**检查预算，超限时不调模型，`wake_runs.status` 记为 `paused`，
    `wake_runs.last_error` 写入可读中文原因（如「预算已用尽：今日 token 用量 … 已达每日上限 …」），
    日志 phase 为 `paused`，调度仍推进到下一个 cron 触发点。跨入下一日/下一月后窗口归零，
    下一次唤醒自动恢复（无需手工清状态）。
- **只读查询 CLI**：`autoai-runtime --v2-usage [--bot ID] [--json] [--day N|--month N] [--config PATH]`：
  - 默认窗口为当前自然月（按 `tzOffsetMinutes`）；`--day 0`=今天、`--day 1`=昨天；`--month 0`=本月、
    `--month 1`=上月；`--day` 与 `--month` 不能同时使用。
  - 只读打开本地库（`SQLITE_OPEN_READ_ONLY` + `query_only`），**不建库、不迁移、不取锁**；
    DB 不存在或 `:memory:` 时输出空摘要（`schemaVersion=0`）退出 0；DB schema 过旧时提示迁移并退出 1；
    参数/配置错误（缺 `v2bot` 段、`--day` 非数字等）中文报错退出 2。
  - 输出：`totals`（rows / inTokens / outTokens / cachedTokens / totalTokens / estCostMicro /
    unpricedRows）、`byBot`（含 `budget`：日/月 token 与费用上限、今日/本月已用及使用率百分比，
    上限为 0 时百分比为 `null`）、`byModel`；`pricing.configured/models/unit/note`。
  - 文本模式用 `--json` 切换机器可读格式；未配置价格时 `totals` 行显示「未配置价格」。

  ```bash
  autoai-runtime --v2-usage --config ~/.config/autobot/v2.json                 # 本月文本摘要
  autoai-runtime --v2-usage --day 0 --bot my-bot --json --config ~/.config/autobot/v2.json
  autoai-runtime --v2-usage --month 1 --json --config ~/.config/autobot/v2.json
  ```

## 15. exec 沙箱三选与审批 UI 强化（O5d / R20）

本章在 R14 占用 §14 后顺延为 **§15**（当前最大章节号 +1，不与既有章节重号）。runtime 侧为 `exec`
增加可选沙箱与只读探测降级，审批 UI 强化工具名、脱敏摘要、风险级别与状态展示；**不改
`node.permissionPolicy` 默认值（仍 `deny`）**，不改既有 JSON 键语义，只增键/增行。

### 15.1 配置与默认值

```json
"tools": {
  "exec": {
    "enabled": true,
    "allow": ["echo", "git"],
    "sandbox": { "mode": "auto", "allowUnsafe": false, "dockerImage": "debian:stable-slim" }
  }
}
```

| 键 | 默认 | 说明 |
|---|---|---|
| `tools.exec.sandbox.mode` | `"off"` | `off` / `auto` / `bwrap` / `landlock` / `docker`（大小写不敏感、去空白；非法值中文配置错误） |
| `tools.exec.sandbox.allowUnsafe` | `false` | 请求的沙箱不可用时是否显式允许降级为无沙箱执行 |
| `tools.exec.sandbox.dockerImage` | `"debian:stable-slim"` | `mode=docker` 时使用的镜像；仅执行时才由 Docker 拉取，探测阶段绝不拉取 |

默认 `off` 的理由：保持已发布 v0.2.x/v2 行为不变，升级不悄悄改变既有部署的执行路径；需要隔离的用户显式开启。

### 15.2 探测矩阵与优先级

启动与每次 exec 前调用同一纯逻辑 `probe`（只读：查 `PATH` 可执行文件、读 `/proc/sys/kernel/unprivileged_userns_clone`
与 `/proc/sys/user/max_user_namespaces`、调用 `landlock_create_ruleset(NULL,0,LANDLOCK_CREATE_RULESET_VERSION)`、stat
`/var/run/docker.sock` 或 `DOCKER_HOST`；**不执行 bwrap/docker、不拉镜像、不启动容器、不改宿主**）：

| 顺序 | 沙箱 | 可用判据 | 隔离能力 | 启动形态 |
|---|---|---|---|---|
| 1 | `bwrap` | 找到 `bwrap` 且非特权 user namespace 可用 | 根只读、仅 workspace 可写、`--unshare-net` 断网、`--die-with-parent` | `bwrap --die-with-parent --unshare-net --ro-bind / / --dev /dev --proc /proc --bind ws ws --chdir cwd --setenv PATH … -- argv…` |
| 2 | `landlock` | Linux x86_64/aarch64 且 Landlock ABI ≥ 1（本机实测 ABI v4） | 只限制写类访问（写/创建/删除/改名/截断按 ABI 逐项加入规则）；保留进程其余权限 | `pre_exec` 内 `landlock_restrict_self`，随后直接启动 `argv` |
| 3 | `docker` | 找到 `docker` CLI 且守护进程可达 | `--network none --read-only --tmpfs /tmp:rw,noexec,nosuid --cap-drop ALL --security-opt no-new-privileges -v ws:ws` | `docker run --rm --network none --read-only … --entrypoint argv[0] image argv[1..]` |

`auto` 按上表顺序取第一个可用者；显式 `bwrap`/`landlock`/`docker` 只使用指定者，不自动换别的沙箱。

### 15.3 降级与拒绝语义（绝不静默）

| 配置 | 探测结果 | 结果 | `degraded` | `refused` | 提示 |
|---|---|---|---|---|---|
| `off` | — | 按旧行为无沙箱执行 | `false` | `false` | 无 warning（audit 仍 WARN 提示无沙箱） |
| `auto` / 显式 | 可用 | 用该沙箱执行 | `false` | `false` | 无 |
| `auto` / 显式 | 不可用，`allowUnsafe=false` | **拒绝 exec**（工具返回中文错误 `exec 沙箱不可用：…已拒绝 exec（不静默降级）…`，不执行命令） | `false` | `true` | `warning` 中文原因；doctor/audit 详情带拒绝原因 |
| `auto` / 显式 | 不可用，`allowUnsafe=true` | 降级为无沙箱执行并**每次在结果 `sandbox.warning` 返回中文告警** | `true` | `false` | `warning` 含「已按 … allowUnsafe=true 降级为无沙箱执行」 |

超时 kill 与 stdout/stderr 各 64 KB 截断语义不变；`exec` 结果 JSON 新增 `sandbox` 对象，既有
`exitCode/stdout/stderr/stdoutTruncated/stderrTruncated` 键不变；`sandbox` 为 `{mode, effective, degraded, warning}`。

### 15.4 三个命令的只增键

- `--v2-status --json` 新增 `execSandbox`：`{mode, effective, degraded, refused, warning, allowUnsafe, dockerImage, probe:{bwrap:{available,detail},landlock:{…},docker:{…}}}`；文本模式增一行 `execSandbox: …`。
- `--v2-doctor` 新增第九项 `sandbox`（exec 关闭 PASS；启用但不可用/降级/无沙箱 FAIL 并带中文告警）。
- `--v2-security-audit` 新增第八项 `execSandbox`（见 §8.1）；`--v2-check-config` 增两行 `tools.exec.sandbox.mode=…` 与 `sandbox.probe: bwrap=… landlock=… docker=…`，`exec.enabled=true` 时按裁决追加 `WARNING:`/`NOTE:`。

### 15.5 审批 UI 强化

- 工具名：标题显示本地化工具标签 + 原始 `toolName` 代码样式。
- 参数摘要：`redactPermissionSummary` 对 `sk-…`/`Bearer …`/`enc:v1:…`/PEM/`ghp_`/`github_pat_`/JWT 等打码为「已脱敏」；敏感键名整值隐藏；`memory_add`/`memory_forget` 隐藏 `content/text/body/memory/note/…`（**绝不展示记忆正文**）；执行类展示 `$ argv…`；最长 600 字符（exec 800）截断加 `…`。
- 风险级别：高风险（exec/bash/shell/terminal/…）、中风险（写文件、记忆写入/忘记）、低风险（读类/描述）；配中文解释文案。
- 状态与按钮：`等待确认 / 已允许 / 已拒绝 / 已超时`，落定后两个按钮禁用并标 `aria-disabled`；倒计时 `剩余 45 秒` 每秒刷新；首次点击后 `submitting` 拦截重复提交；到时限按拒绝处理且只关闭弹窗不回传应答；容器带 `role="dialog" aria-modal="true" aria-labelledby aria-describedby`，状态行 `role="status" aria-live="polite"`，风险 `role="note"`。
- 前端测试：`permissionApproval.test.ts`（17 测）+ `HostPermissionDialog.test.ts`（4 个 SSR 测）。

### 15.6 验收与回滚

- runtime 集成测试 `apps/runtime/tests/v2bot_sandbox.rs`：s1 探测矩阵/优先级、s2 auto 降级/拒绝、s3 显式模式、s4 argv 构造、s5 仅 Landlock 降级计划、s6 配置解析、s7 宿主只读稳定探测、s8 真实 Landlock 子进程（tmp 内外写对比）、s9 exec_tool 拒绝/降级端到端、s10 三命令 CLI 输出。
- 回滚：把 `tools.exec.sandbox.mode` 设回 `off`（默认）即恢复旧行为；`permissionPolicy` 默认值未被修改；schema 仍为 v11，未升版本号、未打 tag。
## 16. 签名 webhook 与唤醒控制（O4a / R10）

网关侧 `WS_V2_WEBHOOK=1` 开启签名 webhook（`POST /api/v2/webhooks/{botId}`，HMAC-SHA256 +
±300s 时间戳窗口 + 幂等键 + 重放拒绝 + 每 bot 限流），以及 `POST /api/v2/webhook-hooks`（建/轮换
secret，明文只返回一次）、`GET/PATCH /api/v2/webhook-hooks/{botId}`、`POST /api/v2/webhook-deliveries/flush`、
`POST /api/v2/wake-controls`；完整签名算法、请求头、错误码与 `wake.control` 帧见
[`docs/v2.md`(v2.md) §30。runtime 本地 schema v12 新增 `wake_runs.event_id/rerun_of/trigger_text`、
`wake_queue` 与 `bot_pauses`，CLI 见上方命令速查；暂停中的 bot 收到事件只入队，`--v2-resume` 后由
`--v2-wake-once` 或 daemon 的队列 drain 执行，重跑通过 `--v2-rerun --wake-id` 入队。

## 17. 任务历史与失败通知（O4b / R11）

- **用途**：Web 侧栏「任务历史」查看某个助手的唤醒记录、事件队列与暂停状态，并在失败时弹 Toast；
  查询走网关 live-only 代理（`docs/v2.md` §31），不改 PG 表，也不需要新环境变量/开关（复用 `WS_V2_NODE=1`）。
- **入口**：`/tasks`（`/tasks?run=<wakeId>` 直接定位）；页面按「节点 + 助手」查询。
- **接口自检**（登录态 Cookie）：
  ```bash
  curl -sS -b cookie.txt \
    'http://127.0.0.1:18080/api/runtime/nodes/<nodeRef>/wake-history?botId=<botId>&status=failed&limit=50' \
    | python3 -m json.tool
  ```
  期望 `ok=true`，`data.runs/queue/counts` 为数组/对象；`paused` 反映 `bot_pauses`。
- **失败对照表**：

  | 状态码 | 含义 | 处理 |
  |---|---|---|
  | 401 | 未登录 | 重新登录后重试 |
  | 403 | runtime 判定 `forbidden`（助手非 `gateway` 来源或 `owner_node_id` 不匹配） | 在节点页重新分配助手或核对来源后重试 |
  | 404 | 节点不属于当前用户 / 助手不存在 | 核对账号；在节点页改派后刷新 |
  | 409 | 助手存在但未分配给该节点 | 在节点页把助手分配给该节点后刷新 |
  | 503 | 节点离线 | 确认设备上的 AutoAI runtime 已启动并在线 |
  | 504 | runtime 未在 8 秒内回帧（含旧 runtime 不识别新帧） | 升级 runtime 后重试；持续超时查该机 runtime 日志 |
  | 400 | `status`/`queueStatus`/`limit` 非法 | 按 `running\|ok\|failed\|cancelled`、`pending\|paused\|consumed\|done\|failed`、1–200 传参 |
  | 502 | runtime 内部错误 | 查 runtime 日志 `wake.history` 相关行后重试 |

- **暂停 / 恢复 / 重跑**：页面按钮经 `POST /api/v2/wake-controls` 下发 `wake.control`；重跑使用
  `{botId, action:"rerun", wakeId}`，runtime 按原 `trigger_text` 入队（`rerun_of=原 wakeId`），可在「事件队列」
  看到 `trigger=rerun` 的记录。暂停中的助手重跑只排队，恢复后 drain 执行。
- **失败通知**：Web 登录后每 60 秒轮询在线节点（首轮 15 秒），同一 run 只弹一次；已见集合存在浏览器
  `localStorage` 的 `autobot.taskFailures.seen`（保留 200 条）。排障时可清空：
  ```js
  localStorage.removeItem('autobot.taskFailures.seen')
  ```
  IM 通知依赖 R12 / O2，本切片未实现。
- **验证命令**：
  ```bash
  cd apps/server && go test ./internal/nodes -run 'WakeHistory' -count=1
  cd apps/runtime && cargo test --features headless,v2-bot --test v2bot_wake_history
  bun test apps/web/src/features/tasks
  ```

## 18. 多 bot 并发与单轮预算（R25）

多个 bot 在同一条 cron 时刻一起到点时，调度器默认**串行**执行（`daemon.concurrency=1`）。
`concurrency>1` 时按 worker 数并发处理到期 bot，每个 worker 各自打开独立的 SQLite 连接
（WAL + `busy_timeout=5000ms`，写冲突由 SQLite 自身排队，不共享单连接）。
单轮墙钟预算 `daemon.turnBudgetSec` 用于给「一个慢任务拖住后面的 bot」兜底。

### 18.1 配置项与默认值

| 键 | 默认 | 取值 | 说明 |
|---|---|---|---|
| `v2bot.daemon.concurrency` | `1`（串行） | clamp `1..=4` | 到期 bot 的并发 worker 数；`1` 或 `:memory:` 库走原串行路径（行为与之前完全一致） |
| `v2bot.daemon.turnBudgetSec` | `0`（不限） | clamp `0..=3600` | 单次唤醒的墙钟预算（秒）；`0` 关闭；`>0` 时超时中止该次唤醒 |

- 两个默认值都保持旧行为：不加配置时与 R24 及之前完全一致。
- `--v2-status` 文本输出新增 `daemon: concurrency=<N> turnBudgetSec=<N>`；`--json` 新增
  `"daemon": {"concurrency": N, "turnBudgetSec": N}`（旧键不重命名）。
- `--v2-check-config` 摘要里也会打印 `concurrency=` / `turnBudgetSec=`。

### 18.2 为什么默认仍是串行（concurrency=1）

- **行为兼容**：预发布阶段不通过默认值改变已有用户的唤醒顺序与同时打模型的并发度。
- **SQLite 单写者**：并发 worker 的写（messages / llm_usage / wake_runs / outbox）仍要排队，
  并发收益只来自「多轮 LLM 网络等待重叠」，不是写吞吐。
- **可解释**：默认串行时「第 k 个 bot 晚 (k-1)×单轮时长」是可预测的；需要更快时再显式开启。

### 18.3 何时开启并发

- 到期 bot 数 ≥ 2，且单轮主要耗时在模型网络往返（不是本地工具/写库）。
- 机器核数足够（每个 worker 一条线程 + 一个 curl 子进程），且模型服务端允许突发并发。
- 打开后建议同时看 `--v2-doctor` 与日志里有没有 `database is locked`；SQLite 写冲突已由
  `busy_timeout=5000ms` 排队，若持续出现说明写事务过长，应降回 `concurrency=1` 排查。

### 18.4 单轮预算（turnBudgetSec）语义

- 预算按**单次唤醒**计墙钟；超时后通过协作取消位在当前 turn/tool 边界中止，不会 panic，
  不影响其它 bot 的唤醒。
- 进行中的单次 LLM `curl` 调用仍受 `v2bot.llm.timeoutSec` 约束；预算到点在当前调用结束后生效，
  因此实际耗时 = `turnBudgetSec` + 至多一个 `llm.timeoutSec` 的量级。
- 超时的唤醒记 `wake_runs.status=budget`、`last_error` 以 `budget:` 开头
  （`budget: 单轮超过 turnBudgetSec=N（elapsed=Mms），已中止并继续下一个 bot`），并照常推进到下一周期。
- `--v2-status --json` 的 `recentWakeRuns[].status` 会直接显示 `budget`。

### 18.5 压测口径（`scripts/v2-concurrency-bench.sh`）

脚本在完全隔离的临时目录里：起 loopback mock LLM（127.0.0.1 随机端口，每请求固定延迟 300ms），
每个场景各自的临时 SQLite 与 workspace；只跑两次 `--v2-wake-once`（每次先把临时库里 bots 的
`next_wake_at` 拨到当前时间），不碰宿主库/网关：

```bash
bash scripts/v2-concurrency-bench.sh                    # stdout 一行 JSON
V2_BENCH_BOTS=4 V2_BENCH_DELAY_MS=300 V2_BENCH_TICKS=2 bash scripts/v2-concurrency-bench.sh
```

输出字段：`bots/ticks/delayMs`、`serialMs/concurrent2Ms/concurrent4Ms`（两 tick 总墙钟）、
各场景 `tickMs`、`fail`（非 ok 的 wake_runs 总数）、`lockedErrors`（`last_error` 含
`database is locked` 的条数）、`integrity`（`PRAGMA integrity_check`）、`mockHits`（mock 收到
的模型请求数，应 ≥ bots×ticks×3）、`perBotRuns`（串行场景每个 bot 的唤醒次数）。任一失败
（fail>0 / locked / integrity 非 ok / 孤立性不成立）退出码非 0。

### 18.6 R25 实测（32 核 Linux 云桌面，4 bot × 2 tick × 300ms mock）

`cargo test --features headless,v2-bot --test v2bot_concurrency -- --nocapture`（同机连跑 4 次）：

| 指标 | 实测 |
|---|---|
| 单 bot 1 tick（含 1 轮 300ms mock） | ~765–804 ms |
| 4 bot 串行（concurrency=1） | ~3071–4181 ms（≈ 单 bot 的 4.0–5.2×） |
| 4 bot 并发 concurrency=2 | ~1673–1681 ms（≈ 串行的 0.40–0.55×） |
| 4 bot 并发 concurrency=4 | ~1012–1056 ms（≈ 串行的 0.24–0.34×） |

`scripts/v2-concurrency-bench.sh` 同机一次实测：

```json
{"bots":4,"ticks":2,"delayMs":300,"serialMs":3245,"concurrent2Ms":1931,"concurrent4Ms":1275,"serialTickMs":[1575,1543],"concurrent2TickMs":[901,895],"concurrent4TickMs":[606,527],"c2OverSerial":0.595,"c4OverSerial":0.393,"fail":0,"lockedErrors":0,"integrity":"ok","mockHits":24,"perBotRuns":{"b0":2,"b1":2,"b2":2,"b3":2},"isolated":true,"expectedRunsPerScenario":8}
```

复跑一次（同机、同参数，见证据 `concurrency-bench.json`）：

```json
{"bots":4,"ticks":2,"delayMs":300,"serialMs":3286,"concurrent2Ms":2322,"concurrent4Ms":1806,"serialTickMs":[1608,1560],"concurrent2TickMs":[1049,870],"concurrent4TickMs":[596,1081],"c2OverSerial":0.707,"c4OverSerial":0.55,"fail":0,"lockedErrors":0,"integrity":"ok","mockHits":24,"perBotRuns":{"b0":2,"b1":2,"b2":2,"b3":2},"isolated":true,"expectedRunsPerScenario":8}
```

两次运行都满足 `fail=0 / lockedErrors=0 / integrity=ok / isolated=true`；并发收益随宿主负载波动
（c2 0.60–0.71× 串行，c4 0.39–0.55× 串行），以趋势看收益即可。

> 口径说明：mock 延迟是固定 sleep，所以并发收益接近理论上限（2 并发≈0.5×、4 并发≈0.25×）；
> 真实模型延迟有抖动、且 SQLite 写仍串行，实际收益会低于上表。上表用于回答「串行会被拖慢多少」，
> 不是任何线上环境的 SLA 承诺。

## 19. MEMORY.md 读写闭环与只读 file CLI（R32）

R32 为工作区记忆文件（`v2bot.memoryFile`，默认 `MEMORY.md`，相对 `workspaceRoot`）补上受控追加工具
`memory_append` 与只读 CLI `--v2-memory file`。与 `docs/v2.md` §32 对应；不升 schema（仍为 12）、
不改 `memories` 三层表语义、不改默认工具清单、不打 tag/不升版本号。

### 19.1 工具 `memory_append`

| 项 | 说明 |
|---|---|
| 暴露条件 | `v2bot.tools.memory.enabled=true` 且 `write != deny`（与 `memory_add/forget` 相同）；默认 false 时工具清单不变 |
| 参数 | `content`（必填非空纯文本）；无 `path`，目标固定为配置的 `memoryFile` |
| 写入语义 | 保留旧内容；旧内容末尾无换行时补 `\n`；追加 `content.trim_end()` + `\n`；同目录临时文件 + `rename` 原子写 |
| 上限 | 单次 `content` 字节数 ≤ `tools.maxWriteBytes`；写入后总字节 ≤ `tools.maxWriteBytes`（默认 256 KB） |
| 路径安全 | 拒绝绝对路径、`..`、父链 symlink 逃逸与工作区外路径；拒绝目标 symlink 与目录；父目录不存在报错且不创建 |
| 确认 | `write=ask`（默认）走 `node/permission.rs` 的 `authorize_ask` 浏览器确认门；未获批/拒绝/超时/无通道不写；`allow` 直接写；`deny` 隐藏且伪造调用拒绝 |
| 隐私 | 确认请求摘要只带固定标签 `memoryFile`，不发送记忆正文；工具结果只回传路径与总字节数 |

### 19.2 只读 CLI `--v2-memory file`

```bash
autoai-runtime --v2-memory file --config ~/.config/autobot/v2.json
autoai-runtime --v2-memory file --json --config ~/.config/autobot/v2.json
```

- 只读：不打开/不建本地库、不写文件；配置缺失、坏 JSON、`memoryFile` 越界、目标 symlink 或目录 → 中文错误
  `exit 2`；文件不存在 → `exit 0` 且 `exists=false`。
- JSON 键：`memoryFile`、`path`、`exists`、`bytes`、`lines`、`chars`、`budgetChars`、`truncated`、
  `appendToolEnabled`、`writePolicy`；文本输出一行同名 `key=value`。
- `budgetChars` = `v2bot.context.memoryMaxChars`（默认 4000）；`truncated` = `chars > budgetChars`。
- 既有动作词 `list|search|add|forget|export|stats` 与无动作词 `exit 2` 行为不变；`file` 为新增只读动作词。

### 19.3 `--v2-check-config` 新增行

原有输出行不变，末尾追加一行（只读）：

```
memory.file=<memoryFile> path=<绝对路径> exists=<bool> bytes=<n> lines=<n> budgetChars=<n> truncated=<bool> appendToolEnabled=<bool> writePolicy=<ask|allow|deny>
```

配置有误（如 `memoryFile` 越界）时该行输出 `memory.file=<memoryFile> error=<原因> …`，不改变既有退出码语义。

### 19.4 验收与回滚

- 测试：`apps/runtime/tests/v2bot_memory_file.rs`（F1 注入/截断/状态、F2 工具策略与追加/上限/原子写、
  F3 路径越界与 symlink、F4 CLI 只读/缺文件/坏配置、F5 mock LLM 写入后下一轮读回）。
- 回滚：`tools.memory.enabled` 默认 false，不配置即无 `memory_append`；`--v2-memory file` 纯只读；
  删除 `MEMORY.md` 或将其移出 workspace 即回到无工作区记忆注入的旧行为。
