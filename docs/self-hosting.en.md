# Self-hosting and long-term operations

> For users who want to run autobot on their own server long-term. After reading this you can: configure environment variables → run under systemd → reverse proxy with Nginx HTTPS (including WebSocket) → back up / upgrade / roll back → run the post-deploy smoke check.
> Related: [5-minute quickstart](quickstart.en.md), [release checklist](release-checklist.md), [FAQ](faq.md), [model configuration](llm-config.md), [secret encryption design](llm-providers-secrets.md).

## 1. Components and suggested layout

| Component | Description | Suggested path |
|---|---|---|
| Go gateway `agent-go` | HTTP API + static frontend + `/ws` realtime channel | `/opt/autobot/dist/server/agent-go` |
| Static web assets | Output of `bun run build:web` | `/opt/autobot/dist/web` |
| Data directory | Agent workspaces, plugins, session work dirs | `/var/lib/autobot/agents` |
| Download directory | Upload/download scratch files | `/var/lib/autobot/download` |
| Env file | Readable only by root / service user | `/etc/autobot/gateway.env` (`chmod 600`, `chown autobot:autobot`) |
| Logs | Collected via systemd/journald or redirection | `journalctl -u autobot-gateway` |
| PostgreSQL | Dedicated service listening on loopback only | `127.0.0.1:5432` or `15432` |

> Principle: **keep the gateway and database on the same host and bind PostgreSQL to `127.0.0.1`**; expose only Nginx on 443.
> Linux hosts should be **Ubuntu 22.04 / glibc >= 2.35** or newer: official CI prebuilt runtimes are built on ubuntu-22.04; binaries built on 24.04 require GLIBC_2.38/2.39 and cannot run on 22.04.

### 1.1 Choosing a deployment path

| Path | Fits | Entry point | Requires |
|---|---|---|---|
| One-command Docker Compose | Local/intranet trials, or servers that already run Docker (keeps the host toolchain clean) | [§4.4](#44-one-command-docker-compose-deployment) | Docker 24+ / Compose v2 able to pull `postgres:17-alpine`, `oven/bun:1.4.5`, `golang:1.26`, `debian:bookworm-slim` |
| Manual GitHub Release artifacts | Servers without a Go/Bun/Rust toolchain; minimal dependencies | [§4.5](#45-downloading-prebuilt-artifacts-from-github-releases-optional) | `curl`, `tar`, `sha256sum`, glibc >= 2.35 |
| Prebuilt container image (GHCR) | Docker already installed, skip build and dependency setup; air-gapped setups can use the image archive attached to the Release | [§4.6](#46-deploying-with-a-prebuilt-image-ghcr) | Docker 24+, reachable `ghcr.io` (or the `autobot-image-<version>.tar.gz` archive) |
| Build from source + systemd | Long-running production service or custom builds | [§3](#3-systemd-unit-example) + [§5.2](#52-upgrade) | Bun >= 1.4.5, Go 1.26+, PostgreSQL 14+ (Rust 1.96+ and ALSA headers to build the runtime) |

`./scripts/quickstart.sh` is a single command for "build from source + local PostgreSQL + background gateway". It is meant for local development and demos: it listens on `127.0.0.1:8765` with `WS_LOCAL_LOGIN=1` and is **not** a production deployment. To change the port use `WS_PORT=18765 ./scripts/quickstart.sh` (takes precedence over `WS_PORT` in `.env`).

## 2. Environment variable reference

> Only names, purposes, and placeholder examples are listed. **Never commit real secrets, paste them into issues, or share logs containing them.** Replace every `<...>` placeholder. The gateway source is authoritative; check `apps/server` for additional optional variables. Keep the env file `chmod 600`.

### Network and paths

| Variable | Purpose | Default / placeholder |
|---|---|---|
| `WS_LISTEN` | Gateway listen address | `127.0.0.1` (behind Nginx) |
| `WS_PORT` | Gateway listen port | `18080` |
| `WS_STATIC_DIR` | Static web directory | `/opt/autobot/dist/web` |
| `WS_AGENTS_ROOT` | Assistant workspace root | `/var/lib/autobot/agents` |
| `WS_DOWNLOAD_DIR` | Download/temp directory | `/var/lib/autobot/download` |
| `AUTOAI_RUNTIME_ARTIFACTS` | Runtime artifact directory (overrides default) | `/opt/autobot/runtime-artifacts` |
| `AUTH_PUBLIC_URL` | Public URL (login redirects, absolute links) | `https://autobot.example.com` |
| `AUTOAI_HTTP_ORIGIN` | Allowed web origin (CORS/Origin) | `https://autobot.example.com` |
| `WS_TLS` / `WS_TLS_CERT` / `WS_TLS_KEY` | Gateway-native TLS (usually terminated at Nginx; set `0`) | `0` / `<cert-path>` / `<key-path>` |
| `LOG_LEVEL` | Log verbosity | `info` |
| `DATABASE_URL` | PostgreSQL DSN | `postgres://<user>:<password>@127.0.0.1:15432/<db>?sslmode=disable` |

### Security and login

| Variable | Purpose | Default / placeholder |
|---|---|---|
| `WS_LOCAL_LOGIN` | Enables zero-config local login (`/api/auth/local/login`); **local demos only, disable in production** | `0` (omit or `0` in production) |
| `AUTOBOT_SECRET_KEY` | Master key for AES-256-GCM at-rest encryption of provider keys; **back up separately from the database** | `<32-byte random master key>` (e.g. `openssl rand -base64 32`) |
| `AUTOBOT_SECRET_KEY_VERSION` | Master key version for rotation | `1` |
| `AUTOBOT_SECRET_KEYS` | Previous master keys used during rotation | `<old-version=old-key,...>` (see implementation format) |
| `GOOGLE_*` / `OIDC_*` | Google / OIDC login settings (see `docs/google-login.md`, `docs/sso-oidc.md`) | `<client-id>` / `<client-secret>` etc. |
| `GOOGLE_ALLOWED_DOMAINS` / `GOOGLE_ALLOWED_EMAILS` | Optional Google account allowlist (comma-separated, empty = unrestricted; mismatch returns 403) | `example.com,partner.org` |
| `WS_CLOUD_DESKTOP` | Platform cloud desktop switch; `0` disables (no seeding, no Docker); unset = enabled | `0` (recommended in production) |

### Model defaults (`LLM_*`, optional; DB default provider takes precedence)

| Variable | Purpose | Default / placeholder |
|---|---|---|
| `LLM_PROVIDER` | Protocol family | `openai` |
| `LLM_BASE_URL` | Model API base URL | `https://llm.example.com/v1` |
| `LLM_MODEL` | Default model name | `<model-name>` |
| `LLM_API_KEY` | Model API key | `<api-key>` |
| `LLM_AUTH_TOKEN` | Bearer token alternative to `LLM_API_KEY` | `<auth-token>` |

> **Session archive and model settings removed (models are configured by deployment config)**: as of v0.2.94 the `/settings/models` page and the `/api/llm/*` management APIs are gone. Configure models with the `LLM_*` env vars above (restart the gateway after changing them) or via the llm plugin; existing default-provider rows in deployed databases are still resolved read-only first. Keep env secrets only in the env file — never in command-line arguments or logs.

## 3. systemd unit example

Save as `/etc/systemd/system/autobot-gateway.service` (adjust paths/user as needed):

```ini
[Unit]
Description=autobot gateway
After=network-online.target postgresql.service
Wants=network-online.target

[Service]
Type=simple
User=autobot
Group=autobot
WorkingDirectory=/opt/autobot
EnvironmentFile=/etc/autobot/gateway.env
ExecStart=/opt/autobot/dist/server/agent-go
Restart=on-failure
RestartSec=5
TimeoutStopSec=20

# Least-privilege hardening
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=strict
ProtectHome=true
ReadWritePaths=/var/lib/autobot
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectControlGroups=true
RestrictSUIDSGID=true
LockPersonality=true
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX
UMask=0077

[Install]
WantedBy=multi-user.target
```

Enable and inspect logs:

```bash
sudo useradd --system --home /var/lib/autobot --shell /usr/sbin/nologin autobot
sudo install -d -o autobot -g autobot -m 750 /opt/autobot /var/lib/autobot
sudo install -m 600 -o root -g root /dev/null /etc/autobot/gateway.env   # fill env vars, keep 600
sudo chown autobot:autobot /etc/autobot/gateway.env
sudo systemctl daemon-reload
sudo systemctl enable --now autobot-gateway
journalctl -u autobot-gateway -f
```

If the gateway writes a log file or the runtime needs other paths, add them to `ReadWritePaths`; avoid disabling `ProtectSystem` wholesale.

## 4. Nginx reverse proxy + WebSocket + HTTPS example

```nginx
# /etc/nginx/conf.d/autobot.conf
map $http_upgrade $connection_upgrade {
    default upgrade;
    ''      close;
}

server {
    listen 80;
    server_name autobot.example.com;
    return 301 https://$host$request_uri;
}

server {
    listen 443 ssl http2;
    server_name autobot.example.com;

    ssl_certificate     /etc/letsencrypt/live/autobot.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/autobot.example.com/privkey.pem;

    client_max_body_size 64m;

    location / {
        proxy_pass http://127.0.0.1:18080;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;

        # WebSocket (/ws and runtime device channel)
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection $connection_upgrade;
        proxy_read_timeout 3600s;
        proxy_send_timeout 3600s;
        proxy_buffering off;
    }
}
```

Reload: `sudo nginx -t && sudo systemctl reload nginx`. If you use a CDN, ensure WebSocket timeouts are long enough and `AUTOAI_HTTP_ORIGIN` matches the public origin so cookies stay same-origin.

## 4.4 One-command Docker Compose deployment

The repository ships `docker-compose.yml` (gateway + PostgreSQL 17) and a single multi-stage `Dockerfile` (builds the web app and the Go gateway, runs on `debian:bookworm-slim`). Requires Docker 24+ / Compose v2.

```bash
git clone https://github.com/songzhang-coder/autobot.git
cd autobot
git checkout v0.2.95            # pin the tag; omit to follow main

# Start: first run pulls base images and builds (~10 min); maps to http://127.0.0.1:8765/
AUTOBOT_PORT=8765 docker compose -p autobot up --build -d

# Wait for readiness
docker compose -p autobot ps                    # autobot shows Up (healthy), db healthy
curl -fsS http://127.0.0.1:8765/healthz | head -c 200

# First login: compose enables WS_LOCAL_LOGIN=1 (demos only)
#   open http://127.0.0.1:8765/ and click "local login"
```

Everyday commands:

```bash
docker compose -p autobot logs -f autobot         # tail gateway logs
docker compose -p autobot down                    # stop (keeps the pgdata volume)
docker compose -p autobot down -v                 # stop and delete volumes (data is lost)
docker compose -p autobot ps --format '{{.Name}} {{.Status}}'
```

**Ports and environment variables**

| Item | Where | Notes |
|---|---|---|
| Host port | `AUTOBOT_PORT` in compose | Only changes the host port; the container always listens on `8765`. If taken, pick another free port such as `18765` |
| Database | `db` service in compose | User/db `autoai`, volume `pgdata`; change `POSTGRES_PASSWORD` for production and keep it on the internal network |
| Static/data dirs | `WS_STATIC_DIR=/app/dist/web`, `WS_AGENTS_ROOT=/app/.ws-agents` | Assistant workspaces live inside the container; mount a volume at `/app/.ws-agents` for long-term use |
| Local login | `WS_LOCAL_LOGIN: "1"` | **Set to `0` in production** and use Google/OIDC (see [§2](#2-environment-variable-reference)) |
| Public URL | `AUTH_PUBLIC_URL` | Set your real domain, otherwise login redirects fall back to `localhost` |
| Models | `LLM_*` block or the "Model settings" page | Page settings are stored encrypted in the DB, hot-reload, no restart needed |
| Secrets | `AUTOBOT_SECRET_KEY` etc. | Inject via `.env` (compose reads it automatically) or `environment:`; **never put them on the command line** |

**Backup / upgrade / rollback**

```bash
# Backup the database (pg_dump inside the container, written to the host cwd)
docker compose -p autobot exec -T db pg_dump -U autoai -Fc autoai > autobot-$(date +%F).dump
# Optional: backup the workspace volume
docker run --rm -v autobot_agents:/data -v "$PWD":/backup alpine \
  tar -czf /backup/agents-$(date +%F).tar.gz -C /data .

# Upgrade: checkout the new tag and rebuild (volumes are kept)
git fetch --tags && git checkout v0.2.95
AUTOBOT_PORT=8765 docker compose -p autobot up --build -d
curl -fsS http://127.0.0.1:8765/healthz >/dev/null && echo upgrade-ok

# Rollback: checkout the previous tag and rebuild; if the schema changed, restore the dump above
git checkout v0.2.23
AUTOBOT_PORT=8765 docker compose -p autobot up --build -d
# docker compose -p autobot exec -T db pg_restore -U autoai -d autoai --clean < autobot-2026-12-19.dump
```

> Measured (P23/P24, 2026-12-19): on the packaging host (CentOS 7 + Docker), cloning tag v0.2.22 and running one `up --build -d` built successfully; `/healthz` reported all seven modules ok, the `/` sha256 matched the release, the login cycle passed, and container logs had 0 ERROR lines. Cleanup was `down -v` + `rmi`. Reports (outside the repo): `/home/autoai/autobot-p23-docker-report.md`, `/home/autoai/autobot-p24-docker-report.md`.
> If the network can't pull base images: pre-pull `postgres:17-alpine oven/bun:1.4.5 golang:1.26 debian:bookworm-slim`; if the mirror's DNS fails, switch to a reachable registry prefix and rebuild.

**Container images are published (GHCR)**: on every release tag, the CI `docker-image` workflow builds the repository `Dockerfile`, pushes `ghcr.io/songzhang-coder/autobot` (`vX.Y.Z` / `X.Y.Z` / `latest`, `linux/amd64` + `linux/arm64` with the matching runtime baked in), and attaches `autobot-image-<version>.tar.gz` (+ `.sha256`) to the same Release. It authenticates with the built-in `GITHUB_TOKEN` (`permissions: contents: read, packages: write`) and needs no personal PAT. See §4.6 for deployment.

## 4.5 Downloading prebuilt artifacts from GitHub Releases (optional)

If you prefer not to build locally, download the release artifacts from [GitHub Releases](https://github.com/songzhang-coder/autobot/releases):

```bash
VER=0.2.95
BASE="https://github.com/songzhang-coder/autobot/releases/download/v${VER}"

mkdir -p /opt/autobot/dist/server /opt/autobot/dist/web /opt/autobot/.ws-agents/runtime-artifacts
curl -fL -o /opt/autobot/dist/server/agent-go              "${BASE}/autobot-server-linux-x64"
curl -fL -o /opt/autobot/.ws-agents/runtime-artifacts/autoai-runtime-linux-x64 "${BASE}/autoai-runtime-linux-x64"
curl -fL -o /opt/autobot/.ws-agents/runtime-artifacts/autoai-runtime-linux-x64.json "${BASE}/autoai-runtime-linux-x64.json"
curl -fL -o /tmp/autobot-web.tar.gz                        "${BASE}/autobot-web-${VER}.tar.gz"
curl -fL -o /tmp/SHA256SUMS.txt                            "${BASE}/SHA256SUMS.txt"

# Verify from the directory containing the downloaded files
sha256sum -c /tmp/SHA256SUMS.txt

# Re-check the runtime binary against its .json manifest (Linux; macOS: shasum -a 256)
exp=$(sed -n 's/.*"sha256" *: *"\([0-9a-f]*\)".*/\1/p' /opt/autobot/.ws-agents/runtime-artifacts/autoai-runtime-linux-x64.json)
got=$(sha256sum /opt/autobot/.ws-agents/runtime-artifacts/autoai-runtime-linux-x64 | awk '{print $1}')
[ "$exp" = "$got" ] && echo 'runtime SHA256 OK'

# Release assets carry no executable bit — chmod explicitly (measured pitfall: skip it and you get Permission denied)
chmod +x /opt/autobot/dist/server/agent-go
tar -xzf /tmp/autobot-web.tar.gz -C /opt/autobot/dist/web
```

- **Where they go**: `autobot-server-linux-x64` → `dist/server/agent-go` (rename + `chmod +x`); extract `autobot-web-<version>.tar.gz` into `dist/web/` (the archive root contains `index.html`/`assets/`); `autoai-runtime-linux-x64` → `.ws-agents/runtime-artifacts/autoai-runtime-linux-x64`; keep the matching `.json` manifest next to the binary — **recommended** because `/api/runtime/version` and `scripts/smoke.sh` read it (regenerate with `bun run build:runtime` if missing).
- The artifact directory can be relocated via `AUTOAI_RUNTIME_ARTIFACTS` as long as filenames stay the same.
- **arm64 servers**: the Release also ships `autoai-runtime-linux-arm64` (+`.json`) — swap `linux-x64` for `linux-arm64` above. Note that `autobot-server-linux-x64` and the web archive are built for amd64, so **on arm64 hosts use §4.4 (Compose build) or §4.6 (prebuilt image)**, where the server is compiled for the target arch and the matching runtime is baked in.
- Maintainer note: the CI `release-assets` workflow (tag push / manual dispatch) builds with pinned toolchains (Go 1.26.12 / Bun 1.4.5 / Rust 1.96.0) and uploads server, web, runtimes for **five platforms** (linux-x64 / linux-arm64 built on ubuntu-22.04 / ubuntu-22.04-arm for glibc 2.35 compatibility; plus darwin-x64, darwin-arm64, windows-x64, each with a `.json` manifest) and SHA256SUMS. CI-built artifacts are the release standard; after deployment run `scripts/verify-release-assets.sh --tag vX.Y.Z` to enforce that release asset hashes equal deployed files (mismatch fails).
- After starting the service, run `scripts/smoke.sh` (see §5.2) to verify `/healthz`, `/` hash, and runtime version; always verify downloads against `SHA256SUMS.txt` first.
- **Upgrade / rollback (artifact path)**: back up the database, `dist/`, and `gateway.env` first (§5.1); re-download and verify the same five assets for the new version → `systemctl stop` → replace `dist/server/agent-go` (temp file + atomic `mv` in the same directory), extract `dist/web`, replace both runtime files → `systemctl start` → `scripts/smoke.sh`. To roll back, re-download the previous version's assets and restore the database from backup (if the schema changed).

## 4.6 Deploying with a prebuilt image (GHCR)

When a release tag is pushed, CI builds and pushes a container image (`linux/amd64` + `linux/arm64` multi-arch manifest, **with the matching runtime baked in**) — **no local Docker build required**:

```bash
# Public image: pull directly. If you get 401/unauthorized, see "Package visibility" below.
docker pull ghcr.io/songzhang-coder/autobot:0.2.95
# Record the exact digest (useful for pinning upgrades/rollbacks)
docker image inspect ghcr.io/songzhang-coder/autobot:0.2.95 --format '{{index .RepoDigests 0}}'
# Verify the manifest and platforms (GHCR serves an OCI image index: the Accept header must include application/vnd.oci.image.index.v1+json; docker v2 alone returns 404)
bash scripts/check-ghcr-image.sh --tag 0.2.95 --expect-platforms linux/amd64,linux/arm64
```

> The image index should contain only `linux/amd64` + `linux/arm64`; `check-ghcr-image.sh` also asserts there is no buildx provenance `unknown/unknown` entry and fails if one appears.

Reference the image in `docker compose` (no build):

```yaml
services:
  autobot:
    image: ghcr.io/songzhang-coder/autobot:0.2.95
```

Or a one-shot `docker run` (with PostgreSQL, good enough for a local/small-team trial):

```bash
docker network create autobot-net 2>/dev/null || true
docker run -d --name autobot-db --network autobot-net \
  -e POSTGRES_USER=autoai -e POSTGRES_PASSWORD=autoai-dev -e POSTGRES_DB=autoai \
  -v autobot_pgdata:/var/lib/postgresql/data postgres:17-alpine
docker run -d --name autobot --network autobot-net -p 8765:8765 \
  -e DATABASE_URL='postgres://autoai:autoai-dev@autobot-db:5432/autoai?sslmode=disable' \
  -e WS_STATIC_DIR=/app/dist/web -e WS_AGENTS_ROOT=/app/.ws-agents \
  -e WS_PORT=8765 -e WS_LISTEN=0.0.0.0 -e AUTH_PUBLIC_URL=http://localhost:8765 \
  -e WS_LOCAL_LOGIN=1 \
  -v autobot_agents:/app/.ws-agents \
  ghcr.io/songzhang-coder/autobot:0.2.95
curl -fsS http://127.0.0.1:8765/healthz
```

- **First login**: the image ships without Google/OIDC credentials; the `docker run` example above already includes `-e WS_LOCAL_LOGIN=1`, so you can open `http://127.0.0.1:8765/` and click "local login" (or hit `/api/auth/local/login` directly) right away. **Set `WS_LOCAL_LOGIN` to `0` for anything public** and configure `GOOGLE_CLIENT_*` or `SSO_OIDC_*`. For compose see [§4.4](#44-one-command-docker-compose-deployment) or the root `docker-compose.ghcr.yml` (`docs/examples/compose.ghcr.yml` is an identical copy).
- **Runtime baked in (works out of the box)**: the image ships the `linux-x64` / `linux-arm64` `autoai-runtime` plus its `.json` manifest under `/app/.ws-agents/runtime-artifacts/`, so after `docker run` the `/api/runtime/version` endpoint returns a real version and you can create sessions on "local machine" **without** running `bun run build:runtime` or copying artifacts by hand. Use the image that matches the host architecture (arm64 servers / Apple Silicon run natively; running arm64 on amd64 needs QEMU).
- **Model**: pass `-e LLM_PROVIDER=openai -e LLM_MODEL=... -e LLM_BASE_URL=... -e LLM_API_KEY=...`, or configure it later in Models settings (hot reload).
- **Upgrade / rollback**: bump both `0.2.95` occurrences → `docker pull` → recreate the container (compose: `up -d`); roll back to the previous tag (or digest).
- **Air-gapped / internal**: each Release ships `autobot-image-<version>.tar.gz` (a `docker save` archive) plus `.sha256`; run `sha256sum -c autobot-image-<version>.tar.gz.sha256`, then `docker load -i autobot-image-<version>.tar.gz` — the image name is the same `ghcr.io/songzhang-coder/autobot:<version>`.
- **Package visibility**: GHCR packages **start private on first push**, so anonymous `docker pull` returns 401. A maintainer flips "Packages → autobot → Package settings" to **Public** once; until then use `docker login ghcr.io -u <user> --password-stdin` (PAT needs `read:packages`) or the offline archive. Publishing and pulling never need a personal `packages:write` PAT: CI pushes with the repository's built-in `GITHUB_TOKEN`.

## 5. Backup, upgrade, and rollback

### 5.1 Backup (schedule daily)

```bash
# 1) Database (replace <...> with your DSN)
pg_dump --format=custom --file="/var/backups/autobot/autobot-$(date +%F).dump" \
  "postgres://<user>:<password>@127.0.0.1:15432/<db>?sslmode=disable"

# 2) Workspace/data directory
tar -czf "/var/backups/autobot/data-$(date +%F).tar.gz" -C /var/lib/autobot agents

# 3) Deployed artifacts and config
tar -czf "/var/backups/autobot/dist-$(date +%F).tar.gz" -C /opt/autobot dist
# Store gateway.env separately and encrypted; do not keep it on the same host as DB backups
```

Critical: **keep `AUTOBOT_SECRET_KEY` (and old keys) separately from database backups**. Losing the master key makes stored provider keys unrecoverable.

### 5.2 Upgrade

1. Read [release-checklist.md](release-checklist.md) and record the current version and hashes (`scripts/smoke.sh` verifies them).
2. Back up first (see 5.1), especially the database and `gateway.env`.
3. Fetch/download and build (or use GitHub Releases artifacts):
   ```bash
   git fetch --tags && git checkout vX.Y.Z
   bun install --frozen-lockfile
   bun run build:web && bun run build:server
   # rebuild runtime if needed: bun run build:runtime
   ```
4. Switch in order: backup → stop service → replace `dist/web`, `dist/server/agent-go`, runtime artifacts (prefer temp file + atomic `mv`) → start:
   ```bash
   sudo systemctl stop autobot-gateway
   # replace /opt/autobot/dist/... and runtime artifacts atomically
   sudo systemctl start autobot-gateway
   ```
5. Read-only post-deploy smoke check (no DB writes, no login, no restart):
   ```bash
   scripts/smoke.sh --base-url https://autobot.example.com \
     --static-dir /opt/autobot/dist/web \
     --server-file /opt/autobot/dist/server/agent-go \
     --runtime-file /opt/autobot/runtime-artifacts/autoai-runtime-linux-x64 \
     --log /var/log/autobot/gateway.log --pidfile /run/autobot/gateway.pid
   ```
   If the deployment directory is fixed (with `gateway.pid` and `logs/gateway.log`), use `scripts/smoke.sh --deploy-dir /opt/autoai-deploy`; without arguments the script only auto-discovers quickstart's `.autobot/` or a sibling `../autoai-deploy`, and exits 2 with a clear message instead of silently reading stale repo defaults.
   For scripted checks add `--json`: stdout is a single JSON object (`ok/pass/fail/skip/checks`), errors go to stderr, and exit codes are unchanged. Example:
   ```bash
   scripts/smoke.sh --deploy-dir /opt/autoai-deploy --json | jq -e '.ok and .fail == 0'
   ```
   With systemd/journald you may omit `--log`/`--pidfile` (those checks report SKIP); the rest still run.
6. Check the `/plugin` deep link and the login/logout cycle in a browser; the removed `/settings/models` should return 404.

### 5.3 Rollback

1. `sudo systemctl stop autobot-gateway`.
2. Restore database (`pg_restore`), `dist/`, runtime artifacts, and `gateway.env` (if changed) from the pre-upgrade backup.
3. `sudo systemctl start autobot-gateway`, then run `scripts/smoke.sh` to confirm `/healthz`, `/` hash, and runtime version match the old release.
4. To revert source, check out the previous tag or `git revert` and re-release per [release-checklist.md](release-checklist.md).

> For team deployments, see the full [production checklist](production.en.md) (Google-only sign-in, cloud desktop disabled, Caddy reverse proxy, backup/upgrade).

## 6. Security notes

- **`WS_LOCAL_LOGIN=1` is for local demos only**: anyone who can reach the port can enter as the local user. Disable it in production and use Google/OIDC or proxy authentication.
- **Secrets only in the env file**: `chmod 600`; never commit them, pass them in argv, or print them in logs/issues. Back up `AUTOBOT_SECRET_KEY(_VERSION)` separately from the database.
- **No secrets in logs**: API responses only expose booleans such as `hasApiKey`; never `cat` or share `gateway.env` while troubleshooting.
- **Device tickets are sensitive**: install commands generated by "Add local machine" contain a device token; regenerate if leaked. Keep `--no-restart` when installing on a host that already runs an AutoAI runtime.
- **Minimize exposure**: bind PostgreSQL to `127.0.0.1`, bind the gateway to `127.0.0.1` behind Nginx TLS, and open only 80/443.
- **Regular checks**: run `scripts/smoke.sh`, inspect ERROR lines in `journalctl -u autobot-gateway`, and verify backups are restorable.

## 7. Common deployment problems

| Symptom | Likely cause | Fix |
|---|---|---|
| `docker compose up --build` hangs pulling images / DNS errors | Internal registry mirror unreachable, or the mirror lacks that tag | Pre-pull the four base images; switch to a reachable registry prefix; keep `--build` but do not add a `# syntax=` frontend directive (the repo Dockerfile no longer has one) |
| Image build prints "could not download the runtime artifact" / the image has no runtime | Offline or intranet build with an empty `docker/runtime/<platform>/`, or that release does not exist yet | Pre-populate with `bash scripts/fetch-runtime-for-docker.sh --version <version>`, copy `autoai-runtime-<platform>` + `.json` there by hand, or point `RUNTIME_VERSION` at a published release. CI builds always bake the artifact in (`RUNTIME_REQUIRED=1`, missing artifact fails the build) |
| Container starts but stays `unhealthy` | Database not ready, port taken, wrong `WS_STATIC_DIR` | `docker compose logs autobot`; confirm `db` is healthy; the container always listens on 8765 — change the host port with `AUTOBOT_PORT` |
| Release artifact fails at start with `Permission denied` | Release assets carry no executable bit | `chmod +x dist/server/agent-go` (documented in §4.5) |
| Gateway exits immediately with an invalid model config | No default model/key, or a placeholder key | Set `LLM_*` and restart (the model settings page was removed in v0.2.94); a placeholder key surfaces as an upstream 401 |
| `/healthz` not 200 | Database unreachable, port in use, static dir missing | Read the startup log via `journalctl -u autobot-gateway` or `docker compose logs` |
| Page returns 401 / bounces back to login right after signing in | Nginx not forwarding cookies, `AUTH_PUBLIC_URL`/`AUTOAI_HTTP_ORIGIN` mismatch the domain, or production still has `WS_LOCAL_LOGIN` on and uses the wrong entry point | Align the public domain and Origin; disable `WS_LOCAL_LOGIN` in production and use Google/OIDC |
| WebSocket keeps disconnecting | Reverse proxy missing `Upgrade`/`Connection`, or `proxy_read_timeout` too short | Configure per §4; raise timeouts on the CDN too |
| "Add local machine" reports the runtime artifact is missing | `runtime-artifacts` lacks `autoai-runtime-<os>-<arch>` and its `.json` | Download both from the Release into the artifact directory, or run `bun run build:runtime`; only generate the install command once the dialog shows "ready" |
| Device stays offline after "Add local machine" | Install command never ran on that host, outbound traffic blocked, ticket expired, or the runtime URL uses `http://` | Check the runtime process and logs on the target host; the connection URL must be `ws://` (`http://` gives `URL scheme not supported`); regenerate the ticket if expired |
| A host's own runtime stops after installing autobot's runtime | The install script restarted a runtime managed by another service | Keep `--no-restart` in the install command |
| `POST /api/bots` returns 400 `workspaceDevice is required` | Calling the API directly without a workspace field | Pick a workspace in the "New assistant" dropdown in the UI; scripts must pass both `title` and `workspaceDevice` |
| Container logs are in UTC, 8 hours off local time | The runtime image defaults to `TZ=UTC` | Add `TZ=Asia/Shanghai` to the service environment and restart; gateway log logic itself does not depend on the timezone |

More: [docs/faq.md](faq.md).
