# autobot v2 运维与诊断（M2.6）

> 适用于 `v2` 分支、`v2-bot` feature 构建的 runtime。命令都不连接网关、不监听端口（D4），
> 也不读写 PostgreSQL；除 `--v2-daemon`/`--v2-selftest` 外都是只读/离线检查。

## 1. 常用命令速查

| 命令 | 用途 | 退出码 |
|---|---|---|
| `autoai-runtime --v2-status [--json] [--config PATH]` | 只读运行态摘要（DB/ bots / outbox / 最近唤醒 / 锁 / 配置摘要） | 0 可读；1 配置或 DB 错误 |
| `autoai-runtime --v2-doctor [--config PATH]` | 离线自检（配置、DB、workspace、curl、LLM、锁） | 0 全 PASS；1 有 FAIL |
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
