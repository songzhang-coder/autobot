# 安全政策

## 支持的版本

默认分支 `main` 上的最新提交与最新 GitHub Release 接受安全修复。

## 如何报告

请优先使用 GitHub 的私密披露渠道：仓库 **Security → Advisories → Report a vulnerability**（GitHub Security Advisory）。如果该入口不可用，请开一个标题含 `security` 的 Issue，但**不要**在 Issue 中写入漏洞细节、复现步骤、利用方式或任何密钥；维护者会在该 Issue 中回复私密的跟进方式。

通过私密渠道跟进时，请尽量包含：

- 影响的组件（网关 / Web / runtime / 移动端）
- 复现步骤与环境
- 预期影响（信息泄露、权限提升等）

维护者会确认收到，并与报告人约定披露节奏。请勿在公开渠道或 Issue 中粘贴 API Key、设备安装令牌、Cookie、私钥或 Cursor CLI 等专有二进制。

## 范围

以下属于本项目安全披露范围：

- 鉴权绕过、会话劫持、CSRF/同源校验失效
- 插件隔离失效导致越权访问
- 远程代码执行、路径穿越、敏感配置外泄
- 模型服务商密钥或本地开发登录态泄露

以下请走普通 Issue：功能建议、文档笔误、需登录态的业务用例讨论。

## 部署注意

- **SSH 主机**：平台只签发设备令牌与安装命令，**不代存 SSH 密码/私钥**，也不代连远程安装；用户在目标机自行执行命令。
- **runtime 令牌**：落在用户私目录（权限 0600）；解绑后吊销。勿把安装命令提交到公开仓库。
- **本地开发登录**：`WS_LOCAL_LOGIN=1` 仅限本机开发，切勿在对外服务上开启。
- **模型服务商密钥**：仅保存在服务端，API 响应与日志不输出明文；当前为数据库明文列（受 DB 访问控制保护），静态加密方案见 `docs/llm-providers-secrets.md`。

## 贡献边界

请勿在 Issue / PR 中上传或请求附带 **Cursor CLI**、密钥、安装令牌或其它专有二进制；执行面制品请用本仓库 `apps/runtime` 自行编译。

---

# Security Policy (English)

## Supported versions

Security fixes are accepted for the latest commit on the default branch `main`
and the latest GitHub Release.

## How to report

Please use GitHub's private disclosure channel first: repository **Security →
Advisories → Report a vulnerability**
(<https://github.com/songzhang-coder/autobot/security/advisories/new>), i.e. a
GitHub Security Advisory. If that entry is unavailable, open an Issue whose
title contains `security`, but **do not** include vulnerability details,
reproduction steps, exploit code or any secret in the Issue; a maintainer will
reply there with a private follow-up channel.

When following up privately, please include:

- the affected component (gateway / web / runtime / mobile)
- reproduction steps and environment
- expected impact (information disclosure, privilege escalation, etc.)

Maintainers will acknowledge receipt and agree on a disclosure timeline with
the reporter. Do not paste API keys, device install tokens, cookies, private
keys or proprietary binaries such as Cursor CLI into public channels or Issues.

## Scope

The following are in scope for security disclosure:

- authentication bypass, session hijacking, broken CSRF / origin checks
- plugin isolation failures leading to unauthorized access
- remote code execution, path traversal, sensitive configuration disclosure
- leakage of model-provider keys or local development login state

Please use a regular Issue for feature requests, documentation typos and
discussion of logged-in business use cases.

## Deployment notes

- **SSH hosts**: the platform only issues device tokens and install commands;
  it does **not** store SSH passwords/private keys or connect to hosts on your
  behalf. Run the command yourself on the target machine.
- **Runtime tokens**: stored in the user's private directory (mode 0600) and
  revoked when unbound. Do not commit install commands to public repositories.
- **Local dev login**: `WS_LOCAL_LOGIN=1` is for local development only; never
  enable it on an externally reachable service.
- **Model-provider keys**: stored only on the server; API responses and logs do
  not output plaintext. They are currently stored in plaintext database columns
  (protected by DB access control); see `docs/llm-providers-secrets.md` for the
  encryption design.

## Contribution boundaries

Do not upload or request **Cursor CLI**, secrets, install tokens or other
proprietary binaries in Issues / PRs; build the runtime yourself from
`apps/runtime` in this repository.
