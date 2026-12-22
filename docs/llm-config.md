# 模型服务商配置（LLM Config）

版本：v0.1.2+（后端 API 已落地；Web 设置页可用这些接口实现）。适用于 `agent.llm_providers` 表与 `/api/llm/*` 路由。

## 数据与优先级

- 表：`agent.llm_providers`（迁移 `065_llm_providers.sql`）。字段：`id`、`name`、`protocol`、`base_url`、`model`、`api_key`、`auth_token`、`is_default`、`created_at`、`updated_at`。
- `is_default` 由部分唯一索引保证至多一个默认；`POST /default` 在事务内先清旧默认再设置新默认。
- 默认模型解析优先级（每次解析现查，切换默认无需重启网关）：
  1. 会话级 `LLM_*`（插件 `session.model` 写入的会话存储，保持既有逻辑）；
  2. 数据库 `is_default=true` 的服务商；
  3. 网关环境变量 `LLM_*`（回落）。
- 未配置任何默认模型时，助手首轮会提示到设置页配置，或设置环境变量 `LLM_*`。
- `GET /api/llm/status` 返回 `source: "db" | "env" | "none"`，供 Onboarding 判断；环境变量来源时只返回 `hasApiKey`/`hasAuthToken`，绝不返回 Key 明文。

## API（均需 Web 登录，未登录 401）

响应遵循 `docs/http-api-standard.md`：`{ "ok": true, "data": ... }`；错误为 `{ "error": true, "message": "..." }`（连通性测试 `/test` 例外，直接返回探测结果对象）。

| 方法与路径 | 说明 |
|---|---|
| `GET /api/llm/providers` | 列表。字段：`id`、`name`、`protocol`、`baseUrl`、`model`、`isDefault`、`hasApiKey`、`hasAuthToken`、`createdAt`、`updatedAt`；**不返回 apiKey/authToken**。 |
| `GET /api/llm/providers/{id}` | 单个服务商（同上公开字段）。 |
| `POST /api/llm/providers` | 新建。必填：`name`、`protocol`、`model`；非 `cursor` 还需要 `baseUrl`。可选 `apiKey`、`authToken`。返回 201。 |
| `PUT /api/llm/providers/{id}` | 更新。字段可省略表示保持不变；`apiKey`/`authToken` 传空字符串也保留旧值，显式 `clearApiKey: true` / `clearAuthToken: true` 才清空。默认服务商更新后仍须有凭据（非 cursor）。 |
| `DELETE /api/llm/providers/{id}` | 删除。默认服务商拒绝删除（`400`），需先把其它服务商设为默认。 |
| `POST /api/llm/providers/{id}/default` | 设为默认；事务内取消旧默认。非 cursor 必须已配置 `apiKey` 或 `authToken`。 |
| `POST /api/llm/providers/{id}/test` | 连通性测试（约 8s 超时）：OpenAI 兼容 `GET {baseUrl}/v1/models`（`Authorization: Bearer <key>`）；Anthropic `GET {baseUrl}/v1/models`（`x-api-key` + `anthropic-version: 2023-06-01`）；`cursor` / realtime 返回明确的「暂不支持自动探测」说明。直接返回 `{ok,status,latencyMs,message}`（不套 `ok/data` 信封，便于直接判断探测结果），错误信息已脱敏并截断。 |
| `GET /api/llm/status` | `{configured, source, provider{...公开字段}, count, encryption{enabled, keyVersion, plaintextCompatible}}`；`encryption` 只描述主密钥配置形态（不含密钥/密文），不返回 Key。 |

## 示例

```bash
# 创建（不设为默认）
curl -sS -X POST http://127.0.0.1:8765/api/llm/providers \
  -H 'Content-Type: application/json' -b "ws_auth=$TOKEN" \
  -d '{"name":"OpenAI","protocol":"openai","baseUrl":"https://api.openai.com/v1","model":"gpt-4o-mini","apiKey":"sk-..."}'

# 设为默认（之后发消息立即使用，无需重启网关）
curl -sS -X POST http://127.0.0.1:8765/api/llm/providers/<id>/default -b "ws_auth=$TOKEN"

# 连通性测试
curl -sS -X POST http://127.0.0.1:8765/api/llm/providers/<id>/test -b "ws_auth=$TOKEN"
```

## Web 设置页

登录后打开任意助手的「助手设置」→「模型」页签：

1. 顶部状态卡显示当前生效来源（数据库默认 / 环境变量 `LLM_*` / 未配置）与一行加密状态（「密钥已加密存储（AES-256-GCM · 主密钥版本 v1）」或「未配置主密钥，密钥以明文兼容模式存储」警告）；数据库默认修改后立即生效，无需重启网关。
2. 列表展示名称、协议、模型、Base URL、默认标记与密钥状态（仅「已保存/未设置」，不显示 Key）。
3. 「添加服务商」/「编辑」表单支持 name、protocol、baseUrl、model、apiKey、authToken；编辑时密钥留空表示保持不变，可勾选「清除已保存的 API Key/Auth Token」。「添加服务商」表单顶部提供常见服务商快捷预设（OpenAI 兼容 / DeepSeek / Anthropic / 自定义），点击只填入协议、Base URL 与建议模型名，不填 Key、不自动保存，用户仍可继续修改。
4. 行内可「设为默认」「测试连通性」（显示 loading、延迟与脱敏 message）、编辑、删除；删除默认项会收到后端提示，需先切换默认。
5. 页面提示「修改后立即生效，无需重启网关」。网络/401/后端校验错误会直接展示后端返回文案。

## 安全边界（重要）

- **密钥只存服务端**：`api_key` / `auth_token` 只用于 kernel → runtime 的模型调用；HTTP 响应、状态接口、列表接口、错误信息和日志均不输出明文，只给 `hasApiKey` / `hasAuthToken`。
- **静态加密已实现（v0.2.3+）**：配置 `AUTOBOT_SECRET_KEY`（32 字节主密钥）后，`api_key` / `auth_token` 以 AES-256-GCM 密文（`enc:v1:...`）存储、读取时透明解密；支持多版本密钥轮换与 `cmd/llm-secrets-migrate` 回填/回滚，详见 [llm-providers-secrets.md](llm-providers-secrets.md)。
- 未配置 `AUTOBOT_SECRET_KEY` 时为明文兼容模式（仅建议本地开发），`/api/llm/status` 的 `encryption.plaintextCompatible=true` 且 Web 模型设置状态卡会给出警告；生产环境请配置主密钥并限制 DB 账号与备份访问。
- 连通性测试错误只返回状态码/截断后的消息，并对可能出现的 key/token 文本做 `[redacted]` 替换。
- 建议在对外部署时通过 HTTPS、限制 `/api/llm/*` 的访问来源（平台已按 Web 登录鉴权），并定期轮换 Key。
- 默认服务商删除被拒绝，避免无默认模型导致会话失败；如需清空默认，请先切换默认或直接维护数据库（运维操作）。

## v2 runtime 的 token 用量与费用估算（O6a）

v2 分支的 runtime 在本地 SQLite 记录模型响应中的 `usage.prompt_tokens` / `completion_tokens` /
`prompt_tokens_details.cached_tokens`，并按 `v2bot.pricing` 可选价格表估算费用：默认价格表为空，
只统计 token 且 `est_cost_micro` 为 NULL（标记「未配置价格」），不会内置或猜测任何服务商价格；
配置价格后仅对新产生的调用估算。价格单位 USD / 1M tokens，cached token 单独计价，费用存 micro-USD。
预算超限时 runtime 在调用模型前暂停唤醒（`wake_runs.status=paused`，中文原因写入 `last_error`），
下一日/月窗口自动恢复。查询用 `autoai-runtime --v2-usage`；完整字段与配置示例见
[v2-ops.md §14](v2-ops.md#14-用量统计费用估算与预算暂停o6a--r14)。

## Ollama / vLLM 三步接入（O6b / R15）

本地模型只需暴露 **OpenAI 兼容** 的 `chat/completions`。下面命令是上游标准用法；模型名、端口与机器性能请按实际环境调整，本文不内置任何价格或性能承诺。

### 第一步：启动本地服务并准备模型

**Ollama**（默认监听 `127.0.0.1:11434`）：

```bash
ollama serve                 # 独立终端保持运行（若已作为系统服务运行可跳过）
ollama pull qwen2.5:7b       # 下载一个支持中文的常用模型（按显存选择其它尺寸）
curl -sS http://127.0.0.1:11434/v1/models   # 应返回 models 列表
```

- OpenAI 兼容 Base URL：`http://127.0.0.1:11434/v1`
- 模型名：与 `ollama list` 显示的名称一致，例如 `qwen2.5:7b`

**vLLM**（默认示例端口 `8000`）：

```bash
pip install vllm             # 或按 vLLM 官方文档用容器安装
vllm serve Qwen/Qwen2.5-7B-Instruct --host 127.0.0.1 --port 8000
curl -sS http://127.0.0.1:8000/v1/models    # 应返回 models 列表
```

- OpenAI 兼容 Base URL：`http://127.0.0.1:8000/v1`
- 模型名：`vllm serve` 的 `served-model-name`（未显式指定时通常为模型路径，如 `Qwen/Qwen2.5-7B-Instruct`）

### 第二步：在 Web 设置页添加服务商

「助手设置」→「模型」→「添加服务商」，点顶部预设 **Ollama（本地）** 或 **vLLM（本地）**：
预设只填协议 `openai`、Base URL 与建议模型名，不填任何密钥、不自动保存。

1. 名称可填 `本地 Ollama` / `本地 vLLM`；按需修正 Base URL 与模型名。
2. API Key 填任意**占位值**（如 `ollama` / `local`）：本地服务通常忽略 `Authorization`，
   但网关要求默认服务商有非空 `apiKey` 或 `authToken`；占位值不是真实密钥，也不要复用线上 Key。
3. 点「测试连通性」（OpenAI 兼容会请求 `{baseUrl}/v1/models`），通过后「设为默认」。
4. 若模型/服务端不支持 OpenAI `tools`，先发纯文本任务验证链路；工具轮次是否可用取决于模型 chat template。

### 第三步：runtime / 网关配置与验证

- **网关托管（推荐）**：设置页保存后网关会把该 provider 下发给在线 v2-node，runtime 用解密凭据调用；
  无需在 runtime 配置里再写一遍密钥。
- **runtime 本地直配（离线/单机）**：在 `v2bot.llm` 写本地地址与模型；密钥可用 `apiKeyEnv`：

```json
{
  "v2bot": {
    "enabled": true,
    "llm": {
      "baseUrl": "http://127.0.0.1:11434/v1",
      "model": "qwen2.5:7b",
      "apiKeyEnv": "LOCAL_LLM_API_KEY",
      "timeoutSec": 120
    }
  }
}
```

验证：

```bash
autoai-runtime --v2-check-config --config ./autobot.json   # 脱敏摘要：baseUrl/model/providerOrder
autoai-runtime --v2-doctor --config ./autobot.json         # llm / workspace / curl / DB 等检查
```

**localhost 与容器注意**：

- `127.0.0.1` 指**进程所在机器**。网关/runtime 跑在容器里时，这是容器自身，不是宿主：
  用宿主可达 IP、Docker Desktop 的 `host.docker.internal`，Linux 可在 `docker run` 加
  `--add-host=host.docker.internal:host-gateway`；或让模型服务监听内网地址。
- Ollama 监听其它地址需设置 `OLLAMA_HOST=0.0.0.0:11434`；vLLM 用 `--host 0.0.0.0`。
  仅在可信内网这样绑定，公网暴露必须加鉴权/反向代理，Ollama/vLLM 本身不是公网网关。
- 本地模型首次加载较慢，`timeoutSec` 建议 120 左右；端口/模型名不一致时表现为连接错误或 404。
- 仅支持 OpenAI 兼容 Chat Completions；Anthropic 协议、非 OpenAI 路径的推理服务不适用。

## provider 失败按配置顺序回退（O6b / R15）

网关下发的 provider 由 runtime 本地缓存（见 [v2-node.md §7](v2-node.md#7-provider-下发与本地缓存)）。
配置 `v2bot.llm.providerOrder` 可指定失败回退顺序：

```json
{
  "v2bot": {
    "llm": {
      "baseUrl": "http://127.0.0.1:11434/v1",
      "model": "qwen2.5:7b",
      "apiKeyEnv": "LOCAL_LLM_API_KEY",
      "providerOrder": ["prov-primary", "prov-backup"]
    }
  }
}
```

- **顺序**：先按 bot 模型匹配到的 provider（`provider_id == model` 或 `providers.model == model`），
  再按 `providerOrder` 中的 provider id 依次尝试，重复项按首次出现去重；`providerOrder` 为空时保持
  旧行为（模型匹配不到就回退本地 `v2bot.llm`）。`providerOrder` 里不存在的/已撤销的 provider 会被跳过。
- **可回退**：网络错误、TLS/DNS/连接失败、超时、HTTP 408/429/5xx、响应 JSON/choices 解析失败。
- **401/403 也回退**：每个 provider 有独立凭据，单个 Key 失效不应阻断链上其它 provider；
  链长有界，日志只记 provider id 与状态码，不打印 Key。
- **不回退**：HTTP 400/404/405/413/422 等其它 4xx（请求/模型契约错误，快速失败，避免把同一错误打到所有 provider）。
- **留痕**：`ChatResponse.attempts` 记录每次尝试（provider id、outcome、是否可回退、耗时）；
  链长 > 1 时 stderr 输出 `phase=llm-fallback` 单行日志（无 Key/密文）；失败最终错误信息按链顺序列出。
  `llm_usage.provider_id` 记录最终成功的 provider；`--v2-check-config` / `--v2-status` / `--v2-doctor`
  的摘要都显示 `providerOrder`。
- 回退只发生在**单个调用内**；不会改写 provider 配置，也不会自动把失败的 provider 设为默认。

