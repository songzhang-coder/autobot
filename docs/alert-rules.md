# autobot v2 告警规则模板（O8b / R17）

> **这是模板，不含真实通知通道配置**：`alertmanager.yml` 的 route/receiver（邮件、IM webhook、值班群）
> 由你自己的 Alertmanager / 通知网关维护，本仓库不内置任何地址、令牌或手机号。
>
> 指标口径以仓库代码为准：网关 `/metrics` 的 `autobot_v2_node_*`（见
> [`v2-ops.md` §6.2](v2-ops.md#62-网关指标清单8-条前缀-autobot_v2_node_)）、runtime `--v2-metrics` 的
> `autobot_v2_runtime_*`（见 [`v2-ops.md` §6.3](v2-ops.md#63-runtime---v2-metrics-指标前缀-autobot_v2_runtime_均为-gauge)）、
> 以及 Prometheus/node_exporter 自带的 `up`、`probe_success`、`node_filesystem_*`。
> **没有的指标不在这里出现**；需要新指标请先在代码里加导出，再补规则。

## 1. 采集前提

| 采集对象 | 怎么开 | 备注 |
|---|---|---|
| 网关指标 | 网关进程环境设 `WS_METRICS_TOKEN`（非空才注册 `GET /metrics`），抓取时带 `Authorization: Bearer <token>` | 默认关闭；未设 token 时 `/metrics` 为 404，属正常 |
| runtime 指标 | cron/systemd timer 每分钟 `autoai-runtime --v2-metrics --config ~/.autoai/config.json > <textfile>.tmp && mv` 落到 node_exporter textfile 目录 | 不监听端口（D4），靠 textfile 采集 |
| 网关存活 | Prometheus 直接抓 `/metrics`，用自带的 `up` | 抓不到即为 0 |
| `/healthz` 模块 | blackbox_exporter HTTP 探针（`probe_success`），或按 §4 用 `scripts/doctor.sh` 巡检 | 模块失败时 HTTP 仍 200，`up` 不会变成 0 |
| 指标维度 | `job` / `instance` 名字按你的 `scrape_configs` 实际填写 | 模板统一用 `job="autobot-v2-gateway"` 作示例 |

## 2. 规则模板

```yaml
groups:
  - name: autobot-v2
    rules:
      # 1) 网关整体不可达（/metrics 抓不到）
      - alert: AutobotV2GatewayDown
        expr: up{job="autobot-v2-gateway"} == 0
        for: 2m
        labels: { severity: critical, service: autobot-gateway }
        annotations:
          summary: "autobot 网关不可达"
          description: "job={{ $labels.job }} instance={{ $labels.instance }} 已 2 分钟抓不到 /metrics"
        # 含义：进程挂了/端口不通/反代断了；此时所有 bot 都无法工作
        # 处置：ss -ltn 看端口 → 看网关日志 → 重启 → 用 scripts/doctor.sh 复检（见 §4）

      # 2) /healthz 探针失败（进程在但模块不健康）
      - alert: AutobotV2HealthzProbeFailing
        expr: probe_success{job="autobot-v2-healthz"} == 0
        for: 3m
        labels: { severity: critical, service: autobot-gateway }
        annotations:
          summary: "autobot /healthz 探针失败"
          description: "{{ $labels.instance }} 的 /healthz 连续 3 分钟探针失败"
        # 含义：HTTP 非 2xx/超时，或 data.modules 里有 ok:false（blackbox 只判状态码时要配合 §4 巡检）
        # 处置：curl -sS http://<网关>/healthz | 看 modules；按失败模块名查日志（auth/llmconfig/bots/session/runtimepkg/runtime/channel）

      # 3) 所有节点离线
      - alert: AutobotV2NodeOffline
        expr: sum(autobot_v2_node_connections) == 0
        for: 5m
        labels: { severity: critical, service: autobot-runtime }
        annotations:
          summary: "v2 节点全部离线超过 5 分钟"
          description: "autobot_v2_node_connections 合计为 0"
        # 含义：runtime 没连上网关（掉线/未启动/令牌或 mTLS 配错）
        # 处置：在被控机上跑 autoai-runtime --v2-doctor 与 --v2-security-audit（见 v2-ops.md §3/§8）

      # 4) 单个 bot 事件延迟
      - alert: AutobotV2EventLagHigh
        expr: autobot_v2_node_event_lag_seconds > 60
        for: 1m
        labels: { severity: warning, service: autobot-runtime }
        annotations:
          summary: "bot {{ $labels.bot_id }} 事件延迟 {{ $value }}s (>60s)"
          description: "该 bot 的 v2_node_events 最新写入时间距今超过 60 秒"
        # 含义：模型调用卡住、工具轮次过长、或 runtime 调度停滞
        # 处置：先看 runtime --v2-status 的 recentWakeRuns 与 lastError；再查 outbox 是否积压

      # 5) 网关 outbox 积压（未投递）
      - alert: AutobotV2OutboxBacklog
        expr: sum(autobot_v2_node_outbox_pending{status="pending"}) > 100
        for: 5m
        labels: { severity: warning, service: autobot-gateway }
        annotations:
          summary: "网关节点 outbox pending 积压 {{ $value }} (>100)"
        # 含义：事件投递不上（节点离线/重连风暴/DB 慢）
        # 处置：先修连通性；仍积压时按 v2-ops.md 的 outbox 运维流程观察，不要手工删行

      # 6) runtime 本地 outbox 积压
      - alert: AutobotV2RuntimeOutboxBacklog
        expr: autobot_v2_runtime_outbox_messages{status="pending"} > 100
        for: 5m
        labels: { severity: warning, service: autobot-runtime }
        annotations:
          summary: "runtime 本地 outbox pending {{ $value }} (>100)"
        # 含义：runtime 无法把事件送达网关（网络/令牌/网关侧拒收），或 daemon 卡住
        # 处置：autoai-runtime --v2-outbox status；修网络后等自动重试，别手动 purge（会丢事件）

      # 7) runtime 没在跑（daemon 未持锁）
      - alert: AutobotV2RuntimeNotRunning
        expr: autobot_v2_runtime_lock_present == 0
        for: 10m
        labels: { severity: warning, service: autobot-runtime }
        annotations:
          summary: "runtime daemon 未持有单进程锁（可能没启动）"
        # 含义：--v2-daemon 不在跑（或换机后没启动）；注意手动 status/doctor 期间短暂也为 0
        # 处置：systemctl status / ps 确认；启动 --v2-daemon 后该值应为 1

      # 8) 节点限流
      - alert: AutobotV2RateLimitedHigh
        expr: sum(increase(autobot_v2_node_rate_limited_total[1m])) > 10
        for: 1m
        labels: { severity: warning, service: autobot-gateway }
        annotations:
          summary: "节点 WS 限流 {{ $value }}/min (>10/min)"
        # 含义：runtime 发帧过密（重连风暴/重复回放/事件洪水）
        # 处置：查该节点是否反复重连、事件是否重复投递；必要时先摘掉问题节点

      # 9) 审批请求积压
      - alert: AutobotV2PermissionPending
        expr: autobot_v2_node_permission_pending > 0
        for: 30m
        labels: { severity: warning, service: autobot-gateway }
        annotations:
          summary: "有 {{ $value }} 条权限审批待处理超过 30 分钟"
        # 含义：bot 在等人工授权（写文件/执行命令），用户没批
        # 处置：在 Web 端处理待审批；长期堆积说明策略过宽，考虑收紧 tools.exec / allowWrite

      # 10) 渠道 relay 积压
      - alert: AutobotV2RelayPending
        expr: autobot_v2_node_relay_pending > 20
        for: 10m
        labels: { severity: warning, service: autobot-gateway }
        annotations:
          summary: "渠道 ingress relay 待完成 {{ $value }} (>20)"
        # 含义：IM/渠道消息没有完成投递（渠道侧限流或回调失败）
        # 处置：看渠道模块日志与 v2_channel_messages 的 status；确认渠道凭据未过期

      # 11) 轮次失败率
      - alert: AutobotV2TurnFailures
        expr: sum(increase(autobot_v2_node_turns_total{status="failed"}[10m])) > 5
        for: 5m
        labels: { severity: warning, service: autobot-runtime }
        annotations:
          summary: "10 分钟内失败轮次 {{ $value }} (>5)"
        # 含义：模型端点报错/超时、工具失败、上下文超预算
        # 处置：看 wake_runs.lastError 与 runtime 日志；模型侧先确认 baseUrl/Key/额度

      # 12) 磁盘空间不足（node_exporter 自带指标）
      - alert: AutobotV2DiskLow
        expr: |
          node_filesystem_avail_bytes{fstype!~"tmpfs|overlay"}
            / node_filesystem_size_bytes{fstype!~"tmpfs|overlay"} < 0.15
        for: 15m
        labels: { severity: warning, service: host }
        annotations:
          summary: "{{ $labels.instance }} {{ $labels.mountpoint }} 可用空间 <15%"
        # 含义：磁盘将满会影响 PG/SQLite 写入与备份
        # 处置：清日志/旧备份；确认 PG 与 runtime DB 所在盘
```

## 3. 规则与代码的对应关系

| 规则 | 依赖的指标 / 端点 | 代码位置 |
|---|---|---|
| `AutobotV2GatewayDown` | Prometheus `up`（抓 `/metrics`） | `apps/server/internal/gateway/metrics*.go` |
| `AutobotV2HealthzProbeFailing` | blackbox_exporter `probe_success`（探 `/healthz`） | `apps/server/internal/gateway/gateway.go`（`handleHealthz`） |
| `AutobotV2NodeOffline` / `EventLagHigh` / `OutboxBacklog` / `RateLimitedHigh` / `PermissionPending` / `RelayPending` / `TurnFailures` | `autobot_v2_node_*` | `apps/server/internal/nodes/metrics.go` |
| `AutobotV2RuntimeOutboxBacklog` / `RuntimeNotRunning` | `autobot_v2_runtime_*` | `apps/runtime/src/v2bot/status.rs`（`--v2-metrics`） |
| `AutobotV2DiskLow` | `node_filesystem_*` | node_exporter（外部组件） |

## 4. 没有对应指标的检查：用 `scripts/doctor.sh` 巡检

以下事项**仓库里没有对应指标**，不写 PromQL，改用一键自检脚本定时跑（输出可直接进日志/值班群）：

| 事项 | 命令 | 判据 |
|---|---|---|
| runtime 六项自检（配置/DB/workspace/curl/LLM/锁/凭据到期/outbox） | `bash scripts/doctor.sh --json` | `checks[id=runtime-doctor].status != PASS` |
| 本地库 schema 过期（需要迁移） | 同上 | `checks[id=runtime-schema].status == FAIL`，`fix` 里有 `--v2-daemon` |
| 节点令牌文件权限 | 同上 | `checks[id=node-token].status == FAIL` |
| 网关 `/healthz` 模块失败 | 同上 | `checks[id=gateway-healthz].status == FAIL` |
| `/metrics` 未启用/令牌不符 | 同上 | `checks[id=gateway-metrics].status`（`WARN`=未启用，`FAIL`=401） |
| 备份是否真的能恢复（备份新鲜度） | `bash scripts/v2-backup-restore-drill.sh`（见 [`v2-ops.md` §9](v2-ops.md#9-备份与恢复演练r2--o8a)） | 末行 `fail=0`；结合备份文件 mtime 判断是否该重跑 |

定时巡检示例（cron，输出到本地日志，由你接通知）：

```bash
# 每天 03:20 巡检；exit 1 表示有 FAIL
20 3 * * *  cd /opt/autoai && bash scripts/doctor.sh --json \
  --config /home/autoai/.autoai/config.json --gateway-url http://127.0.0.1:8765 \
  >> /var/log/autobot-doctor.jsonl 2>&1
```

> 备份陈旧没有现成指标：请用「`scripts/v2-backup-restore-drill.sh` 定时演练 + 备份目录 mtime」判断。
> 如果需要把它变成 PromQL，先在仓库里加一个导出（例如 CI/定时任务写 textfile），再补规则——
> 本模板不虚构指标名。

## 5. 接入步骤（不自带通知通道）

1. Prometheus 增加两个抓取：网关 `/metrics`（`bearer_token_file` 存 `WS_METRICS_TOKEN`，权限 `0600`）、
   node_exporter textfile（runtime `--v2-metrics` 落到 `textfile_collector/`）。
2. 需要 `/healthz` 语义时再加 blackbox_exporter 的 HTTP 探针（`valid_status_codes: [200]`，
   注意模块失败时也是 200，需配合第 4 节的 doctor 巡检）。
3. 把本文件的 `groups` 贴进你的 `rules/*.yml`，`promtool check rules` 通过后 reload。
4. Alertmanager 的 route/receiver、静默与值班表由你配置；**不要把 webhook URL、令牌写进仓库**。
