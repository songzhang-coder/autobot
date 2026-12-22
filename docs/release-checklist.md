# autobot 发布与部署清单

> 适用：维护者发布新版本（如 v0.x.y）并按流程部署到线上/测试网关。配套只读自检脚本：[`scripts/smoke.sh`](../scripts/smoke.sh)。
> 原则：**先落盘报告/备份，再停服务；只精准停止目标 PID，不碰数据库与宿主机 runtime；任何输出不打印密钥。**

## 1. 发布前

- [ ] 版本号统一（通常 13 处）：根 `package.json`、`apps/web/package.json`、`packages/*/package.json`（含 `@auto-ai/agent-linux-x64` 依赖）、`bun.lock`、`apps/runtime/Cargo.toml` + `Cargo.lock`（`autoai-runtime` 条目）、`apps/mobile/pubspec.yaml`（`0.x.y+N`）、`apps/server/cmd/desk-worker/main.go`（`workerVersion`）、`docs/demo.md`；`bun install --frozen-lockfile` 通过
- [ ] `CHANGELOG.md` 新增 `## [x.y.z] - YYYY-MM-DD` 小节，附版本 compare 链接
- [ ] `docs/roadmap.md` 记录本批次进展
- [ ] 本地全量验证：
  - [ ] `cd apps/web && TZ=UTC bun test` 全过
  - [ ] `cd apps/web && bunx tsc --noEmit` 与仓库根 `bunx tsc --noEmit` 均 0 error
  - [ ] `bun run build:web` 成功
  - [ ] `cd apps/server && TEST_DATABASE_URL=... go test ./... -count=1` 36 包全过；`go vet ./...`、`gofmt -l .` 干净
  - [ ] `bash -n scripts/smoke.sh`、`bash -n scripts/quickstart.sh`
  - [ ] `bash scripts/check-version-pins.sh` 通过（package.json / optionalDependency / bun.lock / Cargo / pubspec / desk-worker / Dockerfile+compose 默认版本 / 旧版本号残留）
- [ ] 提交说明清晰（结构重构 / 文档 / `chore(release): vX.Y.Z` 分开提交），工作树干净
- [ ] 涉及数据/目录结构的发布前跑一次恢复演练：`bash scripts/v2-backup-restore-drill.sh`（期望 `[drill] RESULT ... fail=0`，见 [v2-ops.md §9](v2-ops.md#9-备份与恢复演练r2--o8a)）
- [ ] 发布后在新/升级环境跑一遍用户自检：`bash scripts/doctor.sh`（末行 `0 failed` 或 `--json` 的 `ok=true`；FAIL 项按「修法」处理，见 [v2-ops.md §10](v2-ops.md#10-用户侧一键自检与告警模板o8b--r17)）
- [ ] 涉及 v2 迁移/灰度/回滚：按 [v2-upgrade-runbook.md](v2-upgrade-runbook.md)（入口 [v2-ops.md §11](v2-ops.md#11-升级-runbook-入口o8c--r18)）走「升级前 → 迁移 → 灰度 → 回滚 → 升级后验证」，并留档演练证据

## 2. 发布

- [ ] 推送 main（fast-forward）：`git push origin main`
- [ ] annotated tag：`git tag -a vX.Y.Z -m 'vX.Y.Z'` → `git push origin refs/tags/vX.Y.Z`；核对 `git ls-remote origin main refs/tags/vX.Y.Z` 与 `vX.Y.Z^{}` 指向同一 commit
- [ ] GitHub Release（latest，非 draft/prerelease）：标题 `vX.Y.Z`，正文包含「新增 / 重构 / 验证 / 升级提示」，长度适中；发布说明草稿可先落盘 `autoai-release-notes-vX.Y.Z.md`
- [ ] 等待 CI 三个 workflow 全绿：`ci`、`flutter`、`cargo`（记录 run id；若失败先修复再重跑；外部限流可用 GitHub UI 重跑失败 jobs）
- [ ] v2 分支相关改动：`v2-ci` 新增的 `redteam` job 必须绿（17 条 prompt-injection 用例 + 负对照 rc=101 断言；详见 [v2-redteam.md](v2-redteam.md) §1.1）
- [ ] 涉及 v2 签名 webhook 入口（R10 / O4a）：默认 `WS_V2_WEBHOOK=0` 不注册路由；启用前设 `WS_V2_WEBHOOK=1`，用 `POST /api/v2/webhook-hooks` 为每个 bot 生成 secret（明文只返回一次），核对 `X-Autobot-Timestamp/-Signature/-Idempotency-Key` 验签、±300s 窗口、重放 409、幂等与每 bot 429 限流，以及 `POST /api/v2/wake-controls` 的 `wake.control` 暂停/恢复/重跑语义（见 [v2.md §30](v2.md#30-签名-webhook-入口与唤醒控制o4a--r10)）
- [ ] 涉及 v2 任务历史/失败通知（R11 / O4b）：节点在线时 `GET /api/runtime/nodes/<ref>/wake-history?botId=…` 返回 `runs/queue/counts`（未登录 401、他人节点 404、助手未分配给该节点 409、runtime `forbidden` 403、离线 503、超时 504）；Web 侧栏「任务历史」可筛选/刷新/展开、暂停恢复与按 `wakeId` 重跑（`POST /api/v2/wake-controls`）；失败 Toast 同一 run 只弹一次且点击定位 `/tasks?run=…`（见 [v2.md §31](v2.md#31-web-任务历史页与失败通知o4b--r11)）
- [ ] 预编译产物：tag push 会自动触发 `release-assets` 工作流（`workflow_dispatch` 可指定 tag，内置 `GITHUB_TOKEN`），两个 job 依次运行：
  - `assets`：构建并幂等上传 `autobot-server-linux-x64`、`autobot-web-X.Y.Z.tar.gz`、`SHA256SUMS.txt`
  - `runtime`：在 **ubuntu-22.04** 上安装 Rust 1.96.0 + `pkg-config`/`libasound2-dev`，构建 Linux x64 runtime（glibc 2.35 兼容，避免 24.04 产物的 GLIBC_2.38/2.39 依赖）并上传 `autoai-runtime-linux-x64`(+`.json`)，将其合并进 `SHA256SUMS.txt`
  - 工具链已 pin 到 CI 发布基线（Go 1.26.12 / Bun 1.4.5 / Rust 1.96.0）；等待 `release-assets` run 与其两个 job 均成功
- [ ] **发布标准（唯一）：CI 构建产物**——部署时下载 Release 的 5 个资产（`autobot-server-linux-x64`、`autoai-runtime-linux-x64`(+`.json`)、`autobot-web-X.Y.Z.tar.gz`、`SHA256SUMS.txt`），先 `sha256sum -c SHA256SUMS.txt` 校验，再**原样**部署到 `dist/server/agent-go`、`.ws-agents/runtime-artifacts/`、`dist/web/`；不得用本地构建覆盖已成功上传的 CI 资产。
- [ ] **宿主要求**：Linux runtime 必须在 **ubuntu-22.04（glibc 2.35）** 构建；ubuntu-24.04 产物依赖 GLIBC_2.38/2.39，22.04 宿主直接运行会失败。若 CI runtime 在 22.04 宿主不可运行，先修工作流 runner/依赖并**打 patch tag 重新验证**；只有确实无法解决时才允许本地构建兜底，且必须在报告与本节写明原因，并用 `scripts/upload-release-assets.sh --version X.Y.Z --tag vX.Y.Z` 替换对应资产、刷新 `SHA256SUMS.txt`，保证 Release 与部署一致
- [ ] 从 Release 实际下载至少一个 asset 并核对 size 与 `SHA256SUMS.txt`（见第 4 节验收）

## 3. 构建与部署

- [ ] 重建三产物并记录 sha256/大小：
  - [ ] web：`bun run build:web` → `dist/web`（index.html 与 `assets/index-*.js`）
  - [ ] server：`bun run build:server` → `dist/server/agent-go`
  - [ ] runtime：用 Rust 工具链 `bun run build:runtime` → `.ws-agents/runtime-artifacts/autoai-runtime-linux-x64` + `.json`
- [ ] 先把本批报告草稿落盘（含基线、提交、tag、Release、CI、哈希、回滚路径）
- [ ] 备份旧三件套到备份目录（统一时间戳）：`web.<index8>.<TS>.tar.gz`、`agent-go.<sha8>.<TS>`、`autoai-runtime-linux-x64.<旧版本>.<TS>`（+ `.json`）
- [ ] 核验目标网关进程：`cat gateway.pid` → `/proc/<pid>/cmdline` 与 `cwd` 一致（不要用 `pgrep | head -1` 猜 PID）
- [ ] 精准停止：仅 `kill -TERM <pid>` 并等待退出（日志应出现 `graceful shutdown`）；**不碰** PostgreSQL 与宿主 runtime
- [ ] 原子替换：新文件写到同目录临时名后 `mv` 覆盖；web 用新目录切换后删除旧目录
- [ ] 按既有方式启动新网关（`env -i` + 加载部署 env + `exec ./dist/server/agent-go`），确认新 PID，写入 pidfile
- [ ] 在网关日志追加 marker：`=== [vX.Y.Z] start new server at <ISO时间> (commit <sha>) ===`，记录行号
- [ ] 不修改部署 env；确认权限 600，密钥变量计数不变（只计数不打印）

## 4. 部署后验收

- [ ] 只读自检全 PASS：
  ```bash
  scripts/smoke.sh --base-url http://127.0.0.1:18080 \
    --static-dir /path/to/autoai-check/dist/web \
    --server-file /path/to/autoai-check/dist/server/agent-go \
    --runtime-file /path/to/autoai-check/.ws-agents/runtime-artifacts/autoai-runtime-linux-x64 \
    --log /path/to/gateway.log --pidfile /path/to/gateway.pid
  ```
  （应 PASS `/healthz`、`/` 哈希一致、`/settings/models` 200、`/api/nope` 404、runtime version/sha 一致、未登录 401、pidfile 进程存活；日志错误计数仅报告）
- [ ] 若部署目录固定为 `autoai-deploy`（含 `gateway.pid` 与 `logs/gateway.log`），可简化成：
  ```bash
  scripts/smoke.sh --deploy-dir /path/to/autoai-deploy
  ```
  脚本会从 `$DEPLOY_DIR/../autoai-check` 读取 server/web/runtime；也可用环境变量 `AUTOBOT_DEPLOY_DIR`。
- [ ] 浏览器/脚本核对 `/settings/models` 深链 200，登录周期 `login → me → logout → 再 login` 通过
- [ ] `/api/llm/status`：未登录 401；登录后 200、`source` 符合预期、加密状态启用、响应无密钥泄漏；`/api/llm/providers` 无脏数据
- [ ] DB 只读核对：`agent.llm_providers` 0 行（或预期值）、`agent.web_sessions` 本机会话行存在
- [ ] 日志自 marker 起 `level=ERROR|panic|FATAL` 为 0；旧 PID 已退出、新 PID/PG/宿主 runtime 存活
- [ ] Release assets 可下载：`curl -fL` 或 `python urllib` 下载 `SHA256SUMS.txt` 与至少一个制品，size 与 GitHub API 一致，sha256 与 `SHA256SUMS.txt` 一致
- [ ] **硬校验 Release == 部署**：`scripts/verify-release-assets.sh --tag vX.Y.Z` 必须 PASS（server/runtime/runtime.json sha 与 `SHA256SUMS.txt` 一致，web index 与 Release web 包一致）；不一致即失败、不得发布
- [ ] 文档克隆（如 `autoai-docs`）`git pull --ff-only` 到新 HEAD 且干净
- [ ] 补全报告（提交/tag/Release/CI/PID/marker/哈希/备份名/验收表/遗留项/主会话独立核对命令），做一次密钥扫描（确保报告无明文 key/token）

## 5. 回滚路径

1. 精准停止当前网关 PID（`kill -TERM`，等待退出）。
2. 从备份目录恢复旧三件套（按备份名覆盖到部署目录；web 解包到旧内容目录）。
3. 用同一启动方式启动旧 server，写入新 PID 到 pidfile，并追加 marker（注明 rollback）。
4. 执行 `scripts/smoke.sh` 确认回滚后 `/healthz`、`/` 哈希、runtime version 等与旧版本一致。
5. 如需回退源码/标签：`git revert <release commit>` 或切回旧 tag 重新走发布流程；数据库迁移如可逆按对应迁移回滚（本清单不涉及不可逆 schema 变更时无需操作）。
6. v2 迁移/灰度场景另见 [v2-upgrade-runbook.md §5](v2-upgrade-runbook.md#5-回滚步骤)（`scripts/v2-gray-rollback.sh` 一键拨回、`WS_V2_NODE=0` 关闭 v2 控制面、数据一致性验证）。
