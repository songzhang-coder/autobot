# v2 预发布试用指南（alpha）

面向第一次跑 v2（runtime 内置常驻 bot）的人：先在 10 分钟内跑起一个本地 bot，再按需接入网关托管。
背景与协议见 [v2.md](v2.md)、节点部署见 [v2-node.md](v2-node.md)、运维见 [v2-ops.md](v2-ops.md)。

> **alpha 期提示**：v2 分支版本为 `2.0.0-alpha.N`（当前 `2.0.0-alpha.7`），与 main 的稳定线 `v0.2.x` 并行。
> 自 `v2.0.0-alpha.4` 起（alpha.3 已弃用），Release 的 5 平台 runtime（`linux-x64`/`linux-arm64`/`darwin-x64`/`darwin-arm64`/`windows-x64.exe`，各带 `.json`）
> **内置 `v2-bot`/`v2-node` 特性**（alpha.2 及更早资产不含，`--v2-daemon`/`--v2-node` 会报 `unknown argument`；
> `v2.0.0-alpha.3` 因 Windows runtime 编译失败仅上传 3/13 资产，已弃用；`v2.0.0-alpha.4` 的 Windows `.json` 曾非合法 JSON（已修补），建议直接使用 alpha.7 起的资产）；
> 请以各次 [Release 资产清单](https://github.com/songzhang-coder/autobot/releases) 与 `--v2-status` 实测为准。急用旧资产可先按下面「自编译 runtime」。

## 两条路径怎么选

| 路径 | 需要网关 | 适合 | 启动命令 |
|---|---|---|---|
| **A. 纯本机常驻** | 否 | 先验证定时唤醒 + 本地模型/自带 Key | `--v2-daemon` |
| **B. 网关托管节点** | 是（`WS_V2_NODE=1`） | Web 工作台建 bot、网关下发 provider 凭据、节点归属 | `--v2-node` |

两条路径共用同一份 runtime 配置（`--config PATH`）和同一个本地库（默认 `~/.local/share/autobot/runtime-v2.db`）。

## 第一步：准备 runtime

- 下载 Release 的 `autoai-runtime-<平台>` 与同名 `.json` 清单，按 [quickstart.md](quickstart.md) 的校验命令核对 SHA256 后 `chmod +x`。
- 若所用 alpha 资产不含 v2 特性（或要自己编译）：安装 Rust 1.96+ 后本机编译（需要 `curl`，模型调用走系统 `curl`）：

```bash
cd apps/runtime
cargo build --release --features headless,v2-bot,v2-node
# 产物：target/release/autoai-runtime
```

## 第二步：生成配置并校验（A、B 都做）

```bash
autoai-runtime --v2-init --config ~/.config/autobot/v2.json --bot-id my-bot --model gpt-4o-mini
# 已有文件不会被覆盖；要重写加 --force。模板不含任何密钥，只写 apiKeyEnv
chmod 600 ~/.config/autobot/v2.json
mkdir -p ~/autobot-workspace   # 模板 workspaceRoot（默认 ~/autobot-workspace）需存在且可写，否则 --v2-doctor 的 workspace 项会 FAIL

# 编辑 v2bot.llm：baseUrl / model / apiKeyEnv（默认 OPENAI_API_KEY），按需改 v2bot.bots[].wakeCron
# 注意模型取值：v2bot.bots[].model 非空时优先于 v2bot.llm.model（--v2-init --model X 会同时写入两处）；换模型请两处都改，或把 bots[].model 留空
export OPENAI_API_KEY=...   # 不要写进命令行参数或配置文件明文
autoai-runtime --v2-check-config --config ~/.config/autobot/v2.json   # 输出脱敏摘要；rc=0 才继续
```

本地模型（Ollama / vLLM）：把 `v2bot.llm.baseUrl` 设为 `http://127.0.0.1:11434/v1` 或 `http://127.0.0.1:8000/v1`，
模型名用服务端实际名称（如 `qwen2.5:7b`、`Qwen/Qwen2.5-7B-Instruct`；同时把 `v2bot.bots[].model` 改成同名或留空以回退到 `v2bot.llm.model`），详见 [llm-config.md](llm-config.md)。

## 第三步：路径 A —— 纯本机常驻

```bash
autoai-runtime --v2-daemon --config ~/.config/autobot/v2.json
```

- 前台运行（不 daemonize、不监听端口）：首次读取 `v2bot.bots[]` 写入本地库（`source='local'`），拿 `<dbPath>.lock` 单进程锁，
  恢复中断运行，然后按 `wakeCron` / `wakeOnce` / 睡眠与失败退避调度；`SIGTERM` 直接退出。
- 模板里的 `bots[0].wakeCron` 默认是每天 09:00（`0 9 * * *`，`Asia/Shanghai`）；想立刻试一次可把 `wakeOnce` 设为 `true`。

## 第四步：路径 B —— 网关托管节点（可选）

1. **网关开启节点通道**：在启动网关的环境（`.env` 或 shell）设置 `WS_V2_NODE=1`，例如在
   [quickstart.md](quickstart.md) 的 `./scripts/quickstart.sh` 或 compose 前 `export WS_V2_NODE=1`；未开启时 `/ws/v2/node` 返回 404。
2. **创建节点并签发 token**：打开 Web 工作表「设置 → Runtime 节点」深链 `/settings/nodes`，填名称创建；
   **明文 token 只在创建/轮换弹窗里出现一次**，复制后写入 `~/.config/autobot/node.token` 并 `chmod 600`。
   curl 写法（`POST /api/runtime/nodes`）见 [v2-node.md §2](v2-node.md#2-节点身份与-node-token)。
3. **改 runtime 配置**：把 `v2bot.node` 的 `enabled` 改为 `true`，`url` 设为 `ws://127.0.0.1:8765/ws/v2/node`（端口随网关），
   `tokenFile` 设为 `~/.config/autobot/node.token`；`v2bot.llm` 保留作离线兜底。再跑一次 `--v2-check-config`，摘要里应出现 `node: enabled=true token=configured`。
4. **启动节点**：

```bash
autoai-runtime --v2-node --config ~/.config/autobot/v2.json
# stderr 只打印 nodeId/url/token=configured，不打印 token
```

5. **建 bot 并分配**：在 Web 工作台（或 `POST /api/bots`）创建 bot；到 `/settings/nodes` 把 bot 分配给该节点，
   或 `POST /api/runtime/nodes/<ref>/bots` `{"botId":"..."}`。网关是 bot 权威来源，离线节点重连后自动补发分配与配置。
6. **定时唤醒**：本地路径用 `v2bot.bots[].wakeCron`（5 段 cron + `tz`）；网关托管路径在网关侧配置 bot 的周期唤醒并分配给节点。

## 第五步：看状态与自检

```bash
autoai-runtime --v2-status --config ~/.config/autobot/v2.json        # 只读：schema/计数/bots/nextWakeAt/providers/node
autoai-runtime --v2-status --json --config ~/.config/autobot/v2.json # 机器可读；空库（配置存在、db 未创建）schemaVersion=0 退出 0；配置文件不存在时退出码 1
autoai-runtime --v2-doctor --config ~/.config/autobot/v2.json        # 离线自检（配置/DB/workspace/curl/LLM/锁等），全 PASS 退出 0
```

`--v2-status` 不取锁、不启动调度、不写库，可随时执行；摘要与日志都不含 token/key 明文。

## alpha 之间升级

- 换用新 alpha：先停旧 `--v2-daemon`/`--v2-node` 进程 → **备份本地库**（默认 `~/.local/share/autobot/runtime-v2.db`，如 `cp -a` 带日期后缀）→ 用新 Release 的 `autoai-runtime-<平台>` 与同名 `.json` 覆盖原二进制（按 [quickstart.md](quickstart.md) 校验 SHA256 并 `chmod +x`）。
- `~/.config/autobot/v2.json`、`~/.config/autobot/node.token` 与本地库默认保留，**无需重新 `--v2-init`**；启动时仅做只向前 schema 迁移，失败会回滚（细则见 [v2-upgrade-runbook.md](v2-upgrade-runbook.md)）。
- 升级后跑一次 `--v2-check-config` 与 `--v2-status` 确认；回滚只需换回旧二进制并恢复备份的 db 文件。

## 排障 5 条

1. **`--v2-daemon`/`--v2-node` 报 `unknown argument` 或没有 runtime**：所用二进制不是带 v2 特性的构建。
   alpha.2 及更早资产不含 v2 特性——按第一步自编译 `--features headless,v2-bot,v2-node`，或改用 alpha.3+ 资产；`--features headless` 构建只有旧设备能力。
2. **token 报错 / `--v2-node` 退出码 2**：检查 `stat -c %a ~/.config/autobot/node.token` 必须为 `600`（其它权限一律拒绝），
   或改用 0600 文件；`--v2-check-config` 摘要 `token=configured|missing`，不要用命令行参数传 token（会进 shell history）。
3. **`v2-daemon lock busy`（退出码 2）**：同一个 `dbPath` 已有 `--v2-daemon` 在跑（锁文件 `<dbPath>.lock`）；先停掉旧进程，不要手删运行中的锁文件。
4. **schema 版本提示 / 只读命令报版本过低**：`--v2-status` 对不存在的库返回 `schemaVersion=0` 并退出 0（不建库）；
   旧版本库由 `--v2-daemon`/`--v2-node` 启动时按顺序迁移（只向前、失败回滚），升级前备份本地 db 文件，细则见 [v2-upgrade-runbook.md](v2-upgrade-runbook.md)。
5. **`/ws/v2/node` 返回 404 / 连不上网关**：网关未设 `WS_V2_NODE=1`，或 `v2bot.node.url` 的端口/路径写错；
   quickstart 默认网关端口 `8765`，路径应为 `/ws/v2/node`；确认 `curl -fsS http://127.0.0.1:8765/healthz` 正常。

## alpha 期能力边界

- **定位**：v2 是预发布实验线，不替代 main 的 `v0.2.x`；适合本机试用、验证常驻 bot 与网关节点托管，暂不建议直接生产/公网暴露。
- **本地数据**：会话/记忆/用量在本地 SQLite（默认 `~/.local/share/autobot/runtime-v2.db`），网关侧表独立命名；模型只支持 OpenAI 兼容 `chat/completions`（非流式）。
- **工具与权限**：`exec` 默认关闭；节点 `permissionPolicy` 默认 `deny`（可选 `readonly`/`ask`/`allow`），不要随意放开 `allow`。
- **安全**：`WS_LOCAL_LOGIN=1` 仅限本机调试，对外部署必须关闭并配置正式登录与 HTTPS；token/`AUTOBOT_SECRET_KEY` 不进日志与截图。
- **验证范围**：Linux 已做端到端验收；macOS/Windows runtime 资产以各次 Release 说明为准，遇到问题请附 `--v2-doctor` 脱敏输出反馈。
