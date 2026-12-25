<h1 align="center">autobot</h1>

<p align="center">
  <strong>Resident bots: several long-lived assistants, each minding its own patch, woken by channel messages and scheduled events.</strong>
</p>

<p align="center">
  <a href="https://github.com/songzhang-coder/autobot/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/songzhang-coder/autobot/actions/workflows/ci.yml/badge.svg"></a>
  <a href="https://github.com/songzhang-coder/autobot/releases"><img alt="Release" src="https://img.shields.io/github/v/release/songzhang-coder/autobot?display_name=tag"></a>
  <a href="LICENSE"><img alt="License" src="https://img.shields.io/github/license/songzhang-coder/autobot"></a>
</p>

<p align="center"><a href="README.md">简体中文</a> · English · <a href="docs/quickstart.en.md">5-minute quickstart</a> · <a href="docs/production.en.md">Production deployment</a> · <a href="docs/roadmap.md">Roadmap</a> (中文) · <a href="docs/faq.md">FAQ</a> (中文) · <a href="docs/self-hosting.en.md">Self-hosting</a></p>

> **Latest**: autobot v0.2.103 is out ([Release v0.2.103](https://github.com/songzhang-coder/autobot/releases/tag/v0.2.103))

**autobot is a set of resident bots (long-lived assistants), not a one-shot "ask once, get one answer" agent.**

Each bot has its own duty, primary and subtask models, workspace and session ownership, and can bind its own **channels** and **wake sources**: channel messages (IM / bot plugins, etc.), Web and mobile chats, scheduled tasks and due follow-ups all wake the matching bot so it can pick its own work back up. Multiple bots can run side by side, each minding its own patch without crossing sessions; every session, setting and byte of data stays in your own PostgreSQL and local files (no telemetry).

**How this differs from a plain agent**

- **Resident, not one-shot**: a bot has state, a next wake time and periodic wakes; it sleeps when nobody needs it and wakes to continue when a message arrives or a schedule is due (`bots.next_wake_at` / `wake_cron` / `wake_text`, see `apps/server/internal/bots/life*.go` and `apps/server/internal/common/store/wake_cron.go`).
- **One bot, one set of bindings**: duty (system rules), primary and subtask models, workspace and session are fixed when `POST /api/bots` creates the bot; `GET /api/bots` returns `channelSlots` / `wakeSlots` / `nextWakeAt` / `wakeCron` directly.
- **Multiple channels**: plugins expose channel slots via `channelSlots`; a bot binds them in `channelSlots` (`plugin/slotId`, and several bots may bind the same slot); external messages reach a specific bot's session through `POST /api/channel/ingress` (`botId`), while the Web workbench and the Flutter client are built-in entry points (see [plugin kernel](docs/plugin-kernel.md)).
- **Wakeable by events**: `wakeSlots` let a plugin append inbound messages as wake text; `wakeCron` holds standing periodic wakes (5-field cron, `Asia/Shanghai` by default); `nextWakeAt` is a one-off follow-up; when a schedule is due or a wake arrives, the bot starts its own turn.
- **Many bots coexist**: one account can create many bots, each with its own channels, wake sources, models and workspaces; their messages live in their own sessions and the bot's own IM bubbles (`apps/server/internal/common/store/bot_im.go`).

![autobot workbench](docs/images/workbench-empty.png)

**autobot in 30 seconds**

- **The runtime under the resident bots**: Web workbench + Go gateway + Rust headless runtime, started in one command with `./scripts/quickstart.sh` or Docker; bot sessions, channel bindings and wake records all live in the gateway and PostgreSQL (see [docs/architecture.md](docs/architecture.md)).
- **Browser as the workbench**: multi-session chat, plugin tabs and remote control in one Web UI — no local IDE required.
- **Bring your own models**: OpenAI / Anthropic / Cursor / Realtime protocols; model providers are supplied by deployment config (`LLM_*` environment variables) or the llm plugin (LLM Switch); the model settings page was removed in v0.2.94.
- **Understandable failures**: model errors, empty output, over-long context and rate limiting surface as readable explanations in the conversation instead of a bare `model_error` reason code.
- **Agents that can actually act**: Go AgentLoop with built-in tools, skills and remote MCP; attach a local or SSH workspace to run commands and drive pages remotely.
- **Your data stays yours**: PostgreSQL + local files, no telemetry; sign in with Google, enterprise OIDC, or local dev login.
- **One command to start**: `./scripts/quickstart.sh` checks deps, starts the database, builds and launches the gateway; you can also download prebuilt artifacts (server / web / runtime + `SHA256SUMS.txt`) from [GitHub Releases](https://github.com/songzhang-coder/autobot/releases), use Docker Compose (`docker compose -f docker-compose.ghcr.yml up -d` pulls the prebuilt image, or `docker compose up --build` builds locally; image `ghcr.io/songzhang-coder/autobot`, `linux/amd64` + `linux/arm64`, runtime baked in, so sessions work out of the box; see [§4.6](docs/self-hosting.en.md#46-deploying-with-a-prebuilt-image-ghcr)).
- **Open and hackable**: MIT licensed; server, web, runtime and Flutter client in one repo with CI for Go, web, Rust and Flutter.

> New here? Start with the **[5-minute quickstart](docs/quickstart.en.md)**: start the service → configure a model → add your machine → create an assistant → send the first message.

---

autobot is an agent runtime built around a **Go WebSocket gateway** (`agent-go`). The web workbench connects to sessions over `/ws`. Sessions that use openai/anthropic and similar providers run in the in-process **AgentLoop**; sessions that use the `cursor` protocol go through **Cursor ACP**.

- **No telemetry**: outbound OpenTelemetry / GrowthBook / Sentry paths have been removed or stubbed.
- **Configurable guardrails**: system prompts and permission policies can be adjusted per deployment.
- **Two backends**: AgentLoop (built-in tools + skills + remote MCP) and Cursor ACP.

## Model providers

Set the default model with the gateway environment variables `LLM_PROVIDER`, `LLM_MODEL`, `LLM_BASE_URL` and `LLM_API_KEY` (optional `LLM_AUTH_TOKEN`); the per-protocol requirements (`openai` / `anthropic` need a base URL and key, `cursor` needs neither) and the startup validation rules are under **Model** in Configuration notes. When the plugin store is configured, the llm plugin (LLM Switch) can also add providers, which are then picked under "主 bot 模型" (main bot model) in the assistant settings and written to the session's `LLM_*` by the gateway. The model settings page was removed in v0.2.94 — models come from deployment config, not from the UI; [docs/llm-config.md](docs/llm-config.md) and [docs/llm-providers-secrets.md](docs/llm-providers-secrets.md) are historical notes.

When a model call fails, the conversation appends a readable Chinese explanation (no model configured, upstream connection failure, empty output, over-long context, rate limited) while keeping the original reason code for debugging; the same error is not inserted twice.

### Cursor ACP backend

With the `cursor` protocol the Go gateway connects directly to `agent acp`. See [docs/cursor-acp.md](docs/cursor-acp.md) (中文).

---

## Requirements

- [Bun](https://bun.sh) >= 1.4.5 (build scripts and web frontend)
- Go 1.26+ (see `apps/server/go.mod`)
- Rust 1.96+ (only needed to build `autoai-runtime`; dependencies locked in `Cargo.lock` require 1.96)
- On Linux, building the runtime also needs a C compiler, a C++ compiler (`g++`; `openh264-sys2` requires a C++ toolchain), `pkg-config`, and the ALSA development headers (Debian/Ubuntu: `build-essential pkg-config libasound2-dev`), plus `libstdc++-11-dev` (or the matching libstdc++ development package) and `linux-libc-dev`; the binary needs `libasound.so.2` at runtime. A missing dependency causes `cargo build` to exit 101 or fail at link time
- Running `autoai-runtime` on Linux requires **glibc >= 2.35** (for example Ubuntu 22.04+, Debian 12+, or RHEL 9+); prebuilt Release runtimes are built on Ubuntu 22.04 — 24.04-built binaries require GLIBC_2.38/2.39 and cannot run on 22.04 hosts. Systems such as CentOS 7 (glibc 2.17) are currently not supported. The install script pre-checks glibc before downloading and exits with a clear error instead of downloading the binary
- PostgreSQL 14+ (migrations run automatically on first start)

### PostgreSQL configuration

The Go gateway uses PostgreSQL as its only persistence backend (two schemas, `agent` + `taskindex`):

```env
DATABASE_URL=postgres://autoai:change-me@127.0.0.1:5432/autoai?sslmode=disable
```

The role `autoai` and password `change-me` in the example are placeholders: create that role first, or use an existing one. You can also use the split variables `PG_HOST`, `PG_PORT`, `PG_USER`, `PG_PASSWORD`, `PG_DATABASE`, `PG_SSLMODE`. A database is required; database-backed tests read `TEST_DATABASE_URL` or `DATABASE_URL` (see Testing).

---

## Clone, build, and run

### One-command quickstart (recommended)

```bash
git clone https://github.com/songzhang-coder/autobot.git
cd autobot
./scripts/quickstart.sh
```

The script checks dependencies (bun / go / PostgreSQL), creates `.env` (existing files are kept), starts a script-managed local dev PostgreSQL, builds what is missing, starts the gateway in the background, and prints the URL, local login and model setup steps. Use `--dry-run` to preview actions, `--no-runtime` to skip the runtime artifact build, or `--help` for all options. It only manages the processes it starts (PID/log under `.autobot/`). A runtime (`autoai-runtime`) is only required for "Add this machine": without Rust (cargo) the script **does not fail** — it skips the runtime build and prints the two-file download + SHA256 verification commands for the prebuilt runtime from GitHub Releases (see the [5-minute quickstart](docs/quickstart.en.md#no-rust-cargo-you-can-still-start)).

### Manual setup (advanced)

For manual control over PostgreSQL and builds, follow the steps below:

```bash
git clone https://github.com/songzhang-coder/autobot.git
cd autobot
bun install
cp env.example .env          # change DATABASE_URL to a connection string that works on your machine; env.example sets WS_STATIC_DIR=./dist/web, which the gateway requires
createdb autoai              # or create the database named in DATABASE_URL; createdb does not create the role or password in DATABASE_URL
bun run build:web            # -> dist/web/
bun run build:server         # -> dist/server/agent-go
set -a && source .env && set +a
./dist/server/agent-go
```

By default the server listens on port 8765 on all interfaces; open `http://127.0.0.1:8765/` locally. The WebSocket endpoint is `/ws`. Set `WS_LISTEN=127.0.0.1` to bind loopback only. To run from source instead of the binary:

```bash
# Run this from the repository root. `go -C` changes the working directory to apps/server,
# so turn the relative paths from env.example into absolute ones; otherwise WS_STATIC_DIR=./dist/web
# resolves to apps/server/dist/web and the gateway fails to start.
WS_STATIC_DIR="$PWD/dist/web" WS_AGENTS_ROOT="$PWD/.ws-agents" go -C apps/server run ./cmd/agent
```

Build the headless runtime (optional, for local or SSH execution hosts) with `bun run build:runtime`, which produces `apps/runtime/target/release/autoai-runtime` and copies it to `{WS_AGENTS_ROOT}/runtime-artifacts` (or `AUTOAI_RUNTIME_ARTIFACTS`) as `autoai-runtime-<os>-<arch>`.

Build outputs:

| Command | Artifact | Purpose |
|---|---|---|
| `bun run build:web` | `dist/web/` | Web workbench |
| `bun run build:server` | `dist/server/agent-go` | Gateway binary for the host platform |
| `bun run build:runtime` | `apps/runtime/target/release/autoai-runtime` | Headless runtime (also copied to `AUTOAI_RUNTIME_ARTIFACTS`) |

`build:web` and `build:server` write under `dist/`; `build:runtime` writes to `apps/runtime/target/release/` and copies the binary into the artifacts directory. Put cross-platform runtime binaries in `{WS_AGENTS_ROOT}/runtime-artifacts/` (or `AUTOAI_RUNTIME_ARTIFACTS`) named `autoai-runtime-{os}-{arch}` (`.exe` on Windows, `autoai-runtime-android-arm64` for Android) so the install script can serve them; the gateway reads the web static directory from `WS_STATIC_DIR`, and the config template lives at `apps/server/internal/install/env.example`.

When downloading `autoai-runtime-<os>-<arch>` and its `.json` from a Release instead, verify the binary SHA256 first (expected value is the `sha256` field in the sibling `.json`, matching the copy-paste download+verify command in the "Add local machine" dialog):

```bash
exp=$(sed -n 's/.*"sha256" *: *"\([0-9a-f]*\)".*/\1/p' autoai-runtime-linux-x64.json)
got=$(sha256sum autoai-runtime-linux-x64 | awk '{print $1}')
[ "$exp" = "$got" ] && echo 'SHA256 OK'
```

On macOS use `shasum -a 256` instead of `sha256sum`; on Windows PowerShell compare `(Get-Content .\autoai-runtime-windows-x64.exe.json | ConvertFrom-Json).sha256` with `(Get-FileHash .\autoai-runtime-windows-x64.exe -Algorithm SHA256).Hash.ToLower()`. The "Add local machine" install command downloads the runtime from that directory, so run `bun run build:runtime` before using it; until then the download returns 404 and the install command stops and prints the reason from the gateway (actionable Chinese copy, for example "未找到 linux/x64 的 runtime 制品…请执行 bun run build:runtime，或从 GitHub Release 下载该文件及同名 .json 放入 …"). The dialog also pre-checks the artifact read-only and shows checking / ready (with version) / missing; when missing it gives the build or download guidance and only generates the install command once the artifact exists, so you never copy a command that 404s. Without Docker, a local machine running the runtime is the work environment to use. See [docs/runtime-host.md](docs/runtime-host.md) (中文). When starting an isolated second runtime from inside an existing autobot session shell, inherited `AUTOAI_CONFIG` / `AUTOAI_RUNTIME_URL` / `AUTOAI_RUNTIME_TOKEN` variables override the config file and can take over the host workspace: use a separate `HOME` (affects `machine-id`) and launch with `autoai-runtime --config <isolated-config>` (or `--no-env-overrides`); an explicit `--config` ignores inherited variables and logs a warning. You can also start it via `env -i`. Config path precedence: `--config` > `AUTOAI_CONFIG` > `~/.autoai/config.json`.

**Work environment and Docker:** creating a session requires an available work environment. Without a local Docker daemon (or without the `autoai/user-desktop:latest` image), cloud desktops are unavailable and `POST /api/sessions` returns 400 ("工作环境不可用…Docker 不可用…可以改用『添加本机』"). In that case, use "添加本机" (Add local machine) from the "新建助手" dialog or from assistant settings → "插件设置" → "远控" → "添加环境", run its install command on a machine that will host `autoai-runtime`, and create the session after that machine is online.

**Installer verification status:** the Linux install script has 14 installer unit tests (including `--dry-run`, backup, precise-stop, non-interactive linger, startup liveness, and glibc preflight assertions), static audit, and isolated validation. The Windows and macOS installers currently only have static/text-assertion unit tests; real-machine installation and the real restart path are **not yet verified** (recorded as unverified for now). Before running on a shared machine, read the script header and use `--dry-run` / `--no-restart` first.

**Cloud desktop image (optional):** This repository does not publish the cloud desktop image, and there is no registry to pull it from. When the gateway creates an Ubuntu cloud desktop, it uses `autoai/user-desktop:latest` from the local Docker. Without that image, creation fails and suggests using "添加本机" (Add local machine). To use the Ubuntu cloud desktop, run this from the repository root on the amd64 Linux machine whose Docker the gateway uses:

```bash
bash scripts/build-user-desktop.sh --local
```

It uses the local Docker to compile `apps/runtime` inside an `ubuntu:22.04` container (Rust does not need to be installed on the host), then builds the image from `images/user-desktop/Dockerfile`. The image stays on that machine; the script does not push it. The remote build still works: `DEPLOY_HOST=deploy.example.com bash scripts/build-user-desktop.sh` builds over SSH on the remote machine.

The Kylin V10 cloud desktop image `autoai/kylin-desktop:latest` is a separate optional path, and the files in this repository are not enough to build it on their own: you need a Kylin desktop edition ISO, from which the script imports the root filesystem. That build runs over SSH on the machine named by `DEPLOY_HOST`, which must have Docker:

```bash
DEPLOY_HOST=deploy.example.com KYLIN_ISO=~/Downloads/Kylin-Desktop-V10-SP1-2503-HWE-Release-20250430-X86_64.iso bash scripts/build-kylin-desktop.sh
```

The related files are in `images/kylin-desktop/`. If you do not build any cloud desktop image, use "添加本机" (Add local machine) to connect a machine that runs autoai-runtime; local and SSH runtimes work without it.

## Docker quick start

Requires Docker and Docker Compose v2. Pick either path:

```bash
# Path 1 (recommended): pull the CI-published image, no build (defaults to stable v0.2.103)
docker compose -f docker-compose.ghcr.yml up -d
# override the image tag (track latest or pin a version)
AUTOBOT_VERSION=latest docker compose -f docker-compose.ghcr.yml up -d
# Path 2: build locally (multi-stage Dockerfile + docker-compose.yml)
docker compose up --build
```

`docker-compose.ghcr.yml` and `docs/examples/compose.ghcr.yml` are identical copies (same source) that pull the image without a local build (full `docker run` example, upgrade/rollback and the air-gapped archive are in [docs/self-hosting.en.md §4.6](docs/self-hosting.en.md#46-deploying-with-a-prebuilt-image-ghcr)).

```bash
docker compose -f docker-compose.ghcr.yml up -d
# open http://127.0.0.1:8765/ (override host port with AUTOBOT_PORT)
# local demo login: http://127.0.0.1:8765/api/auth/local/login
docker compose -f docker-compose.ghcr.yml down   # add -v to remove the data volume
```

Build toolchain versions stay pinned to CI: the `oven/bun:<version>` tag in `Dockerfile`, `packageManager` in `package.json`, and `bun-version` in the workflows all match (currently 1.4.5; enforced by `scripts/check-docker-config.sh` and a unit test). The container installs workspace dependencies once at the root, and `build:web` skips its inner install via `AUTOBOT_BUILD_WEB_SKIP_INSTALL=1`.

For local demos the compose file enables `WS_LOCAL_LOGIN=1` and auto-provisions the `local-dev` session; **do not use this for production** — disable `WS_LOCAL_LOGIN` and configure Google/OIDC login instead. Pass `LLM_*` env vars to configure the default model (the model settings page was removed; models are configured by deployment config). The image ships the matching `autoai-runtime` (`linux-x64` / `linux-arm64`), so after `docker run` you can create sessions on "local machine" without installing the runtime by hand.

For a long-running Compose deployment (ports, env vars, backup/upgrade/rollback, troubleshooting) see [docs/self-hosting.en.md §4.4](docs/self-hosting.en.md#44-one-command-docker-compose-deployment); for the prebuilt image (GHCR) and the offline archive see [§4.6](docs/self-hosting.en.md#46-deploying-with-a-prebuilt-image-ghcr).

## Health check

The real health endpoint is `GET /healthz`, which returns `{"ok":true,"data":{"modules":[...]}}` (for example `auth`, `bots`, `session`, `runtimepkg`). `/api/version` and `/api/health` are not routes on this server and return 404. When no runtime artifact has been published yet, `GET /api/runtime/version` returns `ok:true` with an empty `version` string; treat `ok` as authoritative.

## Configuration notes

| Variable | Purpose |
|---|---|
| `DATABASE_URL` | PostgreSQL connection string, e.g. `postgres://autoai:change-me@127.0.0.1:5432/autoai?sslmode=disable` (or `PG_HOST`, `PG_PORT`, `PG_USER`, `PG_PASSWORD`, `PG_DATABASE`, `PG_SSLMODE`). The role `autoai` and password `change-me` are placeholders: create that role first, or use an existing one. |
| `WS_PORT` | Listen port, default 8765 |
| `WS_LISTEN` | Listen host / IP; empty binds all interfaces, `127.0.0.1` listens on loopback only |
| `WS_STATIC_DIR` | Web static directory (point it at `dist/web` in development) |
| `WS_AGENTS_ROOT` | Agent data directory (defaults to `.ws-agents` under the current directory) |
| `WS_LOCAL_LOGIN` | `1` enables local token login for development |
| `GOOGLE_CLIENT_*` / `SSO_OIDC_*` | Login providers, see [env.example](env.example) |
| `LLM_PROVIDER` / `LLM_MODEL` / `LLM_BASE_URL` / `LLM_API_KEY` | Default model configuration (see Model providers above); the `cursor` protocol needs neither a base URL nor a key |

- **Login:** the default acceptance path uses Google (`GOOGLE_CLIENT_*`, see [docs/google-login.md](docs/google-login.md) (中文)). Enterprise OIDC is optional ([docs/sso-oidc.md](docs/sso-oidc.md) (中文)). Without Google, you can use local login: start the gateway with `WS_LOCAL_LOGIN=1` (the gateway automatically creates/refreshes the `local-dev` development session at startup and logs a local-development-only warning), then open `http://127.0.0.1:8765/`. The login page shows **本地登录（仅本机开发）** (local login, local development only); click it to enter the workbench. You can also open `http://127.0.0.1:8765/api/auth/local/login` directly. While `WS_LOCAL_LOGIN=1` is active, the logged-in workbench shows a dismissible yellow banner reminding you that local-login mode is for local evaluation only and must not be exposed publicly or used in production. For older builds or an explicit refresh, run:

```bash
psql "$DATABASE_URL" -c "INSERT INTO agent.web_sessions (token, user_id, provider, expires_at) VALUES ('local-dev', 'local', 'local', NOW() + INTERVAL '30 days') ON CONFLICT (token) DO UPDATE SET expires_at = EXCLUDED.expires_at;"
```

Local login is for local development only; do not enable it on a publicly reachable server.
- **Plugin store:** optional. Without `GITLAB_*` the gateway and workbench still run; the assistant settings still show the "商店" (store) tab, but it only says "没有配置插件商店" (plugin store not configured) and no plugins can be installed.
- **Cursor backend:** the Cursor CLI (`agent` / `cursor-agent`) must be installed separately. Without it, openai/anthropic AgentLoop sessions still work; only `cursor` protocol sessions are unavailable. This repository does not bundle Cursor binaries. See [docs/cursor-acp.md](docs/cursor-acp.md) (中文).

**Model:** the assistant needs a model before it can reply; the `LLM_*` lines in `env.example` are commented out by default. Without a model, the assistant's first turn fails with "任务已中断：未配置模型…" (task interrupted: no model configured). Uncomment and fill in these lines in `.env`, then restart the gateway:

When no default model is configured, a banner above the composer says "尚未配置默认模型：现在发送会失败"; set the `LLM_*` variables in your deployment config and restart the gateway. If only some `LLM_*` variables are set (for example `LLM_PROVIDER` / `LLM_MODEL` without `LLM_BASE_URL`, or a non-`cursor` protocol without `LLM_API_KEY` / `LLM_AUTH_TOKEN`, or an invalid protocol or missing model name), the gateway validates the default model at startup, logs `default model config invalid`, and exits with status 1; fix the reported setting and restart. When all `LLM_*` variables are empty, the gateway starts normally and the assistant's first turn fails with "未配置模型…". The `cursor` protocol does not require `LLM_BASE_URL` or an API key.

```env
LLM_PROVIDER=openai          # protocol: openai / anthropic / cursor, or a realtime protocol
LLM_MODEL=gpt-4o-mini        # model name
LLM_BASE_URL=https://api.openai.com/v1   # endpoint; required for openai / anthropic, not for cursor
LLM_API_KEY=                 # API key for that service
```

These variables are the gateway's default model, used when a session has not selected a model provider of its own. Providers can also come from the llm plugin (LLM Switch) in the plugin store and be picked under "主 bot 模型" (main bot model) in the assistant settings. Without `GITLAB_*` there is no plugin store, so use the environment variables above.

> **Session archive and model settings removed (models are configured by deployment config)**: as of v0.2.94 the code no longer ships session archiving or the model settings / LLM configuration page (`/settings/models`, `/api/llm/providers`, `/api/llm/status` and `/api/sessions/archive` are gone). Models are still configured through the `LLM_*` gateway environment variables or the llm plugin; existing default-provider rows and archived sessions in deployed databases are kept as read-only legacy data (no table drops, no destructive migration). Historical notes: [docs/llm-config.md](docs/llm-config.md), [docs/llm-providers-secrets.md](docs/llm-providers-secrets.md).

When a model call fails, the conversation appends a readable Chinese explanation (no model configured, upstream connection failure, empty output, over-long context, rate limited) while keeping the original reason code for debugging; the same error is not inserted twice.

- **Model providers:** set the default model with the gateway environment variables `LLM_PROVIDER`, `LLM_MODEL`, `LLM_BASE_URL`, and `LLM_API_KEY` (optional `LLM_AUTH_TOKEN`); see **Model** above. When the plugin store is configured, the llm plugin (LLM Switch) can also add providers, which are then picked under "主 bot 模型" (main bot model) in the assistant settings.

## Empty-machine acceptance (Google sign-in · no GitLab / no Cursor CLI / no SSO)

This path needs only a PostgreSQL database and a Google OAuth client — no GitLab, no Cursor CLI and no enterprise SSO:

1. In Google Cloud Console create a Web OAuth client with authorized callback `{AUTH_PUBLIC_URL}/api/auth/google/callback`.
2. `createdb autoai`, `cp env.example .env`, then fill in:
   - `DATABASE_URL`
   - `AUTH_PUBLIC_URL` (the origin the browser actually visits, e.g. `https://autoai.example.com` or `http://127.0.0.1:8765`)
   - `GOOGLE_CLIENT_ID` / `GOOGLE_CLIENT_SECRET`
   - `GOOGLE_REDIRECT_URL` (exactly the callback registered in the Console; optional locally, defaults to `PublicOrigin`)
   - do **not** set `SSO_OIDC_*` (the login page then offers Google only)
3. `bun install && bun run build:web && bun run build:server && bun run build:runtime`
4. `set -a && source .env && set +a && ./dist/server/agent-go`
5. Open the site → sign in with Google → enter the workbench; `GET /api/auth/providers` should list `google` and no enterprise SSO; `GET /healthz` returns `ok:true`.
6. With no assistant yet, click **Add local machine** in the New assistant dialog; with an existing assistant, open its settings → **Plugin settings** → **Remote control** → **Add environment** → **Add local machine**, run the install command to start the runtime on that machine, and wait for the device to come online.
7. Without a Docker daemon, the local-machine runtime registered in step 6 is the work environment new sessions use; before a runtime is registered `POST /api/sessions` returns 400 "工作环境不可用…Docker 不可用…" (workspace unavailable, Docker unavailable).

What is absent on such a machine: no GitLab means no plugin store (the assistant settings "商店" tab only says the plugin store is not configured); no Cursor CLI means only `openai` / `anthropic` AgentLoop sessions work (`cursor` sessions are unavailable); no SSO means the login page shows Google only (or local login when `WS_LOCAL_LOGIN=1` is enabled for local evaluation).

Database-backed tests need `TEST_DATABASE_URL` or `DATABASE_URL`.

## Testing

```bash
# Go gateway (database-backed tests need TEST_DATABASE_URL or DATABASE_URL; they are skipped when neither is set)
cd apps/server && go test ./... -count=1

# Web workbench unit tests (bun:test)
cd apps/web && bun test

# Headless runtime (Rust)
cargo test --manifest-path apps/runtime/Cargo.toml --features headless
cargo check --manifest-path apps/runtime/Cargo.toml --locked --features headless

# Flutter mobile client
cd apps/mobile && flutter pub get && flutter test
```

The web unit tests are timezone-independent and can run in the system default timezone; use `TZ=UTC bun test` if you want the same UTC environment as CI.

CI workflows live in `.github/workflows/`:

- `ci.yml`: gitleaks secret scan, Go (`gofmt` / `go vet` / `go test ./... -count=1` against a temporary PostgreSQL, failing if database tests were skipped / `build:server`), Web (`bun test` / `build:web`), and the Rust runtime (`cargo check --features headless` / `cargo test --features headless`).
- `flutter.yml`: runs `flutter pub get`, `flutter test`, and `flutter build apk --debug` when `apps/mobile/**` changes.

## Screenshots

Screenshots below are from a real local isolated deployment (its own port and PostgreSQL data directory, `WS_LOCAL_LOGIN=1`, empty state with no assistant/work environment; no AI conversation is shown; the one-time install token in the add-local-machine screenshot is redacted as `token=<redacted>`; re-captured on 2026-12-25 on a local isolated instance running the main code just before the v0.2.103 release):

| Login | Empty workbench |
|---|---|
| ![Login](docs/images/login.png) | ![Empty workbench](docs/images/workbench-empty.png) |

| New assistant dialog | Add local machine (New assistant → Workspace → Add local machine, per-OS install commands) |
|---|---|
| ![New assistant](docs/images/new-assistant.png) | ![Add local workspace](docs/images/add-local-workspace.png) |

For reproducible local steps and expected outputs see [docs/demo.md](docs/demo.md) (中文); architecture diagrams are in [docs/architecture.md](docs/architecture.md) (中文).

## Project layout

See [docs/architecture.md](docs/architecture.md) (中文) for the component topology, data flows, and directory map (with Mermaid diagrams).

```
apps/server/cmd/agent/     # Go gateway entry point
apps/server/internal/
  agentloop/               # in-process AgentLoop (openai/anthropic)
  channel/                 # WS / Channel / Cursor sync
  runner/                  # Cursor ACP and ACP transport
apps/web/                  # web workbench (the only UI)
apps/runtime/              # headless runtime autoai-runtime
.plugins/                  # local clone of the plugin repository (git-ignored)
packages/agent/            # launcher for the RPM install layout (from source, run agent-go directly; see its README)
scripts/                   # build scripts (build:web / build:server / build:runtime)
```

Most documentation under [docs/](docs/) is written in Chinese, and links marked **(中文)** point to Chinese-only pages — currently only [quickstart](docs/quickstart.en.md) and [self-hosting](docs/self-hosting.en.md) have English versions.

## Tech stack

| | |
|---|---|
| **Runtime** | Go gateway binary (distribution) / Bun (web frontend and build scripts) |
| **Languages** | Go, TypeScript (web frontend) |
| **Protocols** | WebSocket, remote MCP, Cursor ACP |
| **UI** | React (web workbench) |
| **API** | User-configured openai / anthropic / cursor providers |

## Roadmap

Start with the 5-minute guide in [docs/quickstart.en.md](docs/quickstart.en.md). For team deployments, see the [production deployment checklist](docs/production.en.md) (Google-only sign-in, cloud desktop disabled, Caddy reverse proxy, backup/upgrade). See [docs/self-hosting.en.md](docs/self-hosting.en.md) for long-term self-hosting — start with §1.1 "Choosing a deployment path" (Docker Compose §4.4, prebuilt release artifacts §4.5, prebuilt container image §4.6, source + systemd §3/§5.2; plus Nginx+HTTPS, backup/upgrade/rollback and §7 common deployment problems). Also see [docs/faq.md](docs/faq.md) (中文) for frequently asked questions, [docs/release-checklist.md](docs/release-checklist.md) (中文) for the release/deploy/rollback checklist (`scripts/smoke.sh` is a read-only post-deploy smoke check), [docs/roadmap.md](docs/roadmap.md) (中文) for the public roadmap and current status, [docs/launch.md](docs/launch.md) (中文) for the public launch overview, and [docs/llm-providers-secrets.md](docs/llm-providers-secrets.md) (中文) for the historical provider secret encryption design.

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) and [.github/ISSUE_TEMPLATE](.github/ISSUE_TEMPLATE); open Pull Requests using [.github/PULL_REQUEST_TEMPLATE.md](.github/PULL_REQUEST_TEMPLATE.md). Report security issues privately via [SECURITY.md](SECURITY.md) (GitHub Security Advisory). Code of conduct: [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md). Third-party components: [NOTICE](NOTICE), [docs/licenses](docs/licenses/README.md), [docs/third-party-licenses.md](docs/third-party-licenses.md) (中文).

## License

See [LICENSE](LICENSE) (MIT). Third-party components and the summarized license inventory: [NOTICE](NOTICE), [docs/licenses/third-party-inventory.md](docs/licenses/third-party-inventory.md); for a quick license-type overview read [docs/third-party-licenses.md](docs/third-party-licenses.md) (中文). H.264/AVC and WebRTC patent/export compliance notices: [NOTICE](NOTICE) and [docs/licenses/README.md](docs/licenses/README.md).
