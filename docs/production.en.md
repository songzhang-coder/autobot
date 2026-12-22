# Production deployment checklist

For administrators running autobot for a team: **Google sign-in only**, **no platform cloud desktops**,
and each user installs the runtime on their own machine via "Add local machine". For local evaluation and
generic self-hosting, see [quickstart.en.md](quickstart.en.md) and [self-hosting.en.md](self-hosting.en.md).

> All domains, emails and secrets below are placeholders. Never commit real credentials.

## 1. Prerequisites

- A public Linux server (2 vCPU / 4 GB RAM or more) with DNS pointing at it (the server must be able to reach Google OAuth endpoints).
- Domain + TLS certificate (Caddy or Nginx can obtain one automatically); `https://autobot.example.com` is used below.
- PostgreSQL 16/17 (local or managed).
- One or more user machines: no Docker and no platform VM needed — run the install command from "Add local machine".
- A Google Cloud OAuth client (see §3).
- Runtime artifacts: `autoai-runtime-<os>-<arch>[.exe]` plus the matching `.json` (from GitHub Releases or `bun run build:runtime`).

## 2. Environment variables

Full templates live in [env.example](../env.example) and `apps/server/internal/install/env.example`. Recommended for production:

| Variable | Required | Value / notes |
|---|---|---|
| `DATABASE_URL` | Yes | `postgres://user:pass@127.0.0.1:5432/autobot?sslmode=disable` |
| `AUTH_PUBLIC_URL` | Yes | `https://autobot.example.com` (browser origin; used for OAuth redirects and absolute links) |
| `GOOGLE_CLIENT_ID` | Yes | Google Cloud OAuth client ID |
| `GOOGLE_CLIENT_SECRET` | Yes | Google Cloud OAuth client secret |
| `GOOGLE_REDIRECT_URL` | No | `https://autobot.example.com/api/auth/google/callback` (defaults to request origin + path) |
| `GOOGLE_ALLOWED_DOMAINS` | Recommended | Comma-separated domain allowlist, e.g. `example.com,partner.org`; **empty = allow any Google account** |
| `GOOGLE_ALLOWED_EMAILS` | Optional | Comma-separated exact email allowlist (union with domains), e.g. `founder@outside.com` |
| `WS_CLOUD_DESKTOP` | Recommended | Set to `0` to disable platform cloud desktops (no seeding, no Docker calls, API returns 403); unset = enabled (backward compatible) |
| `WS_LOCAL_LOGIN` | **Do not set** | Local no-login mode for evaluation only; keep it off (unset or `0`) in public deployments |
| `WS_PORT` / `WS_LISTEN` | Yes | `8765` / `0.0.0.0` inside containers; bind loopback or container network behind a proxy |
| `WS_STATIC_DIR` | Yes | Frontend static directory (`dist/web` from the release bundle) |
| `WS_AGENTS_ROOT` | Yes | Workspace root (e.g. `/opt/autobot/agents`) |
| `AUTOAI_RUNTIME_ARTIFACTS` | Recommended | Directory holding `autoai-runtime-linux-x64`, `autoai-runtime-darwin-arm64`, `autoai-runtime-windows-x64.exe` and their `.json` sidecars (defaults to `{WS_AGENTS_ROOT}/runtime-artifacts`) |
| `AUTOBOT_SECRET_KEY` | Recommended | Static encryption key for model provider secrets (keep it safe) |

Allowlist matching for `GOOGLE_ALLOWED_DOMAINS` / `GOOGLE_ALLOWED_EMAILS` (case-insensitive):

- Both empty: allow any Google account (default, backward compatible).
- Domains only: allow emails in those domains (`example.com` allows `alice@example.com`, rejects `alice@evil.com`).
- Emails only: allow only the listed full addresses.
- Both set: union — matching either rule is enough. Disallowed accounts get a **403 Chinese page**; no user or session is created.

Behaviour with `WS_CLOUD_DESKTOP=0`:

- New users no longer get an automatic platform cloud desktop, and Docker is never invoked;
- `POST /api/runtime/terminals` (`provisionedBy=platform`) returns 403 with guidance to use "Add local machine" and run the runtime install command;
- `/api/auth/me` exposes `cloudDesktopEnabled: false`; the UI hides "New Ubuntu cloud desktop" and the empty state points to "Add local machine".

## 3. Google Cloud Console

1. Open [Google Cloud Console → APIs & Services → Credentials](https://console.cloud.google.com/apis/credentials) and configure the OAuth consent screen if needed.
2. **Create Credentials → OAuth client ID**, application type **Web application**.
3. Add an **Authorized redirect URI** that exactly matches your site:
   `https://autobot.example.com/api/auth/google/callback`.
4. Put the **Client ID** / **Client secret** into `GOOGLE_CLIENT_ID` / `GOOGLE_CLIENT_SECRET` (never commit them).
5. To restrict accounts, set `GOOGLE_ALLOWED_DOMAINS` / `GOOGLE_ALLOWED_EMAILS` (§2). Do not set `SSO_OIDC_*` unless you use enterprise SSO; the login page will then only offer Google.

Verify: `GET https://autobot.example.com/api/auth/providers` only lists `google`; signing in with Google returns to the workbench; accounts outside the allowlist see the 403 Chinese page.

## 4. Reverse proxy (Caddy example)

Caddy obtains HTTPS certificates automatically and forwards WebSockets:

```caddyfile
autobot.example.com {
    reverse_proxy 127.0.0.1:8765
}
```

See [self-hosting.en.md §4](self-hosting.en.md#4-nginx-reverse-proxy--websocket--https-example) for the Nginx equivalent
(WebSocket upgrade and `X-Forwarded-*`). In all cases `AUTH_PUBLIC_URL` must match the browser origin
(`https://autobot.example.com`), otherwise OAuth redirects fall back to `localhost`.

## 5. Runtime artifacts

Place every platform runtime and its `.json` sidecar (version + sha256) in `AUTOAI_RUNTIME_ARTIFACTS`:

```
/opt/autobot/runtime-artifacts/
  autoai-runtime-linux-x64
  autoai-runtime-linux-x64.json
  autoai-runtime-darwin-arm64
  autoai-runtime-darwin-arm64.json
  autoai-runtime-windows-x64.exe
  autoai-runtime-windows-x64.exe.json
```

- The release page ships five platform runtimes plus `SHA256SUMS.txt`; verify checksums with the README steps.
- Once artifacts exist, "Add local machine" returns copyable install commands (download → verify → start runtime → device online).
- After a gateway upgrade, an outdated runtime shows an "artifact vs gateway version mismatch" notice until you refresh the artifacts.

## 6. Startup order (source or prebuilt artifacts)

```bash
# 1) database and directories
mkdir -p /opt/autobot/agents /opt/autobot/runtime-artifacts
# 2) environment variables (see §2; keep them in a 600 file injected by systemd / container)
# 3) start the gateway (prebuilt server binary + dist/web + runtime artifacts)
WS_PORT=8765 WS_LISTEN=127.0.0.1 ./agent-go
```

systemd, Docker Compose and the GHCR image are covered in [self-hosting.en.md](self-hosting.en.md).
For containers, mount `AUTOAI_RUNTIME_ARTIFACTS` and **never** pass `WS_LOCAL_LOGIN=1`.

## 7. First-run acceptance

1. Open `https://autobot.example.com/` — only Google sign-in is offered.
2. Sign in with Google and enter the workbench; `/api/auth/me` reports `cloudDesktopEnabled: false` (with `WS_CLOUD_DESKTOP=0`).
3. Use "Add local machine" to get the install command; run it on a user machine and see the device online.
4. Create an assistant bound to that machine, configure a model (`/settings/models`), and send the first message.
5. A Google account outside the allowlist gets the 403 Chinese page and no `agent.users` row is created.
6. Run `bash scripts/doctor.sh` on the host: no FAIL (WARN usually means optional pieces such as "gateway not running / metrics disabled / DB not initialized"); fix each FAIL using the printed remedy or see [v2-ops.md §10](v2-ops.md#10-用户侧一键自检与告警模板o8b--r17).

## 8. Backup and upgrade

- **Backup**: schedule daily `pg_dump` plus archives of `WS_AGENTS_ROOT` (sessions and bot workspaces) and `AUTOAI_RUNTIME_ARTIFACTS`; take an extra backup before every upgrade. See [self-hosting.en.md §5.1](self-hosting.en.md#51-backup-schedule-daily).
  Prove a backup is actually restorable with `bash scripts/v2-backup-restore-drill.sh` (isolated PG + SQLite snapshot + count/integrity assertions; see [v2-ops.md §9](v2-ops.md#9-备份与恢复演练r2--o8a)).
- **Upgrade**: download the new release artifacts (server / web / runtime), stop the gateway, replace the binary and `dist/web`, refresh runtime artifacts, start again and run `scripts/smoke.sh --deploy-dir <dir>`; confirm the log has no `ERROR` and `/api/runtime/version` returns the new version without a placeholder `gatewayVersion`.
- **Rollback**: keep the previous binary, web bundle and runtime artifacts; switch back as described in [self-hosting.en.md §5.3](self-hosting.en.md#53-rollback) and restart.
- **v2 migration / gray rollout / rollback**: see [v2-upgrade-runbook.md](v2-upgrade-runbook.md) (Chinese) for the PG → runtime SQLite migration, staged rollout and one-command rollback.

## 9. Security notes

- Never enable `WS_LOCAL_LOGIN=1` in public deployments.
- Restrict Google accounts with `GOOGLE_ALLOWED_DOMAINS` or `GOOGLE_ALLOWED_EMAILS`.
- Set `WS_CLOUD_DESKTOP=0` so no cloud desktop or Docker scheduling surface is exposed.
- Keep the env file at mode 600; never commit `GOOGLE_CLIENT_SECRET` or `AUTOBOT_SECRET_KEY`.
- Serve over HTTPS and keep `AUTH_PUBLIC_URL` aligned with the public domain.
