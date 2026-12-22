# autobot v2 老数据迁移：PostgreSQL → runtime 本地 SQLite（M5.5 / S7）

> 适用于 `v2` 分支、`v2-bot` feature 构建的 runtime。迁移是**一次性**的：从旧网关的 PostgreSQL
> 只读导出 bot / 会话 / 会话事件，导入 runtime 本地 SQLite，然后切节点开关。**不做双写**
> （S7-D2），迁移后新产生的数据只写本地库；旧 PG 保持只读，需要回退时切开关即可。

## 1. 迁移范围（S7-D1）

| 导出 | 不导出 |
|---|---|
| `agent.bots` → 本地 `bots`（`paused` → `enabled=false`） | 插件凭据、IM / 渠道配置（仍由网关按 D2 加密下发） |
| `agent.sessions`（`bot_id` 非空且 bot 存在）→ 本地 `sessions` | 用户账号、权限、审计（仍留在网关侧） |
| `agent.session_events` → 本地 `synced_events` + `messages` | `v2_node_events` 之外的网关内部表 |

事件到消息的映射与实时同步（`sync.pull`）口径完全一致：只有
`eventType=item.completed` 且 `data.message.role` 为 `user` / `assistant` 的事件才落成一条
`messages` 记录，其余事件（`item.started`、工具调用等）只进 `synced_events`，用于事件幂等与
后续 `sync.pull` 的游标衔接。

## 2. 迁移前后检查清单

迁移前：

1. `autoai-runtime --v2-status --json --config <cfg>` 可读（DB 不存在时返回 `schemaVersion=0`，正常）；
2. `autoai-runtime --v2-doctor --config <cfg>` 的 `config` / `db` / `workspace` 三项 PASS；
3. 旧网关仍在服务（`/healthz` 200），且已确认 **没有正在进行中的 bot 唤醒**（避免导出后又产生新事件）；
4. 导出目标磁盘留足空间：实测 50 万事件约 146 MB（见 §8），按 `事件数 × 约 290 B` 估算；
5. 记录导出源库的 `bots / sessions / events` 计数，作为导入后的比对基准。

迁移后：

1. `--v2-import` 报告的 `bots / sessions / events / messages` 与源端一致，`integrity=ok`；
2. `PRAGMA integrity_check` 返回 `ok`；
3. 至少抽查一个会话的 `/api/sessions/replay`，历史消息与本地库逐条一致；
4. `--v2-doctor` 全 PASS（含凭据到期、outbox 积压）；
5. 观察 24 小时 `phase=wake` 日志无 `ERROR`。

## 3. 导出：`scripts/v2-export-from-pg.sh`

```bash
bash scripts/v2-export-from-pg.sh \
  --dsn "postgres://user:pass@db-host:5432/agent?sslmode=disable" \
  --out /secure/path/export.jsonl \
  [--bot <bot-id>]      # 只导出单个 bot（分批迁移用）
```

- **只读**：整个导出在 `BEGIN; SET TRANSACTION READ ONLY; … COMMIT;` 内完成，不建表、不写 PG；
  另外 `SET LOCAL jit = off`，避免部分发行版缺 `llvmjit.so` 时 COPY 中途报错。
- **输出**：JSONL，每行一个对象，三种 `kind`：
  - `{"kind":"bot","botId","name","enabled","source","configVersion","wakeText","wakeCron","nextWakeAt","model","updatedAt"}`
  - `{"kind":"session","sessionId","botId","title","titleSource","sessionKind","createdAt","updatedAt","lastTurnAt"}`
  - `{"kind":"event","eventId","sessionId","botId","eventType","botSeq","createdAt","payload"}`
- **时间**：统一转成 UTC epoch 秒（本地库口径）；`eventId` 去掉 `v2:` 投影前缀，保证与后续
  `sync.pull` 的 `event_id` 幂等。
- **汇总**：成功后写 `<out>.summary.json`
  （`{bots,sessions,events,invalid,lines,fileBytes,elapsedMs,source,readOnly}`）；文件名与权限
  `0600`（含会话文本）。任何一行非法 JSON 直接失败并保留临时文件供排查。
- 脚本不打印 DSN 密码；建议用只读账号导出。

## 4. 导入：`autoai-runtime --v2-import`

```bash
# 先空跑：只解析和校验，不创建、不写入本地库
autoai-runtime --v2-import --from /secure/path/export.jsonl --dry-run --config <cfg>

# 真正导入
autoai-runtime --v2-import --from /secure/path/export.jsonl --config <cfg>

# 单 bot 增量（配合 --bot 导出）
autoai-runtime --v2-import --from /secure/path/bot-42.jsonl --bot 42 --config <cfg>
```

语义：

- **单事务**：所有写入在一个 `BEGIN IMMEDIATE` 事务内，失败整体回滚，不会留下半截数据；
- **幂等**：事件以 `event_id` 去重（`(session_id, event_id)` 唯一），重复导入同一文件时
  `events=0 / skippedEvents=<全部>`、`messages=0`，可直接用于「导入中断后重跑」；
- **分批写入**：消息按 500 行一批刷库，事件按导入顺序推进游标，每 1000 行打印一次进度；
- **超长消息**：单条 `content` 超过 1 MB 时截断并追加 `…[v2-import 已截断]`，报告
  `truncatedMessages` 计数（不静默丢数据）；
- **中文错误**：文件不存在、行 JSON 非法、必填字段缺失等一次性错误都以中文说明行号后退出（非 0）。

报告（stdout 一行）：

```
import: dryRun=false lines=511000 filtered=0 bots=1000 sessions=10000 events=500000 \
skippedEvents=0 messages=250000 truncatedMessages=0 integrity=ok
```

| 字段 | 含义 |
|---|---|
| `lines` | 读取的 JSONL 行数 |
| `filtered` | 因 `--bot` 过滤而跳过的记录数 |
| `bots/sessions/events` | 本次真正写入（或 dry-run 校验通过）的记录数 |
| `skippedEvents` | 已存在（幂等跳过）的事件数 |
| `messages` | 本次新写入的消息数 |
| `truncatedMessages` | 被截断的超长消息数 |
| `eventTypes` | 事件类型分布（迁移前后可比对） |
| `integrity` | 导入结束时 `PRAGMA integrity_check` 的结果 |

## 5. 校验

```bash
autoai-runtime --v2-status --json --config <cfg>     # counts.bots/sessions/messages
sqlite3 <dbPath> "PRAGMA integrity_check;"
curl -s -b cookie.jar "http://<gateway>/api/sessions/replay?sessionId=<sid>&compact=0"
```

`--v2-status` 的 `counts` 与导出 `summary.json` 对照；`/api/sessions/replay` 返回的
`data.envelopes` 中每条 `item.completed` 消息都应能在本地 `messages` 找到同一条内容。

## 6. 切换与回滚（S7-D2：无双写）

- **切换**：导入并校验通过后，把 runtime 的节点连上网关
  （`v2bot.node.enabled=true` + `tokenFile`），网关侧 `WS_V2_NODE=1` 打开 `/ws/v2/node`；
  旧的浏览器 / 渠道请求由网关路由到节点。
- **回滚**：网关侧把 `WS_V2_NODE=0`（`/ws/v2/node` 返回 404，浏览器与本地登录不受影响），
  runtime 侧停止 `--v2-node` / `--v2-daemon` 即可。本地 SQLite 保留，可以修好后再切回来；
  因为迁移是只读导出 + 一次性导入，PG 侧数据从未被改写，回退不需要回灌。
- **注意**：迁移完成后旧会话不会自动继续在旧链路上执行；双写阶段不存在，这是 alpha 期的
  明确取舍（S7-D2），因此切换窗口应选在没有 bot 唤醒的时间段。

## 7. 规模与分批（S7-D3）

- 单 bot 事件量 ≤ 100 万时，一次性全量导入即可（默认参数下实测 50 万事件 ≈ 90s，见 §8）；
- 超过 100 万事件，或单库事件总量超过约 200 万时，用 `--bot` 分批：
  逐个 bot 导出 `--out bot-<id>.jsonl` 再逐个 `--v2-import --from … --bot <id>`；
  每批都可独立幂等重跑，失败只影响该 bot；
- 导入过程长时间占用单事务，期间不要并发跑 `--v2-daemon`（会等锁）；
  需要边导边跑时按 bot 分批并让 daemon 在批次间隙启动。

## 8. 实测 RTO（2026-12-22，`scripts/v2-migration-drill.sh` 隔离环境）

演练环境：Ubuntu 云桌面（62 GB 内存），隔离 PG 14（`127.0.0.1:15441`）+ 临时网关
（`127.0.0.1:18087`），runtime 用 **debug（未优化）** 构建 —— release 构建应更快。

| 阶段 | 数据量 | 耗时 |
|---|---|---|
| 合成数据（PG 侧写入） | 1000 bots / 10000 sessions / 500000 events | 24,446 ms |
| 只读导出 → JSONL | 511,000 行 / 146,277,292 B | 12,308 ms |
| `--v2-import`（单事务，250,000 条消息） | 500,000 events | 90,583 ms（≈90.6s） |
| 导出 → 回连可回放（含网关启动 + 节点上线轮询） | — | 178,297 ms |

结论：**50 万事件 / 25 万消息 ≈ 12 秒导出 + 90.6 秒导入**（导出到回连约 3 分钟 = 178,297 ms），
可以按「单 bot ≤100 万事件一次导入」的口径排维护窗口；更大规模按 §7 分批。

## 9. 常见错误

| 现象 | 原因 | 处理 |
|---|---|---|
| `v2-import: 文件不存在: …` | 路径错或权限不足 | 用绝对路径，确认运行用户可读 |
| `v2-import: 第 N 行不是合法 JSON` | JSONL 被截断/手工编辑 | 重新导出；临时文件保留在 `<out>.tmp.*` 供比对 |
| `v2-import: 第 N 行缺少 kind` | 混入了非本脚本输出的行 | 只导入 `v2-export-from-pg.sh` 的产物 |
| 导入报 `database is locked` | 同库有 daemon / 另一导入在跑 | 先停 `--v2-daemon`，或改为按 bot 分批 |
| 导出报 `could not load library … llvmjit.so` | PG 启用了 JIT 但缺依赖 | 脚本已 `SET LOCAL jit = off`；自定义导出请同样关闭 |
| `messages` 少于预期 | 源端多为 `item.started` 或非 user/assistant 角色 | 比对报告里的 `eventTypes` 分布，属正常口径 |
| `--v2-status` 的 `schemaVersion` 低于 9 | 本地库是旧 schema | 先让 runtime 正常启动一次完成迁移，再导入 |

## 10. 演练脚本

`scripts/v2-migration-drill.sh` 在一台机器上复现整条链路（隔离 PG → 合成数据 → 导出 → 导入 →
校验 → 临时网关回连 + `/api/sessions/replay` 连续性 → RTO 记录）：

```bash
bash scripts/v2-migration-drill.sh                       # 默认 1000/10000/500000
bash scripts/v2-migration-drill.sh --bots 20 --sessions 60 --events 2000   # 冒烟
bash scripts/v2-migration-drill.sh --rollback            # 回滚演练（WS_V2_NODE=0）
```

隔离保证：独立 PG（端口 15441，数据目录 `/tmp/vm55-pgdata`）、临时网关端口 18087，
结束时停进程并清理数据目录（`DRILL_KEEP=1` 保留）；脚本从不连接宿主机 DB / 线上网关。
产物写到 `DRILL_EVIDENCE_DIR`（默认 `/tmp/vm55-drill-evidence-<run>`）：
`drill.log`、`export-summary.json`、`import.txt`、`import-rerun.txt`、`status.json`、
`replay.json`、`rto.json`。
