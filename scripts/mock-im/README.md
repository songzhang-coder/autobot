# scripts/mock-im —— 第一方 IM（Telegram）mock 验收套件（R12 / O2a）

在没有真实 Telegram Bot Token 的前提下，离线验收网关侧第一方 IM 通道骨架：

| 文件 | 作用 |
|---|---|
| `mock_telegram.py` | 最小 Telegram Bot API mock：`getUpdates` 长轮询（offset 确认、重复 `update_id` 抑制）、`sendMessage`、`getMe`，外加 `/__admin/*` 测试注入口 |
| `telegram_channel_plugin.py` | 通道插件骨架：轮询 mock `getUpdates` → `POST /api/channel/im/inbound` → 配对码回发；出站回执（JSONL）→ mock `sendMessage`。生产形态由 runtime 的 `autoai.runtime.listen` 与 `channel.reply` 驱动 |
| `run_mock_im_e2e.py` | 一键驱动：临时 PG + 临时网关 + mock + 插件，断言配对/白名单/幂等/撤销/限流/审计/出站 |
| `run_mock_im_e2e.sh` | 工具链探测（PostgreSQL 14+ 私有时加到 PATH/LD_LIBRARY_PATH）后执行驱动 |

## 一键跑

```bash
R12_EVIDENCE_DIR=/home/autoai/v2-r12-evidence/mock-im-e2e \
  scripts/mock-im/run_mock_im_e2e.sh
```

隔离口径：PG、网关、mock 都使用 **随机空闲端口**；禁止使用宿主网关 `18080/18086`，禁止使用宿主 PG
`127.0.0.1:15432`。临时状态全部落在 `/tmp/r12-im-e2e-<run>/`，默认跑完即删；`--keep-work` 保留现场。

## 手动演示（可选）

```bash
# 1) mock（随机端口；状态文件 0600，不含 token）
python3 scripts/mock-im/mock_telegram.py --port 0 --state /tmp/r12-mock-telegram.json
# 2) 注一条入站（sender/chat/message id 为任意测试值）
curl -sS -X POST http://127.0.0.1:<mockPort>/__admin/push -H 'Content-Type: application/json' \
  -d '{"update_id":1,"sender_id":9001,"chat_id":9001,"message_id":101,"text":"你好"}'
# 3) 插件（token 放 0600 文件，禁止写进 argv）
python3 scripts/mock-im/telegram_channel_plugin.py \
  --mock-url http://127.0.0.1:<mockPort> --gateway-url http://127.0.0.1:<gwPort> \
  --bot-id <botId> --token-file /tmp/r12-secrets/mock-token \
  --cookie-file /tmp/r12-secrets/ws_auth --reply-file /tmp/r12-replies.jsonl
```

## 生产接线（真实 Telegram，当前未联调）

- 插件在 runtime 内以长驻 listen 形态运行：`autoai.runtime.listen` + `AUTOAI_CHANNEL_BINDINGS`；
  入站仍 POST `/api/channel/im/inbound`（Runner 身份用 `X-AutoAI-Session-Id`）。
- Bot Token 作为插件加密环境变量（`TELEGRAM_BOT_TOKEN`）下发，**不写磁盘明文、不打印、不进 argv**；
  如需代理再加 `TELEGRAM_API_BASE` / `HTTPS_PROXY`。
- 出站把 runtime 的 `channel.reply` 帧转成 `sendMessage`；`messageId` 用 Telegram 的
  `update.update_id`（跨重试稳定），入站幂等与限流由网关承担。
- 真实联调阻塞项：Bot Token 与可达 Telegram API 的网络出口（见 `docs/v2.md` 对应小节）。
