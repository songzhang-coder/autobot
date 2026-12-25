# autobot 5-minute quickstart

Goal: go from zero to **sending your first message to an assistant in the browser and getting a reply** in about **5 minutes**.

> Requires Bun ≥ 1.4.5, Go 1.26+, PostgreSQL 14+ (`scripts/quickstart.sh` checks Bun/Go and the database). Building the local runtime also needs Rust 1.96+ and ALSA headers (see [README](../README.en.md#requirements)).

## 0. Get the code

```bash
git clone https://github.com/songzhang-coder/autobot.git
cd autobot
```

## 1. Start the service (pick one)

### Option A: one-command script (recommended)

```bash
./scripts/quickstart.sh
```

The script checks dependencies, creates `.env` (keeps an existing one), starts a script-managed local PostgreSQL, builds web / server / runtime as needed, launches the gateway in the background, and prints the URL plus next steps.

- Preview only: `./scripts/quickstart.sh --dry-run`
- Skip the runtime build: `--no-runtime` (you can run `bun run build:runtime` later)
- All options: `--help`

> The script only manages the processes it starts (PID/log under `.autobot/`) and never stops other services. **Do not** run install scripts that restart an existing runtime on a shared machine.

#### No Rust (cargo)? You can still start

If `cargo` is not on `PATH`, `quickstart.sh` **does not fail**: it skips the `autoai-runtime` build (the gateway and web workbench still come up) and prints copy-paste commands to download the prebuilt runtime (binary + matching `.json`) from GitHub Releases together with the SHA256 check. Only "Add this machine" needs a runtime, so you can start the gateway first and add the runtime later.

```bash
# Start gateway + web first (the script takes this path automatically when cargo is missing)
./scripts/quickstart.sh

# Or skip the runtime build explicitly
./scripts/quickstart.sh --no-runtime

# Add the runtime later: download both files for the same version as the gateway
# (version = "version" in the repo's package.json)
VER=$(sed -n 's/^[[:space:]]*"version": *"\([^"]*\)".*/\1/p' package.json | head -n 1)
BASE="https://github.com/songzhang-coder/autobot/releases/download/v${VER}"
mkdir -p .ws-agents/runtime-artifacts && cd .ws-agents/runtime-artifacts
curl -fsSLO "${BASE}/autoai-runtime-linux-x64"
curl -fsSLO "${BASE}/autoai-runtime-linux-x64.json"

# Verify (use `shasum -a 256` on macOS)
exp=$(sed -n 's/.*"sha256" *: *"\([0-9a-f]*\)".*/\1/p' autoai-runtime-linux-x64.json)
got=$(sha256sum autoai-runtime-linux-x64 | awk '{print $1}')
[ "$exp" = "$got" ] && echo 'SHA256 OK'
chmod +x autoai-runtime-linux-x64
./autoai-runtime-linux-x64 --version   # smoke check
```

> Stable releases ship runtime assets for 5 platforms (`linux-x64` / `linux-arm64` / `darwin-x64` / `darwin-arm64` / `windows-x64.exe`, each with a `.json` manifest; the [Release asset list](https://github.com/songzhang-coder/autobot/releases) is authoritative). If the `curl` above returns 404 for a given release, that release did not attach the platform asset: install Rust 1.96+ and rerun `./scripts/quickstart.sh` to build locally, or start with `--no-runtime` and use a runtime from another machine / an SSH environment. Without a runtime, "Add this machine" returns 404 by design; the gateway itself is still usable.

### Option B: Docker Compose

```bash
docker compose up --build
```

If you already have the prebuilt image, skip the build (defaults to stable v0.2.103, `linux/amd64` + `linux/arm64`, runtime baked in):

```bash
docker compose -f docker-compose.ghcr.yml up -d
# override the image tag (track latest or pin a version)
AUTOBOT_VERSION=latest docker compose -f docker-compose.ghcr.yml up -d
```

`docker-compose.ghcr.yml` and `docs/examples/compose.ghcr.yml` are identical copies (same source) that pull the image without a local build; see [self-hosting.en.md §4.6 Deploying with a prebuilt image (GHCR)](self-hosting.en.md#46-deploying-with-a-prebuilt-image-ghcr).

Open `http://127.0.0.1:8765/`. `WS_LOCAL_LOGIN=1` in the compose file is for local evaluation only — **never** expose it to the public internet or use it in production.

Build toolchain versions are pinned to match CI: `oven/bun:<version>` in `Dockerfile`, `packageManager` in `package.json`, and `bun-version` in the workflows must agree (currently 1.4.5); run `bash scripts/check-docker-config.sh` to verify. The container installs workspace dependencies at the root and `build:web` skips its inner install via `AUTOBOT_BUILD_WEB_SKIP_INSTALL=1`.

For a long-running Compose deployment see [self-hosting.en.md §4.4 One-command Docker Compose deployment](self-hosting.en.md#44-one-command-docker-compose-deployment): change the host port with `AUTOBOT_PORT` (the container always listens on 8765) and turn `WS_LOCAL_LOGIN` off in production.

### Option C: manual

```bash
bun install
cp env.example .env          # adjust DATABASE_URL and LLM_* as needed
createdb autoai
bun run build:web
bun run build:server
bun run build:runtime        # needed for "Add local machine"
set -a && source .env && set +a
./dist/server/agent-go       # default port 8765
```

### Option D: download prebuilt artifacts (Release, ~1 minute)

If you do not want to build locally, download the artifacts for release `vX.Y.Z` from [GitHub Releases](https://github.com/songzhang-coder/autobot/releases):

```bash
VER=0.2.103
BASE="https://github.com/songzhang-coder/autobot/releases/download/v${VER}"
curl -fL -O "${BASE}/SHA256SUMS.txt"
curl -fL -O "${BASE}/autobot-server-linux-x64"
curl -fL -O "${BASE}/autobot-web-${VER}.tar.gz"
curl -fL -O "${BASE}/autoai-runtime-linux-x64"
curl -fL -O "${BASE}/autoai-runtime-linux-x64.json"
sha256sum -c SHA256SUMS.txt               # verify first

# re-check the runtime binary against its .json manifest (Linux; macOS: shasum -a 256)
exp=$(sed -n 's/.*"sha256" *: *"\([0-9a-f]*\)".*/\1/p' autoai-runtime-linux-x64.json)
got=$(sha256sum autoai-runtime-linux-x64 | awk '{print $1}')
[ "$exp" = "$got" ] && echo 'runtime SHA256 OK'

mkdir -p dist/server dist/web .ws-agents/runtime-artifacts
mv autobot-server-linux-x64 dist/server/agent-go && chmod +x dist/server/agent-go
tar -xzf "autobot-web-${VER}.tar.gz" -C dist/web
mv autoai-runtime-linux-x64 .ws-agents/runtime-artifacts/autoai-runtime-linux-x64
mv autoai-runtime-linux-x64.json .ws-agents/runtime-artifacts/autoai-runtime-linux-x64.json
```

Then prepare `.env` and start `./dist/server/agent-go` as in Option C (default port 8765); sign-in, model and add-machine steps are identical. See [self-hosting.en.md](self-hosting.en.md#45-downloading-prebuilt-artifacts-from-github-releases-optional) for placement details.

## 2. Sign in

Open `http://127.0.0.1:8765/` in a browser.

![Login page (local login)](images/login.png)

- Local development: set `WS_LOCAL_LOGIN=1` in `.env`, restart the gateway, and the login page shows **Local login (local dev only)**; you can also open `/api/auth/local/login` directly.
- Teams / production: configure Google (`GOOGLE_CLIENT_*`, see [google-login.md](google-login.md)) or enterprise OIDC (see [sso-oidc.md](sso-oidc.md)).

After logging out, local login works again without restarting — the gateway idempotently re-creates the `local-dev` session (since v0.2.7).

## 3. Configure a model (~1 minute)

> **Session archive and model settings removed (models are configured by deployment config)**: since v0.2.94 there is no model settings page (`/settings/models`) or `/api/llm/providers`, `/api/llm/status`; configure models via deployment config (`LLM_*` env vars) or the llm plugin.

An assistant needs a model before it can reply:

**Environment variables**: fill `LLM_PROVIDER`, `LLM_MODEL`, `LLM_BASE_URL`, `LLM_API_KEY` in `.env` (the `cursor` protocol needs no Base URL or key), then restart the gateway.

- You can also configure the plugin store and add providers through the llm plugin (LLM Switch), then pick one under "主 bot 模型" in the assistant settings.
- With no model at all, a banner above the composer says "尚未配置默认模型：现在发送会失败" and the first turn fails with "no model configured"; once `LLM_*` is set and the gateway restarted, the banner disappears.

## 4. Add a local workspace (~1 minute)

The agent needs a machine it can execute on (local or SSH):

![New assistant dialog after clicking Add local machine: the workspace section lists Windows / macOS / Linux install commands (the one-time token is redacted as token=<redacted>)](images/add-local-workspace.png)

1. On the empty workbench, click **New assistant** and then **Add local machine** in the workspace section of the dialog (with an existing assistant: assistant settings → **Plugin settings** → **Remote control** → **Add environment** → **Add local machine**, or assistant settings → **Workspace**). The dialog first checks the runtime artifact read-only and shows checking / ready (with version) / missing; when missing, run `bun run build:runtime` or download `autoai-runtime-<os>-<arch>` and its `.json` from [GitHub Releases](https://github.com/songzhang-coder/autobot/releases) into the artifacts directory — the install command is generated only after the artifact exists.
2. Run the install command shown for your OS (Linux / macOS / Windows) **on the target machine**. If that machine already runs a runtime managed by another service, keep `--no-restart` in the command so it is not interrupted.
3. Run the generated install command on the target machine, then click **Refresh** in the New assistant dialog; once the workspace dropdown lists the device as online, finish creating the assistant.
4. Wait until the machine shows online and workspace-ready; if it stays offline, see Troubleshooting below and [faq.md](faq.md).

## 5. Create an assistant and send your first message (~1 minute)

1. Click **New assistant** on the empty workbench.
2. Pick the workspace you just added, optionally fill in a name/duty, and keep the default model.
3. Open the assistant and send something like "introduce yourself in three sentences".
4. The first turn creates a session and calls the model; a streamed reply means the whole path works.

## Troubleshooting

| Symptom | Fix |
|---|---|
| Assistant says "no model configured" | Configure a provider or `LLM_*` (env vars require a gateway restart). |
| No "Local login" on the login page | Set `WS_LOCAL_LOGIN=1` and restart; use Google/OIDC in production. |
| Workspace stays offline after "Add local machine" | Check the runtime process and outbound network on the target machine, confirm the full install command ran there, regenerate the command if the ticket expired, and click **Refresh** next to the workspace dropdown. |
| Port 8765 already in use | Set `AUTOBOT_PORT` (Docker) or the listen/port env, or free the port. |
| Runtime build fails | Check Rust ≥ 1.96, `build-essential`, `pkg-config`, `libasound2-dev`; prebuilt runtimes need glibc ≥ 2.35 (Ubuntu 22.04+). |
| "Add local machine" says the runtime artifact is missing | Run `bun run build:runtime` at the repo root (produces `autoai-runtime-<os>-<arch>` and its `.json`), or download both files from GitHub Releases into `{WS_AGENTS_ROOT}/runtime-artifacts`; click **Add local machine** again once the dialog shows ready. |

## Next steps

- Models and secrets (historical notes; page/API removed): [llm-config.md](llm-config.md), [llm-providers-secrets.md](llm-providers-secrets.md)
- Architecture and protocols: [architecture.md](architecture.md), [ws-v4-protocol.md](ws-v4-protocol.md)
- Runtime and remote execution: [runtime-host.md](runtime-host.md), [remote-control-v2.md](remote-control-v2.md)
- Release/deploy checklist: [release-checklist.md](release-checklist.md); read-only post-deploy check: `scripts/smoke.sh`
- Long-term self-hosting: [self-hosting.en.md](self-hosting.en.md) — start with §1.1 "Choosing a deployment path" (Docker Compose §4.4, Release artifacts §4.5, prebuilt container image §4.6, source + systemd §3/§5.2; env vars, Nginx+HTTPS, backup/upgrade/rollback, §7 common deployment problems)
- Roadmap and contributing: [roadmap.md](roadmap.md), [CONTRIBUTING.md](../CONTRIBUTING.md)
