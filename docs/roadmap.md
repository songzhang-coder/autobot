# autobot 路线图 / Roadmap

> 更新：2026-12-24（当前版本 v0.2.95）。路线图会随社区反馈与进展调整，欢迎在 GitHub Issues / Discussions 提出建议。
>
> **2026-12-24（v0.2.94）**：按用户决定，代码中已彻底移除「会话归档」与「模型设置 / LLM 配置页」（`/settings/models`、`/api/llm/providers`、`/api/llm/status`、`/api/sessions/archive` 均不再提供）。模型改由部署配置（`LLM_*` 环境变量）或 llm 插件提供；历史数据库中的默认服务商行与归档会话数据保留为只读遗留（不删表、不写 DROP）。下文历史条目中关于这两项功能的描述仅作记录。

## 目标

1. **简单易用**：新用户在 10 分钟内从零跑起来，并完成一次可用的 AI 对话。
2. **让更多人使用**：项目可获得、可理解、可信任、可传播。

## 近期（1–3 天）：把「跑起来」变简单

| 事项 | 说明 | 状态 |
|---|---|---|
| 公开路线图 | `docs/roadmap.md` 并在 README 中链接 | ✅ 本版 |
| 一键快速开始 | `scripts/quickstart.sh`：检查依赖、初始化 `.env`、起本地开发 PostgreSQL、按需构建 web/server/runtime、打印访问地址与登录/模型配置步骤；支持 `--dry-run` / `--no-runtime` | ✅ 本版 |
| 品牌一致性 | 侧栏/文档字标更新为 autobot，保留既有技术标识与兼容性 | ✅ 本版 |
| 首次使用体验盘点 | 梳理从安装到第一次 AI 回复的全部步骤与可自动化缺口 | ✅ 本版（公开摘要见下） |

已知的首次使用摩擦点（下一阶段优先解决）：

- 本地登录目前需要写入一条开发会话（`WS_LOCAL_LOGIN=1`）才能进入工作台；
- 默认模型需要编辑 `.env` 的 `LLM_*` 并重启网关；
- 「添加本机」的执行端需要先构建 `autoai-runtime` 制品。

## 下一阶段（1–2 周）：不碰终端也能用

- ✅ **首次登录引导（Onboarding）**：无助手空工作台提供可关闭的三步引导卡片（配置模型 → 添加工作环境/新建助手 → 发第一条消息），并支持独立「模型设置」入口（侧栏/空状态直达，无需已有助手）。（R41 已移除模型设置功能，见文首说明）
- ✅ **模型配置 UI + 管理接口**：后端 `/api/llm/providers`（CRUD、默认切换、连通性测试）与 `/api/llm/status` 已落地；Web 独立模型设置与「助手设置 → 模型」页已接入，支持状态卡、服务商增删改、默认切换与连通性测试。数据库默认模型优先于 `LLM_*` 且热生效（无需重启网关），密钥只在服务端保存且不出现在响应/日志。（R41 已移除模型设置功能，见文首说明）
- ✅ **本地登录零配置**：`WS_LOCAL_LOGIN=1` 时网关启动自动创建/刷新 `local-dev` 会话并打印仅限本机开发的警示，不再需要手工 `psql`。
- ✅ **v0.2.0 发布**：web / runtime / server 同版本制品与部署验收。
- ✅ **Docker Compose 快速体验**：`Dockerfile` + `docker-compose.yml` 单命令拉起网关 + PostgreSQL（本地体验登录；生产警示见 README）。

## P3 维护批次（2026-12-19）
## P9 维护批次（2026-12-19）

- ✅ 结构治理第四批：`internal/channel/manager.go` 拆出会话工作区解析与 turn 运行态跟踪（`manager_session_workspace.go`、`manager_turn_runtime.go`）；web 最大组件 `AutoAIHostApp.tsx` 拆出 `HostHome.tsx` 与 `autoAIHostAppModel.ts` 并补单测。
- ✅ 增长/易用文档：中英文 README 顶部重写（一行定位、CI/Release/License 徽章、30 秒亮点、工作台截图、快速开始入口）；新增 `docs/quickstart.md` 与 `docs/quickstart.en.md` 的 5 分钟上手指南。
- ✅ v0.2.8：版本统一、CHANGELOG、tag 与 GitHub Release，以及全量重建部署验收。


- ✅ 首登引导「添加本机」直达：OnboardingCard 第 2 步可生成安装命令，附 `--no-restart` 与令牌保密提示，并可继续新建助手。
- ✅ 社区/健康文件：Issue Forms（Bug / Feature request）、PR 模板、`SECURITY.md` 私密披露指引与 `CONTRIBUTING.md` 更新。
- ✅ 安全设计：`docs/llm-providers-secrets.md`（`llm_providers` 密钥静态加密方案，仅设计未改 schema/代码）。
- ✅ 公开推广稿：`docs/launch.md` 与内部草稿更新到 v0.2.1（深链、UI 截图、Docker、Onboarding）。
- ✅ v0.2.1：`/settings/models` 深链 + gateway SPA fallback + CI Docker Compose 配置校验。（R41 已移除：`/settings/models` 深链随模型设置功能移除，见文首说明）

## P10 维护批次（2026-12-19）

- ✅ 结构治理第五批：`internal/channel/manager.go` 1,108 → 912 行，turn 收口与浏览器事件推送拆到 `manager_turn_mode.go`（135 行）与 `manager_broadcast.go`（80 行）；web 侧 `HostBotList.tsx` 1,261 → 987 行，头像轨名牌拆到 `HostBotRailItem.tsx`（294 行），定位/摘要等纯函数抽到 `hostBotRailItemModel.ts` 并新增 9 个单测。
- ✅ 隔离环境端到端验收：临时 PostgreSQL（55432）+ 临时网关（18765）+ 直接以 `AUTOAI_CONFIG` 启动 runtime 二进制，跑通「设备票据 → runtime 注册在线 → 新建助手 → `/ws` listen → 首条消息投递 → 结构化错误回推 → 事件入库」；全程未触碰线上 18080 / 15432 与宿主进程，结束后临时进程与目录全部清理。
- ✅ v0.2.9：版本统一、CHANGELOG、tag 与 GitHub Release，以及全量重建部署验收。

## P11 维护批次（2026-12-19）

- ✅ 结构治理第六批：`internal/bots/module.go` 923 → 762 行，JSON 序列化与校验辅助拆到 `module_json.go` 并新增 6 个单测；web 侧 `AutoAIHostApp.tsx` 抽出 `HostSidebarRail.tsx`、`hostAuthGate.tsx`、`hostDismissFlags.ts`、`useDismissibleFlag.ts` 并补单测。
- ✅ 隔离环境端到端验收（真实模型回复）：临时 PostgreSQL（56432）+ 临时网关（18766，仅继承 `LLM_*` 环境变量）+ 直接以 `AUTOAI_CONFIG` 启动 runtime，跑通「登录 → 设备票据 → runtime 上线 → 新建助手 → `/ws` listen + prompt → 真实模型回复（`channel.reply`）与 `turn.terminal` → 事件入库」，耗时约 1.26 秒、0 `session.error`；结束清理全部临时资源，未触碰线上 18080 / 15432 与宿主进程。
- ✅ 文档：新增中英文 `docs/faq.md`（登录安全、模型与密钥加密、添加本机与 `--no-restart`、Docker 限制、runtime 制品、常见错误排查），README / README.en 顶部与底部导航加入 FAQ 链接。
- ✅ v0.2.10：版本统一、CHANGELOG、tag 与 GitHub Release，以及全量重建部署验收。

## P12 维护批次（2026-12-19）

- ✅ 发布工程：新增只读自检脚本 `scripts/smoke.sh`（检查 `/healthz`、`/` 静态哈希、`/settings/models`、`/api/nope` 404、runtime 版本/哈希、未登录 401、pidfile 进程与日志错误计数，全部只读不写库不登录不重启），CI 增加 `bash -n scripts/smoke.sh`；新增 `docs/release-checklist.md`（发布前/发布/部署/部署后/回滚清单），README、README.en、CONTRIBUTING 与 quickstart 均已链接。（R41 已移除：`/settings/models` 深链随模型设置功能移除，见文首说明）
- ✅ 结构治理第七批：web `HostBotSettingsModal.tsx` 1,104 → 972 行，纯函数抽到 `botSettingsModel.ts`（目录/搜索目录/设置目录/标题占位/提交禁用判定）并新增 9 组单测；Go `internal/channel/host_rpc.go` 927 → 824 行，表单路由、会话摘要/分页/时间与 `channel.reply` 判定辅助迁到 `host_rpc_format.go` 并补单测。
- ✅ v0.2.11：版本统一、CHANGELOG（含 compare 链接）、tag 与 GitHub Release，以及全量重建部署与 `scripts/smoke.sh` 线上验收。

## P13 维护批次（2026-12-19）

- ✅ 添加本机上线自动探测：`OnboardingCard` 生成安装命令后只读轮询 `GET /api/runtime/terminals`（每 3 秒、最长 5 分钟，卸载/关闭即清理定时器）；检测到任意在线终端后显示「已检测到设备上线」并把主按钮切换为「去新建助手」，支持手动「停止检测」/「重新检测」与离线时直接继续；纯逻辑抽到 `onboardingTerminalProbe.ts` 并用 mock API + fake timers 覆盖上线切换、超时、停止清理与瞬时错误重试。
- ✅ 文档：quickstart（中英）与 FAQ（中英）补充「添加本机后一直离线 / 如何确认上线」的排查说明；新建助手弹窗已有的空环境「添加本机」提示经核对保持可用。
- ✅ 结构治理第八批：Go `internal/common/store/bots.go` 903 → 748 行，wake 块解析/编码/到期/合并/时间等纯辅助迁到 `bot_wake.go`（162 行）并新增 5 组单测。
- ✅ v0.2.12：版本统一、CHANGELOG（compare 链接）、tag 与 GitHub Release，以及全量重建部署与 `scripts/smoke.sh` 线上验收。

## P14 维护批次（2026-12-19）

- ✅ 自助部署与运维文档：新增中英文 `docs/self-hosting.md` / `docs/self-hosting.en.md`（环境变量参考表、systemd 最小权限 unit、Nginx 反代 + WebSocket + HTTPS、备份/升级/回滚、安全提示与故障排查），README、README.en 与 quickstart 中英已链接。
- ✅ 结构治理第九批：Go `internal/common/store/session_events.go` 872 → 476 行，会话回放/折叠/上下文纯辅助迁到 `session_replay.go`（406 行）并新增 3 个单测；Web `HostBotList.tsx` 987 → 831 行，选项加载与纯解析辅助迁到 `hostBotListOptions.ts` 并新增 3 组单测。
- ✅ v0.2.13：版本统一、CHANGELOG（compare 链接）、tag 与 GitHub Release，以及全量重建部署与 `scripts/smoke.sh` 线上验收。

## P15 维护批次（2026-12-19）

- ✅ 发布可下载产物：新增 `scripts/upload-release-assets.sh`（打包 server/runtime/web、生成 SHA256SUMS，按 release id/tag 幂等上传；token 只从文件读取、不打印），为 v0.2.13 Release 补传 `autobot-server-linux-x64`、`autoai-runtime-linux-x64`(+`.json`)、`autobot-web-0.2.13.tar.gz`、`SHA256SUMS.txt`；v0.2.14 起按同一流程发布并验证可下载。
- ✅ 下载安装文档：`docs/self-hosting.md`/`.en.md` 新增「从 GitHub Release 下载预编译产物」，quickstart 中英补充入口，发布清单增加上传与下载校验步骤，README 中英补充说明。
- ✅ 结构治理第十批：Go `internal/channel/acp_usage.go` 998 → 844 行，usage/token 估算纯辅助迁到 `acp_usage_tokens.go`（168 行）并新增单测；Web `hostContentTabs.ts` 792 → 647 行，布局持久化解析抽到 `hostContentTabsStorage.ts` 并新增 4 组单测。
- ✅ v0.2.14：版本统一、CHANGELOG（compare 链接）、tag 与 GitHub Release，以及全量重建部署与 `scripts/smoke.sh` 线上验收。

## P16 维护批次（2026-12-19）

- ✅ Release 持续自动化：新增 `.github/workflows/release-assets.yml`（tag push `v*` / `workflow_dispatch` 指定 tag，`permissions: contents: write`，内置 `GITHUB_TOKEN`），`scripts/upload-release-assets.sh` 增加 `--no-runtime`/`--token-env`/`--wait-release-seconds`；CI 构建并幂等上传 server/web/SHA256SUMS，Linux runtime 由本地脚本补传并刷新清单（`v0.2.15` 首次验证自动上传 + 本地补齐）。
- ✅ 结构治理第十一批：Go `internal/channel/stdout_dispatch.go` 908 → 807 行，format/usage 辅助迁到 `stdout_dispatch_format.go` 并补测试；Web `botListApi.ts` 597 → 432 行，格式化/wake 辅助迁到 `botListFormat.ts` 并补测试。
- ✅ 文档打磨：quickstart 中英增加「方式 D：下载预编译产物」5 分钟路径（下载→校验→放置→启动），FAQ 新增 3 条下载/CI 资产/校验问题，self-hosting 与发布清单同步说明 CI/本地分工。
- ✅ v0.2.15：版本统一、CHANGELOG（compare 链接）、tag 与 GitHub Release，以及全量重建部署与 `scripts/smoke.sh` 线上验收。

## P17 维护批次（2026-12-19）

- ✅ Release 工作流 CI 构建 Linux x64 runtime：`release-assets.yml` 新增 `runtime` job（`needs: assets`，安装 Rust stable 与 `pkg-config`/`libasound2-dev`，`scripts/publish-runtime-artifact.sh` 构建，上传 `autoai-runtime-linux-x64` + `.json` 并合并进 `SHA256SUMS.txt`）；`scripts/upload-release-assets.sh` 新增 `--runtime-only` 模式。v0.2.16 tag push 实测：`release-assets` run `50422139208` **success**（`assets` 与 `runtime` 两个 job 均 success，CI 构建出 runtime sha `51738208…`/24,339,952 B）；CI runtime 与本地构建 sha `49467f9c…`/23,372,992 B 不一致（工具链/产物差异），且首版 `--runtime-only` 漏传参数导致 `SHA256SUMS` 未合并，已用 `c56768b` 等修复并在 v0.2.16 用本地脚本补齐与部署一致的制品；后续版本起 CI 自动合并 + digest 幂等。
- ✅ 结构治理第十二批：Go `internal/runner/process.go` 983 → 753 行，进程格式/权限/提示词纯辅助迁到 `process_format.go`（244 行）+ 单测；Web `ChatTranscriptSnapshot.ts` 592 → 454 行，工具格式化辅助迁到 `ChatTranscriptToolFormat.ts`（154 行）+ 单测。
- ✅ v0.2.16：版本统一、CHANGELOG（compare 链接）、tag 与 GitHub Release，以及全量重建部署与 `scripts/smoke.sh` 线上验收。

## P18 维护批次（2026-12-19）

- ✅ 对齐 CI/本地 runtime 构建差异并定发布标准：差异源于 CI 与本地工具链版本不同（CI 未 pin：Go 解析 1.26.0 / Bun 1.3.11 / Rust stable + 系统 gcc；本地 Go 1.26.12 / Bun 1.4.5 / Rust 1.96.0 + gcc-11 包装）；`release-assets.yml` 固定 Go 1.26.12 / Bun 1.4.5 / Rust 1.96.0。**发布标准 = CI 构建产物**：部署直接使用 Release 下载的 server/runtime(+json)/web，部署后以 `scripts/verify-release-assets.sh --tag vX.Y.Z` 硬校验 Release 资产 sha 与部署文件一致（不一致即失败）；同步写入 `docs/release-checklist.md` 与 `docs/self-hosting*.md`。
- ✅ 依赖升级：合入 `apple-cf` 0.11.7 → 0.12.0（Dependabot 分支 `dependabot/cargo/apps/runtime/apple-cf-0.12.0`），`cargo test --features headless --locked` 与 runtime 构建通过。
- ✅ 结构治理第十三批：Go `internal/bots/life.go` 869 → 663 行，wake/sleep/cron/告警纯辅助迁到 `life_helpers.go` + 单测；Web `HostBotTimeline.tsx` 554 → 466 行，`ImBubble` 与模型辅助迁到 `hostBotTimelineModel.tsx` + 单测。
- ✅ v0.2.17：版本统一、CHANGELOG（compare 链接）、tag 与 GitHub Release，CI 四绿（release-assets run `50424507999` 两 job success）；实测 CI runtime（ubuntu-latest/24.04）在本机 22.04 报 `GLIBC_2.38/2.39 not found`，已将 runtime runner 改为 ubuntu-22.04（`74e5660`，PAT 无 Actions dispatch 权限，待下个 tag 验证）；v0.2.17 部署采用 CI 的 server/web + 本地构建 runtime(+json)（`--runtime-only` 合并 SHA256SUMS），`scripts/smoke.sh` 7/7 与 `scripts/verify-release-assets.sh` 6/6 均 PASS。

## P19 维护批次（2026-12-19）

- ✅ ubuntu-22.04 CI runtime 验证与唯一发布标准：`release-assets.yml` 的 `runtime` job 固定 `ubuntu-22.04`（glibc 2.35），v0.2.18 tag push 实测；Release 5 个资产全部由 CI 构建（server/web/runtime/runtime.json/SHA256SUMS），部署直接使用 CI runtime，`scripts/verify-release-assets.sh --tag v0.2.18` 硬校验 Release 与部署一致。
- ✅ 宿主兼容要求固化：README / README.en / quickstart / self-hosting 明确预编译 runtime 需 glibc ≥ 2.35（Ubuntu 22.04+），24.04 产物 GLIBC_2.38/2.39 不可用于 22.04；release-checklist 写明「CI 构建为唯一标准」与不兼容时的 patch tag 处理流程。
- ✅ 结构治理第十四批：Go `internal/common/store/session_history.go` 760 → 552 行，标题/摘要/回放分页纯辅助迁到 `session_history_format.go` + 单测；Web `hostContentTabs.ts` 645 → 408 行，架子/布局操作迁到 `hostContentTabsLayout.ts` + 单测。
- ✅ v0.2.18：版本统一、CHANGELOG（compare 链接）、tag 与 GitHub Release；`release-assets` run `50426832269` success（assets + **ubuntu-22.04 runtime** 两 job success），CI runtime `b0ca76f8…`/23,285,096 B 在宿主 22.04（glibc 2.35）`--help` 与隔离连接重试均正常；Release 5 个资产全部为 CI 产物，部署 CI runtime 后 `scripts/smoke.sh` 7/7、`scripts/verify-release-assets.sh --tag v0.2.18` 6/6 PASS。CI `flutter` attempt1 `Build debug APK` 失败（外部构建瞬时问题），UI 重跑 attempt2 success；`cargo` 外部 workflow 本批无依赖变更未触发（apple-cf 0.12 的 cargo run 50424655672 success 已在 P17/P18 记录）。

## P20 维护批次（2026-12-19）

- ✅ 「添加本机」向导加固：生成安装命令前只读检查 `/api/runtime/version?os=…&arch=…`，制品缺失时在引导卡片与新建助手工作环境面板给出可执行指引（`bun run build:runtime` 或从 Release 取 `autoai-runtime-<os>-<arch>` + `.json` 放入 `.ws-agents/runtime-artifacts/`），避免复制命令后才发现 `runtime binary not found`；新增前端平台检测/查询逻辑单测。
- ✅ 首次体验端到端核查（隔离环境）：local 登录 → 假 provider（不可达 base URL，无真实 LLM 调用）→ 设备票据 + runtime 上线 → 新建助手 → 首条消息返回可读的 `turn.terminal status=failed reason=model_error`（connection refused）→ 删除助手/设备并销毁临时 PG/网关/runtime；记录缺口：唯一默认 provider 不能直接删除（需先设其它默认），临时环境整体销毁后数据归零。
- ✅ 结构治理第十五批：Go `internal/agentloop/session.go` 842 → 770 行，env/usage/MCP/LLM 辅助迁到 `session_helpers.go` + 单测；Web `webHostRuntime.ts` 568 → 539 行，user/websocket/reconnect 辅助迁到 `webHostRuntimeModel.ts` + 单测。
- ✅ v0.2.19：版本统一、CHANGELOG（compare 链接）、tag 与 GitHub Release；`release-assets` run `50429292313` success（assets job 155598445047 + runtime job 155598775685，ubuntu-22.04），5 个资产全部 CI 产物（server `47500d3a…`/17,641,737 B、web `b9de560e…`/1,023,911 B、runtime `68dd7316…`/23,285,216 B、json `8c509a60…`/235 B、SHA 370 B）；部署后 `scripts/smoke.sh` 7/7、`scripts/verify-release-assets.sh --tag v0.2.19` 6/6 PASS。CI `flutter` attempt1 `Build debug APK` 因阿里云 Maven 镜像 502 失败（外部瞬时），UI 重跑 attempt2 success；`cargo` 外部 workflow 本批无依赖变更未触发。


## P21 维护批次（2026-12-19）

- ✅ 模型设置默认服务商 UX：多服务商时禁止直接删除默认（提示先设其它为默认），卡片显示「当前默认」与引导文案；唯一默认可删除并在无默认时给出警告提示；后端允许删除唯一默认并返回 `configured:false, source:"none"`；前后端单测覆盖。（R41 已移除模型设置功能，见文首说明）
- ✅ 首条消息 `model_error` 可读展示：服务端 `failedReasonText` 为 `model_error`/`empty_output` 等补齐中文文案并与前端 `humanizeSessionError` 对齐；`turn.terminal` 失败优先展示 `resultText`，时间线补系统气泡且对服务端已发同文错误去重；新增单测。
- ✅ Flutter CI 稳定性：`flutter.yml` 增加 Gradle/pub 缓存与 3 次重试；`settings.gradle.kts` / `build.gradle.kts` 将 Google/Maven Central 置于阿里云镜像之前（镜像保留为回退）。
- ✅ 结构治理第十六批：Go `internal/bots/module.go` 762 → 626 行（`module_helpers.go` + 单测）；Web `projectBotEntries.ts` 502 → 420 行（`projectBotEntriesFormat.ts` + 单测）。
- ✅ v0.2.20：版本统一、CHANGELOG（compare 链接）、tag 与 GitHub Release；CI 三 run 与 release-assets（assets + ubuntu-22.04 runtime）均 success；部署 CI 资产后 `scripts/smoke.sh` 7/7、`scripts/verify-release-assets.sh --tag v0.2.20` 6/6 PASS。

## P22 维护批次（2026-12-19）

- ✅ 开源合规补齐：核对 LICENSE / NOTICE / SECURITY / CONTRIBUTING / CODE_OF_CONDUCT / Issue 与 PR 模板；新增公开的第三方许可类型摘要 `docs/third-party-licenses.md`（仅许可类型与项目名），并按当前 Go modules / Cargo.lock / bun.lock 刷新 `docs/licenses/third-party-inventory.md`；`CODE_OF_CONDUCT.md` 升级为完整 Contributor Covenant 2.1；扫描仓库确认无内部主机、凭据或专有二进制。
- ✅ 增长与可传播：`README.md` / `README.en.md` / `docs/launch.md` / `docs/demo.md` 更新到 v0.2.20 能力（模型设置、默认服务商切换/删除指引、可读报错、添加本机只读预检）；在 v0.2.20 部署上重拍工作台 / Onboarding / 模型设置截图并更新引用；输出可直接发社区的中文发布公告。（R41 已移除模型设置功能，见文首说明）
- ✅ 结构治理第十七批：Go `internal/voice/upstream.go` 808 → 757 行（`upstream_format.go` + 单测）；Web `features/plugin-center/WorkspaceManager.tsx` 529 → 463 行（`workspaceManagerModel.ts` + 单测）。
- ✅ v0.2.21：版本统一、CHANGELOG（compare 链接）、tag 与 GitHub Release；部署 CI 资产后 `scripts/smoke.sh` 7/7、`scripts/verify-release-assets.sh --tag v0.2.21` 6/6 PASS。

## P23 维护批次（2026-12-19）

- ✅ Docker 一键体验修复：`Dockerfile` 删 `# syntax=docker/dockerfile:1`、补 `COPY scripts scripts`、`oven/bun:1.4.5`，`build:web` 支持 `AUTOBOT_BUILD_WEB_SKIP_INSTALL=1`/`--skip-install` 跳过内层安装；CI/packageManager/文档统一 Bun 1.4.5；新增 `scripts/check-docker-config.sh`（接入 CI）与 `dockerConfig.test.ts` 静态校验。
- ✅ 结构治理第十八批：Go `internal/agentloop/compact.go` 887 → 761 行（`compact_messages.go` + 单测）；Web `features/chat/session/ChatSession.ts` 971 → 916 行（`chatSessionEvents.ts` + 单测）。
- ✅ v0.2.22：版本统一、CHANGELOG（compare 链接）、tag 与 GitHub Release；部署 CI 资产后 `scripts/smoke.sh` 7/7、`scripts/verify-release-assets.sh --tag v0.2.22` 6/6 PASS。
- ✅ Docker 镜像实跑复测：在打包机 pkg100v（10.16.211.44）用 v0.2.22 原样仓库 `docker compose up --build -d` 一次构建成功（镜像 `sha256:21f913d5…b1af4`，≈108.8 MB），healthz 7 模块、首页哈希、模型设置页、登录周期与日志 0 ERROR 全过，随后 `down -v` 全量清理（报告 `autobot-p24-docker-report.md`）。（R41 已移除模型设置页，见文首说明）

## P25 易用性批次（2026-12-19）

- ✅ 运行时获取体验：「添加本机」弹窗先只读检查当前平台 runtime 制品，显示「正在检查 / 已就绪（含版本）/ 缺失」；缺失时给出 `bun run build:runtime` 或从 Release 下载同名 `.json` 的可执行指引，制品就绪后才生成安装命令；Go 侧缺失制品错误改为中文并带文件名、构建命令、Release 与目标目录。
- ✅ 首次使用引导：输入框上方常驻「尚未配置默认模型：现在发送会失败」提示条（含「去配置」直达），每 8 秒与窗口聚焦时只读刷新，配好后自动消失；OnboardingCard 每 5 秒只读刷新模型状态，配置完成即变为「已配置」。
- ✅ 常见错误文案：PostgreSQL 连接/迁移失败与 runtime 制品缺失均给出中文可操作提示（提示 `DATABASE_URL`/`PG_*`、数据库是否启动、端口与账号权限），不泄露密钥。
- ✅ 文档与发布：README 中英、quickstart 中英与 CHANGELOG 更新；roadmap 记录本批次；预编译 runtime 制品仍仅 linux-x64（Windows/macOS 需在对应平台 `cargo build`，已在 CHANGELOG 说明）。
- ✅ v0.2.23：版本统一、CHANGELOG（compare 链接）、tag 与 GitHub Release；部署 CI 资产后 `scripts/smoke.sh` 7/7、`scripts/verify-release-assets.sh --tag v0.2.23` 6/6 PASS。

## P26 上手体验与部署文档批次（2026-12-19）

- ✅ 首次上手全链路走查：在隔离目录按 README/quickstart 从零实跑（独立端口 8765 + 独立 PostgreSQL 数据目录 + 临时数据，用完清理），修复 `scripts/quickstart.sh` 环境变量 `WS_PORT` 不生效问题并补静态测试 `quickstartPort.test.ts`；其余卡点（Release 产物无执行位、runtime 地址须用 `ws://`、`POST /api/bots` 需带 `title`+`workspaceDevice`、`psql` 需 libpq）已写入部署文档与 FAQ。
- ✅ 截图与演示刷新：在隔离实例上用已登录页面重拍工作台/Onboarding/模型设置/添加本机/新建助手/登录页截图，更新 README 中英与 `docs/demo.md` 引用及来源说明，不含任何密钥或真实账号。（R41 已移除模型设置功能，见文首说明）
- ✅ 部署文档强化：`docs/self-hosting.md` 中英新增 §1.1 三条路径、§4.4 Docker Compose 一键部署（端口/环境变量/备份/升级/回滚）、§4.5 Release 产物手动部署（`VER=0.2.24`、`chmod` 坑、升级/回滚）、§7 常见部署问题 12 行；quickstart 与 README 入口对齐。
- ✅ 运营口径说明：查清 `web_sessions=1` 与 `users=0` 差异原因（本地登录只写浏览器登录态、不写账号表，账号表仅 OAuth/OIDC 写入），写入 `autobot-ops-snapshot.py` 注释/输出标签与 `docs/faq.md` 中英。
- ✅ v0.2.24：版本统一、CHANGELOG、tag 与 GitHub Release；部署 CI 资产后 `scripts/smoke.sh` 7/7、`scripts/verify-release-assets.sh --tag v0.2.24` 6/6 PASS。

## P27 GitHub 分发补齐批次（2026-12-19）

- ✅ GHCR 镜像发布：新增 `.github/workflows/docker-image.yml`，tag `v*` 时用仓库根 `Dockerfile` 构建 `linux/amd64` 镜像并推送 `ghcr.io/songzhang-coder/autobot`（`:vX.Y.Z` / `:X.Y.Z` / `:latest`，`permissions: contents: read, packages: write`，`docker/login-action` 用内置 `GITHUB_TOKEN`），摘要打印到 job summary，并把 `autobot-image-<version>.tar.gz` + `.sha256` 挂到同一个 Release 供离线/内网使用。
- ✅ 镜像部署验收：在打包机（pkg100v）用 `docker load` 离线 tar（匿名拉取受限时）或 `docker pull` 起临时项目名 + 临时端口，验收 `/healthz` 七模块、首页哈希与发布 index 一致、本地登录周期、容器日志 0 ERROR，随后 `down -v` / `rmi` / 删目录与远端 sudo 密码文件。
- ✅ 多平台 runtime：`release-assets` 的 runtime 作业改为 matrix（`ubuntu-22.04`→linux-x64、`macos-26-intel`→darwin-x64、`macos-latest`→darwin-arm64、`windows-latest`→windows-x64），各平台产物经 `upload-artifact`/`download-artifact` 汇总后一次性合并进 `SHA256SUMS.txt`；`scripts/upload-release-assets.sh` 支持可重复的 `--runtime-file`。
- ✅ 文档与易用性：`docs/self-hosting` 中英新增 §4.6「用预构建镜像部署（GHCR）」（拉取/digest/`docker run`/升级回滚/离线 tar/包可见性），§1.1 部署路径表加一行；README 中英快速开始加 `docker pull` 选项；`scripts/check-docker-config.sh` 增加镜像工作流权限/tag 与文档拉取命令校验；网关「制品缺失」错误提示当前已就位平台。
- ✅ v0.2.25：版本统一、CHANGELOG、tag 与 GitHub Release（含多平台 runtime 与镜像归档）；部署后 `scripts/smoke.sh` 7/7、`scripts/verify-release-assets.sh --tag v0.2.25` 6/6 PASS。

## P28 镜像开箱即用与多架构批次（2026-12-19）

- ✅ 镜像内置 runtime：构建期把 `autoai-runtime-<platform>` 与 `.json` 清单放进 `/app/.ws-agents/runtime-artifacts/`（`amd64→linux-x64`、`arm64→linux-arm64`），用清单 `sha256` 与 `version` 双重校验；`docker run` 后 `/api/runtime/version` 直接返回版本、可直接新建会话，不必再 `bun run build:runtime`。
- ✅ 镜像运行依赖：最终镜像安装 `libasound2`（runtime 二进制链接 `libasound.so.2`，Debian slim 默认没有；缺失时 runtime 起不来，安装脚本的 ALSA 步骤还会因镜像里没有 `sudo` 失败），`check-docker-config.sh` 与 `dockerConfig.test.ts` 增加门禁。
- ✅ 容器内「添加本机」：镜像增加 `docker/entrypoint.sh`（`ENTRYPOINT`）在启动前补 `/etc/machine-id`（容器内没有 systemd，runtime 会因「缺少机器标识」算不出 deviceId），`check-docker-config.sh` 与 `dockerConfig.test.ts` 增加门禁；pkg100v 实测镜像内 runtime 注册 + 建会话通过（容器内测试时把 install.sh 生成的 `localhost:18767` 改为容器回环 `127.0.0.1:8765`，宿主机正常流程用默认地址即可）。
- ✅ 多架构镜像：`docker-image.yml` 先在 `ubuntu-22.04`/`ubuntu-22.04-arm` 原生构建两平台 runtime，再用 buildx + QEMU 推 `linux/amd64` + `linux/arm64` manifest list（Web/Go 阶段交叉编译，QEMU 只用于最终 debian 阶段），amd64 离线 tar 依旧挂 Release；CI 传 `RUNTIME_REQUIRED=1`，缺制品即失败。
- ✅ 校验与脚本站：新增 `scripts/check-ghcr-image.sh`（匿名校验 digest/平台，Accept 必须含 `application/vnd.oci.image.index.v1+json`，只带 docker v2 会 404）与 `scripts/fetch-runtime-for-docker.sh`（离线预置 `docker/runtime/<platform>/`）；`check-docker-config.sh` 增加内置 runtime、多架构、两脚本与文档措辞门禁。
- ✅ 文档与易用性：README 中英顶部 `docker pull` 说明 `linux/amd64 + linux/arm64`、开箱即用；§4.4/§4.5 说明 arm64（Release 的 server 产物仍是 amd64，arm64 服务器走 Compose/镜像路径）；§7 增加「镜像构建取不到 runtime 制品」的处置。
- ✅ v0.2.26：版本统一、CHANGELOG、tag 与 GitHub Release（五平台 runtime + 镜像归档 + SHA256SUMS）；部署后 `smoke.sh` 7/7、`verify-release-assets.sh --tag v0.2.26` 6/6。

## P29 arm64 实机验证与运维脚本批次（2026-12-19）

- ✅ arm64 实机验证：新增 `.github/workflows/arm64-verify.yml`（push main / tag `v*`，可选 workflow_dispatch），在 GitHub `ubuntu-24.04-arm` runner 上拉取 GHCR 镜像跑 healthz/runtime version/首页/登录周期/日志，并下载 Release `autoai-runtime-linux-arm64` 校验 sha256 与 `--version`/`--help`；结果写入 job summary。
- ✅ `scripts/smoke.sh` 部署发现：新增 `--deploy-dir` / `AUTOBOT_DEPLOY_DIR` 等环境变量，未传参时自动发现 `.autobot/quickstart-gateway.pid` 或同盘 `../autoai-deploy`，找不到时中文报错并以 2 退出，避免读到仓库旧默认路径；新增 `scripts/check-smoke-defaults.sh` 接入 CI 与 `smokeScript.test.ts`。
- ✅ 易用性：`autoai-runtime --version` 打印版本；部署文档中英与 release checklist 写明 `--deploy-dir` 用法。
- ✅ 结构治理：`internal/agentloop/llm/openai.go` 拆为 `openai.go`（流式/分发）与 `openai_encode.go`（请求编码），新增 `openai_encode_test.go`。
- ✅ v0.2.27：版本统一、CHANGELOG、tag 与 GitHub Release；部署后 `smoke.sh` 7/7、`verify-release-assets.sh --tag v0.2.27` 6/6。

## P30 macOS/Windows runtime 实机验证与镜像 provenance 清理批次（2026-12-19）

- ✅ 镜像 provenance：`docker-image.yml` 的 `build-push-action` 设 `provenance: false`，新版本 GHCR manifest list 只含 `linux/amd64` + `linux/arm64`；`scripts/check-ghcr-image.sh` 新增「无 unknown 平台」断言，`check-docker-config.sh` 增加对应门禁，自托管文档中英写明。
- ✅ macOS/Windows runtime 实机验证：`release-assets.yml` 的 runtime job 在 `macos-26-intel` / `macos-latest` / `windows-latest` 真实 runner 上执行刚构建的制品 `--version` 并断言等于发布版本（结果写入 job summary）。
- ✅ 易用性：runtime 缺制品指引给出可直接下载的 GitHub Release 链接，Windows 使用 `.exe`（含 `.json`），单测覆盖。
- ✅ 结构治理：`apps/server/internal/channel/manager.go` 拆出 `manager_prompt.go`（提示词入队/执行与控制消息），新增 `manager_prompt_test.go`。
- ✅ v0.2.28：版本统一、CHANGELOG、tag 与 GitHub Release；部署后 `smoke.sh` 7/7、`verify-release-assets.sh --tag v0.2.28` 6/6。

## P31 Dependabot 收口与 arm64 注册建会话批次（2026-12-19）

- ✅ Dependabot：#4/#6/#9 均为「up-to-date」关闭（apple-cf 0.12 / cpal 0.18 / typescript 7.0.2 已在 main），无 open PR。
- ✅ arm64 全链路：`arm64-verify.yml` 在真实 `ubuntu-24.04-arm` runner 上用临时 PG + 网关创建设备令牌、启动镜像内置 arm64 runtime 注册，再 `POST /api/sessions` 建会话成功，容器日志 0 ERROR。
- ✅ 易用性：runtime 缺制品指引给出可直接复制的 `curl` 下载命令（二进制 + 同名 `.json`），单测覆盖。
- ✅ 结构治理：`runtime_install.go` 的制品路径/平台归一化 helpers 拆到 `runtime_artifact.go`，新增别名归一化单测。
- ✅ v0.2.30：版本统一、CHANGELOG、tag 与 GitHub Release；部署后 `smoke.sh` 7/7、`verify-release-assets.sh --tag v0.2.30` 6/6。

## P33 文档修正、易用性与结构治理批次（2026-12-19）

- ✅ 文档：修正 v0.2.30 拆分后 `browser_desktop.go` 行数笔误（728 → 实测 721），同步 Release body、发布说明与 P32 报告。
- ✅ 易用性：缺 runtime 指引给出一段可直接复制的「下载二进制 + 同名 `.json` + SHA256 校验」命令（Linux/macOS/Windows），三平台单测覆盖。
- ✅ 文档：README 中英、quickstart 中英、自托管文档中英补齐 runtime 制品 SHA256 校验步骤。
- ✅ 结构治理：`apps/server/internal/channel/acp_usage.go` 由 842 行降到 749 行，上下文用量逻辑拆到 `acp_usage_context.go`（95 行）并补单测。
- ✅ v0.2.31：版本统一、CHANGELOG、tag 与 GitHub Release；部署后 `smoke.sh` 7/7、`verify-release-assets.sh --tag v0.2.31` 6/6。

## 长期（持续）


- **可获得与传播**：中英文 README 与截图/demo 更新（含短视频/GIF）、5 分钟上手指南、规范的 Release Notes、Issue/PR 模板与社区渠道。
- **稳定性**：定期健康巡检、发布前检查清单（备份、哈希、回滚路径）、Go/Web/Rust 回归测试、日志与错误信息降噪。
- **代码质量**：拆分超大文件、补齐关键路径单测、统一 API 与错误约定。
- **产品能力**：降低运行时门槛（自动下载/引导安装与进度显示）、插件/模板市场雏形、移动端（Flutter）构建与分发说明。

## English summary

**Goal:** make autobot easy enough to go from clone to a first AI reply in under 10 minutes, and make the project easy to discover, trust, and share.

**Near term (done in v0.1.2):** public roadmap, `scripts/quickstart.sh` one-command setup (dependency checks, local dev PostgreSQL, builds, local login and model setup hints; `--dry-run` / `--no-runtime`), and consistent autobot branding.

**Delivered in v0.2.0:** dismissible three-step onboarding and standalone model settings, model-provider API + UI with hot default switching, zero-config local login with `WS_LOCAL_LOGIN=1`, synchronized v0.2.0 artifacts, and a Docker Compose quick start. (Model settings and the model-provider API were removed in v0.2.94; see the notice at the top of this file.)

**Long term:** documentation and demo improvements, release automation, stability and test coverage, code cleanup, runtime installation UX, plugin/template ecosystem, and mobile distribution notes.

Feedback and contributions are welcome at <https://github.com/songzhang-coder/autobot>.
