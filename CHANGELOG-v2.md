# autobot v2 变更日志（v2 分支）

> 本文件只记录 **v2 预发布线**（`2.0.0-alpha.N`）。稳定线 `v0.2.x` 的变更见 main 分支的 [`CHANGELOG.md`](CHANGELOG.md)。
> 两个文件互相独立，避免 v2 与 v0.2.x 并行维护时的合并冲突。
> 在途变更临时放在 `## 未发布` 段，发布时归并进对应 `## [X.Y.Z]` 段。

## [2.0.0-alpha.2] - 2026-12-22

本版为 v2 首个完整 M5 预发布：在 M5.1 版本号与发布流水线基础上，合入 M5.3 节点 mTLS、M5.4 模型凭据轮转、M5.5 老数据迁移、M5.6 默认值翻转与灰度、M5.7 连接上限/弱网注入与双执行面收敛文档。

M5 首批：把 v2 分支的版本号与发布流水线切到 `2.0.0-alpha.N` 口径，并补上 v2 专用发布工作流。

- **版本号统一**：`2.0.0-alpha.2`（6 个 `package.json`、`apps/runtime/Cargo.toml` + `Cargo.lock`、`bun.lock`、
  `apps/mobile/pubspec.yaml`（`+76`）、`apps/server/cmd/desk-worker/main.go` 的 `workerVersion`、
  `Dockerfile` 的 `ARG RUNTIME_VERSION`、`docker-compose.yml` 的 `AUTOBOT_RUNTIME_VERSION` 默认值）；
  文档与示例（`docs/quickstart*`、`docs/self-hosting*`、`docs/roadmap.md`、`docs/demo.md`、README 中英、
  issue 模板、协议 fixture `docs/v2-node-fixtures/hello_ok.json`）同步到 v2 口径。
- **版本钉脚本支持 semver 预发布**（`scripts/check-version-pins.sh`）：版本正则接受 `X.Y.Z-alpha.N`；
  旧版本号扫描按发布线隔离（v2 只与 `v2.*` tag 比较、v0.2.x 只与 `v0.*` 比较），
  预发布线的 `CHANGELOG-v2.md` 与 `docs/` 允许出现历史版本号。
- **新增 v2 发布流水线**（`.github/workflows/v2-release.yml`）：push tag `v2.*` 时构建
  server（linux-amd64）+ web tar + 5 平台 runtime + `SHA256SUMS.txt`，创建 **pre-release**
  （`prerelease: true`）并上传资产；容器镜像只推 `ghcr.io/songzhang-coder/autobot:v2.0.0-alpha.N`
  （**不推 `latest`**、不推 `0.2.x` 类标签）。`workflow_dispatch` 为干跑：只构建与打包，不建 Release、不推镜像。
  `verify` job 断言 prerelease 状态、资产数 ≥ 13 且 13 个必需资产名逐个存在（v2 不产出 image `tar.gz`/`.sha256`，
  比 main 的 15 件少 2）。
- **v2-ci 增加 workflow YAML 校验**：`.github/workflows/*.yml` 全部用 `js-yaml` 解析，避免 YAML 语法错误静默失效。
- **文档**：`docs/v2.md` 新增「版本与发布」小节（版本方案、tag 规则、发布链隔离、回滚口径）。
- **文档修正**（承接 M4 收口核对）：`docs/ws-v2-node-protocol.md` 三处 `§` 交叉引用改为带文件名的正确指向
  （PR #43 已合并）。

### M5.7 / M5-B9 连接上限 + 弱网注入（S10）与双执行面收敛（S11）

- **连接上限（S10-D1）**：`apps/server/internal/nodes` 新增每节点/每实例名额表
  （`NewHubWithLimits`/`TryRegister`，默认每节点 4、每实例 1000，环境变量
  `WS_V2_NODE_MAX_CONNS_PER_NODE` / `WS_V2_NODE_MAX_CONNS_TOTAL`，未设/非正整数回退默认）；
  超限回 `node.reject{code:"too_many_connections"}` 并关闭 `1008`，断开或新连接替换旧连接后释放名额；
  与逐帧令牌桶互不冲突。
- **runtime 退避**：`apps/runtime/src/v2bot/node/client.rs` 将 `too_many_connections` 视为可重试
  （非致命），使用专用指数退避（封顶 60 秒）与中文错误文本，token 不进入事件/日志。
- **弱网注入（S10-D2）**：新增零 sudo 零依赖的用户态 TCP 代理 `scripts/netem-proxy.py`
  （`--delay/--loss/--jitter/--retransmit/--stats-file/--self-test`；“丢包”为延迟后按序补发，字节流完整）；
  `scripts/v2-node-chaos.sh` 新增 `--netem <percent>`（可带 `--netem-delay/--netem-jitter/--netem-retransmit`）
  并在收尾断言代理统计；CI 只做 `bash -n`（S10-D3 不作为 PR 阻断）。
- **测试**：Go `hub_test.go`（默认上限、释放名额、总量上限、非正数回退、拒绝帧 `1008`）与
  `config_test.go` `TestV2NodeConnLimitEnv`；Rust `tests/v2bot_node_limits.rs`（CL1–CL3 错误分类/中文文本/
  退避序列/封顶 60s）；`scripts/v2-node-e2e.sh` 新增连接上限拒绝与释放、netem 自测与代理基本路径断言。
- **文档（S11-D1/D2）**：新增 `docs/v2-execution-planes.md`（两套执行面对照、v1 `runtime.exec` →
  v2 `turn.prompt` + 工具映射、何时仍需 `/ws/device`）；`docs/v2.md` 新增 §24（v2.0 不删
  `/ws/device`、v2.1 再评估合并、新功能只写 v2 面）。
- **未做**：双执行面合并（S11-D2）、远控/终端/桌面数据面迁入 v2 面、`tc` 内核级 netem、连接上限持久化
  配额（纯内存名额表，重连会短暂占两条）。

### M5.6 / S8 默认值翻转与灰度

- **开关**（`apps/server/internal/common/features/features.go`）：新增 `BotHost()` 读 `WS_BOT_HOST`
  （`gateway|runtime`），默认 `gateway`；非法值回退 `gateway` 并 warn 一次（中文）。
- **灰度**（新 `apps/server/internal/nodes/gray.go`）：`ShouldRouteToRuntime(botID, userID)` 按
  `sha256(botID) 前 8 字节 % 100` 稳定分桶 + `WS_V2_GRAY_BOTS` / `WS_V2_GRAY_USERS` 白名单
  （用户只做白名单）；percent 越界/非法值 clamp 并 warn；`BotBucket()` 可单测。
- **接线**（`apps/server/internal/channel`）：IM / 渠道 ingress 的 relay 判定（未命中回落本地，
  不写 `v2_channel_messages`/`node_outbox`）、本地 `ExecutePrompt` 的 wake/dream/web 触发走
  `turn.prompt`（trigger=`wake|dream|web`）；命中 runtime 且 bot 已绑节点时网关不再跑常驻 bot 生命周期
  （`botEternalEligible=false`），避免同一 bot 双跑；节点侧仍靠 M4 租约 + `configVersion` 兜底。
- **回滚**：新 `scripts/v2-gray-rollback.sh`（`--env-file` 必填；`--assert` 断言 env 值、旧路径
  `/healthz`、`session_events` 计数不回退、RTO < 60s，可 `--restart-cmd` 重启）。
- **文档**：`docs/v2.md` 新增 §23（默认值、灰度维度与判定顺序、观察窗口 48h/7 天、回滚流程、
  S8-D3 不双写口径）。
- **测试**：`features_test.go` 的 `TestBotHostSwitch`、`gray_test.go` 的 `TestGrayRouting`（分桶边界、
  白/名单、非法值）、`v2_route_test.go` 新增 5 个通道层用例（默认回落、0% 回落、bot 白名单、
  wake 触发走节点、gateway host 保持本地）；`scripts/v2-node-e2e.sh` 补 M5.6 断言
  （默认值 / 分桶边界 / bot 白名单 / 非法值 / 回滚脚本含 RTO 与计数断言）。
- **未做**：双写（S8-D3 明确不做）、按用户分桶、灰度名单持久化（纯环境变量、零迁移）、
  v2 切 main 默认值（门槛写在 §23，本切片不动 main）。

### M5.5 / S7 老数据迁移（PG → runtime 本地 SQLite）

- **导出**（新 `scripts/v2-export-from-pg.sh`）：`--dsn/--out [--bot]`，全程
  `BEGIN; SET TRANSACTION READ ONLY; … COMMIT;`（另 `SET LOCAL jit = off`，规避缺 `llvmjit.so` 的发行版
  在大表 COPY 时中途报错），输出 `{kind:"bot"|"session"|"event"}` JSONL 与 `<out>.summary.json`
  （`bots/sessions/events/invalid/lines/fileBytes/elapsedMs/readOnly`），文件 0600；
  `eventId` 去掉 `v2:` 投影前缀，`botSeq` 关联 `agent.v2_node_events`（旧事件为 0）。
- **导入**（runtime 新 `--v2-import --from <jsonl> [--dry-run] [--bot ID] [--config PATH]`）：
  `v2bot/migrate.rs`（约 630 行）单 `BEGIN IMMEDIATE` 事务，事件按 `(session_id,event_id)` 幂等
  （`INSERT OR IGNORE` + `synced_events`），消息 500 条一批、每 1000 行打进度，失败整体回滚，
  单条消息超 1 MB 截断并计数；报告一行
  `import: dryRun=… lines=… filtered=… bots=… sessions=… events=… skippedEvents=… messages=… truncatedMessages=… integrity=ok`，
  `--dry-run` 只解析校验、不创建本地库；错误信息中文并带行号。
- **本地库 API**（`v2bot/db.rs`）：新增 `ImportMessageRow`/`insert_messages_batch(_tx)`（`Immediate` 事务
  批量插入）与 `integrity_check()`（`PRAGMA integrity_check`）。
- **测试**：`tests/v2bot_migrate.rs` M1–M6（空库导入计数与 synced_events、重复导入幂等、
  超长消息截断、非法 JSONL 回滚并报行号、`--dry-run` 无副作用、`--v2-status` 计数与 `--bot` 过滤）。
- **演练**：新 `scripts/v2-migration-drill.sh`（隔离 PG `127.0.0.1:15441` + 临时网关
  `127.0.0.1:18087`：合成 1000 bots / 10000 sessions / 500000 events → 导出 → 导入 → 计数与
  `integrity_check` 断言 → 节点回连后 `/api/sessions/replay` 与本地消息逐条一致 → `rto.json`；
  `--rollback` 分支验证 `WS_V2_NODE=0` 时 `/ws/v2/node` 404、本地登录 302、`/api/auth/me localLogin=true`）。
  实测（debug 构建）：导出 12.3s / 导入 90.6s（50 万事件、25 万消息），27 项断言全 PASS。
- **文档**：新 `docs/v2-migration.md`（范围 S7-D1、检查清单、导出/导入字段口径、校验、
  S7-D2 无双写的切换与回滚、S7-D3 分批规模口径、实测 RTO、常见错误、演练脚本）；
  `docs/v2.md` 新增 §22；`scripts/v2-node-e2e.sh` 补 M5.5 断言。
- **未做**：双写 / 增量追平（S7-D2 明确不做）、导入期间在线 daemon 并发迁移、PG 侧数据回灌删除、
  超过 100 万事件的单 bot 一次性导入（按 §7 分批）。

### M5.4 / S6 模型凭据轮转（手动轮转 + 到期告警）

- **网关**（`apps/server/internal/nodes`）：新增 `POST /api/runtime/nodes/<ref>/providers/<id>/rotate`
  （Web 鉴权 + `confirm=true` 二次确认，缺 `confirm` 返回 400 中文）；`RotateProviderKey` 用当前
  secretbox 主密钥重新封装凭据（或采用传入的新 `apiKey`/`authToken`），`key_version+1`、
  `key_rotated_at=now`、`key_expires_at=now+90d`（S6-D2），在线直推 `provider.config`（带新
  `keyVersion`/`keyExpiresAt` RFC3339）、离线入 `node_outbox`，写 `node_audit{provider.rotate}`。
- **到期告警**：新迁移 `074_provider_key_rotation.sql`（`llm_providers` 只加 `key_version`/
  `key_rotated_at`/`key_expires_at` 列）；`WS_NODE_KEY_SWEEP_SEC`（默认 3600s）后台 sweeper 对
  `key_expires_at < now()+14d` 的 provider 写 `node_audit{provider.expiring}`（同 node/provider/到期时刻去重）。
- **runtime**（`v2bot`，schema v9）：`providers` 增加 `sealed_api_key_prev`/`sealed_auth_token_prev`/
  `key_version_prev`/`prev_valid_until`/`key_rotated_at`/`key_expires_at`；新 `config.keyRotationGraceSec`
  （默认 3600，clamp 0–86400，S6-D3）；轮转时旧密文保留一个版本，当前密文解密失败且在过渡期内回退旧 key
  并打 `phase=provider-fallback` 告警日志；低 `keyVersion` 帧判 `stale`，同版本重发幂等且不清过渡期副本。
- **doctor**：`--v2-doctor credentialExpiry` 输出 `providerKeys=[{providerId,keyVersion,expiresInDays,status}]`，
  剩余 <14 天 `WARN`、已过期 `EXPIRED` 均判 FAIL，未设置到期时间/≥14 天 `OK`。
- **测试**：Go `internal/nodes/provider_rotate_test.go`（`TestProviderRotate*`/`TestKeyExpiry*`，先红后绿）；
  Rust `tests/v2bot_provider.rs`（R1–R5，先红后绿）；`scripts/v2-node-e2e.sh` 新增 §11.4 M5.4 断言。
- **文档**：`docs/v2-node.md` §1/§3/§4/§7.1（轮转流程、过渡期语义、到期告警、回滚）。
- **未做**：自动轮转/定时强制轮转、凭据吊销后立即踢正在进行的 turn（沿用下一轮调用生效）。

### M5.3 / S1 节点 mTLS 与客户端证书

- **网关**（`apps/server/internal/nodes`）：新增 `mtls.go` 与独立 TLS 监听（只挂 `/ws/v2/node`，默认
  `127.0.0.1:18443`）；`WS_V2_NODE_TLS_MODE=off|optional|required`（默认 `off`，无 TLS 路径保持兼容）。
  `required` 下无客户端证书返回 `403 client_certificate_required`，证书 nodeId 与 `hello.nodeId` 不一致返回
  `node_mismatch`；两者都写 `node_audit`（`node.tls_rejected`），通过后写含 `sha256:` 指纹的 `node.tls_identity`。
- **自签 CA 工具**：新增 `ca.go` + `agent-go ca init|show|issue`（ECDSA P-256，CA 10 年、叶子默认 90 天
  `--days` 可改、产物 0600、`show` 输出 `nodeId/notAfter/daysLeft/status=OK|WARN|EXPIRED`，14 天告警）。
  同时支持运维自备 CA（网关 `WS_V2_NODE_TLS_CLIENT_CA_FILE`，runtime `node.tls.caFile`）。
- **runtime**：`v2bot.node.tls`（`mode/caFile/certFile/keyFile/serverName`，env 前缀 `AUTOBOT_V2_NODE_TLS_*`），
  新增 `src/v2bot/node/tls.rs` 用 rustls 校验 CA 并支持客户端证书；`required` 下非回环 `ws://` 报
  `insecure_transport`；`--v2-doctor` 的 `credentialExpiry` 从「不可测」改为实测证书到期
  （`certNodeId`/`daysLeft`/`status`，剩余 <14 天或已过期判 FAIL）。
- **测试**：Go `internal/nodes/mtls_test.go`（M1–M7，自签夹具全离线）；Rust `tests/v2bot_node_tls.rs`（T1–T6）；
  `scripts/v2-node-e2e.sh` 新增 §11.3 mTLS 小节（required 上线 / node_mismatch / 指纹审计 / insecure_transport /
  缺证书护栏 / optional 仅 CA 灰度），全脚本 **334 PASS / 0 FAIL**（M5.3 断言 30 条）。
- **文档**：`docs/v2.md` §21（协议与两条 CA 路径）、`docs/v2-ops.md` §7（运维/轮换/错误码）与
  `--v2-doctor credentialExpiry` 口径、`docs/security-v2-node-review.md` §9、`docs/v2-node.md` §10/§11 同步更新。
- **未做**：证书自动轮换、CRL/OCSP 吊销、热加载、Windows 证书存储导入；`required` 作为默认强制计划在
  `v2.0.0` 前完成。

### 已知偏差

- `v2.0.0-alpha.1` 发布（2026-12-22）时仓库版本号仍是 `0.2.81`（v2 分支自 `ca2a196` 分叉后未跟进 main 的
  `0.2.9x`）。**已发布的 tag 与 Release 资产不回填**，`v2.0.0-alpha.2` 起使用 `2.0.0-alpha.N` 口径。
- v2 预发布不适用于生产：mTLS、Windows 节点、网关 HA、真实 IM 联调等仍在 M5 后续切片（见
  `/home/autoai/autobot-v2-slice-m5.md` 的 S1–S11）。

## [2.0.0-alpha.1] - 2026-12-22

v2 第二版第一个预发布：bot 能力迁到 runtime（`/ws/v2/node` 控制面 + 本地调度/工具/上下文），
网关退为「调度面 + Web 入口面」。M1–M4 全量交付（最小唤醒闭环、本地库与调度、outbox、工具与权限、
会话上下文、可观测性、事件持久化与回放、浏览器入口桥接、节点管理页、权限确认转发、`sync.pull`、
运维与安全补强、渠道 ingress relay、chaos 总验收与文档冻结）。

- CI：隔离 chaos `--full` 134 PASS / 1848s、`--smoke` 103 PASS / 209s；隔离 e2e 268 PASS / 0 FAIL。
- 已知限制（留 M5）：mTLS、Windows 跨平台验收、多节点 HA、真实 IM 插件联调与富媒体、事件归档与审计导出、
  凭据自动轮换、更多模型协议。
- 说明：本版发布时仓库版本号仍为 `0.2.81`（见上一节「已知偏差」）。
