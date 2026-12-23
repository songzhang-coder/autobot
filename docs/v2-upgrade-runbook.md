# autobot v2 升级 Runbook：迁移、灰度与回滚（O8c / R18）

> 面向运维与自托管用户：把「v0.2.x 旧网关 + PostgreSQL」升级到 v2 的「网关调度 + runtime 本地 SQLite」
> 时该按什么顺序做、每一步用什么命令、看到什么算通过、出问题怎么退回去。
> 本文只做流程编排与判据汇总，细节口径分别以
> [v2-migration.md](v2-migration.md)（PG → runtime 迁移）、
> [v2-ops.md §9](v2-ops.md#9-备份与恢复演练r2--o8a)（备份与恢复演练）、
> [v2-ops.md §10](v2-ops.md#10-用户侧一键自检与告警模板o8b--r17)（一键自检）、
> [v2.md §23](v2.md#23-默认值翻转与灰度切换m56--s8)（灰度开关）为准。
>
> 约定：命令都在仓库根目录执行；`<cfg>` 指 runtime 的 v2 配置（含 `v2bot` 块），`<db>` 指本地 SQLite
> 路径（`v2bot.dbPath`）；**不要把 DSN 密码、token、`AUTOBOT_SECRET_KEY` 写进命令历史或日志**。

## 1. 适用前提与版本矩阵

### 1.1 四条升级路径

| 场景 | 起点 → 终点 | 是否动 PG | 数据迁移 | 主要开关 | 回退方式 |
|---|---|---|---|---|---|
| **v2.x 内部升级** | v2 预发布线上一个版本 → 下一个版本（如 `2.0.0-alpha.1` → `2.0.0-alpha.2`） | 网关启动自动跑只向前 PG 迁移 | 本地 SQLite 由 runtime 启动时按 `PRAGMA user_version` 顺序迁移（当前 `schemaVersion=12`） | 无新增开关；沿用现有 `WS_V2_NODE`/灰度值 | 回退二进制 + 升级前备份恢复（见 §5.5） |
| **从 v0.2.x 迁移到 v2** | 旧网关 + PG 旧数据 → v2 网关 + runtime 本地库 | 只读导出，**不改写 PG** | 一次性 `v2-export-from-pg.sh` → `--v2-import`（**不双写**，S7-D2） | `WS_V2_NODE=1` + `WS_BOT_HOST=runtime` + `WS_V2_GRAY_*` | 拨回 `WS_BOT_HOST=gateway`（本地库保留） |
| **灰度切换** | 部分 bot 走 v2 runtime → 全部 | 否 | 否 | `WS_V2_GRAY_PERCENT` / `WS_V2_GRAY_BOTS` / `WS_V2_GRAY_USERS` | 一键 `v2-gray-rollback.sh` |
| **回滚** | v2 执行后端 → 网关旧路径 | 否 | 不搬数据（S8-D3） | `WS_BOT_HOST=gateway` / `WS_V2_GRAY_PERCENT=0`；彻底关闭再加 `WS_V2_NODE=0` | — |

> **alpha.6 → alpha.7 实测（R31）**：两版本地库 `schemaVersion` 均为 **12**，旧库直启无需迁移、`counts` 不变，只替换二进制与同名 `.json` 即可。alpha.6 资产的 daemon 日志仍是旧口径（`dur_ms=0 rounds=0`），依赖日志排障/监控请换用 alpha.7 资产（`dur_ms`/`durMs` 为毫秒、`rounds` 为真实 LLM 请求轮次，见 `CHANGELOG-v2.md`）。

### 1.2 适用前提（逐项确认）

- 仓库在 `v2` 分支的已知提交：`git rev-parse HEAD` 与待升级版本一致；
- runtime 二进制带 `v2-bot` 与 `v2-node` feature：`autoai-runtime --help` 能看到
  `--v2-status`、`--v2-import`、`--v2-node`；`autoai-runtime --version` 打印版本号；
- 网关二进制用 `bun run build:server` 构建（会注入 `main.version`，`/api/runtime/version` 才有 `gatewayVersion`）；
- 旧网关仍在服务（`/healthz` 200），且升级窗口内**没有正在进行的 bot 唤醒**；
- 环境开关口径（与代码一致，见 [v2.md §23](v2.md#23-默认值翻转与灰度切换m56--s8)）：
  `WS_V2_NODE`（默认关，`1` 才注册 `/ws/v2/node`）、`WS_BOT_HOST`（默认 `gateway`，可设 `runtime`）、
  `WS_V2_GRAY_PERCENT`（0–100）、`WS_V2_GRAY_BOTS`、`WS_V2_GRAY_USERS`（逗号分隔白名单）；
- 对外部署 **不要设置 `WS_LOCAL_LOGIN=1`**（仅本机体验用）；`/metrics` 默认不注册，需在网关环境显式设
  `WS_METRICS_TOKEN` 才可读，或设 `WS_METRICS_ADDR`（建议回环地址）。
- 维护窗口按 §3.5 的 RTO 口径预留（50 万事件量级：导出约 12 秒 + 导入约 90 秒 + 回连校验约 3 分钟）。

## 2. 升级前检查清单

> 全部只读；把输出落盘到同一个变更记录目录（下面用 `/tmp/upgrade-check/` 示例），升级后逐项对照。

### 2.1 记录基线：版本 / commit / schemaVersion / 计数

```bash
mkdir -p /tmp/upgrade-check
git rev-parse HEAD | tee /tmp/upgrade-check/commit.txt
autoai-runtime --version | tee /tmp/upgrade-check/runtime-version.txt
autoai-runtime --v2-status --json --config <cfg> | tee /tmp/upgrade-check/status-before.json
curl -fsS "http://127.0.0.1:18080/api/runtime/version?os=linux&arch=x64" | tee /tmp/upgrade-check/runtime-version.json
curl -fsS "http://127.0.0.1:18080/healthz" | tee /tmp/upgrade-check/healthz-before.json
```

预期要点：

- `status-before.json`：`schemaVersion` 为当前迁移版本（当前 **12**，以 `--v2-status --json` 实测为准）；`counts` 里 `bots/sessions/messages` 是基线计数；
  库不存在时 `schemaVersion=0` 且退出 0（属「尚未初始化」，不是错误）；
- `/api/runtime/version`：带 `?os=linux&arch=x64` 时有 `version` 与 `gatewayVersion`（旧环境里没有制品时
  `version` 为空字符串，属既有口径；**不带参数时 `version` 恒为空**，不要拿它当检查失败）；
- `/healthz`：`{"ok":true,"data":{"modules":[...]}}`，所有模块 `ok:true`（v2 网关含 `nodes` 模块，
  实测隔离演练 8 个模块：`auth/llmconfig/nodes/bots/session/runtimepkg/runtime/channel`）。

源端 PG 计数（只读，用作导入后比对基准）：

```bash
psql "$DATABASE_URL" -X -q -At -c \
  "SELECT 'bots='||count(*) FROM agent.bots UNION ALL
   SELECT 'sessions='||count(*) FROM agent.sessions UNION ALL
   SELECT 'events='||count(*) FROM agent.session_events;" | tee /tmp/upgrade-check/pg-counts-before.txt
```

### 2.2 备份并**验证能恢复**

备份能不能用，以演练脚本退出码与 `restore-checks.txt` 为准，不看「备份文件存在」。

```bash
# A) 先在隔离环境跑一遍标准演练（自带临时 PG 15461/15462，合成数据；不碰宿主 PG/网关）
bash scripts/v2-backup-restore-drill.sh
# 末行期望： [drill] RESULT pass=15 fail=0 scenario=normal rtoMs=...  （退出码 0）

# B) 再对真实备份源做一次只读演练（pg_dump 走只读事务、SQLite 用只读连接；只写恢复目标）
R2_SRC_PG_PORT=15471 R2_DST_PG_PORT=15472 \
  bash scripts/v2-backup-restore-drill.sh \
    --dsn "$DATABASE_URL" --sqlite <db> --agents-root "$WS_AGENTS_ROOT"
```

要点（来自脚本用法与 [v2-ops.md §9](v2-ops.md#9-备份与恢复演练r2--o8a)）：

- 脚本拒绝端口 `14509 / 15432 / 5432 / 18080`，`R2_SRC_PG_PORT`/`R2_DST_PG_PORT` 必须是空闲 `15xxx`；
  `--dsn` 模式仍会准备恢复端隔离端口与临时目录；
- 产物在 `R2_EVIDENCE_DIR`（默认 `/tmp/r2-drill-evidence-<run>`）：`manifest.json`、`restore-checks.txt`、
  `rto.json`、`drill.log`；
- `backupMs` 记备份耗时，`rtoMs` 适用范围是「备份文件就绪 → 恢复实例通过全部校验」；备份文件一键 `chmod 600`，
  且 `AUTOBOT_SECRET_KEY` 必须与备份分开保管；
- 演练过的破坏场景（`--scenario broken-sqlite` / `broken-agents`）须非 0 退出并带失败原因，证明校验不是空转。

### 2.3 `doctor.sh --json` 基线快照

```bash
bash scripts/doctor.sh --json \
  --config <cfg> --runtime-bin /path/to/autoai-runtime \
  --ws-agents-root "$WS_AGENTS_ROOT" \
  --gateway-url http://127.0.0.1:18080 > /tmp/upgrade-check/doctor-before.json
echo "rc=$?"
```

预期要点：退出码 `0`、JSON `ok=true`、`exitCode=0`，8 项检查按固定顺序全 `PASS`：
`runtime-bin`、`runtime-config`、`runtime-doctor`、`runtime-schema`、`node-token`、`gateway-healthz`、
`gateway-port`、`gateway-metrics`（未给 `--metrics-token` 时该项记 `WARN`，不算失败）。

### 2.4 升级前检查表

- [ ] 已记录 `commit / runtime --version / gatewayVersion / schemaVersion / counts / PG 三表计数`
- [ ] 备份演练 `fail=0`，且真实备份源只读演练通过
- [ ] `doctor.sh --json` 为 `ok=true`（0 FAIL）作为基线
- [ ] 已确认升级窗口无 bot 唤醒、旧网关 `/healthz` 正常
- [ ] 导出目标磁盘空间：`事件数 × 约 290 B`（实测 50 万事件 ≈ 146 MB）

## 3. 迁移步骤（v0.2.x PG → runtime 本地 SQLite）

> 完整字段映射与错误表见 [v2-migration.md](v2-migration.md)。口径一句话：只读导出 `agent.bots`、
> `agent.sessions`（`bot_id` 非空且 bot 存在）、`agent.session_events`；`item.completed` 且
> `data.message.role` 为 `user`/`assistant` 的事件落成 `messages`，其余进 `synced_events`；
> 插件凭据、IM/渠道配置、用户/权限/审计仍留在网关侧。

### 3.1 先空跑整链路演练（建议，隔离环境）

```bash
WS_V2_NODE=1 bash scripts/v2-migration-drill.sh \
  --bots 200 --sessions 1000 --events 20000
# 末行期望：[drill] RESULT pass=27 fail=0 evidence=/tmp/vm55-drill-evidence-<run>
```

- 默认规模 `1000 / 10000 / 500000`；冒烟可缩小参数；回滚演练加 `--rollback`（§5.3）。
- 隔离保证：独立 PG（`DRILL_PG_PORT`，默认 `15441`）与临时网关（`DRILL_GW_PORT`，默认 `18087`），
  数据目录 `DRILL_PGDATA`（默认 `/tmp/vm55-pgdata`）、工作目录 `DRILL_WORKDIR`，
  证据目录 `DRILL_EVIDENCE_DIR`（默认 `/tmp/vm55-drill-evidence-<run>`）；
  脚本绝不连接宿主 PG 14509/15432、线上网关 18080 或宿主 runtime；不跑 Docker。
- 可复用已构建二进制：`DRILL_SERVER_BIN=/path/to/agent-go`、`DRILL_RUNTIME_BIN=/path/to/autoai-runtime`；
  `DRILL_KEEP=1` 保留工作目录与隔离 PG 数据（排查用）。
- 产物：`drill.log`、`export-summary.json`、`import.txt`、`import-rerun.txt`、`status.json`、`replay.json`、`rto.json`。

### 3.2 只读导出

```bash
bash scripts/v2-export-from-pg.sh \
  --dsn "postgres://<只读账号>:<密码>@<db-host>:5432/agent?sslmode=disable" \
  --out /secure/path/export.jsonl
# 单 bot 分批（超过 100 万事件或按 bot 灰度时）：
# bash scripts/v2-export-from-pg.sh --dsn "..." --out /secure/path/bot-42.jsonl --bot 42
```

预期输出（末行示例，数值随数据量变化）：

```
v2-export-from-pg: 导出完成 out=/secure/path/export.jsonl {"bots": 200, "sessions": 1000, "events": 20000, "invalid": 0, "lines": 21200, "fileBytes": 5941956, "elapsedMs": 1407, "source": "postgres", "readOnly": true}
```

要点：全程 `BEGIN; SET TRANSACTION READ ONLY; … COMMIT`；`SET LOCAL jit = off`；输出 JSONL 与
`export.jsonl.summary.json` 均为 `0600`；任一行非法 JSON 直接失败（非 0）并保留临时文件；不打印 DSN 密码。

### 3.3 导入本地 SQLite（先 dry-run 再正式导入）

```bash
# 空跑：只解析/校验，不建库、不写入
autoai-runtime --v2-import --from /secure/path/export.jsonl --dry-run --config <cfg>

# 正式导入（单事务 BEGIN IMMEDIATE；失败整体回滚）
autoai-runtime --v2-import --from /secure/path/export.jsonl --config <cfg>

# 幂等验证：重复导入同一文件，应 events=0 / skippedEvents=全部 / messages=0
autoai-runtime --v2-import --from /secure/path/export.jsonl --config <cfg>
```

预期输出示例：

```
import: dryRun=false lines=21200 filtered=0 bots=200 sessions=1000 events=20000 skippedEvents=0 messages=10000 truncatedMessages=0 integrity=ok
```

- 报告字段：`lines/filtered/bots/sessions/events/skippedEvents/messages/truncatedMessages/eventTypes/integrity`；
- 单条 `content` 超 1 MB 会截断并追加 `…[v2-import 已截断]`，`truncatedMessages` 非 0 时要人工确认；
- 导入期间不要并发跑 `--v2-daemon`（会等锁）；大库按 bot 分批。

### 3.4 导入后校验

```bash
autoai-runtime --v2-status --json --config <cfg> | tee /tmp/upgrade-check/status-after-import.json
sqlite3 <db> "PRAGMA integrity_check;"
autoai-runtime --v2-doctor --config <cfg>
```

通过判据：

1. `counts.bots / counts.sessions / counts.messages` 与 §2.1 源端计数和 `export.jsonl.summary.json` 一致
   （`messages` 等于 `item.completed` 且角色为 user/assistant 的事件数，不是事件总数）；
2. `PRAGMA integrity_check` 返回 `ok`（脚本演练还会断言 `schemaVersion` 与 `messages` 计数）；
3. `--v2-doctor` 全 PASS；
4. 回连后抽查一个会话 `/api/sessions/replay?sessionId=<sid>&compact=0`，`item.completed` 消息逐条能在本地
   `messages` 找到同内容（`v2-migration-drill.sh` 已自动断言 `sess-1`）。

### 3.5 RTO 实测口径

- 口径定义：从**导出开始**到回连可回放（`exportToReplayMs`）＝ 导出 + 导入 + 网关启动 + 节点上线轮询；
  `rto.json` 同时记录 `seedMs/exportMs/importMs/exportBytes`。`exportMs` 以 `summary.json.elapsedMs` 为准口径。
- 隔离环境实测（`docs/v2-migration.md §8`，debug 未优化构建，2026-12-22）：

| 规模（bots/sessions/events） | 导出 | 导入 | 导出 → 回连可回放 |
|---|---|---|---|
| 1000 / 10000 / 500000（511,000 行 / 146,277,292 B） | 12,308 ms | 90,583 ms（≈90.6 s，250,000 条消息） | 178,297 ms（≈3 分钟） |

- R18 复测（2026-12-23，隔离端口 15471/18111，合成数据 200/1000/20000）：

| 规模 | 合成数据 | 导出 | 导入 | 导出 → 回连 | 整脚本墙钟 |
|---|---|---|---|---|---|
| 200 / 1000 / 20000（21,200 行 / 5,941,956 B，10,000 条消息） | 1,278 ms | 1,407 ms（`exportMs` 1,532 ms） | 4,563 ms | 12,723 ms | 32 s（27 PASS / 0 FAIL） |

结论：50 万事件 / 25 万消息 ≈ 12 秒导出 + 90.6 秒导入，导出到回连约 3 分钟；按「单 bot ≤100 万事件一次导入」
排维护窗口，更大规模按 [v2-migration.md §7](v2-migration.md#7-规模与分批s7-d3) 分批。

> 备注（R18 实测发现）：`rto.json` 的 `note` 字段把默认端口写死为 `isolated PG 15441`，即使通过
> `DRILL_PG_PORT` 改了端口也不会变；引用时以实际启动日志里的端口为准。

## 4. 灰度步骤与判据

### 4.1 开关语义（代码口径，`apps/server/internal/nodes/gray.go`）

| 开关 | 默认 | 含义 |
|---|---|---|
| `WS_V2_NODE` | 关 | `1` 才注册 `/ws/v2/node`；为 `0` 时该路径 404，**灰度开关不产生任何效果** |
| `WS_BOT_HOST` | `gateway` | 必须是 `runtime` 才启用灰度判定；非法值回退 `gateway` 并打中文告警（网关仍能启动） |
| `WS_V2_GRAY_BOTS` | 空 | bot 白名单（逗号分隔、精确匹配、trim 空格），命中直接走 runtime，忽略分桶 |
| `WS_V2_GRAY_USERS` | 空 | 用户白名单，只在 bot 未命中白名单/分桶之后判断；为空表示不限制 |
| `WS_V2_GRAY_PERCENT` | 0 | `0–100`；`≤0` 全不命中、`≥100` 全命中、非整数告警后按 0 处理；按 `sha256(botId)` 前 8 字节大端取模 100 稳定分桶，`< percent` 命中 runtime |

判定顺序：`WS_BOT_HOST=runtime` → bot 白名单 → 用户白名单 → 分桶。同一 bot 的结果只由 botId 决定；
仅**已绑定节点**的 bot 会真正走 runtime，未绑定的即使命中分桶也回落本地。`WS_V2_NODE=0` 或旧 runtime
（未启用 `v2-bot`/`v2-node` feature）不参与灰度。

### 4.2 灰度节奏（[v2.md §23](v2.md#23-默认值翻转与灰度切换m56--s8)）

`1% → 10% → 50% → 100%`，**每档观察 ≥ 48 小时**；100% 后 **≥ 7 天无 P0/P1** 才满足「v2 切 main 默认值」
的门槛（本阶段只写门槛，不改 main 默认值）。建议先用 `WS_V2_GRAY_BOTS` 放 1–2 个内部 bot 做金丝雀，
再叠百分比分桶。

改法（先拷贝副本、改关键行、备份原文件，再重启网关；脚本只用于回滚，不用于放大灰度）：

```bash
cp -p gateway.env /tmp/gateway.env.r18-$(date +%Y%m%d-%H%M%S) && chmod 600 /tmp/gateway.env.r18-*
# 在网关环境文件里设置（示例：金丝雀 + 10% 分桶）
#   WS_V2_NODE=1
#   WS_BOT_HOST=runtime
#   WS_V2_GRAY_BOTS=bot-1,bot-2
#   WS_V2_GRAY_USERS=
#   WS_V2_GRAY_PERCENT=10
# 重启网关（按你的部署方式），确认启动日志无「WS_BOT_HOST 取值非法」「灰度环境变量取值非法」告警
```

### 4.3 每档观察的指标与判据

采集：

```bash
curl -fsS -H "Authorization: Bearer $WS_METRICS_TOKEN" \
  "http://127.0.0.1:18080/metrics" | grep '^autobot_v2_node_'
curl -fsS "http://127.0.0.1:18080/healthz"
bash scripts/doctor.sh --json --config <cfg> --runtime-bin /path/to/autoai-runtime \
  --ws-agents-root "$WS_AGENTS_ROOT" --gateway-url http://127.0.0.1:18080 \
  --metrics-token "$WS_METRICS_TOKEN"
autoai-runtime --v2-metrics --config <cfg>         # 本地积压/唤醒文本指标
autoai-runtime --v2-status --json --config <cfg>   # counts / outboxByStatus / lockPresent
```

`/metrics` 8 个指标族（前缀 `autobot_v2_node_`，详见 [v2-ops.md §6](v2-ops.md#6-指标与告警m52--s5)）：

| 指标 | 看什么 |
|---|---|
| `autobot_v2_node_connections{platform}` | 在线节点数；全部掉线 = 业务中断信号 |
| `autobot_v2_node_turns_total{status}` | `ok/failed/cancelled/duplicate/timeout/other` 的轮次分布 |
| `autobot_v2_node_events_total{kind,type}` | 事件写入量（snapshot/delta/terminal × 4 类） |
| `autobot_v2_node_event_lag_seconds{bot_id}` | 最近 24h 有事件的 bot（top 20）事件延迟 |
| `autobot_v2_node_outbox_pending{status}` | `pending/delivered` 积压（网关未投递） |
| `autobot_v2_node_rate_limited_total` | 节点 WS 帧限流累计 |
| `autobot_v2_node_permission_pending` | 等待审批条数 |
| `autobot_v2_node_relay_pending{status}` | 渠道 ingress relay 待完成条数 |

判据（与 [v2-ops.md §6.4](v2-ops.md#6-指标与告警m52--s5) 的 4 条告警规则同口径）：

- **正常**：`/healthz` `ok=true` 且模块全 `ok:true`；`doctor.sh --json` `ok=true`（0 FAIL，8 项 PASS）；
  `connections` > 0；`event_lag_seconds` 无 > 60s 的 bot；`outbox_pending{status="pending"}` ≤ 100；
  `increase(rate_limited_total[1m])` ≤ 10；`permission_pending`/`relay_pending` 不持续增长；
  `turns_total{status="failed"}` 占比无异常抬升；网关日志 `level=ERROR` / `panic` / `FATAL` 为 0（或仅历史条目）。
- **暂停放大（保持当前档，不加百分比）**：任一告警处于边界（如 `event_lag_seconds > 60` 持续 1 分钟、
  `outbox pending > 100` 持续 5 分钟、限流 > 10/min 持续 1 分钟），或 `doctor.sh` 出现单项 WARN/FAIL、
  用户反馈单 bot 异常——先定位，不进入下一档。
- **立即回滚**（§5）：`connections` 总和为 0 持续 5 分钟；`turns_total{failed/timeout}` 持续显著上升；
  核心会话历史丢失/回放异常；网关进程重启循环或 `level=ERROR` 持续增加；备份/数据一致性校验失败。

## 5. 回滚步骤

### 5.1 什么时候回滚

触发 §4.3 的「立即回滚」条件，或任一硬性判据失败（`doctor.sh` FAIL、`/healthz` 模块 `ok:false`、
`/api/sessions/replay` 历史与本地库不一致、数据计数异常）时，**不要继续调大灰度比例**，先拨回旧后端。

### 5.2 一键灰度回滚（推荐）

`scripts/v2-gray-rollback.sh` 只改环境文件，不改数据库、不搬数据；**不设默认 env 路径**，必须显式 `--env-file`
（避免误改线上 `gateway.env`）。脚本先备份 `<env>.bak.<时间戳>`（0600），再写
`WS_BOT_HOST=gateway`、`WS_V2_GRAY_PERCENT=0`、清空 `WS_V2_GRAY_BOTS` / `WS_V2_GRAY_USERS`；它**不会改**
`WS_V2_NODE`。

```bash
# 先对副本演练确认数值（不重启也能看配置与断言结果）
cp -p gateway.env /tmp/gw.env && chmod 600 /tmp/gw.env
bash scripts/v2-gray-rollback.sh --env-file /tmp/gw.env --assert \
  --base-url http://127.0.0.1:18080 --db-url "$DATABASE_URL" \
  --restart-cmd "bash deploy/restart.sh" --timeout 60

# 正式回滚（直接传线上 env 文件，按实际重启命令替换）
bash scripts/v2-gray-rollback.sh --env-file /path/to/gateway.env --assert \
  --base-url http://127.0.0.1:18080 --db-url "$DATABASE_URL" \
  --restart-cmd "<你的重启命令>" --timeout 60
```

预期输出（隔离演练实测，2026-12-23，隔离 env 副本 + 隔离网关 18112 + 隔离 PG 15471）：

```
拨回 gateway：WS_BOT_HOST=gateway，WS_V2_GRAY_PERCENT=0，清空灰度白名单（备份 /tmp/r18-gray/gateway.env.bak.20261223-011731）
执行重启命令: bash /tmp/r18-gray/restart.sh
RTO=1s
PASS WS_BOT_HOST=gateway
PASS WS_V2_GRAY_PERCENT=0
PASS WS_V2_GRAY_BOTS 已清空
PASS WS_V2_GRAY_USERS 已清空
PASS 回滚前配置已备份（…env.bak.…）
PASS 旧路径网关健康（http://127.0.0.1:18112/healthz ok=true）
PASS session_events 计数未回退（20000 -> 20000）
PASS RTO 1s < 60s
回滚断言全部通过；v2 侧本地数据保留，回滚期间 v2 新会话在网关侧不可见（S8-D3 不双写）
```

退出码：`0` 成功 / `1` 断言失败（或重启命令失败）/ `2` 用法错误。`RTO` 口径 = 脚本开始到断言完成
（含可选重启）。不传 `--assert` 只改配置并提示重启后生效；`--base-url`/`--db-url` 不给时对应断言记 `SKIP`。

### 5.3 彻底关闭 v2 控制面（可选，双保险）

如果连 `/ws/v2/node` 也要关掉（例如准备回退网关二进制/维护窗口）：

```bash
# 隔离演练（自动起隔离 PG/网关，验证 WS_V2_NODE=0 后端点 404、旧登录正常）
DRILL_PG_PORT=15442 DRILL_GW_PORT=18088 \
  bash scripts/v2-migration-drill.sh --rollback
# 期望：[drill] RESULT pass=6 fail=0 rollback=1 evidence=...

# 线上：在网关 env 设 WS_V2_NODE=0 并重启，旧浏览器/登录链路不受影响
```

`WS_V2_NODE=0` 时 `/ws/v2/node` 返回 404，本地登录与 `/api/auth/me`（`localLogin:true`）正常；
runtime 侧顺手停掉 `--v2-node`/`--v2-daemon` 即可。

### 5.4 回滚后验证

1. `curl -fsS http://127.0.0.1:18080/healthz` → `ok:true`，模块全 `ok:true`；
2. 本地登录周期：`GET /api/auth/local/login`（302）→ `/api/auth/me` 的 `localLogin:true`（对外部署改走 Google 登录）；
3. `bash scripts/doctor.sh --json ...` → `ok=true`（0 FAIL）；
4. PG 计数不回退：`SELECT count(*) FROM agent.session_events` 与回滚前一致或更大（脚本 `--assert --db-url` 自动断言）；
5. runtime 本地 SQLite 数据仍在：`autoai-runtime --v2-status --json --config <cfg>` 的 `counts` 不回退
   （**不双写**：回滚期间 v2 侧新会话在网关侧不可见；网关侧历史完整、无需回灌；PG 从未被改写，不需要回灌）；
6. 网关日志从重启 marker 起 `level=ERROR` / `panic` / `FATAL` 为 0。

数据一致性验证补充：`sqlite3 <db> "PRAGMA integrity_check;"` 为 `ok`；对回滚前已迁会话抽查
`/api/sessions/replay?sessionId=<sid>&compact=0` 能读到历史（迁移前旧会话本就在 PG 的 `session_events`，
回滚后走旧链路可读）。

### 5.5 二进制 / 数据回滚（仅 v2.x 内部升级或 schema 不兼容时）

- 网关/runtime/web：按发布流程从升级前备份恢复三件套（见 [release-checklist.md §5](release-checklist.md#5-回滚路径)）；
- 本地 SQLite：schema 迁移只向前；若必须退回旧 runtime，用 §2.2 验证过的 `runtime.sqlite` 快照恢复
  （`scripts/v2-backup-restore-drill.sh --sqlite <snapshot>` 可先验证快照可恢复）；
- PG：用升级前 `pg.dump` 恢复到旧实例（`pg_restore --no-owner --no-privileges`），恢复后跑
  `--v2-status` / `--v2-doctor` 与 §6 的验证项；
- 回退后再切回 v2 时重新走 §3（导入幂等：`skippedEvents` 跳过已存在事件）。

## 6. 升级后验证

逐项执行并留档（对照 §2 的基线快照）：

```bash
bash scripts/doctor.sh --json --config <cfg> --runtime-bin /path/to/autoai-runtime \
  --ws-agents-root "$WS_AGENTS_ROOT" --gateway-url http://127.0.0.1:18080 \
  --metrics-token "$WS_METRICS_TOKEN" | tee /tmp/upgrade-check/doctor-after.json
# 期望：ok=true、exitCode=0、8 项全 PASS

curl -fsS http://127.0.0.1:18080/healthz
curl -fsS "http://127.0.0.1:18080/api/runtime/version?os=linux&arch=x64"
autoai-runtime --v2-status --json --config <cfg>
autoai-runtime --v2-doctor --config <cfg>
curl -fsS -H "Authorization: Bearer $WS_METRICS_TOKEN" http://127.0.0.1:18080/metrics \
  | grep -c '^autobot_v2_node_'
git rev-parse HEAD
```

| 检查 | 通过标准 |
|---|---|
| `doctor.sh` | 退出码 0、`ok=true`、`doctor.sh: 8 passed, 0 warn, 0 failed`；人读末行「结论：全部 PASS，可以正常使用。」 |
| `/healthz` | `ok:true`，模块全 `ok:true`（v2 网关含 `nodes`） |
| `/api/runtime/version` | 带 `?os=&arch=` 时可读；`gatewayVersion` 等于预期版本（由 `build:server` 注入时出现） |
| `--v2-status --json` | `schemaVersion=12`；`counts` 与 §2/§3.4 基准一致（迁移后 bots/sessions/messages 与导出 summary 一致） |
| `--v2-doctor` | 全部 `[PASS]`，末行 `doctor: 8 passed, 0 failed`（或全 PASS 的对应条数） |
| `/metrics` | 有 `WS_METRICS_TOKEN` 时 200，`^autobot_v2_node_` 行数 ≥ 8（实测隔离演练 15 行 / 7 个指标族；`event_lag_seconds` 无近 24h 事件时可为 0 行） |
| 网关日志 | 自启动 marker 起 `level=ERROR` / `panic` / `FATAL` 为 0；无灰度开关非法告警 |
| 版本/提交 | `git rev-parse HEAD` 与 `/api/runtime/version` 的 `gatewayVersion`、`autoai-runtime --version` 三者与计划一致 |

## 7. 演练记录（R18，2026-12-23，隔离合成数据）

全部在 `/tmp/r18-*` 临时目录 + 隔离端口执行，未触碰宿主 PG 14509/15432、宿主 runtime 120、线上网关 18080；
演练结束后 `/tmp/r18*` 已删除，证据保存在仓库外 `v2-r18-evidence/`（本次变更记录随交付报告）。

| 步骤 | 命令/环境 | 实测结果 | 耗时 |
|---|---|---|---|
| 备份恢复演练 | `v2-backup-restore-drill.sh`（隔离 PG 15483/15484，20/40/200） | `pass=15 fail=0`，`rtoMs=883`（备份 623 ms / 恢复 320 ms / 校验 563 ms） | 20 s（整脚本） |
| 迁移演练 | `v2-migration-drill.sh --bots 200 --sessions 1000 --events 20000`（隔离 PG 15471 / 网关 18111） | `pass=27 fail=0`；导出 1,407 ms / 导入 4,563 ms / 导出→回连 12,723 ms；幂等重导 `skippedEvents=20000 messages=0` | 32 s（整脚本） |
| 灰度判定观测 | 隔离网关 18112（`WS_V2_NODE=1`、`WS_BOT_HOST=runtime`、`GRAY_PERCENT=10`、白名单 `bot-1,bot-2` / `user-1`） | `/healthz` 8 模块全 ok；`/metrics` `autobot_v2_node_*` 15 行；`doctor.sh --json` 8 PASS `ok=true`；`--v2-status` bots=200/sessions=1000/messages=10000/schemaVersion=9；日志无灰度告警、ERROR 0 | 启动 2.5 s |
| 一键回滚 | `v2-gray-rollback.sh --env-file /tmp/r18-gray/gateway.env --assert --base-url …18112 --db-url …15471 --restart-cmd … --timeout 60` | `RTO=1s`，8 项 PASS，退出码 0；回滚后 `WS_BOT_HOST=gateway`、`GRAY_PERCENT=0`、白名单清空；`session_events` 20000→20000；`/healthz` ok、`/metrics` 15 行、登录 302；runtime 本地库 counts 不变 | 1.0 s |
| 关闭 v2 面回滚演练 | `v2-migration-drill.sh --rollback`（隔离 PG 15472 / 网关 18113） | `pass=6 fail=0`；`/ws/v2/node` 404；本地登录 302；`/api/auth/me` `localLogin:true` | 16 s（整脚本） |

**未演练 / 阻塞（如实说明）**：

- 未连接任何**真实生产 PG / 线上网关**做演练（约束禁止触碰 14509/15432/18080；迁移与回滚均为隔离临时 PG + 临时网关 +
  合成数据）；
- **真实灰度流量路由**（一个已绑定节点 + 真实 bot 唤醒经网关 `WS_BOT_HOST=runtime` 命中分桶并由 runtime 执行完整轮次）
  未在本轮演练：受限于隔离环境无可用模型端点与已绑定在线 bot；本轮验证的是灰度配置可被网关正常加载、健康/指标/自检
  判据可读、以及回滚开关与断言生效（迁移演练已覆盖 `--v2-node` 回连与 `/api/sessions/replay` 历史一致）；
- 50 万事件全量规模本轮未重复跑（引用 `docs/v2-migration.md §8` 的 2026-12-22 实测数据）；
- 破坏场景 `broken-sqlite` / `broken-agents` 本轮未重复跑（R2 已有 12-23 实测记录，见 [v2-ops.md §9.4](v2-ops.md#9-备份与恢复演练r2--o8a)）。

## 8. 常见失败与处理

| 现象 | 原因 | 处理 |
|---|---|---|
| `v2-import: 文件不存在: …` | 路径错或权限不足（导出文件 0600） | 用绝对路径并确认运行用户可读 |
| `v2-import: 第 N 行不是合法 JSON` | JSONL 被截断/手工改过 | 重新导出；临时文件 `<out>.tmp.*` 保留供比对 |
| 导入报 `database is locked` | 同库有 daemon 或另一导入在跑 | 先停 `--v2-daemon`，或按 bot 分批 |
| `--v2-status` 的 `schemaVersion` 低于当前值 | 本地库是旧 schema | 先让 runtime 正常启动一次（`--v2-daemon` 或 `--v2-selftest`）完成迁移，再导入 |
| 导出报 `could not load library … llvmjit.so` | PG 启用了 JIT 但缺依赖 | 脚本已 `SET LOCAL jit = off`；自定义导出同样关闭 |
| `messages` 少于事件数 | 源端多为 `item.started` 或非 user/assistant 角色 | 比对报告 `eventTypes` 分布，属正常口径 |
| `/ws/v2/node` 404 | `WS_V2_NODE` 未设或为 0 | 设 `WS_V2_NODE=1` 并重启；回滚场景下 404 是预期 |
| 灰度比例调了但没生效 | `WS_BOT_HOST` 不是 `runtime`，或 bot 未绑定节点 | 检查 `WS_BOT_HOST=runtime`、启动日志无非法告警、节点在线（`/api/runtime/nodes` 或 `autobot_v2_node_connections`） |
| `doctor.sh` 报 `runtime-schema` FAIL | 旧 schema 或读取失败 | 先按提示完成迁移，再重跑 `doctor.sh --json` |
| `/metrics` 404 | 未设 `WS_METRICS_TOKEN`（默认不注册） | 在网关环境显式设置，或用 `WS_METRICS_ADDR` 回环 listener |
| 回滚断言失败 `RTO … 未达标` | 重启命令慢或网关未起 | 查看 env 备份可回退；确认重启命令与 `/healthz`，修好后重跑 `--assert` |

## 9. 关联文档

- [v2-migration.md](v2-migration.md)：PG → runtime 迁移范围、字段映射、规模分批与 RTO 实测
- [v2-ops.md](v2-ops.md)：常用命令（§1–§5）、指标告警（§6）、mTLS（§7）、安全审计（§8）、备份恢复（§9）、一键自检（§10）、Runbook 入口（§11）
- [v2.md §23](v2.md#23-默认值翻转与灰度切换m56--s8)：`WS_BOT_HOST` 与灰度开关口径
- [v2-node.md](v2-node.md)：节点注册、token、mTLS 与握手错误处理
- [release-checklist.md](release-checklist.md)：版本发布与部署后验收清单（含回滚路径）
- [production.md](production.md)：正式环境部署清单（Google 登录、关闭云桌面等）