# 正式环境部署清单（Production checklist）

本文面向把 autobot 长期部署给团队使用的管理员：只使用 **Google 登录**、**不提供平台云桌面**，
每个用户用自己的机器安装 runtime（「添加本机」）。本地体验与自托管通用说明见
[quickstart.md](quickstart.md) 与 [self-hosting.md](self-hosting.md)。

> 文档里所有域名、邮箱、密钥均为占位示例；请勿把真实凭据提交到仓库。

## 1. 准备清单

- 一台可公网访问的 Linux 服务器（2C4G 起），已解析到域名的 A/AAAA 记录（服务器需能访问 Google OAuth 端点）。
- 域名 + TLS 证书（Caddy / Nginx 自动申请均可），下文以 `https://autobot.example.com` 为例。
- PostgreSQL 16/17（本机或托管均可）。
- 一台（或多台）用户机器：不需要 Docker、不需要平台虚拟机，按页面「添加本机」给出的命令安装 runtime 即可。
- Google Cloud OAuth 客户端（见 §3）。
- runtime 安装包：`autoai-runtime-<os>-<arch>[.exe]` 与同名 `.json`（从 GitHub Release 下载或 `bun run build:runtime` 构建）。

## 2. 环境变量

完整模板见仓库根 [env.example](../env.example) 与 `apps/server/internal/install/env.example`。正式环境建议：

| 变量 | 必填 | 建议值 / 说明 |
|---|---|---|
| `DATABASE_URL` | 是 | `postgres://user:pass@127.0.0.1:5432/autobot?sslmode=disable` |
| `AUTH_PUBLIC_URL` | 是 | `https://autobot.example.com`（浏览器访问源，OAuth 回跳与绝对链接都用它） |
| `GOOGLE_CLIENT_ID` | 是 | Google Cloud OAuth 客户端 ID |
| `GOOGLE_CLIENT_SECRET` | 是 | Google Cloud OAuth 客户端密钥 |
| `GOOGLE_REDIRECT_URL` | 否 | `https://autobot.example.com/api/auth/google/callback`（省略时用请求 Origin 拼接） |
| `GOOGLE_ALLOWED_DOMAINS` | 推荐 | 逗号分隔域名白名单，如 `example.com,partner.org`；**为空 = 不限制任何 Google 账号** |
| `GOOGLE_ALLOWED_EMAILS` | 可选 | 逗号分隔完整邮箱白名单（与域名白名单取并集），如 `founder@outside.com` |
| `WS_CLOUD_DESKTOP` | 推荐 | 设 `0` 关闭平台云桌面（不 seed、不调 Docker、接口返回 403）；未设 = 开启（兼容旧部署） |
| `WS_LOCAL_LOGIN` | **不要设置** | 本机体验用的免登模式，对外部署必须关闭（不设或 `0`） |
| `WS_PORT` / `WS_LISTEN` | 是 | 容器内 `8765` / `0.0.0.0`；反代后建议只监听回环或容器网络 |
| `WS_STATIC_DIR` | 是 | 前端静态目录（发布包解压后的 `dist/web`） |
| `WS_AGENTS_ROOT` | 是 | 工作区根目录（如 `/opt/autobot/agents`） |
| `AUTOAI_RUNTIME_ARTIFACTS` | 推荐 | 放 `autoai-runtime-linux-x64`、`autoai-runtime-darwin-arm64`、`autoai-runtime-windows-x64.exe` 及各自 `.json` 的目录（默认 `{WS_AGENTS_ROOT}/runtime-artifacts`） |
| `AUTOBOT_SECRET_KEY` | 推荐 | 模型服务商密钥静态加密用（生成后妥善保存，不要外泄） |

`GOOGLE_ALLOWED_DOMAINS` / `GOOGLE_ALLOWED_EMAILS` 的匹配规则（大小写不敏感）：

- 两项都为空：不限制，任何 Google 账号都可以登录（默认，兼容旧部署）。
- 只设域名：只允许该域名下的邮箱，例如 `example.com` 允许 `alice@example.com`，拒绝 `alice@evil.com`。
- 只设邮箱：只允许列出的完整邮箱。
- 两项都设：命中任一即放行（并集）。不在范围内时回调返回 **403 中文页**，不会建号也不会创建会话。

`WS_CLOUD_DESKTOP=0` 的行为：

- 新用户登录后不再自动创建平台云桌面，也不会调用 Docker；
- `POST /api/runtime/terminals`（`provisionedBy=platform`）返回 403 与中文指引：「请使用『添加本机』执行 runtime 安装命令」；
- `/api/auth/me` 返回 `cloudDesktopEnabled: false`，前端隐藏「新建 Ubuntu 云桌面」入口，空态改为引导「添加本机」。

## 3. Google Cloud Console 配置

1. 打开 [Google Cloud Console → APIs & Services → Credentials](https://console.cloud.google.com/apis/credentials)，
   如未配置 OAuth 同意屏幕先配置（User type 选 External，发布状态按需设置）。
2. **Create Credentials → OAuth client ID**，类型选 **Web application**。
3. **Authorized redirect URIs** 增加一条，必须与访问地址完全一致：
   `https://autobot.example.com/api/auth/google/callback`。
4. 记下 **Client ID** / **Client secret**，写入网关环境变量 `GOOGLE_CLIENT_ID` / `GOOGLE_CLIENT_SECRET`（不要提交到仓库）。
5. 如需限制账号范围，在网关侧设置 `GOOGLE_ALLOWED_DOMAINS` / `GOOGLE_ALLOWED_EMAILS`（见 §2）。
   不要配置 `SSO_OIDC_*`（如无企业 SSO 需求），登录页就只显示 Google。

验收：`GET https://autobot.example.com/api/auth/providers` 只含 `google`；浏览器点 Google 登录后回到工作台；
不在白名单的账号会看到 403 中文提示页。

## 4. 反向代理（Caddy 示例）

Caddy 会自动申请 HTTPS 证书并转发 WebSocket：

```caddyfile
autobot.example.com {
    reverse_proxy 127.0.0.1:8765
}
```

Nginx 等价写法（含 WebSocket 升级与 `X-Forwarded-*`）见 [self-hosting.md §4](self-hosting.md#4-nginx-反向代理--websocket--https-示例)。
无论哪种反代，都要保证 `AUTH_PUBLIC_URL` 与浏览器访问地址一致（`https://autobot.example.com`），否则 OAuth 回跳会落到 `localhost`。

## 5. runtime 制品

把各平台 runtime 与同名 `.json`（含版本与 sha256）放到 `AUTOAI_RUNTIME_ARTIFACTS` 目录，例如：

```
/opt/autobot/runtime-artifacts/
  autoai-runtime-linux-x64
  autoai-runtime-linux-x64.json
  autoai-runtime-darwin-arm64
  autoai-runtime-darwin-arm64.json
  autoai-runtime-windows-x64.exe
  autoai-runtime-windows-x64.exe.json
```

- Release 页面提供 5 平台 runtime 与 `SHA256SUMS.txt`，下载后按 README 的 sha256 校验步骤核对。
- 制品就绪后，用户在工作台「添加本机」会得到对应系统的安装命令（下载 → 校验 → 启动 runtime → 设备上线）。
- 网关升级后若 runtime 制品版本落后，会话里会看到「制品与网关版本不一致」提示，更新制品即可。

## 6. 启动顺序（源码 / 预编译产物）

```bash
# 1) 数据库与目录
mkdir -p /opt/autobot/agents /opt/autobot/runtime-artifacts
# 2) 环境变量（示例，实际放在 /etc/autobot/env 等 600 权限文件，由 systemd / 容器注入）
#    参考 §2 表格
# 3) 启动网关（预编译 server 资产 + dist/web + runtime 制品）
WS_PORT=8765 WS_LISTEN=127.0.0.1 ./agent-go
```

systemd、Docker Compose、GHCR 镜像部署见 [self-hosting.md](self-hosting.md)；
容器部署记得把 `AUTOAI_RUNTIME_ARTIFACTS` 挂载进容器，并**不要**传 `WS_LOCAL_LOGIN=1`。

## 7. 首次验收

1. 打开 `https://autobot.example.com/`，只看到 Google 登录入口。
2. Google 登录后进入工作台；`/api/auth/me` 里 `cloudDesktopEnabled` 为 `false`（设置 `WS_CLOUD_DESKTOP=0` 时）。
3. 在「添加本机」拿到安装命令，在用户机器上执行后设备在线。
4. 新建助手并选择该机器 → 配置模型（`/settings/models`）→ 发第一条消息。
5. 不在白名单的 Google 账号登录时看到 403 中文提示，数据库 `agent.users` 不新增该用户。
6. 在部署机上跑 `bash scripts/doctor.sh`：无 FAIL（WARN 多为「网关未启动 / 指标未启用 / 库未初始化」这类可选项）；FAIL 按输出「修法」处理，或看 [v2-ops.md §10](v2-ops.md#10-用户侧一键自检与告警模板o8b--r17)。

## 8. 备份与升级

- **备份**：每日定时 `pg_dump` 数据库 + 打包 `WS_AGENTS_ROOT`（会话与岗位目录）与 `AUTOAI_RUNTIME_ARTIFACTS`；
  升级前额外做一次完整备份。命令示例见 [self-hosting.md §5.1](self-hosting.md#51-备份建议每日定时)。
  备份是否**真能恢复**用 `bash scripts/v2-backup-restore-drill.sh` 演练（隔离 PG/SQLite 快照 + 计数与完整性断言，见 [v2-ops.md §9](v2-ops.md#9-备份与恢复演练r2--o8a)）。
- **升级**：下载新版本 Release 资产（server / web / runtime），先停网关，替换二进制与 `dist/web`，
  更新 runtime 制品，再启动并跑 `scripts/smoke.sh --deploy-dir <部署目录>` 做只读自检；
  最后检查日志无 `ERROR`、`/api/runtime/version` 返回新版本且不带占位 `gatewayVersion`。
- **回滚**：保留上一版二进制、web 目录与 runtime 制品，按 [self-hosting.md §5.3](self-hosting.md#53-回滚) 换回并重启。
- **v2 迁移 / 灰度 / 回滚**：PG → runtime 本地 SQLite 迁移、灰度放量与一键回滚见 [v2-upgrade-runbook.md](v2-upgrade-runbook.md)。

## 9. 安全要点

- 对外环境不要设置 `WS_LOCAL_LOGIN=1`（免登仅本机体验用）。
- 限制 Google 账号范围：至少设置 `GOOGLE_ALLOWED_DOMAINS` 或 `GOOGLE_ALLOWED_EMAILS`。
- 设置 `WS_CLOUD_DESKTOP=0`，不提供平台云桌面与 Docker 调度面。
- 环境变量文件权限 600，勿把 `GOOGLE_CLIENT_SECRET`、`AUTOBOT_SECRET_KEY` 提交到仓库或贴到 issue。
- 通过 HTTPS 对外，并保持 `AUTH_PUBLIC_URL` 与访问域名一致。
