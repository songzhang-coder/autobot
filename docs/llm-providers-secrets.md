# 模型服务商密钥静态加密设计（`agent.llm_providers`）

> **历史说明：已移除（v0.2.94）**。模型设置页与 `/api/llm/*` 管理接口已删除，`/api/llm/status` 不再提供，Web 模型设置状态卡已移除；`secretbox` 仍在运行路径中只读解密既有 `agent.llm_providers` 行，表结构不变、不做破坏性迁移。本文仅作历史设计记录。

状态：**历史设计（当时已实现，2026-12-19；v0.2.94 起模型设置页、`/api/llm/status` 与写接口已移除）**。实现位于 `apps/server/internal/secretbox`、`apps/server/internal/common/store/llm_providers.go`（历史上写入 Seal / 读取 Open；现运行路径仅保留只读解密既有行）与 `apps/server/cmd/llm-secrets-migrate`（回填/轮换/回滚工具）；`GET /api/llm/status` 曾附带 `encryption` 状态对象（仅配置形态，不含任何密钥或密文），Web 模型设置状态卡曾据此展示一行加密状态（该接口与状态卡已随 v0.2.94 移除）；启动时 `secretbox.InitFromEnv()` 解析主密钥（配置无效则 fail closed），未配置主密钥时保持明文兼容并打印一次 warning。表结构未变（仍为 `TEXT` 列），不需要新迁移。

## 1. 当时现状与风险（历史）

`agent.llm_providers` 保存平台默认模型服务商（`id`、`name`、`protocol`、`base_url`、`model`、`api_key`、`auth_token`、`is_default`…）。安全边界目前是：

- API 响应、列表/状态接口、错误消息与日志均**不输出**密钥明文（只返回 `hasApiKey` / `hasAuthToken`）；
- 连通性测试错误已脱敏并截断；
- 但数据库中的 `api_key` / `auth_token` 为**明文列**。

因此，任何能读取数据库（SQL 权限、备份、快照、误导出日志/dump）或读取 `gateway.env` 的人都可以直接拿到模型 Key。对自托管部署，数据库通常由运维者控制，这是可接受的初始信任边界；但备份外泄、只读报表账号、共享 PG 实例会扩大风险面。

## 2. 推荐方案：应用层 AES-256-GCM + 主密钥（`AUTOBOT_SECRET_KEY`）

### 2.1 密钥格式

- 主密钥（KEK）来自环境变量 **`AUTOBOT_SECRET_KEY`**（仅服务端，绝不写入仓库/日志/API 响应）；推荐 32 字节随机值的 base64url 或 hex（例如 `openssl rand -base64 32`）。
- 兼容多版本/轮换：支持 **`AUTOBOT_SECRET_KEYS`**（JSON 或 `v1:base64,v2:base64` 形式）与可选 `AUTOBOT_SECRET_KEY_VERSION`（默认取最新版本），读取时按密文前缀选择对应密钥；新写入始终用当前版本。
- 密文列格式（新增值统一前缀，便于与旧明文区分）：
  - `enc:v1:<base64url(nonce || ciphertext || tag)>`
  - 使用 AES-256-GCM；nonce 12 字节随机（每次加密独立生成）；附加认证数据（AAD）建议绑定 `llm_providers:<id>:<field>`（例如 `llm_providers:3f2c…:api_key`），防止把一行的密文挪到另一行/另一字段仍能解密。
  - 空值保持空串（表示未设置）；不要用空串加密成非空密文，否则 `hasApiKey` 语义会变。
- 主密钥缺失/格式错误时的行为：
  - 启动时若配置了 `AUTOBOT_SECRET_KEY` 但无法解析 → 启动失败（fail closed），避免误写不可解密密文；
  - 未配置主密钥 → 兼容模式：继续读写明文（与当前行为一致）并打印一次 warning（建议仅用于本地开发/过渡期）；一旦配置即对新建/更新密钥加密。
  - 读取密文时找不到对应版本密钥 → 该 provider 视为凭据不可用（返回明确错误，不猜测、不回落明文），并由运维修复密钥环。

### 2.2 代码改动点（下个实现批次）

1. 新增 `internal/secretbox`（或 `internal/common/secret`）：
   - `Seal(plaintext string, aad string) (string, error)` → `enc:v1:...`；
   - `Open(value string, aad string) (string, error)`：`enc:` 前缀走解密；无前缀按明文原样返回（向后兼容）；未知版本/认证失败返回错误；
   - 单元测试覆盖加解密、随机 nonce、AAD 错配、篡改密文、多版本密钥轮换、明文兼容读。
2. `internal/common/store/llm_providers.go`：
   - 写入（Create/Update）前对 `APIKey`/`AuthToken` 调用 `Seal`（AAD 需要 provider id，因此 Update 需在已知 id 时加密；Create 生成 id 后再加密）；
   - 读取（Get/List/DefaultLLMProvider）后调用 `Open` 得到明文供 kernel/探针使用；**API 层仍只暴露 `hasApiKey`/`hasAuthToken`**；
   - 保持密文/明文字段长度兼容（`TEXT` 足够；密文约比明文多 `enc:v1:` + 12 nonce + 16 tag + base64 膨胀 ≈ 40%）。
3. 连接与迁移工具：
   - 不修改表结构（仍为 `TEXT`），不新增列；如需可加注释或非敏感元数据列（`key_version`）但非必需（前缀已携带版本）。
4. 日志与错误：绝不记录 `Seal` 前后明文；解密失败只记录 provider id/字段名/版本（不记录密文全文）。

### 2.3 迁移与回填步骤（向后兼容）

1. **准备**：生成主密钥并写入部署环境（`AUTOBOT_SECRET_KEY` / `AUTOBOT_SECRET_KEYS`），确保权限仅运维可读；备份数据库。
2. **发布代码**（带“读兼容旧明文、写新密文”），确认启动日志无密钥/无 warning 异常，API/探针工作正常（旧行加解密无感）。
3. **回填**（一次性命令或管理端点，建议放在 `scripts/` 或启动可选任务；不要自动在启动时全表重写）：
   - 遍历 `agent.llm_providers` 中 `api_key`/`auth_token` 非空且不以 `enc:` 开头的行，在事务内用当前密钥 `Seal` 并 `UPDATE`；
   - 分批（如 100 行/批）并记录转换数量（只记录行数，不记录值）；
   - 回填完成后验证：`SELECT count(*) FROM agent.llm_providers WHERE (api_key <> '' AND api_key NOT LIKE 'enc:v%')` 应为 0（无密钥值时跳过）。
4. **回滚策略**：保留旧版本二进制与备份；若需回滚，旧代码会把 `enc:v1:` 当普通字符串使用而无法调用上游，因此回滚前需用回填工具的反向解密脚本（带主密钥）把 `enc:` 值还原为明文，或恢复数据库备份。建议在维护窗口执行回填并先试运行（`--dry-run` 只统计）。
5. **轮换**：在 `AUTOBOT_SECRET_KEYS` 加入新版本密钥 → 重新回填或用后台脚本把所有可解密的旧版本密文重写为新版本 → 确认无旧版本引用后移除旧密钥（轮换流程应先在测试库演练）。

## 2.4 实际实现与运维命令

- 代码：`internal/secretbox`（`LoadFromEnv` / `InitFromEnv` / `Seal` / `Open` / `AAD`）；`store` 的 `CreateLLMProvider` / `UpdateLLMProvider` 写入前加密，`GetLLMProvider` / `ListLLMProviders` / `DefaultLLMProvider` 读取后解密；REST API 仍只输出 `hasApiKey` / `hasAuthToken`。
- 环境变量（实际格式）：
  - `AUTOBOT_SECRET_KEY`：当前主密钥，32 字节；支持 base64（标准/无 padding）、base64url、hex（64 hex 字符）或 32 字符原始字符串。默认版本 `v1`，可用 `AUTOBOT_SECRET_KEY_VERSION` 指定；
  - `AUTOBOT_SECRET_KEYS`（可选）：多版本密钥，支持 JSON 对象 `{"v1":"<key>","v2":"<key>"}` 或 `v1:<key>,v2:<key>`（逗号/分号/空白分隔）；
  - `AUTOBOT_SECRET_KEY_VERSION`（可选）：当前写入版本；多版本时必须是已配置的版本，否则启动 fail closed；
  - 只配置 `AUTOBOT_SECRET_KEYS` 且未指定版本时，优先选 `v1`，否则按版本名排序取第一个。
- 密文实际格式：`enc:<version>:<base64url(nonce(12B)||ciphertext||tag)>`（例如 `enc:v1:...`）；AAD = `llm_providers:<provider-id>:<api_key|auth_token>`；空串保持空串；无 `enc:` 前缀的值按旧明文原样读取。
- 错误语义：未知版本 / AAD 不匹配 / 密文篡改返回 `secretbox: ...` 明确错误（不回落明文）；日志只记录 provider id/字段/版本，不记录明文或密文全文。
- 可观测状态（v0.2.94 已移除）：`GET /api/llm/status` 曾在需 Web 登录时于原有 `configured/source/provider/count` 之外返回
  `encryption: {enabled, keyVersion, plaintextCompatible}`：
  - 已配置主密钥：`enabled=true`、`keyVersion` 为当前版本号（`v1` → `1`，非数字版本为 `null`）、`plaintextCompatible=false`；
  - 未配置主密钥：`enabled=false`、`keyVersion=null`、`plaintextCompatible=true`（明文兼容模式）；
  - 响应只描述配置形态，**绝不包含任何密钥或密文**。
  （v0.2.94 已移除）此前 Web 模型设置状态卡显示一行加密状态：已启用时「密钥已加密存储（AES-256-GCM · 主密钥版本 v1）」，明文兼容模式时显示警告「未配置主密钥，密钥以明文兼容模式存储」。
- 回填/回滚工具（在 `apps/server` 目录执行；只输出行数统计与 id/字段，不打印值）：
  ```bash
  # 1) 先看需要处理多少行（不写库）
  DATABASE_URL=... AUTOBOT_SECRET_KEY=... go run ./cmd/llm-secrets-migrate --dry-run
  # 2) 加密回填（事务内更新明文行），并把旧版本密文重加密为当前版本（主密钥轮换）
  DATABASE_URL=... AUTOBOT_SECRET_KEY=... go run ./cmd/llm-secrets-migrate
  # 3) 回滚（把密文行还原为旧明文；需对应版本密钥）
  DATABASE_URL=... AUTOBOT_SECRET_KEY=... go run ./cmd/llm-secrets-migrate --decrypt
  ```
  启动时**不会**自动全表重写；新写入/更新自动加密，旧明文需显式运行回填工具。加密模式对「已加密但版本不是当前版本」的行会先用原版本密钥解开、再用当前版本重新加密（轮换重加密），已是当前版本的行跳过，因此重复运行幂等；输出只包含计数（`mode= total= pending_fields= already_encrypted_fields= pending_rows= updated_rows=`），不打印任何明文或密文值。
- 测试：
  - `internal/secretbox`：加解密、随机 nonce、AAD 错配、篡改、多版本轮换、明文兼容、空串、无密钥 warning、非法配置 fail closed、`Status()`/`CipherVersion()`/`CurrentVersion()` 状态与版本解析；
  - `common/store` DB 集成测试：写入密文前缀、读取解密、更新轮换、空值、旧明文兼容，以及多版本主密钥轮换（旧版本解密旧密文 → 当前版本新写入 → 去掉旧密钥后仍可读 → 错误密钥环解密失败）；
  - `cmd/llm-secrets-migrate` 集成测试：`--dry-run` 不写库、加密后裸列 `enc:v1:` 且无明文、幂等重复运行、`--decrypt` 回滚、轮换重加密为 `enc:v2:`、输出只含计数、非法/缺失主密钥配置 fail closed。

## 3. 威胁模型

### 覆盖的威胁
- **数据库备份/快照/只读账号泄露**：攻击者拿到 `llm_providers` 行但无主密钥时，无法还原 `api_key`/`auth_token`。
- **SQL 注入/报表误导出**：列内容为密文；仍需防止应用层错把明文写日志（已有不回声策略保持）。
- **密文跨行/跨字段重放**：AAD 绑定 `id` 与字段名，认证失败。
- **旧明文行过渡期**：读取兼容；回填工具可逐步消除明文（需监控未回填计数）。

### 不覆盖/残余风险
- **主机被入侵**：攻击者同时能读取 `gateway.env`（主密钥）与 DB 时仍可解密；需要主机级隔离（独立密钥管理/KMS/HSM、最小权限、磁盘加密）才可进一步降低。
- **运行时内存**：解密后的 Key 会进入进程内存并传给上游请求；不防内存抓取/调试接口；避免 core dump 与调试日志输出。
- **模型请求链路**：上游服务商、代理或网络抓包不在本方案范围（依赖 TLS 与上游合规）。
- **环境变量管理**：`AUTOBOT_SECRET_KEY` 仍落在 `gateway.env`（权限受限）；后续可接外部 secret manager（Vault/KMS）替代。
- **`gateway.env` 中的 `LLM_API_KEY`**：环境变量默认模型密钥仍由宿主机文件/进程环境保护，本方案只覆盖数据库表；如要统一，可把默认模型也迁到 DB provider 后清理 env。
- **前端/API**：确保后续 UI 永不显示明文；导出/诊断脚本需过滤敏感列。

## 4. 验收标准（实现批次）

- 配置 `AUTOBOT_SECRET_KEY` 后：新建/更新的 `api_key`/`auth_token` 在 DB 中均以 `enc:v1:` 存储；API/日志无明文；连通性测试与真实调用可正常解密。
- 旧明文行可正常读取；回填后明文行计数为 0；无主密钥时行为与当前一致（且有告警）。
- 密钥版本轮换/错配/密文篡改测试通过；未配置密钥环读取 `enc:` 值时返回明确错误而非静默明文。
- 不改变现有 REST API 合约与 `hasApiKey`/`hasAuthToken` 行为。

## 5. 本批范围说明

本批只新增本设计文档，**未修改 `agent.llm_providers` 表结构、store/kernel 代码或线上环境变量**；现有明文列与安全边界保持不变。实现与回填建议在独立批次进行并配套密钥管理方案评审。
