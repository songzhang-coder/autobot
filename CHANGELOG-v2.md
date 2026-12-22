# autobot v2 变更日志（v2 分支）

> 本文件只记录 **v2 预发布线**（`2.0.0-alpha.N`）。稳定线 `v0.2.x` 的变更见 main 分支的 [`CHANGELOG.md`](CHANGELOG.md)。
> 两个文件互相独立，避免 v2 与 v0.2.x 并行维护时的合并冲突。

## [2.0.0-alpha.2] - 2026-12-22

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
