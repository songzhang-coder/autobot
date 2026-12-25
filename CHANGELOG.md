# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.2.103] - 2026-12-25

Structure, test-guard and documentation release: splits the assistant settings modal and the server bot store, adds an SSR render smoke test plus a generalized React hooks-order guard, and adds a real "add local machine" screenshot together with README.en parity sections.

### Changed

- **Assistant settings modal split (`HostBotSettingsModal.tsx` 645 → 414 lines; exports, behavior and caller imports unchanged)**: extracted `useBotSettingsModal.ts` (165 lines — state, load/save, bot/env/model handlers), `HostBotModelSection.tsx` (211 lines — model slot section) and `HostBotSettingsFooter.tsx` (57 lines — cancel/save/create footer); plus pure helpers in `botSettingsModalModel.ts` (69 lines). Tests: `botSettingsModalModel.test.ts` (71 lines) and `hostBotSettingsSplit.test.ts` (57 lines).
- **Server bot store split (`internal/common/store/bots.go` 528 → 221 lines)**: split into `bots.go` (221), `bots_slots.go` (230 — LLM slot persistence) and `bots_sessions.go` (173 — session binding / lookup); `bots_split_test.go` (81 lines) bounds the split sizes (100..260 lines) and asserts the exported symbol set is unchanged (32 symbols).

### Testing

- **SSR render smoke (`hostRenderSmoke.test.tsx`, 177 lines)**: renders plugin-host components with `react-dom/server` `renderToStaticMarkup` — no new dependencies (no happy-dom / jsdom / testing-library); `apps/web/tsconfig.json` excludes `src/**/*.test.tsx`.
- **Generalized hooks-order guard (`hostHooksOrder.ts`, 403 lines + `hostHooksOrder.test.ts`, 131 lines)**: a dependency-free lexer that flags React hook calls after an early `return` in a component/hook body; `autoAIHostAppHooks.test.ts` (38 lines) now delegates to it.

### Documentation

- **New real screenshot `docs/images/add-local-workspace.png`** (1440×900, 115,054 bytes): the 新建助手 dialog after clicking 添加本机, showing the 工作环境 section with Windows / macOS / Linux install commands; captured on 2026-12-25 from a real local isolated deployment (own port + temporary PostgreSQL, `WS_LOCAL_LOGIN=1`, loopback `127.0.0.1` only); the one-time install token is redacted as `token=<redacted>`. Wired into the README / README.en screenshot tables, `docs/quickstart(.en).md` §4, `docs/demo.md` and `docs/launch.md`.
- **README.en parity**: added Model providers (including a Cursor ACP pointer), Tech stack, Empty-machine acceptance (Google sign-in with no GitLab / no Cursor CLI / no SSO), PostgreSQL configuration and Build outputs sections; the README environment table gained the `LLM_PROVIDER` / `LLM_MODEL` / `LLM_BASE_URL` / `LLM_API_KEY` row.
- Demo recording / GIF: not produced yet (no ffmpeg on the build host); docs state this truthfully.
- Version references bumped to v0.2.103 across package manifests, lockfiles, Docker/compose defaults, docs and scripts.

### Verification

- Go: `gofmt -l` 0 / `go vet ./...` rc=0 / `go test ./...` (TEST_DATABASE_URL) 36 ok / 10 no test files / 0 FAIL; `go mod verify` all modules verified.
- Web: `bun test` 770 pass / 9 skip / 0 fail (2,486 expect / 779 tests / 142 files); `bun x tsc --noEmit` rc=0; `bun run build:web` succeeded (879 ms).
- Real browser smoke (headless Chrome 1440×900 against a local isolated preview gateway): after local login `/` renders (assistant list + 新建助手), the 新建助手 → 添加本机 flow and the existing-assistant 助手设置 modal open with 0 console/exception errors.
- Gates: `check-version-pins.sh` 17 PASS; `check-docker-config.sh` 15 PASS / fail=0; `check-smoke-defaults.sh` PASS; `bash -n` 32 shell scripts 0 bad; workflow YAML 5/5; Markdown links 54 docs / 262 relative / 0 missing.

### Release & deploy

- annotated tag `v0.2.103` points at the release commit; GitHub Release ships 15 assets (`SHA256SUMS.txt` 12 lines); GHCR multi-arch `v0.2.103` / `0.2.103` / `latest` (linux/amd64 + linux/arm64, no unknown platforms).
- Deployed to the demo environment (Release binaries + user-level PG, no Docker/sudo): backup, graceful gateway/runtime restart, new marker; `gateway.env` (600) and PG data untouched; verification covers healthz, `/api/runtime/version?os=linux&arch=x64`=0.2.103 without `gatewayVersion`, web index sha, smoke, verify-release-assets 6/0, login cycle, six table counts, and 0 ERROR after the marker.

## [0.2.102] - 2026-12-25

Bug-fix and structure release: fixes the plugin-host workbench blank screen after login on v0.2.101, splits `AutoAIHostApp.tsx`, and re-captures the real UI screenshots wired into README / quickstart / demo docs.

### Fixed

- **Plugin-host workbench blank screen after login (v0.2.101 regression, React #310)**: `AutoAIHostApp.tsx` called a `useMemo` for the main-session assistant *after* the `if (!loggedIn) return <HostAuthGate .../>` early return, so the hook count changed once the user logged in and React threw error #310, leaving a white page. The lookup is now the pure helper `mainBotForSession()` in `autoAIHostAppModel.ts`, called after the early return without occupying a hook slot. Regression tests: `mainBotForSession` unit cases plus a source-scan guard (`autoAIHostAppHooks.test.ts`) asserting no React hook call appears after the early return.

### Changed

- **`AutoAIHostApp.tsx` split (1,138 → 912 lines; exports, behavior and caller imports unchanged)**:
  - new `useHostTabActions.ts` (268 lines): tab activate/close, add-from-catalog, built-in/help tabs, session detail/changes/voice-call tabs, remote tab, plugin-manager entry and the open-plugin-view / workspace-host bridge registrations;
  - new `useHostColumnClamp.ts` (71 lines): ResizeObserver column-clamp effect;
  - new pure helpers in `autoAIHostAppModel.ts` with tests: `mainBotForSession`, `pluginMaxWidth`, `builtinTabActive`, `sidebarReservedWidth` (tests in `autoAIHostAppModel.test.ts` / `autoAIHostAppHooks.test.ts`; red→green evidence in `p107-evidence/p106-3-*.log`).

### Documentation

- **Real UI screenshots re-captured (P106-4)**: `docs/images/login.png`, `docs/images/workbench-empty.png`, `docs/images/new-assistant.png` retaken on 2026-12-25 at 1440×900 from a real local isolated deployment (own port + PostgreSQL data directory, `WS_LOCAL_LOGIN=1`, empty state with no assistant and no usable workspace) running current main code; README / README.en / docs/demo / docs/quickstart(.en) now show the current UI; docs/launch caption updated; version references bumped to v0.2.102.

### Verification

- Go: `gofmt -l` 0 / `go vet ./...` rc=0 / `go test ./...` (TEST_DATABASE_URL) 36 ok / 10 no test files / 0 FAIL.
- Web: `bun test` 750 pass / 9 skip / 0 fail (2,402 expect / 759 tests / 138 files); `bun x tsc --noEmit` rc=0; `bun run build:web` succeeded (904 ms); headless Chrome check against a local isolated gateway renders the workbench with no console errors.
- Gates: `check-version-pins.sh` 17 PASS; `check-docker-config.sh` 15 PASS / fail=0; `check-smoke-defaults.sh` 12 PASS; `bash -n scripts/*.sh` 18/0; workflow YAML 5/5; Markdown relative links 54 docs / 0 missing.

### Release & deploy

- annotated tag `v0.2.102` points at the release commit; GitHub Release ships 15 assets (`SHA256SUMS.txt` 12 lines); GHCR multi-arch `v0.2.102` / `0.2.102` / `latest` (linux/amd64 + linux/arm64, no unknown platforms).
- Deployed to the demo environment (Release binaries + user-level PG, no Docker/sudo): backup, graceful gateway/runtime restart, new marker; `gateway.env` (600) and PG data untouched; verification covers healthz, `/api/runtime/version?os=linux&arch=x64`=0.2.102 without `gatewayVersion`, web index sha, smoke, verify-release-assets 6/0, login cycle, six table counts, and 0 ERROR after the marker.

## [0.2.101] - 2026-12-25

Feature release: merges the 13 commits of the auto-ai round-2 sync (assistant model slots / bot settings, assistant-scoped cloud desktops and workspace preparation, plugin-center partial loading, model-switch cleanup) plus the `pgx/v5` upgrade.

### Features

- **Assistant model slots / bot settings (slice 3)**: `066_bot_llm_slots.sql` migration, `LlmSlot` model, `plugin-v3.schema.json` `llmSlots`, bot JSON slot fields, plugin `syncModel` action, and the assistant settings modal updated to edit main/subtask model slots (kept on autobot's split modal structure; no private `tuitui-proxy` hard-coding).
- **Assistant-scoped terminals & desktop tickets (slices 5A/5B/5C/5F)**: terminal ownership by assistant (`BotID`, `DeskScope`, `ManagedByPlatform`, `EnsureBotPlatformDevice`, `ClaimUserDevice`); backfill for existing machines (`BackfillBotMachines` / `BackfillDesks` / `AssignLegacyTerminals`); assistant terminal lists and cross-device ownership checks (`tools.BotTools` / `RemoteTools` / `FilterRemoteByCaps`); platform-device fallback; destroy the assistant's desktop before deleting the assistant.
- **Assistant-scoped cloud desktops (slices 5D-i/ii/iii)**: per-assistant desktop naming/home/state files, create/destroy/migrate/preview hooks, and automatic desktop provisioning when an assistant is created or repaired (`BotDesktopProvisioner`, `createBotWithSlots` flavor).
- **Assistant-scoped terminal/device APIs (slice 5W)**: plugin-host terminal/device endpoints accept assistant ownership (`?bot=`); bound creation and SSH handling.
- **"Prepare workspace" page when an assistant has no workspace (slice 5E)**: `HostNoWorkspace.tsx` with model and tests, shown in plugin-host when an assistant has no ready workspace.
- **Plugin-center partial loading (slice 1)**: contributions are fetched locally; plugin-center list/loading states updated.
- **Model-switch cleanup (slice 4B)**: switching an assistant's model closes the old backend and settles resident state; test fixture kernel initialization fixed.

### Dependencies

- **`github.com/jackc/pgx/v5` v5.13.0 → v5.14.0** (direct, P106-2); `go mod verify` all modules verified; `go list -m -u all` has no remaining outdated modules.

### Verification

- Go: `gofmt -l` 0 / `go vet ./...` rc=0 / `go test ./... -count=1` 36 ok / 10 no test files / 0 FAIL.
- Web: `bun test` 745 pass / 9 skip / 0 fail (2,384 expect / 754 tests / 137 files); `bun x tsc --noEmit` rc=0; `bun run build:web` succeeded.
- `check-version-pins.sh` 17 PASS; `check-docker-config.sh` fail=0; `bash -n scripts/*.sh` 18/0; workflow YAML 5/5; Markdown relative links 54 docs / 0 missing.

### Release & deploy

- annotated tag `v0.2.101` points at the release commit; GitHub Release ships 15 assets (`SHA256SUMS.txt` 12 lines); GHCR multi-arch `v0.2.101` / `0.2.101` / `latest` (linux/amd64 + linux/arm64, no unknown platforms).
- Deployed to the demo environment (Release binaries + user-level PG, no Docker/sudo): backup, graceful gateway/runtime restart, new marker; `gateway.env` (600) and PG data untouched; verification covers healthz, `/api/runtime/version?os=linux&arch=x64`=0.2.101 without `gatewayVersion`, web index sha, smoke, verify-release-assets 6/0, login cycle, six table counts, and 0 ERROR after the marker.

## [0.2.100] - 2026-12-25

Documentation and maintenance release: onboarding documentation aligned with the current UI (P105-A), plus the two maintenance commits since v0.2.99 (three Go indirect-module upgrades and the HostBotList split).

### Documentation

- **FAQ onboarding aligned with the current UI (P105-A)**: `docs/faq.md` (zh/en) no longer describes the removed onboarding card or an empty device list; it now documents the current "工作环境 / Workspace" section of the assistant settings dialog —「添加本机」lists Windows/macOS/Linux install commands to copy and run, then click「刷新」to pick the online device (plus「新建 Ubuntu 云桌面」when cloud desktops are enabled) — and the real polling behavior: the dialog does not count down, while the page still polls `GET /api/runtime/terminals` every 5 seconds (every 2 seconds while seeding). Old brand names `AutoAI 云桌面` / `AutoAI runtime` changed to autobot in `docs/faq.md`, `docs/self-hosting.md` and `docs/self-hosting.en.md`.
- **README "3 步跑起来" TL;DR (P105-A)**: `README.md` gains a three-step quick start pointing to `scripts/quickstart.sh` and the quickstart doc, the GHCR compose file, and GitHub Release prebuilt artifacts.

### Dependencies

- **Go indirect modules (P104-1)**: `github.com/creack/pty` v1.1.9 → v1.1.24, `github.com/pkg/diff` → v0.0.0-20241224192749-4e6772a4315c, `github.com/rogpeppe/go-internal` v1.9.0 → v1.16.0 (all `// indirect`; `go mod verify` all modules verified).

### Structure

- **HostBotList split (P104-2)**: `apps/web/src/features/plugin-host/widgets/HostBotList.tsx` 788 → 7 lines (re-exports only); extracted `hostBotListState.ts` (172), `hostBotListState.test.ts` (172 lines, 11 tests / 38 expects), `useHostBotList.tsx` (584), `useHostBotOptions.ts` (151), `useHostBotSettingsForm.ts` (31). Exports and public signatures unchanged; `bun test` 729 pass / 9 skip / 0 fail.

## [0.2.99] - 2026-12-25

Feature and maintenance batch: ten merged feature/fix commits synced from the private `auto-ai` line (PromptSession `wait`, plugin events `reply.sent` / `wake.reply.before`, `/api/model/complete`, archived-session filtering, listen conditions, plugingit store TTL cache, gateway startup resumes running assistants, plugin-kernel docs), plus the three remaining Dependabot upgrades and the refreshed third-party license inventory from P102.

### Features

- **PromptSession `wait`** (`apps/server/internal/channel`): wait for the target session to finish its current turn and return the final reply (`wait` mode, timeout and cancellation); docs updated in `docs/plugin-kernel.md` (P103 merge, from `auto-ai`).
- **Plugin events `reply.sent` and `wake.reply.before`** (`apps/server/internal/channel`): emit lifecycle events around replies and wakes so plugins can observe outgoing replies and adjust wake context (from `auto-ai`).
- **`/api/model/complete`** (`apps/server/internal/runtimepkg`): one-shot model call for plugin scripts using the session's assistant model, with optional memory injection and a read-only memory query tool (from `auto-ai`).
- **Gateway startup resumes running assistants** (`apps/server/internal/bots`): on gateway start, all `running` assistants are launched again (from `auto-ai`).

### Fixes

- **Archived-session filtering**: restart-resume skips archived sessions; session id listing excludes archived sessions; workspace-stat rescan SQL restores its `WHERE` clause so archived and non-assistant sessions are excluded (from `auto-ai`).
- **Channel listen conditions**: paused assistants or assistants without a bound workspace no longer pull `listen`; unbound slots are judged by plugin slot (from `auto-ai`).
- **Plugingit store TTL cache**: store manifest entries are cached by TTL and local plugin state is collected in parallel (from `auto-ai`).
- **Plugin-kernel docs**: record `reply.sent` / `wake.reply.before` events, PromptSession `wait` and the `listen` launch conditions.

### Dependencies

- **docker/setup-qemu-action 3 → 4** (`.github/workflows/docker-image.yml`, #105).
- **actions/download-artifact 4 → 8** (`.github/workflows/release-assets.yml`, #108).
- **sha2 0.10.9 → 0.11.3** (`apps/runtime`, #106), with the runtime hex formatting updated for the new API.

### Compliance

- **Third-party license inventory refresh (P102-D)**: `docs/licenses/third-party-inventory.md` updated to 373 Cargo packages / 338 unique package names; `docs/third-party-licenses.md` synced; direct-dependency wording unified to 25 dependencies (26 rows, `windows` two versions).

## [0.2.98] - 2026-12-25

Maintenance batch: three Dependabot upgrades merged (`base64` 0.22.1 → 0.23.1, `docker/setup-buildx-action` 3 → 4, Flutter `provider` 6.1.5+1 → 6.1.6), and `ChatSession.ts` is split into cohesive submodules with no behavior change.

### Dependencies

- **base64 0.22.1 → 0.23.1** (`apps/runtime`, #104): runtime Base64 dependency bumped via Dependabot; `runtime` CI green.
- **docker/setup-buildx-action 3 → 4** (`.github/workflows/docker-image.yml`, #107): multi-arch image build action bumped on CI.
- **Flutter provider 6.1.5+1 → 6.1.6** (`apps/mobile`, #109): mobile dependency bump; `mobile` CI green.
- Left open (not merged): `docker/setup-qemu-action` 3 → 4 (#105, `apps/web/src/shared/dockerConfig.test.ts` still pins `@v3`), `sha2` 0.10.9 → 0.11.3 (#106, runtime `cargo check` failed), `actions/download-artifact` 4 → 8 (#108, `scripts/check-docker-config.sh` still pins `download-artifact@v4`); `webrtc` 0.12.0 → 0.21.4 (#99) untouched.

### Structure

- **ChatSession split (P100-5)**: `apps/web/src/features/chat/session/ChatSession.ts` 850 → 423 lines; extracted `chatSessionTypes.ts` (61), `chatSessionRecall.ts` (50), `chatSessionLive.ts` (300) and `chatSessionReplay.ts` (278). Exports and public signatures are unchanged; `bun test` 718 pass / 9 skip / 0 fail (5 new recall tests), `tsc --noEmit` and `build:web` green.

## [0.2.97] - 2026-12-25

Usability and maintenance batch: README's outdated model-settings blurb is corrected and points to the GHCR Compose entry, `scripts/quickstart.sh` now degrades gracefully without Rust/cargo (synced from the v2 line), and five Go dependencies are upgraded.

### Usability

- **README model-settings wording (P100-1)**: `README.md` / `README.en.md` no longer claim model providers can be configured in the UI (or that UI-saved keys are encrypted at rest) — the model settings page was removed in v0.2.94; providers are configured via `LLM_*` deployment env vars or the llm plugin (LLM Switch). The top "one command to start" bullet now points to `docker compose -f docker-compose.ghcr.yml up -d` (or `docker compose up --build`) instead of `docker pull …:latest`.
- **Quickstart without Rust/cargo (P100-4)**: `scripts/quickstart.sh` synced from the v2 line — when `cargo` is missing it no longer dies; it skips the `autoai-runtime` build (gateway and web workbench still start), prints the two-file prebuilt runtime download + SHA256 verification commands (version from `package.json`), and reminds at the end where to place the artifact. `--force-build` without cargo still fails with an actionable message. `docs/quickstart.md` / `docs/quickstart.en.md` gained a "没有 Rust（cargo）也能先跑" / "No Rust (cargo)? You can still start" section, and `README*.md` the one-line pointer.

### Dependencies

- Go (`apps/server/go.mod` / `go.sum`): `github.com/google/go-cmp` 0.6.0 → 0.7.0, `github.com/kr/pretty` 0.3.0 → 0.3.1, `github.com/stretchr/objx` 0.5.3 → 0.9.0, `github.com/yuin/goldmark` 1.4.13 → 1.8.8, `golang.org/x/telemetry` 20261209 → 20261221 (with transitive `kr/text`, `rogpeppe/go-internal`, `golang.org/x/sys` recorded as indirect). `webrtc` (#99) remains untouched.

### Changed

- Version bumps to 0.2.97 across pinned files (`pubspec.yaml` `0.2.97+91`), docs (`README*.md` latest line, `docs/quickstart*.md`, `docs/self-hosting*.md`, `docs/demo.md`, `docs/roadmap.md`, `docs/launch.md`), compose files and issue template.

## [0.2.96] - 2026-12-25

Release and maintenance batch: the GHCR Compose entry and launch docs are synced from the v2 line, historical model-settings leftovers and internal host paths are cleaned from public docs, `.github/dependabot.yml` is valid YAML again, and 10 Dependabot dependency PRs are merged.

### Docs and packaging

- **GHCR Compose entry**: new root `docker-compose.ghcr.yml` (pins `ghcr.io/songzhang-coder/autobot:${AUTOBOT_VERSION:-v0.2.96}`, `linux/amd64` + `linux/arm64`, runtime baked in, no `build:`) with a byte-identical `docs/examples/compose.ghcr.yml`; `docs/self-hosting*.md` §4.6, `docs/quickstart*.md` and `README*.md` point to the root file and document the `AUTOBOT_VERSION` override; `scripts/check-docker-config.sh` validates both compose files (item 11) and their same-source key fields (item 12).
- **Launch and historical docs**: `docs/launch.md` rewritten for the current stable scope (bilingual, includes the v0.2.94 removal of session archive and model settings and the ghcr Compose entry); `docs/llm-config.md` / `docs/llm-providers-secrets.md` body wording marked historical while keeping the read-only `secretbox`/legacy-data notes; `docs/roadmap.md` historical entries annotated as removed.
- **Internal path cleanup**: public docs no longer contain internal absolute paths or hosts (`/home/autoai`, `10.16.211.44`); packaging-host wording is generic.
- **Dependabot config**: `.github/dependabot.yml` indentation fixed (valid YAML, 5 ecosystems: github-actions, gomod, bun, cargo, pub).

### Dependencies (Dependabot PRs #93–#103)

- GitHub Actions: `actions/upload-artifact` 4 → 7, `docker/login-action` 3 → 4, `docker/build-push-action` 6 → 7 (`dockerConfig.test.ts` accepts v6/v7).
- Rust runtime: `rustls` 0.23.46 → 0.23.49, `portable-pty` 0.8.1 → 0.9.0.
- Web: `vite` 6.4.6 → 8.4.5, `@vitejs/plugin-react` 4.7.0 → 6.3.1 (paired upgrade).
- Mobile: `flutter_lints` 5.0.0 → 6.0.0, `cupertino_icons` 1.0.9 → 2.0.0, `http` 1.6.0 → 1.7.0.
- Deferred: `webrtc` 0.12.0 → 0.21.4 (#99 remains open; `cargo check --features headless` fails with 20 errors and needs a dedicated migration of `apps/runtime/src/rc/webrtc_sess.rs`).
- Version bumps to 0.2.96 across 26 pinned files, `pubspec.yaml` `0.2.96+90`, docs (README zh/en latest line, `docs/quickstart*.md`, `docs/self-hosting*.md`, `docs/demo.md`, `docs/roadmap.md`, `docs/launch.md`) and issue template.

## [0.2.95] - 2026-12-24

Usability and structure batch: Web API error mapping now turns raw English errors returned by the workspace (`/api/runtime/devices*`) endpoints into actionable Chinese next steps, and `internal/install/install.go` was split with a systemd-unit sibling while its declaration set stayed unchanged.

### Usability

- `API_ERROR_HINTS` (`apps/web/src/shared/api.ts`, +10 −1) adds mappings for raw English errors the gateway returns from `/api/runtime/devices*` (keys matched case-insensitively via `raw.toLowerCase()`): `unauthorized` → 登录已过期或未登录，请重新登录后重试。; `runtime manager is required` → 工作环境服务尚未就绪：请确认网关已正常启动并能连接数据库后重试；若持续失败请查看网关日志。; `user device store unavailable` → 工作环境存储不可用：请确认网关已正常启动并能连接数据库后重试；若持续失败请查看网关日志。; `sshUser is required` → 添加 SSH 主机时缺少登录用户名：请填写 SSH 用户名（如 zhangsan）后重试。; `deviceId is required` → 缺少设备 ID：请刷新「工作环境」列表后重试。; `not found` → 接口或资源不存在（HTTP 404）：请刷新页面后重试；若仍失败请确认网关版本与页面版本一致。 Also fixed a mis-indented existing `runtime token required` entry (behavior unchanged).
- Test: `apps/web/src/shared/api.test.ts` new case "maps runtime device endpoint raw errors to Chinese next steps" (33 lines, 5 messages; red 6 pass / 1 fail before the mapping → green 7 pass / 0 fail / 38 expect).

### Changed

- Structure: `apps/server/internal/install/install.go` split 460 → 326 lines; new `apps/server/internal/install/install_unit.go` (142 lines) holds `//go:embed env.example`, `SystemUnitPath`, `UnitPath`, `Port`, `EnvFile`, `defaultHTTPOrigin`, `detectGatewayHost`, `outboundIP`, `UnitFile`, `lowPortHint`. Package top-level declaration set identical before/after (23 identifiers; no behavior change).
- Version bumps to 0.2.95 across the 22 pinned files, `pubspec.yaml` `0.2.95+89`, docs (README zh/en latest line, `docs/quickstart*.md`, `docs/self-hosting*.md`, `docs/demo.md`, `docs/roadmap.md`) and issue template; removal notes keep their historical `v0.2.94` reference.

### Tests

- Go: `go test ./internal/install/` ok (0.040s); `gofmt -l internal/install/` clean; `go vet ./internal/install/` clean.
- Full gates (Go 46 packages, Web bun / tsc / build:web, bash -n, YAML, pins 17, links): see the batch report.

## [0.2.94] - 2026-12-24

Removal batch (user decision): session archiving and the model-settings / LLM-config page are removed from the codebase (UI, routes, APIs, store writers, tests, docs), while the agent model resolution path stays read-only compatible with existing databases. Models are configured by deployment env (`LLM_*`) or the llm plugin.

### Removed

- **Session archive**: `/api/sessions/archive` route and handler (`session/module.go`); `ArchiveSession` / `RestoreSession` / `setSessionArchived` and archive status branches in `common/store` (`session_lifecycle.go`, `session_status.go`, `session_events.go`, `session_overrides_batch.go`, `session_code_changes_backfill.go`); `bots.go` no longer filters `archived_at` and `DeleteBot` detaches tagged sessions (`UPDATE sessions SET bot_id = '' ...`) instead of archiving them. Web: `sessionArchiveStore.ts`, `sessionArchiveError.ts`, `HostSessionArchiveControls.tsx`, `hostSessionArchiveModel.ts`, `sessionArchiveFailureText.ts` (+ tests), composer archive button and sidebar archived-sessions drawer; archive CSS blocks removed. Migration `005_session_archive.sql` is kept (no DROP, existing data stays as read-only legacy).
- **Model settings / LLM config page**: whole `apps/web/src/features/llm-config/` directory (25 files: `ModelSettingsPanel`, `ModelSettingsDialog`, `ModelStatusBanner`, `ProviderPresets`, onboarding card and their tests); `/settings/models` SPA route; sidebar gear entry, settings-modal "models" tab, onboarding card; `apps/server/internal/llmconfig` package (4 files) and its registration in `cmd/agent/main.go`; `/api/llm/providers*`, `/api/llm/status` routes; write-side CRUD in `common/store/llm_providers.go` (`ListLLMProviders`, `CreateLLMProvider`, `UpdateLLMProvider`, `DeleteLLMProvider`, `SetDefaultLLMProvider`, `sealProviderSecrets`).
- Tests: `session_archive_test.go`; archive cases in `bots_test.go`, `session_status_test.go`, `access/isolation_test.go`; `botSettingsModel.test.ts` "models" tab case.

### Kept (read-only legacy, model path intact)

- `common/store/llm_providers.go` keeps `LLMProvider`, `scanLLMProvider`, `GetLLMProvider`, `DefaultLLMProvider` and `openProviderSecrets` so `kernel.defaultBinding()` and `bots.modelPatchFromDBProvider()` still resolve an existing DB default provider read-only; `LLM_*` env fallback unchanged. `llmenv/complete.go` is kept (used by the agent loop / llm plugin, not page-specific).
- Default-model error messages now point to gateway environment variables (`LLM_PROVIDER` / `LLM_MODEL` / `LLM_*`) instead of the removed settings page.
- Web model-provider pickers inside bot settings keep working with the llm plugin (`loadModelProviderOptions` lists plugin providers only) and fall back to the gateway default model.

### Changed

- `scripts/smoke.sh`: SPA step `/settings/models` → `/plugin`; unauthenticated 401 step `/api/llm/status` → `/api/sessions`. `scripts/quickstart.sh`, `.github/workflows/arm64-verify.yml` login cycle, `docker-compose.yml` comment updated accordingly.
- Docs: README (zh/en), `docs/faq.md` (zh/en), `docs/quickstart*.md`, `docs/demo.md`, `docs/launch.md`, `docs/production*.md`, `docs/release-checklist.md`, `docs/self-hosting*.md`, `docs/roadmap.md` updated; `docs/llm-config.md` and `docs/llm-providers-secrets.md` carry a removal header and remain as historical design notes. Replacement line: 已移除会话归档与模型设置（改由部署配置模型）.
- Version bumps to 0.2.94 across the 22 pinned files, `pubspec.yaml` `0.2.94+88`, docs and issue template.

### Tests

- New guards: `apps/server/internal/common/store/p97_removed_features_test.go` (69 lines; reflection asserts removed store methods are gone, `GetLLMProvider` / `DefaultLLMProvider` remain, `internal/llmconfig` dir absent, routes/imports absent from source) and `apps/web/src/p97RemovedFeatures.test.ts` (71 lines; deleted files/dir absent, routes and plugin-host/chat sources free of removed identifiers and endpoints). Both went red against the pre-change tree (see `p97-evidence/red-guard-*.log`) and green after removal.
- Go: 46 packages (35 ok, 11 no test files), 0 fail (was 47 with `internal/llmconfig`).
- Web: `bun test` 712 pass / 9 skip / 0 fail (721 tests, 131 files, 2255 expects).

## [0.2.93] - 2026-12-24

Usability and structure batch: the desk-worker one-line install script endpoint (`/api/desk/worker/install.sh`) now answers missing/expired/invalid join tokens and an unavailable node store with an actionable Chinese cause plus next step instead of raw English, and `internal/linuxhost/host.go` was split with a lifecycle sibling while its symbol set stayed unchanged.

### Usability

- `WorkerInstallFailureText()` (`apps/server/internal/linuxhost/worker_install_failure.go`, new 18 lines) maps install-script failure kinds to a Chinese cause plus next step: `token_missing` → 缺少加入令牌：请回到「工作环境」页点「添加本机」，重新复制完整安装命令（含 token 参数）后再执行。; `token_expired` → 加入令牌已过期：请在「工作环境」页点「添加本机」重新生成安装命令后再执行。; `token_invalid` → 加入令牌无效：请确认复制的是最新一条完整安装命令，或在「工作环境」页重新生成后再执行。; `unavailable` → 机群服务尚未就绪：请确认网关已启动且节点表可用（必要时重启网关），然后重新生成安装命令。; unknown → 生成安装脚本失败：请稍后重试；若持续失败请查看网关日志（logs/gateway.log）中安装脚本相关报错。
- `fleet_api.go` (`handleWorkerInstallSH`) now routes `token required`, `unavailable` and the raw `invalid join token` / `join token expired` errors through `WorkerInstallFailureText()`; HTTP status codes are unchanged (400 / 503 / 401) and a valid token still returns the bash installer.
- Tests: `worker_install_failure_text_test.go` (new 115 lines / 2 tests: 5-kind text table + 5 handler subtests) went red first (`undefined: WorkerInstallFailureText`) then green (`ok autoai/agent/internal/linuxhost 0.018s`).

### Changed

- Structure: `apps/server/internal/linuxhost/host.go` **483 → 369 lines**; `Owns`, `flavorOfDevice`, `Release`, `Destroy`, `clearState`, `removeWorkspace`, `Close` and `MigrateDeviceID` moved to `host_lifecycle.go` (124 lines, same package `linuxhost`). Behavior unchanged: top-level declaration set diff 0 (28 = 28), no added or removed symbols, `gofmt -l` empty, `go vet` ok, and `go test -count=1 ./internal/linuxhost/` ok.
- Dependencies: no upgrades this batch. `bun audit` reports no vulnerabilities (180 packages); open issues 4 (#14–#17) / open PR 0 untouched; Dependabot alerts and traffic APIs returned 403 and are reported as-is.
- Docs: version pins, quickstart / self-hosting / demo / roadmap examples and README (zh/en) updated to v0.2.93 (`pubspec.yaml` is `0.2.93+87`); bug report template placeholder bumped to `v0.2.93`.

## [0.2.92] - 2026-12-24

Usability and structure batch: terminal (PTY) HTTP/WebSocket failures now return an actionable Chinese cause plus next step instead of raw English, and `internal/desktop/terminals.go` was split with a platform-implementation sibling while its symbol set stayed unchanged.

### Usability

- `PTYFailureText()` (`apps/server/internal/desktop/pty_failure_text.go`, new 24 lines) maps terminal (PTY) failure kinds to a Chinese cause plus next step: `method` → 请求方法不支持：请刷新页面后重试；若仍失败请确认网关与客户端版本一致; `unauthorized` / `ws_unauthorized` → 登录状态已失效，请刷新页面重新登录后再试; `no_runtime` / `ws_no_runtime` → 终端服务未就绪（runtime PTY 不可用）：请确认网关与 runtime 服务运行正常后重试; `not_found` / `ws_not_found` → 终端会话不存在或已关闭：请回到工作区重新打开终端; unknown → 终端服务暂时不可用：请稍后重试；若持续失败请刷新页面并查看网关日志.
- `pty_http.go` (149 lines) now routes 11 error responses in `handlePtyCreate()`, `handlePtyItem()` and `handlePtyWS()` through `PTYFailureText()` — replacing `method not allowed`, `unauthorized`, `runtime pty is required`, `not found`, `pty not found` and `runtime pty missing` on both the JSON and plain-text paths while HTTP status codes are unchanged (405 / 401 / 500 / 404).
- Tests: `pty_failure_text_test.go` (new 33 lines / 1 table test covering 7 kinds) went red first (`undefined: PTYFailureText`) then green (`ok autoai/agent/internal/desktop 3.558s`).

### Changed

- Structure: `apps/server/internal/desktop/terminals.go` **483 → 287 lines**; the platform-specific terminal implementation block moved to `terminals_platform.go` (204 lines, same package `desktop`). Behavior unchanged: top-level declaration set diff 0 (440 = 440 after excluding the new `PTYFailureText` helper), no added or removed symbols, `gofmt -l` empty, `go vet` ok, and `go test -count=1 ./internal/desktop/` ok.
- Dependencies: no upgrades this batch. `bun audit` reports no vulnerabilities (180 packages); open issues 4 (#14–#17) / open PR 0 untouched; Dependabot alerts and traffic APIs returned 403 and are reported as-is.
- Docs: version pins, quickstart / self-hosting / demo / roadmap examples and README (zh/en) updated to v0.2.92 (`pubspec.yaml` is `0.2.92+86`); bug report template placeholder bumped to `v0.2.92`.

## [0.2.91] - 2026-12-22

Usability, structure and licensing batch: plugin action WebSocket failure frames now reply with an actionable Chinese message instead of raw English, `internal/agentloop/tools/browser_desktop.go` was split with a CDP transport sibling while its symbol set stayed unchanged, and the copyright holder across LICENSE / NOTICE / package licenses was unified to `autobot`.

### Usability

- `handlePluginActionWS()` (`apps/server/internal/gateway/plugin_action_ws.go`, 130 lines) now replies with a Chinese cause plus next step on all three failure paths: missing `requestId` → `缺少 requestId，无法对应回包：请刷新页面后重试`; no runtime module → `runtime 未就绪，无法执行插件动作：请确认网关与 runtime 服务可用后重试`; non-object `input` → `插件动作参数格式错误：input 必须是对象（JSON object）`. Previously the frames carried `requestId required` / `runtime unavailable` / `input must be an object`, which the plugin host appended verbatim after a Chinese prefix, so the user saw a half-English toast with no next step.
- Tests: `plugin_action_ws_test.go` (new 75 lines / 3 tests) went red first (`requestId required`, `runtime unavailable`, `input must be an object` all reaching the reply frame) then green (`ok autoai/agent/internal/gateway 0.019s`).

### Changed

- Structure: `apps/server/internal/agentloop/tools/browser_desktop.go` **529 → 339 lines**; the CDP transport / WebSocket read-write / pending-request / connection-lifecycle block moved to `browser_desktop_cdp.go` (193 lines). Behavior unchanged: top-level declaration set diff 0 (49 = 49), no added or removed symbols, `gofmt -l` empty, `go vet` ok, `go build ./...` ok, and `go test -count=1 ./internal/agentloop/tools/` ok.
- Licensing: the copyright holder line `Copyright (c) 2026 Auto AI` in `LICENSE`, `NOTICE`, `apps/mobile/LICENSE`, `packages/agent/LICENSE` and `packages/agent-linux-x64/LICENSE` is now `Copyright (c) 2026 autobot` (5 files); third-party license bodies and product-name mentions elsewhere are untouched.
- Dependencies: no upgrades this batch. `bun audit` reports no vulnerabilities (180 packages); open issues 4 (#14–#17) / PR 1 (#45, v2 line) untouched; Dependabot alerts and traffic APIs returned 403 and are reported as-is.
- Docs: version pins, quickstart / self-hosting / demo / roadmap examples and README (zh/en) updated to v0.2.91 (`pubspec.yaml` is `0.2.91+85`); bug report template placeholder bumped to `v0.2.91`.

## [0.2.90] - 2026-12-22

Usability and structure batch: archive / restore session failures caused by a dropped connection or timeout now explain the cause and next step in Chinese instead of surfacing raw English, and `internal/common/store/session_replay_window.go` was split with summary-SQL and row-dedupe siblings while its function and exported sets stayed unchanged.

### Usability

- `sessionArchiveFailureText()` (`apps/web/src/features/plugin-host/widgets/sessionArchiveFailureText.ts`, new 48 lines) turns archive / restore failures into a Chinese cause plus next step: `Failed to fetch` / `NetworkError` → 无法连接网关（保留原文）；请确认网关进程在运行、网络可达，然后重试; timeout / aborted → 请求超时或已取消；请稍后重试，若多次超时请检查网络与网关负载; 401/unauthorized → 登录状态已失效；请刷新页面重新登录后再试; 403/forbidden → 当前账号没有该会话的归档权限；请确认会话归属或重新登录后再试; 404/not found → 会话不存在或已被删除；请刷新会话列表后重新选择; 429 → 请求过于频繁；请稍等片刻后重试; 5xx → 网关暂时不可用；请稍后重试，若持续失败请查看网关日志; already-Chinese `归档会话失败：` / `恢复会话失败：` messages (from `sessionArchiveError`) pass through unchanged, other English keeps the raw text with a Chinese next-step suffix, and blank errors never render `undefined`.
- `hostSessionArchiveModel.ts` (84 → 80 lines) — `runArchiveSession()` / `runRestoreSession()` now call `sessionArchiveFailureText('archive' | 'restore', error)` instead of passing `error.message` straight to the toast / inline hint. Real call path: `HostSessionArchiveButton` / `HostArchivedSessionsButton` (`HostSessionArchiveControls.tsx`) → `runArchiveSession()` / `runRestoreSession()` → toast + `archivedRestoreFailureText()` inline.
- Tests: `sessionArchiveFailureText.test.ts` (new 57 lines / 5 tests / 24 assertions) went red first (module missing: 0 pass / 1 fail / 1 error) then green; two new wiring tests in `hostSessionArchiveModel.test.ts` (88 → 115 lines / 8 tests) went red first (6 pass / 2 fail / 22 expect, raw `Failed to fetch` reaching notify) then green (8 pass / 0 fail / 25 expect); combined run of the helper, model and controls tests is 15 pass / 0 fail / 55 expect across 3 files.

### Changed

- Structure: `apps/server/internal/common/store/session_replay_window.go` **482 → 383 lines**; the replay summary SQL projection moved to `session_replay_window_summary_sql.go` (77 lines) and the replay-row dedupe helpers (`LatestReplayRows` / `laterReplayRow`) moved to `session_replay_window_rows.go` (27 lines). Behavior unchanged: symbol set diff 0 (23 = 23), exported identifiers unchanged (9 = 9), `gofmt -l` empty, `go build ./internal/common/store/` ok, and `go test -count=1 ./internal/common/store/...` ok; the full `go test -count=1 ./...` in `apps/server` is 36 ok packages (47 packages total, 11 with no test files, 0 failed).
- Dependencies: no upgrades this batch. `bun audit` reports no vulnerabilities (180 packages checked); `bun outdated` lists no outdated packages. Open issues 4 (#14–#17) / PR 0 untouched; Dependabot alerts and traffic APIs returned 403 and are reported as-is.
- Docs: version pins, quickstart / self-hosting / demo / roadmap examples and README (zh/en) updated to v0.2.90 (`pubspec.yaml` is `0.2.90+84`); bug report template placeholder bumped to `v0.2.90`.

## [0.2.89] - 2026-12-22

Usability and structure batch: unrecognised English runner errors in chat now explain the cause and next step in Chinese instead of surfacing raw text, and `internal/agentloop/session.go` was split with a turn-control sibling while its function and exported sets stayed unchanged.

### Usability

- `runnerFailureText()` (`apps/web/src/features/chat/session/runnerFailureText.ts`, new 46 lines) maps unmapped runner errors onto a Chinese cause plus next step: timeout → 模型或工具长时间没有响应（请求超时）；请重新发送…; connection refused / reset / EOF / TLS / dial tcp → 无法连接模型服务或网关（连接被拒绝/中断）；请确认网关进程在运行、网络可达，然后重新发送; 401 / 403 / permission denied → 登录状态或权限不足（保留原文）；请刷新页面重新登录，或换一个有权限的工作环境后再试; 429 → 请求过于频繁（被限流）；请稍等片刻后重新发送; ENOSPC → 工作区磁盘空间不足；请清理文件后重新发送; OOM / killed → 会话进程被系统终止；请缩小任务规模后重新发送（按词边界匹配，`boom` 这类含 OOM 子串的词不会误判）; canceled → 本次执行已被取消；如需继续请重新发送一条消息; 5xx → 网关暂时不可用（服务端错误）；请稍后重试; unknown English errors keep the raw text with a Chinese next-step suffix, Chinese text passes through unchanged, and blank errors never render `undefined`.
- `sessionErrorText.ts` (43 → 48 lines) — `humanizeSessionErrorHeadline()` now falls back to `runnerFailureText(raw)` instead of returning raw English, and abort reason codes (`interrupted` / `aborted_streaming` / `aborted_tools`) pass through so the `任务已中断：` prefix is not wrapped twice. The real call path is `ChatSession.ts` → `chatSessionEvents.ts` (`resolveTerminalOutcome` / `resolveSessionErrorOutcome`) → `humanizeSessionError()`.
- Tests: `runnerFailureText.test.ts` (new 40 lines / 5 tests / 15 assertions) went red first (module missing: 0 pass / 1 fail / 1 error) then green; `sessionErrorText.test.ts` (30 → 34 lines / 3 tests) went red first (1 fail / 7 expect) then green; wired run is 8 pass / 0 fail / 24 expect across 2 files. Three existing assertions that encoded the old raw-English passthrough were updated to the new Chinese output (`ChatSession.test.ts` 614 → 622 lines, `chatSessionEvents.test.ts` 204 → 207 lines); full web suite is 775 pass / 9 skip / 0 fail (2518 expect, 784 tests / 144 files).

### Changed

- Structure: `apps/server/internal/agentloop/session.go` **538 → 426 lines**; the steer / tool-cancel / end-turn / cancel-control block moved to `session_control.go` (122 lines). Behavior unchanged: symbol set diff 0 (34 = 34), exported identifiers unchanged (21 = 21), `gofmt -l` empty, `go vet` ok, and `go test -count=1 ./internal/agentloop/...` all ok; the full `go test -count=1 ./...` in `apps/server` is 36 ok packages (47 packages total, 11 with no test files, 0 failed).
- Dependencies: no upgrades this batch. `bun audit` reports no vulnerabilities (180 packages checked); `bun outdated` lists no outdated packages. Open issues 4 (#14–#17) / PR 0 untouched; Dependabot alerts and traffic APIs returned 403 and are reported as-is.
- Docs: version pins, quickstart / self-hosting / demo / roadmap examples and README (zh/en) updated to v0.2.89 (`pubspec.yaml` is `0.2.89+83`); bug report template placeholder bumped to `v0.2.89`.

## [0.2.88] - 2026-12-22

Usability and structure batch: failed chat composer attachment uploads now explain the cause and next step in Chinese instead of surfacing the raw English error, and `internal/runner/process.go` was split with a process-lifecycle sibling while its function and exported sets stayed unchanged.

### Usability

- `composerUploadFailureText()` (`apps/web/src/features/plugin-host/widgets/composerUploadFailureText.ts`, new 33 lines) maps attachment upload failures onto a Chinese cause plus next step: `upload returned empty path` / missing path → 文件已上传，但服务端没有返回工作区路径；请重新发送一次，若仍失败请刷新页面并查看网关日志; 401 → 登录状态已失效，请刷新页面重新登录后再上传; 403 → 当前账号没有该工作区的上传权限，请联系工作区管理员或换一个工作区; 413 / too large → 文件超过上传大小限制，请压缩或拆分后重试; quota / storage / 磁盘 → 工作区存储空间不足，请清理文件或换一个工作区后重试; fetch failed / network → 无法连接网关，请确认网关进程在运行、网络可达; unknown errors keep the raw text in the fallback, and blank errors never render `undefined`.
- `HostChat.tsx` (503 lines) — both upload failure paths (lines 198 and 245, alongside the import at line 12) now call `composerUploadFailureText(error)` instead of `hostActionError('上传失败', error)`, so the inline message and the toast both show the Chinese cause and next step.
- `composerUploadFailureText.test.ts` (new 40 lines / 7 tests / 12 assertions) went red first (`Cannot find module './composerUploadFailureText'`, 0 pass / 1 fail / 1 error) then green (7 pass / 0 fail / 12 expect); the full web suite is recorded in the batch report.

### Changed

- Structure: `apps/server/internal/runner/process.go` **485 → 333 lines**; `SetOnExit` and the `killProcess` helpers moved to `process_lifecycle.go` (163 lines). Behavior unchanged: function-name set diff 0 (24 = 24), exported identifiers unchanged (15 = 15), `gofmt -l` empty, `go vet` ok, and `go test -count=1 ./internal/runner/` passes; the full `go test -count=1 ./...` in `apps/server` is 36 ok packages (47 packages total, 11 with no test files, 0 failed).
- Dependencies: no upgrades this batch. `bun audit` reports no vulnerabilities (180 packages); `bun outdated` only offers a prerelease (`@vscode/codicons` 0.0.46-24) and majors (`vite` 8, `@vitejs/plugin-react` 6) that are out of scope for a patch batch. Open issues 4 (#14–#17) / PR 0 untouched; Dependabot alerts and traffic APIs returned 403 and are reported as-is.
- Docs: version pins, quickstart / self-hosting / demo / roadmap examples and README (zh/en) updated to v0.2.88 (`pubspec.yaml` is `0.2.88+82`); bug report template placeholder bumped to `v0.2.88`.

## [0.2.87] - 2026-12-22

Usability and structure batch: failed inline `@workspace` media previews in chat bubbles now explain the cause and next step in Chinese instead of silently falling back to a file card, and `internal/desktop/live_hub.go` was split with a live-link sibling while its function and exported sets stayed unchanged.

### Usability

- `workspaceMentionMediaFailureText()` (`apps/web/src/features/chat/workspaceMentionMediaFailureText.ts`, new 37 lines) maps a workspace media preview read failure onto a Chinese cause plus next step: 401 → 登录状态已失效，请重新登录后重试; 403 → 确认工作区权限或让发送方重新发送; 404 / missing file → 文件可能已被移动或删除，请刷新会话后重试或让发送方重新发送; 429 → 稍等约 1 分钟后重试; timeout → 检查网络后重试; network / fetch failed → 确认网关与网络状态后重试; 5xx → 服务暂时不可用，请稍后重试; unknown errors keep the raw text in the fallback, and blank errors never render `undefined`.
- `WorkspaceMentionBody.tsx` (102 → 120 lines) now remembers the last read error and, when an image/video/audio preview fails in both workspace scopes, renders the existing file card plus an alert line with `workspaceMentionMediaFailureText(reason)`; previously the failure was swallowed and only the file card appeared with no reason or next step. `workbench-chat.css` adds the fallback block and failure text styles.
- `workspaceMentionMediaFailureText.test.ts` (new 56 lines / 7 tests / 20 assertions) went red first (`Cannot find module './workspaceMentionMediaFailureText'`, 0 pass / 1 fail / 1 error) then green (7 pass / 0 fail / 20 expect); the full web suite is 763 pass / 9 skip / 0 fail (2483 expect, 772 tests / 142 files), i.e. +7 tests over the 756-pass baseline, with `tsc` clean.

### Changed

- Structure: `apps/server/internal/desktop/live_hub.go` **462 → 329 lines**; the `LiveLink` accessors/actions and frame parsing helpers moved to `live_link.go` (145 lines). A new `errLiveLinkClosed` sentinel replaces the inline `live link closed` error so callers can use `errors.Is`. The function set is unchanged (24 = 24) and exported functions remain 11 = 11; `live_hub_test.go` grew from 44 to 62 lines with a sentinel regression test (red first on undefined `errLiveLinkClosed`, then green). `gofmt -l` empty, `go vet` ok, and `go test -count=1 ./...` in `apps/server` is 36 ok packages (47 packages total, 11 with no test files, 0 failed).
- Dependencies: no upgrades this batch. `bun audit` reports no vulnerabilities (180 packages); `bun outdated` only offers a prerelease (`@vscode/codicons` 0.0.46-24) and majors (`vite` 8, `@vitejs/plugin-react` 6) that are out of scope for a patch batch. Open issues 4 (#14–#17) / PR 0 untouched; Dependabot alerts and traffic APIs returned 403 and are reported as-is.
- Docs: version pins, quickstart / self-hosting / demo / roadmap examples and README (zh/en) updated to v0.2.87 (`pubspec.yaml` is `0.2.87+81`); bug report template placeholder bumped to `v0.2.87`. `docs/faq.md` (zh/en troubleshooting tables) gained a row explaining an inline `@workspace` media preview failure and its next steps.

## [0.2.86] - 2026-12-22

Usability and structure batch: failed cloud-desktop fleet panel actions (add node, drain, retire, pull image) now show a Chinese cause plus next step instead of the raw server error, and `internal/common/store/session_events.go` was split with a session-lifecycle sibling while its function and exported sets stayed unchanged.

### Usability

- `deskFleetActionFailureText()` (`apps/web/src/features/plugin-center/deskFleetActionFailureText.ts`, new 74 lines) maps a cloud-desktop fleet action failure onto a Chinese cause plus next step: 401 → 登录状态已失效，请刷新页面后重新登录; 403 → 当前账号没有云桌机群管理权限，请联系管理员; retired node → 刷新列表后确认节点状态; unknown node / not found → 点「刷新」后重试; expired join token → 重新点「添加节点」签发; `node store unavailable` → 网关未启用云桌机群存储（查看网关日志 logs/gateway.log）; image pull / manifest errors → 确认节点在线且可访问镜像仓库; timeout / fetch failed → 确认网关可达后重试; 5xx → 服务暂时不可用，稍后重试并查看网关日志; unknown errors keep the raw text in the fallback, and blank errors never render `undefined`.
- `DeskFleetPanel.tsx` (185 lines) — the add-node catch branch (line 85) and the drain/retire/pull-image catch branch (line 112) now call `deskFleetActionFailureText(...)`; they previously fell back to generic `userFacingError(e)`, leaving raw English/HTTP status strings untranslated.
- `deskFleetActionFailureText.test.ts` (new 85 lines / 10 tests / 34 assertions) went red first (`Cannot find module './deskFleetActionFailureText'`, 0 pass / 1 fail / 1 error) then green (10 pass / 0 fail / 34 expect); the full web suite is 756 pass / 9 skip / 0 fail (2463 expect, 765 tests / 141 files), i.e. +10 tests over the 746-pass baseline, with `tsc` clean.

### Changed

- Structure: `apps/server/internal/common/store/session_events.go` **475 → 390 lines**; the session-lifecycle helpers moved to `session_lifecycle.go` (93 lines). Behavior unchanged: function-name set diff 0 (16 = 16), exported identifiers unchanged (12 = 12), `gofmt -l` empty, `go vet` ok, `go test -count=1 ./internal/common/store/...` ok, and `go test -count=1 ./...` in `apps/server` is 36 ok packages (47 packages total, 11 with no test files, 0 failed).
- Dependencies: no upgrades this batch; 5 outdated Go modules are only recorded (`go-cmp` 0.6.0 → 0.7.0, `kr/pretty` 0.3.0 → 0.3.1 test-only, `objx` 0.5.3 → 0.9.0, `goldmark` 1.4.13 → 1.8.8, `x/telemetry` pseudo-version), as `x/mod`/`x/tools` were already bumped in v0.2.83. `bun audit` reports no vulnerabilities (180 packages); `bun outdated` only offers a prerelease (`@vscode/codicons` 0.0.46-24) and majors (`vite` 8, `@vitejs/plugin-react` 6) that are out of scope for a patch batch. Open issues 4 (#14–#17) / PR 0 untouched; Dependabot alerts, traffic, and actions:write APIs returned 403 and are reported as-is.
- Docs: version pins and quickstart / self-hosting / demo / roadmap examples plus README (zh/en) updated to v0.2.86 (`pubspec.yaml` is `0.2.86+80`); bug report template placeholder bumped to `v0.2.86`. `docs/faq.md` (zh/en troubleshooting tables) gained a row explaining what each cloud-desktop fleet panel action failure means and where to look (`logs/gateway.log`), matching the new web message mapping.

## [0.2.85] - 2026-12-22

Usability and structure batch: the first-run onboarding card's 「添加本机」 step now explains a failed installation-command request in Chinese with the next step instead of surfacing a generic error, and `internal/gateway/gateway.go` was split with a device WebSocket handler sibling while its function set stayed unchanged.

### Usability

- `localInstallFailureText()` (`apps/web/src/features/llm-config/localInstallFailureText.ts`, new 53 lines) maps an onboarding "添加本机" failure onto a Chinese cause plus next step: 401 / unauthorized → 刷新并重新登录后再点「添加本机」; 403 → 确认账号角色或联系管理员授权; missing/invalid runtime token → 刷新后重新生成安装命令; 404 / not found → 确认网关版本与页面一致后刷新重试; timeout → 确认网关与网络可达后重试; network / fetch failed → 确认网关进程在运行、网络可达; 5xx → 稍后重试并查看网关日志; unknown errors keep the raw text in the fallback, and blank errors never render `undefined`.
- `OnboardingCard.tsx` (277 lines) — the `addLocalMachine` catch branch now calls `localInstallFailureText(err)`; it previously fell back to the generic `userFacingError(err)` which left 401/403/404/token/5xx server strings untranslated.
- `localInstallFailureText.test.ts` (new 69 lines / 8 tests / 26 assertions) went red first (`Cannot find module './localInstallFailureText'`, 0 pass / 1 fail / 1 error) then green (8 pass / 0 fail / 26 expect); the full web suite is 746 pass / 9 skip / 0 fail (2429 expect, 755 tests / 140 files), i.e. +8 tests over the 738-pass baseline, with `tsc` clean.

### Changed

- Structure: `apps/server/internal/gateway/gateway.go` **515 → 384 lines**; the four device WebSocket handlers (`handleDeviceWS`, `handleDeviceRCWS`, `handleDeviceLiveWS`, `handleDeviceAudioWS`) and `resolveDevicePeer` moved to `device_ws_handlers.go` (144 lines). Behavior unchanged: function-name set diff 0 (18 = 18), exported identifiers unchanged, `gofmt -l` empty, `go vet` ok, and `go test -count=1 ./...` in `apps/server` is 36 ok packages (47 packages total, 11 with no test files, 0 failed).
- Dependencies: no upgrades this batch; 5 outdated Go modules are only recorded (`go-cmp` 0.6.0 → 0.7.0, `kr/pretty` 0.3.0 → 0.3.1 test-only, `objx` 0.5.3 → 0.9.0, `goldmark` 1.4.13 → 1.8.8, `x/telemetry` pseudo-version), as `x/mod`/`x/tools` were already bumped in v0.2.83. `bun audit` reports no vulnerabilities (180 packages); `bun outdated` only offers a prerelease (`@vscode/codicons` 0.0.46-24) and majors (`vite` 8, `@vitejs/plugin-react` 6) that are out of scope for a patch batch. Open issues 4 (#14–#17) / PR 0 untouched; Dependabot alerts, traffic, and actions:write APIs returned 403 and are reported as-is.
- Docs: version pins and quickstart / self-hosting / demo / roadmap examples plus README (zh/en) updated to v0.2.85 (`pubspec.yaml` is `0.2.85+79`); bug report template placeholder bumped to `v0.2.85`.

## [0.2.84] - 2026-12-22

Usability and structure batch: failed plugin terminal calls in the bot detail pane now explain the cause and the next step in Chinese instead of dumping the raw server error into the details column, and `internal/channel/stdout_dispatch.go` was split with a turn-stream sibling while its function set stayed unchanged.

### Usability

- `terminalCallFailureText()` (`apps/web/src/features/plugin-center/terminalCallFailureText.ts`, new 42 lines) maps a terminal-call error onto a Chinese cause plus next step: 401 / unauthorized → 登录状态已失效，请重新登录; 403 → 确认账号角色或插件归属; 404 / not found → 在商店确认插件已安装后刷新; offline / disconnected → 确认工作环境已启动并重新登录终端 (checked before timeout so neither swallows the other); 429 → 稍等片刻后重试; timeout / deadline exceeded → 检查网络后重试; network / fetch failed → 确认网关与网络状态; 5xx → 服务暂时不可用，请稍后重试; unknown errors keep the raw text in the fallback, and blank errors never render `undefined`.
- `MyPluginsView.tsx` (153 lines) — the `TerminalCallRows` details cell now uses `call.error ? terminalCallFailureText(call.error) : terminalResultText(call.result)`; the raw `call.error` string was previously rendered verbatim.
- `terminalCallFailureText.test.ts` (new 59 lines / 8 tests / 20 assertions) went red first (`Cannot find module './terminalCallFailureText'`, 0 pass / 1 fail / 1 error) then green (8 pass / 0 fail / 20 expect); the full web suite is 738 pass / 9 skip / 0 fail (2403 expect, 747 tests / 139 files), i.e. +8 tests over the 730-pass baseline, with `tsc` clean.

### Changed

- Structure: `apps/server/internal/channel/stdout_dispatch.go` **511 → 422 lines**; the six prompt-turn stream helpers (`resetPromptTurnStream`, `clearPromptTurnDelta`, `markPromptTurnDelta`, `markPromptTurnTerminal`, `hasPromptTurnTerminal`, `normalizeTurnTerminal`) moved to `stdout_turn_stream.go` (90 lines). Behavior unchanged: function-name set diff 0 (12 = 12), exported identifiers unchanged, `gofmt -l` empty, `go vet` ok, `go test ./internal/channel` passes, and `go test ./...` in `apps/server` is 36 ok packages (47 packages total, 11 with no test files, 0 failed).
- Dependencies: no upgrades this batch; 5 outdated Go modules are only recorded (`go-cmp` 0.6.0 → 0.7.0, `kr/pretty` 0.3.0 → 0.3.1 test-only, `objx` 0.5.3 → 0.9.0, `goldmark` 1.4.13 → 1.8.8, `x/telemetry` pseudo-version), as `x/mod`/`x/tools` were already bumped in v0.2.83. `bun audit` reports no vulnerabilities (180 packages); `bun outdated` only offers a prerelease (`@vscode/codicons` 0.0.46-24) and majors (`vite` 8, `@vitejs/plugin-react` 6) that are out of scope for a patch batch. Open issues 4 (#14–#17) / PR 0 untouched; Dependabot alerts, traffic, and actions:write APIs returned 403 and are reported as-is.
- Docs: version pins and quickstart / self-hosting / demo / roadmap examples plus README (zh/en) updated to v0.2.84 (`pubspec.yaml` is `0.2.84+78`); bug report template placeholder bumped to `v0.2.84`.

## [0.2.83] - 2026-12-22

Usability and structure batch: saving an assistant in the bot list no longer surfaces the raw upstream error — the toast now names the cause and the next step in Chinese — and `internal/agentloop/loop.go` was split into tool-execution and turn-accounting siblings with the declaration list unchanged.

### Usability

- `botSubmitFailureText()` (`apps/web/src/features/plugin-host/widgets/botSubmitFailureText.ts`, new 49 lines) turns the create/save error into 「<创建助手|保存助手设置>失败：<中文原因>」 plus an actionable next step: 401 → 重新登录, 403 → 让管理员确认账号角色, 404 → 刷新列表重新选择, 409 同名冲突 → 换一个名称, 400/422 → 检查名称/工作环境/唤醒时段, 429 → 稍等再试, timeout / 断网 / 5xx → 稍后重试并看网关日志, and a raw-text fallback for anything else. A blank error never degrades into `Error:` noise.
- `botSubmitErrorText()` (`apps/web/src/features/plugin-host/widgets/hostBotSettingsForm.ts`, 112 → 116 lines) now delegates to the new helper while keeping its name and signature, so the real toast call site (`HostBotList.tsx` 新建/编辑助手保存失败) needs no change and there is no uncalled code path.
- `botSubmitFailureText.test.ts` (new 58 lines / 8 tests / 21 assertions) went red first (`Cannot find module './botSubmitFailureText'`, 0 pass / 1 fail / 1 error) then green (8 pass / 0 fail / 21 expect); the full web suite is 730 pass / 9 skip / 0 fail (2383 expect, 138 files), i.e. +8 tests over the 722-pass baseline, with `tsc` clean.

### Changed

- Structure: `apps/server/internal/agentloop/loop.go` **600 → 442 lines**; `runToolCalls`, `appendToolResult` and `failOpenTools` moved to `loop_tools.go` (98 lines) and `addUsage`, `beginTiming`, `addDurationMs` and `flushTimingSegment` moved to `loop_metrics.go` (76 lines). Behavior unchanged: extracted function-name set diff 0 (18 = 18), exported identifiers still exactly `RunTurn` / `RunTurnOpts`, `gofmt -l` empty, `go vet ./internal/agentloop` ok, `go test ./internal/agentloop` passes.
- Dependencies: two indirect toolchain modules bumped — `golang.org/x/mod` 0.43.0 → 0.44.0 and `golang.org/x/tools` 0.53.0 → 0.54.0 — with the `go 1.26.0` directive unchanged and `go build ./...` plus `go test ./...` (36 ok packages) green afterwards. `github.com/kr/pretty` 0.3.0 → 0.3.1 (test-only) and `github.com/stretchr/objx` 0.5.3 → 0.9.0 (larger jump) were left alone and only recorded. `bun audit` reports no vulnerabilities (180 packages); `bun outdated` only offers a prerelease (`@vscode/codicons` 0.0.46-24) and majors (`vite` 8, `@vitejs/plugin-react` 6) that are out of scope for a patch batch. Open issues 4 (#14–#17) / PR 0 untouched; Dependabot alerts and traffic APIs returned 403 and are reported as-is.
- Docs: version pins and quickstart / self-hosting / demo / roadmap examples plus README (zh/en) updated to v0.2.83 (`pubspec.yaml` is `0.2.83+77`); bug report template placeholder bumped to `v0.2.83`.

## [0.2.82] - 2026-12-21

Usability and structure batch: model-service failures in the chat stream (`api_error`) now keep the upstream text and append a Chinese next step instead of showing raw English, and `internal/runtimepkg/workspace_cwd.go` was split into a file-operations sibling with the declaration list unchanged.

### Usability

- `llmApiErrorGuidanceText()` (`apps/web/src/features/chat/ws/llmApiErrorGuidance.ts`, new 46 lines) maps the upstream message plus optional HTTP status onto a Chinese 「下一步」: 401/403 → 模型设置 check address/API Key, quota/billing → 补充额度或换服务商, 429 → 请求过于频繁稍后重试, context-length → 缩短消息或换更大上下文模型, 5xx/timeout → 服务暂时不可用 + 网关日志, and a generic fallback for other English errors. Text that is already Chinese is left untouched, so the helper never double-explains.
- `extractApiErrorText()` (`apps/web/src/features/chat/ws/ChatTranscriptParse.ts`, 317 → 321 lines) keeps the `HTTP <status>: <upstream text>` prefix and appends `；<guidance>` when the helper returns one. Before this, the chat bubble for e.g. `Incorrect API key provided` showed only the English text and pointed at nothing.
- `llmApiErrorGuidance.test.ts` (new 64 lines / 8 tests / 22 assertions) went red first (`Cannot find module './llmApiErrorGuidance'`, 0 pass / 1 fail / 1 error) then green (8 pass / 0 fail / 22 expect); the full web suite is 722 pass / 9 skip / 0 fail (2361 expect, 137 files), i.e. +8 tests over the 714-pass baseline, with `tsc` clean.

### Changed

- Structure: `apps/server/internal/runtimepkg/workspace_cwd.go` **529 → 265 lines**; the file read/write/delete/mkdir/upload handlers (`handleWorkspaceCwdFile`, `serveWorkspaceCwdFile`, `writeWorkspaceCwdFile`, `deleteWorkspaceCwdFile`, `handleWorkspaceCwdMkdir`, `handleWorkspaceCwdUpload`, `countReader`) moved to `workspace_cwd_files.go` (277 lines; the +13 lines over the deleted block are the sibling file's package/import header). Behavior unchanged: sorted declaration list diff 0 (the file has no exported identifiers), `gofmt -l` empty, `go vet` ok, `go test ./internal/runtimepkg` passes, and `go test ./...` in `apps/server` is 36 ok packages.
- Dependencies: no upgrades this batch; 4 outdated Go indirect modules (`kr/pretty` 0.3.0 → 0.3.1, `objx` 0.5.3 → 0.9.0, `x/mod` 0.43.0 → 0.44.0, `x/tools` 0.53.0 → 0.54.0) are only recorded (`objx` is a major bump and `x/tools`/`x/mod` track the toolchain). `bun audit` reports no vulnerabilities (180 packages). Open issues 4 (#14–#17) / PR 0 untouched; Dependabot alerts and traffic APIs returned 403 and are reported as-is.
- Docs: version pins and quickstart / self-hosting / demo / roadmap examples plus README (zh/en) updated to v0.2.82 (`pubspec.yaml` is `0.2.82+76`); bug report template placeholder bumped to `v0.2.82`.

## [0.2.81] - 2026-12-21

Usability and structure batch: loading older IM messages in the assistant chat pane no longer fails silently — the pane shows a Chinese cause plus a retry button — and `internal/bots/module.go` was split into handler and prompt files with the exported API unchanged.

### Usability

- `botImFailureText()` (`apps/web/src/features/plugin-host/bot-timeline/botImFailureText.ts`, 54 → 57 lines) gains an `older` scope for the "load older messages" path: 401/403 get 重新登录 guidance, 429 gets 请求过于频繁 + 重试, network failures get 网络不可达, and every branch ends with a concrete next step (请稍后点「重试」继续向上翻…). Previously `HostBotImPane.loadOlder` swallowed the error (`catch { return false }`) and the user saw nothing.
- `HostBotImPane.tsx` (432 → 448 lines) now keeps a separate `olderError` state, renders a `host-inline-error` row with a 重试 button above the message list, and clears it on session switch and on each new attempt.
- `botImFailureText.test.ts` 54 → 80 lines (+3 tests, 8 assertions on the `older` scope) went red first (`older` scope missing → 10 pass / 2 fail) then green (12 pass / 0 fail / 27 expect across the file).

### Changed

- Structure: `apps/server/internal/bots/module.go` **626 → 262 lines**; HTTP handlers moved to `module_handlers.go` (326 lines, `handleRoot` … `handleBotWake`), prompt constants to `module_prompt.go` (49 lines). Behavior unchanged; `go doc -all ./internal/bots` export list diff 0, `gofmt -l` empty, `go vet` ok, `go test ./internal/bots` 76 tests pass.
- Dependencies: `vite` 6.4.3 → 6.4.6 (web dev dependency, patch) with lockfile transitive `semver` 6.3.1 → 6.3.2 and `source-map-js` 1.2.1 → 1.2.2; `bun audit` now reports no vulnerabilities (180 packages). Open issues 4 (#14–#17) / PR 0 untouched; Dependabot alerts and traffic APIs returned 403 and are reported as-is.
- Docs: version pins and quickstart / self-hosting / demo / roadmap examples plus README (zh/en) updated to v0.2.81 (`pubspec.yaml` is `0.2.81+75`); bug report template placeholder bumped to `v0.2.81`.

## [0.2.80] - 2026-12-21

Usability and structure batch: directory picker failures now explain the cause and next step in Chinese instead of exposing raw HTTP/English errors, and `llmconfig` connectivity probe helpers were split out of `module.go` with unit tests.

### Usability

- `dirPickerFailureText()` (`apps/web/src/shared/ui/dirPickerFailureText.ts`, new 42 lines) replaces raw `userFacingError` output in the folder picker for both `list` and `mkdir` actions: 401/403/404/409/429/timeout/network/5xx each get a Chinese cause plus a next step (e.g. 目录不存在请返回上一级并刷新目录后重试), and the fallback keeps the raw detail. Wired into `DirPickerDialog.tsx` (`load` and `commitCreate`, 493 → 489 lines). New `dirPickerFailureText.test.ts` (34 lines / 2 tests / 14 assertions) went red first (`Cannot find module`) then green (2 pass / 0 fail / 14 expect).

### Changed

- Structure: `apps/server/internal/llmconfig/module.go` **501 → 399 lines** (−102, pure move); `probeResult`, `probeProvider`, `sanitizeProbeMessage` and `modelsURL` moved to `probe.go` (112 lines, behavior unchanged). New `probe_test.go` (72 lines / 3 tests) covers `modelsURL`, probe message redaction/truncation, protocol normalization and provider validation; `go test ./internal/llmconfig` passes. Exported declarations unchanged: `go doc -all ./internal/llmconfig` 18 lines both sides, diff 0; source export list 4 = 4; `gofmt -l` empty.
- Dependencies: no upgrades this batch; 4 outdated Go indirect modules (`kr/pretty` 0.3.0 → 0.3.1, `objx` 0.5.3 → 0.9.0, `x/mod` 0.43.0 → 0.44.0, `x/tools` 0.53.0 → 0.54.0) and 3 web prerelease/major versions (`@vscode/codicons` 0.0.45 → 0.0.46-24, `@vitejs/plugin-react` 4.7.0 → 6.3.1, `vite` 6.4.3 → 8.4.5) are only recorded; no safe small-version security upgrade found. Open issues 4 (#14–#17) / PR 0 untouched; Dependabot alerts and traffic APIs returned 403 and are reported as-is.
- Docs: version pins and quickstart / self-hosting / demo / roadmap examples plus README (zh/en) updated to v0.2.80 (`pubspec.yaml` is `0.2.80+74`); bug report template placeholder bumped to `v0.2.80`.
- Compliance: 8 core compliance docs plus 5 issue/PR templates non-empty, Markdown relative links missing 0 (54 Markdown files, 239 relative + 26 external + 60 anchor-only), license inventory matches lock files (0 mismatches; Go 12 = 6 direct + 6 indirect, Cargo 370/341, Flutter 60 = 56 + 4, Bun 14).

## [0.2.79] - 2026-12-21

Workflow scoping for the upcoming v2 line plus a usability and structure batch: the three release workflows now only fire on `v0.*` tags (and `ci`/`flutter` only run pull requests against `main`/`master`), two plugin-host failure paths explain the cause and the next step in Chinese, and `channel/session_file_changes.go` was split into a pure-parsing helper file with tests.

### Workflows

- **Tag scoping for v2**: `release-assets.yml`, `docker-image.yml` and `arm64-verify.yml` now trigger on `tags: ['v0.*']` instead of `tags: ['v*']`, so an eventual `v2` pre-release tag will not publish v0.x assets; the `docker-image.yml` build-push `tags:` metadata block is untouched. `ci.yml` and `flutter.yml` gained `pull_request.branches: [main, master]`, so a pull request against a v2 branch is not judged by the main-line checks (`check-version-pins.sh` and friends). Five workflow files, +6/−4; all five parse with `bun x js-yaml` and `bun.lock` is unchanged by the validation. This batch does **not** add a `v2` branch or `v2-ci.yml` — that follows on top of this scoping.

### Usability

- `botTaskFormMissingItemText()` (`apps/web/src/features/plugin-host/bot-timeline/botTaskFormMissingItemText.ts`, new 9 lines) replaces the bare 「缺少待决策事项 id，无法提交」 in `HostBotImForm.tsx` `finish` (259 lines, +2/−1): the message now says the pending-decision item has no id, asks to close the form and reopen it from the 「待决策」 card in the message, and falls back to refreshing the page if it keeps happening. New `botTaskFormMissingItemText.test.ts` (18 lines, 2 tests / 4 assertions) went red first (`Cannot find module`) then green.
- `pluginSessionEnvUnavailableText()` (`apps/web/src/features/plugin-host/pluginSessionEnvUnavailableText.ts`, new 9 lines) replaces the bare 「当前不在聊天会话，无法写入会话环境」 toast in `HostPluginPane.tsx` `env.set` (210 lines, +2/−1): it tells the user to select a chat session on the left, then come back to the plugin tab and retry. New `pluginSessionEnvUnavailableText.test.ts` (18 lines, 2 tests / 4 assertions) went red first (`Cannot find module`) then green. Combined new tests: 4 pass / 0 fail / 8 assertions across 2 files.

### Changed

- Structure: `apps/server/internal/channel/session_file_changes.go` **504 → 375 lines** (+0/−129, pure move); the seven pure parsing helpers (`acpIsFileChange`, `acpFileChangePath`, `acpDiffLineStats`, `contentDiffLineStats`, `toolMutateFilePath`, `toolMutateLineStats`, `countTextLines`) moved to `session_file_changes_parse.go` (132 lines, `import "strings"` only, no Manager state). New `session_file_changes_parse_test.go` (47 lines / 2 tests / 9 subtests) locks the moved behaviour and passes; `go test ./internal/channel` ok. Exported declarations unchanged: `go doc -all ./internal/channel` sorted diff 0 (410 lines both sides) and source export list 83 = 83; `gofmt -l` empty.
- Dependencies: no upgrades this batch; 4 outdated Go indirect modules (`kr/pretty` 0.3.0 → 0.3.1, `objx` 0.5.3 → 0.9.0, `x/mod` 0.43.0 → 0.44.0, `x/tools` 0.53.0 → 0.54.0) and 3 web prerelease/major versions (`@vscode/codicons` 0.0.45 → 0.0.46-24, `@vitejs/plugin-react` 4.7.0 → 6.3.1, `vite` 6.4.3 → 8.4.5) are only recorded. Open issues 4 (#14–#17) / PR 0 untouched; Dependabot alerts and traffic APIs returned 403 and are reported as-is.
- Docs: version pins and quickstart / self-hosting / demo / roadmap examples plus README (zh/en) updated to v0.2.79 (`pubspec.yaml` is `0.2.79+73`); bug report template placeholder bumped to `v0.2.79`.
- Compliance: 8 core compliance docs plus 5 issue/PR templates non-empty, Markdown relative links missing 0 (54 Markdown files, 239 relative + 26 external + 60 anchor-only), license inventory matches lock files (0 mismatches; Go 12, Cargo 370/341, Flutter 60 = 56 + 4, Bun 14).

## [0.2.78] - 2026-12-21

Positioning and usability batch: the Chinese and English READMEs now lead with **resident bots — not one-shot agents** (per-bot duty, models, workspace, session ownership, channel and wake bindings), bot wake/history failures explain the cause and the next step, and `bots/life.go` was split into focused schedule helpers with tests.

### Positioning (README)

- **README lead rewritten (zh/en in sync)**: the first screen no longer opens with "browser workbench + Go gateway + runtime"; it starts with 「autobot 是一组常驻的 bot（长期助手），不是『你问一句、它答一句』的一次性 agent」 and a section 「和普通 agent 有什么不同」 / "How this differs from a plain agent": resident state with `bots.next_wake_at` / `wake_cron` / `wake_text` (`apps/server/internal/bots/life*.go`, `common/store/wake_cron.go`); one bot, one set of bindings (`POST /api/bots` fixes duty / primary + subtask models / workspace / session; `GET /api/bots` returns `channelSlots` / `wakeSlots` / `nextWakeAt` / `wakeCron`); multiple channels (`channelSlots` as `plugin/slotId`, several bots may bind the same slot, `POST /api/channel/ingress` routes by `botId`); event wakes (`wakeSlots` append inbound messages as wake text, 5-field `wakeCron` defaulting to `Asia/Shanghai`, `nextWakeAt` one-off follow-ups); many bots coexisting (`common/store/bot_im.go`). The former 「30 秒了解」 list is kept after the new lead with every item still verifiable in code/docs; Markdown relative links remain missing 0.

### Usability

- `botWakeRefreshFailureText()` (`apps/web/src/features/plugin-host/widgets/botWakeRefreshFailureText.ts`, new 39 lines) turns a failed wake-info refresh (`useHostBotsState.ts` `onToggleWake` → `fetchBot` catch) into a Chinese cause plus next step: 401 asks to sign in again, 403 asks to confirm bot ownership, 404 points to refreshing the bot list, 429 says wait a moment, timeout asks to check the network, connection errors point at the gateway, 5xx asks to retry later and check gateway logs, and the fallback keeps the raw message. Wired in `useHostBotsState.ts` (160 lines, +5/−2); new `botWakeRefreshFailureText.test.ts` (31 lines, 4 tests / 12 assertions) went red first (`Cannot find module`) then green; `bun x tsc --noEmit` passes.
- `botRailOlderErrorText()` (`apps/web/src/features/plugin-host/bot-timeline/botRailOlderErrorText.ts`, new 38 lines) replaces the silently swallowed error in `useBotRail.ts` `loadOlder` (117 lines, +9/−2): the hook now returns `olderError`, and `HostBotTimeline.tsx` (479 lines, +16/−2) renders an inline alert with a 「重试」 button above the older timeline. 401/403/404/429/timeout/network/5xx each get a concrete next step and the fallback keeps the raw message. New `botRailOlderErrorText.test.ts` (26 lines, 4 tests / 9 assertions) went red first (`Cannot find module`) then green. Combined new tests: 8 pass / 0 fail / 21 assertions; full `bun test` 705 pass / 9 skip / 0 fail (714 tests / 133 files / 2309 assertions).

### Changed

- Structure: `apps/server/internal/bots/life.go` **545 → 317 lines** (+0/−228, pure move); the wake schedule functions (Start due-wake claiming, `clearWakeAtIfDue`, `ConsumeScheduled`, `EnsureWake`) moved to `life_schedule.go` (247 lines) with an unexported `dueWakePlan()` helper that folds due wake blocks, work-clock and cron text into one focus. New `life_schedule_test.go` (40 lines / `TestDueWakePlan` 4 subtests) went red first (`undefined: dueWakePlan`) then green (PASS); exported declarations unchanged (`go doc -all ./internal/bots` sorted diff 0, source export list 28 = 28); `gofmt -l` empty, `go vet ./...` rc=0.
- Dependencies: no upgrades this batch; 4 outdated Go indirect modules (`kr/pretty` 0.3.1, `objx` 0.9.0, `x/mod` 0.44.0, `x/tools` 0.54.0) and 3 web prerelease/major versions (`@vscode/codicons` 0.0.46-24, `@vitejs/plugin-react` 6.3.1, `vite` 8.4.5) are only recorded. Open issues 4 (#14–#17) / PR 0 untouched; Dependabot alerts and traffic APIs returned 403 and are reported as-is.
- Docs: version pins and quickstart / self-hosting / demo / roadmap examples plus README (zh/en) updated to v0.2.78 (`pubspec.yaml` is `0.2.78+72`); license inventory review baseline moved to the v0.2.77 release commit `d5497025`; bug report template placeholder bumped to `v0.2.78`.
- Compliance: 12 compliance files non-empty, Markdown relative links missing 0, license inventory matches lock files (0 mismatches).

## [0.2.77] - 2026-12-21

Usability and structure batch: plugin-host session channel failures (permission response, channel connect, message send) now explain the cause in Chinese with a concrete next step, and session title storage was split out of `session_history.go` with tested pure helpers plus refreshed docs/version pins.

### Usability

- `hostChannelActionFailureText()` (`apps/web/src/features/plugin-host/webHostRuntimeFailureText.ts`, new 53 lines) turns failures of the plugin-host channel actions (`permission` 回传权限应答 / `connect` 连接会话通道 / `send` 发送消息) into a Chinese cause plus next step: 401/expired login asks to sign in again, 403 asks to confirm account/workspace ownership, WebSocket/socket errors say the channel is not connected yet and point to waiting for auto-reconnect or refreshing, timeouts say the request timed out, network failures point at the gateway, JSON/circular errors ask to refresh, and any fallback keeps the raw message. Wired at 3 call sites in `apps/web/src/features/plugin-host/webHostRuntime.ts` (540 → 541 lines, +4/−3), replacing the bare `err.message` / generic fallbacks. New `webHostRuntimeFailureText.test.ts` (41 lines, 4 tests / 19 assertions) went red first (`Cannot find module`) then green; `bun test src/features/plugin-host` 356 pass / 0 fail across 65 files / 1110 assertions; `bun x tsc --noEmit` passes.

### Changed

- Structure: `apps/server/internal/common/store/session_history.go` **548 → 389 lines**; session title storage moved to `session_title_store.go` (182 lines) and the title overwrite/cleanup rules were extracted into unexported helpers `sessionAITitleInput` / `sessionTitleOverwriteAllowed`. New `session_title_store_test.go` (50 lines / 2 tests / 12 subtests) went red first (`undefined: sessionAITitleInput`, `undefined: sessionTitleOverwriteAllowed`) then green (PASS). Exported declarations unchanged: `go doc -all ./internal/common/store` sorted diff 0 and source export list 229 = 229 (both proofs); `gofmt -l .` empty, `go vet ./...` rc=0.
- Dependencies: no upgrades this batch; 4 outdated Go indirect modules (`kr/pretty` 0.3.1, `objx` 0.9.0, `x/mod` 0.44.0, `x/tools` 0.54.0) and 3 web prerelease/major versions (`@vscode/codicons` 0.0.46-24, `@vitejs/plugin-react` 6.3.1, `vite` 8.4.4) are only recorded. Open issues 4 (#14–#17) / PR 0 untouched; Dependabot alerts and traffic APIs returned 403 and are reported as-is.
- Docs: license inventory and third-party license review baseline moved to `e2d34b6` (P79 review comments folded in); version pins and quickstart / self-hosting / demo / roadmap examples plus README (zh/en) updated to v0.2.77 (`pubspec.yaml` is `0.2.77+71`); bug report template placeholder bumped to `v0.2.77`.
- Compliance: 12 compliance files non-empty, Markdown relative links missing 0, license inventory matches lock files (0 mismatches).

## [0.2.76] - 2026-12-21

Usability and structure batch: Bot IM attachment/history load failures now end with a concrete next step (and rate-limit responses tell the user how long to wait), the runtime install script template was split into focused section files with the rendered script pinned byte-for-byte by a digest test, and docs/compliance touches from the previous docs-only commits are folded into this release.

### Usability

- `botImFailureText()` (`apps/web/src/features/plugin-host/bot-timeline/botImFailureText.ts`, 46 → 54 lines, +10/−2) now appends a scope-aware next step to the fallback and empty-error branches: history failures say 「请返回列表重新打开该会话后重试；若仍失败请查看网关日志。」, media failures say 「请刷新会话后重试；若仍失败请确认附件仍在原路径。」. HTTP 429 / "too many requests" / "rate limit" responses return 「请求过于频繁；请等待约 1 分钟后重试。」. New cases in `botImFailureText.test.ts` (30 → 54 lines, +24; 4 new tests): the file went red first (4 fail) then green (9 pass / 19 assertions), and `bun x tsc --noEmit` passes.

### Changed

- Structure: `apps/server/internal/desktop/runtime_install_sh.go` **618 → 24 lines**; the install script template was split into `runtime_install_sh_preamble.go` (95 lines), `runtime_install_sh_linux_deps.go` (177), `runtime_install_sh_mac_app.go` (213) and `runtime_install_sh_restart.go` (146), joined by `installSHSections()` + `renderInstallSH()`. Each section still passes through `fmt.Sprintf` so the escaped `%%` sequences stay byte-identical. New `runtime_install_sh_sections_test.go` (57 lines / 2 tests) pins the rendered script to the baseline sha256 `b228a63d…d71a` and 611 newlines, went red first (`undefined: installSHSections`) then green; exported declarations unchanged (diff 0), `gofmt -l` empty, `go vet` rc=0.
- Dependencies: no upgrades this batch; 4 outdated Go indirect modules (`kr/pretty` 0.3.1, `objx` 0.9.0, `x/mod` 0.44.0, `x/tools` 0.54.0) and 3 web prerelease/major versions (`@vscode/codicons` 0.0.46-24, `@vitejs/plugin-react` 6.3.1, `vite` 8.4.4) are only recorded. Open issues 4 (#14–#17) / PR 0 untouched; Dependabot alerts and traffic APIs returned 403 and are reported as-is.

### Docs

- `env.example`: link the production deployment checklist (`docs/production.md` / `docs/production.en.md`) right next to the `WS_CLOUD_DESKTOP` and `GOOGLE_ALLOWED_*` examples. Comments only, no code changes.
- Compliance docs: add `.github/ISSUE_TEMPLATE/config.yml` (disable blank issues; route vulnerability reports to GitHub Security Advisories and usage questions to the FAQ), add an English section to `SECURITY.md`, and document the vendored `termios 0.2.2` (MIT, `apps/runtime/third_party/termios`) attribution in `NOTICE`, `docs/licenses/third-party-inventory.md` and `docs/third-party-licenses.md`. No code, version or release changes.
- Compliance distribution: the runtime Docker image now copies repo-root `LICENSE` and `NOTICE` into `/app/`, and `scripts/upload-release-assets.sh` packages both files at the root of `autobot-web-<version>.tar.gz` (index.html and assets unchanged); `docs/licenses/README.md` and `docs/third-party-licenses.md` note the shipped license files. `.github/dependabot.yml` adds the `pub` ecosystem for `/apps/mobile`, and `ci.yml` / `flutter.yml` declare top-level `permissions: contents: read`.
- Version pins and quickstart / self-hosting / demo / roadmap examples plus README (zh/en) updated to v0.2.76 (`pubspec.yaml` is `0.2.76+70`); license inventory review baseline moved to `d9a97b6`; bug report template placeholder bumped to `v0.2.76`.
- Compliance: 12 compliance files non-empty, Markdown relative links missing 0 (54 Markdown files, 235 relative + 26 external links, 60 anchor-only links), license inventory matches lock files (0 mismatches).

## [0.2.75] - 2026-12-21

Production-readiness batch: the platform cloud desktop can now be switched off (`WS_CLOUD_DESKTOP=0`) so a production deployment relies solely on "add local host" runtime installs, Google sign-in can be restricted to allowed email domains/addresses (`GOOGLE_ALLOWED_DOMAINS` / `GOOGLE_ALLOWED_EMAILS`), and a bilingual production deployment checklist was added. Also includes plugin settings load failure guidance, a channel backend split, and version/doc updates.

### Added (production environment)

- **`WS_CLOUD_DESKTOP` switch** (default on, compatible): `apps/server/internal/common/features/features.go` exports `CloudDesktopEnabled()` (`WS_CLOUD_DESKTOP=0` disables, unset/any other value keeps it on). When disabled, `OnUserReady` no longer seeds a platform desktop and `seedPlatformDesktop` returns early; `POST /api/runtime/terminals` returns 403 with the Chinese hint 「平台云桌面已关闭；请在目标机器上使用「添加本机」执行 runtime 安装命令」. `GET /api/auth/me` now exposes the `cloudDesktopEnabled` capability beside `localLogin`.
- **Web UI honours the capability**: `authRuntime.ts` holds `cloudDesktopEnabled` (`setCloudDesktopEnabled` / `getCloudDesktopEnabled`), `auth.ts` hydrates it from `/api/auth/me` (missing field defaults to enabled for older gateways); `WorkspaceManager.tsx` and `HostBotWorkspaceSection.tsx` hide the 「新建 Ubuntu 云桌面」 button when disabled and point the empty state at 「添加本机」 with the runtime install command.
- **Google account allow-list**: `apps/server/internal/auth/google.go` adds `googleEmailAllowed(email)` with `GOOGLE_ALLOWED_DOMAINS` (comma separated, case-insensitive, optional leading `@`) and optional `GOOGLE_ALLOWED_EMAILS`; empty/empty keeps the old unrestricted behaviour. The Google callback checks the profile email before `UpsertIdentity`, so a mismatch returns a 403 Chinese HTML page (`writeGoogleAccessDenied`, listing the email and the two env names) and creates no user/session.
- **Production docs**: new `docs/production.md` (134 lines) and `docs/production.en.md` (128 lines) covering the env variable table (`WS_CLOUD_DESKTOP`, `GOOGLE_*`, `AUTH_PUBLIC_URL`, `AUTOAI_RUNTIME_ARTIFACTS` …), Google Cloud Console OAuth client setup with Authorized redirect URI `https://<domain>/api/auth/google/callback`, Caddy reverse proxy (and Nginx pointers), runtime artifacts, first-run checks, backup/upgrade/rollback and security notes. `env.example`, `README.md`, `README.en.md`, `docs/self-hosting.md` and `docs/self-hosting.en.md` link to it; no real credentials are written.
- Tests (red → green): `cloud_desktop_test.go` (61 lines / 3 tests: switch values, seed skipped when disabled, 403 hint), `cloud_desktop_cap_test.go` (42 lines: `/api/auth/me` exposes the flag), `google_allow_test.go` (56 lines / 10 subtests + 403 page test), plus web `cloudDesktopCapability.test.ts` (43 lines / 2 tests; `src/shared` auth suite 4 pass / 14 assertions with `auth.test.ts`).

### Usability

- Plugin settings load failure now explains the cause and next step. `settingsLoadFailureText()` in `apps/web/src/features/plugin-center/pluginFailureText.ts` (29 → 51 lines, +22) classifies 401 login expiry, 403 permission, "plugin not found" (point at the plugin store), unconfigured plugin action, network failure (check the gateway) and keeps the raw message as fallback. New `settingsLoadFailureText.test.ts` (47 lines, 6 tests) went red first (5 fail / 1 pass) then green (`pluginFailureText.test.ts` + new file: 8 pass / 22 assertions). `bun x tsc --noEmit` passes.

### Changed

- Structure: `apps/server/internal/channel/backend.go` **559 → 407 lines**; the `agentLoopBackend` implementation moved into `backend_loop.go` (122 → 283 lines) together with a new unexported `agentLoopPromptText(run)` helper. Exported declarations unchanged (25 = 25, diff 0). New `backend_loop_test.go` (45 lines / 2 tests, 5 subtests, red → green). `gofmt -l` empty.
- Dependencies: no upgrades this batch; 4 outdated Go indirect modules (`kr/pretty` 0.3.1, `objx` 0.9.0, `x/mod` 0.44.0, `x/tools` 0.54.0) and 3 web prerelease/major versions (`@vscode/codicons` 0.0.46-24, `@vitejs/plugin-react` 6.3.1, `vite` 8.4.4) are only recorded. Open issues 4 (#14–#17) / PR 0 untouched; Dependabot alerts and traffic APIs returned 403 and are reported as-is.
- Compliance: 12 compliance files non-empty, Markdown relative links missing 0 (54 Markdown files including the two new production docs, 249 relative + 36 external links), license inventory matches lock files (0 mismatches).

### Docs

- Version pins and quickstart / self-hosting / demo / roadmap examples plus README (zh/en) updated to v0.2.75 (`pubspec.yaml` is `0.2.75+69`).

## [0.2.74] - 2026-12-21

Usability and structure batch: refreshing plugin contributions from the Host tab "+" menu now surfaces a Chinese cause and next step instead of silently leaving an empty menu, and the runner process helpers were split into focused files without changing exported behavior. Distribution artifacts now ship the license documents (runtime image and web tarball), and CI/dependency automation got least-privilege permissions plus pub (Flutter) updates.

### Usability

- Refreshing plugin contributions no longer fails silently (`console.warn` only, leaving "暂无可新增的插件" empty state). New `pluginContributionsFailureText.ts` (`apps/web/src/features/plugin-host/pluginContributionsFailureText.ts`, 41 lines, exporting `pluginContributionsFailureText(error)`) maps 401/403/404/429, network failure, timeout, 5xx and empty/unknown errors to a Chinese cause + next step while keeping the raw reason as fallback.
- `refreshPluginContributions()` (`apps/web/src/features/plugins/contributionHost.ts`) accepts an optional `onError` callback; `HostTabAddButton.tsx` passes a toast error handler so opening the "+" menu shows the real failure reason. New `pluginContributionsFailureText.test.ts` (38 lines, 5 tests / 12 assertions) went red first (`Cannot find module`) then green; `bun x tsc --noEmit` passes; the `src/features/plugin-host` suite passes 348 tests / 64 files / 1083 assertions.

### Changed

- Structure: `apps/server/internal/runner/process.go` **626 → 485 lines**; frame writing moved to `process_write.go` (53 lines) and Cursor soft-cancel helpers moved to `process_cursor_cancel.go` (110 lines, with new unexported `softCancelExitMessage`). Exported declarations unchanged (43 = 43, `go doc -all` diff 0). New `process_cursor_cancel_test.go` (39 lines / 2 tests, red → green). `gofmt -l` empty, `go vet` rc=0.
- Dependencies: no upgrades this batch; 4 outdated Go indirect modules (`kr/pretty` 0.3.1, `objx` 0.9.0, `x/mod` 0.44.0, `x/tools` 0.54.0) and 3 web prerelease/major versions (`@vscode/codicons` 0.0.46-24, `@vitejs/plugin-react` 6.3.1, `vite` 8.4.4) are only recorded. Dependabot alerts and traffic APIs returned 403 and are reported as-is.

### Docs

- Distribution compliance: `Dockerfile` copies repo-root `LICENSE` and `NOTICE` into `/app/`; `scripts/upload-release-assets.sh` packages both files at the root of `autobot-web-<version>.tar.gz` without changing `index.html`/`assets`; `docs/licenses/README.md` and `docs/third-party-licenses.md` note the shipped files. `.github/dependabot.yml` adds the `pub` ecosystem for `/apps/mobile`; `ci.yml` and `flutter.yml` declare top-level `permissions: contents: read`.
- Version pins and quickstart / self-hosting / demo / roadmap / license docs plus README (zh/en) updated to v0.2.74 (24 files = 23 version-pin/doc files + this CHANGELOG; `pubspec.yaml` is `0.2.74+68`).

## [0.2.73] - 2026-12-21

Usability and structure batch: opening the remote-control view (`打开远控`) now explains the real cause and a concrete next step instead of echoing a raw browser error, and the kernel environment helpers were split into focused files without changing exported behavior. Dependency audit found no security updates to apply, and docs make it explicit that `WS_LOCAL_LOGIN=1` is for local evaluation only.

### Usability

- Opening the remote-control view no longer surfaces the raw error (`打开远控失败：<raw>`). New `remoteOpenFailureText.ts` (`apps/web/src/features/plugin-host/remoteOpenFailureText.ts`, 50 lines, exporting `remoteOpenFailureText(error)`) maps the failure to a Chinese cause + next step: missing workspace id (pick or add a work environment), remote tab not ready (check the remote-control plugin and retry), duplicated or missing plugin host entry, expired login (401), missing permission (403), rate limit (429), unreachable gateway/network, timeout, gateway 5xx, and a fallback that keeps the original reason and suggests a retry.
- `AutoAIHostApp.tsx` wiring: 1 call site (`toast.error('打开远控失败：' + errorText(err))` → `toast.error(remoteOpenFailureText(err))`) and the now-unused `errorText` import removed.
- New `remoteOpenFailureText.test.ts` (41 lines, 5 tests / 14 assertions) went red first (`Cannot find module`) then green; `bun x tsc --noEmit` passes; the `src/features/plugin-host` suite passes 343 tests / 63 files / 1071 assertions.

### Changed

- Structure: `apps/server/internal/kernel/env.go` **564 → 262 lines**; reserved-key rules, model secret/record keys, type checks and env views moved to `env_keys.go` (162 lines), while session tags, composer selection patching, subtask model-provider rotation and `LongTaskEnvFromBot` moved to `env_subtask.go` (164 lines). Exported declarations unchanged (197 = 197, diff 0; both `go doc -all` and source-level export listing). New `env_split_test.go` (65 lines / 3 tests) covers the four reserved key classes, `CheckEnvWrite` rejection/allowance and `ComposerSelectionPatch` filtering. `gofmt -l` empty, `go vet ./...` rc=0, `go test ./...` 46 packages (36 ok / 10 without test files) green, also re-run under `env -i`.
- Dependencies: no upgrades this batch; 4 outdated Go indirect modules (`kr/pretty` 0.3.1, `objx` 0.9.0, `x/mod` 0.44.0, `x/tools` 0.54.0) and 3 web prerelease/major versions (`@vscode/codicons` 0.0.46-24, `@vitejs/plugin-react` 6.3.1, `vite` 8.4.4) are only recorded. Dependabot alerts and traffic APIs returned 403 and are reported as-is.
- Compliance: 12 compliance files non-empty, Markdown relative links 217 with 0 missing, license inventory matches lock files (Go 12 = 6 direct + 6 indirect, Cargo 370 packages / 341 unique, Bun 14 direct, Flutter 60 entries).

### Docs

- Version pins and quickstart / self-hosting / demo / roadmap examples plus README (zh/en) updated to v0.2.73 (24 files = 23 version-pin/doc files + this CHANGELOG; `pubspec.yaml` is `0.2.73+67`).
- `docs/faq.md` (bilingual; the repository has no separate `faq.en.md`) now states in both the Chinese and English `WS_LOCAL_LOGIN=1` answers that externally reachable deployments must disable `WS_LOCAL_LOGIN` and set `AUTH_PUBLIC_URL` to the externally reachable address.

## [0.2.72] - 2026-12-21

Usability and structure batch: approving or denying a pending tool permission now explains *why* it failed and what to do next instead of echoing a raw browser error, and the runtime-plane RPC helpers moved into their own file without changing exported behavior. Docs also make the GHCR image path copy-paste runnable.

### Usability

- 工具权限应答（允许/拒绝）回传失败时不再只弹原始错误（过去是 `回传权限应答失败：Failed to fetch`，用户既不知道工具调用还在等，也不知道该重连、重新登录还是刷新页面）：新增 `permissionResponseFailureText.ts`（`apps/web/src/features/plugin-host/permissionResponseFailureText.ts`，64 行，导出 `permissionResponseFailureText(behavior, error)`），区分登录失效（提示重新登录）、会话连接断开（提示等待自动重连或刷新）、网络不可达（提示确认网关进程与网络）、超时、权限请求已结束（404/已取消，提示刷新看工具结果）、网关 5xx（带原文并提示看网关日志）与兜底；文案区分「允许」「拒绝」两种动作，且不写死版本号。
- `AutoAIHostApp.tsx` 接线 1 处调用点（原 `toast.error('回传权限应答失败：' + errorText(err))`）。
- 新增 `permissionResponseFailureText.test.ts`（5 测 / 15 断言，48 行），先红（`Cannot find module`）后绿；`bun x tsc --noEmit` 通过；相关目录（`src/features/plugin-host`）复跑 338 测 / 62 文件 / 1057 断言通过。

### Changed

- Structure: `apps/server/internal/desktop/runtime_plane.go` **548 → 435 行**，拆出 `runtime_plane_rpc.go`（139 行；文件写入超时、会话 exec 环境变量过滤、RPC 错误映射 `fs.ErrNotExist`、`asMapString`/`asMapInt`/`msToUnixNano`/`parseFileInfo`/`dirEntFromMap`/`parseDirEnts`）；导出声明 4 = 4（diff IDENTICAL），全包导出 funcs/methods 统计 149/195 vs 基线 142/195（+7 恰为本批新增测试函数）；新增 `runtime_plane_rpc_test.go`（120 行 / 7 测）覆盖数值类型转换、毫秒换算、notFound 映射、文件信息/目录项解析（跳过畸形项）、身份类环境变量剔除与写入超时随大小放大；`gofmt -l` 空、`go vet`、`go test ./...`（46 个包）全绿，并在 `env -i` 下复跑通过。
- Dependencies: 本批未升级任何依赖；4 项 Go 间接模块（kr/pretty 0.3.1、objx 0.9.0、x/mod 0.44.0、x/tools 0.54.0）与 3 项 web 预发布/大版本（codicons 0.0.46-24、@vitejs/plugin-react 6.3.1、vite 8.4.4）仅记录。
- 合规：12 个合规文件非空、Markdown 相对链接 missing 0、许可清单与锁文件逐项一致（mismatches 0）。

### Docs

- 版本钉与 quickstart / self-hosting / demo / roadmap 示例、README 中英最新动态更新到 v0.2.72（24 个文件 = 21 个版本钉文件 + README 中英 + 本 CHANGELOG，`pubspec.yaml` 为 `0.2.72+66`）。
- `docs/self-hosting.md` / `docs/self-hosting.en.md` §4.6 的 `docker run` 示例补上 `-e WS_LOCAL_LOGIN=1`，照抄即可打开首页点「本地登录」（并保留「对外部署必须关闭」的警告）；新增 `docs/examples/compose.ghcr.yml`（`ghcr.io/songzhang-coder/autobot:latest`，只 pull 不 build，含 PostgreSQL 健康检查与 `WS_LOCAL_LOGIN`）。
- `README.en.md` 给中文-only 的文档链接标注 `(中文)`，并说明目前只有 quickstart 与 self-hosting 有英文版。

## [0.2.71] - 2026-12-21

Usability and structure batch: the login page now distinguishes "login methods request failed" from "nothing configured", and the device registry's PTY relay plus remote-control/voice attachments moved into dedicated files without changing exported behavior.

### Usability

- 登录页「可用登录方式」请求失败不再静默按空数组处理（过去会误报「当前未配置任何登录方式」，把网络/网关故障误导成配置问题）：新增 `loginProvidersFailure.ts`（`apps/web/src/features/plugin-host/widgets/loginProvidersFailure.ts`，34 行，导出 `loginProvidersFailureText()`），区分网络不可达或超时（提示检查网络、网关进程与地址后刷新重试）与网关返回的错误原文（保留原文并追加「检查 `/api/auth/providers` 是否可访问」）；`shared/auth.ts` 新增 `fetchAuthProvidersLoad()` 返回 `{ providers, failure }`，原 `fetchAuthProviders()` 行为保持不变；`HostLoginPage.tsx`（211 行）与 `pages/LoginPage.tsx`（117 行）两处接线。
- 新增 `loginProvidersFailure.test.ts`（5 测 / 10 断言），先红后绿；`bun x tsc --noEmit` 通过；相关目录（`src/features/plugin-host`）复跑 333 测 / 61 文件 / 1042 断言通过。

### Changed

- Structure: `apps/server/internal/desktop/devices.go` **554 → 431 行**，拆出 `devices_pty.go`（82 行；PTY 中继登记/查找/注销与客户端上报处理，含未导出助手 `ptyOpenErrorMessage()`）与 `devices_rc_voice.go`（58 行；远控与语音挂接），导出符号集合不变（29 = 29，diff 0）；新增 `devices_test.go`（89 行 / 5 测）覆盖空错误说明、登记查找注销、输出解码（坏 base64 忽略）、打开/退出信号与打开失败传递；`gofmt -l` 空、`go vet`、`go test ./internal/...`（34 个包 ok）全绿，并在 `env -i` 下复跑通过。
- Dependencies: 本批未升级任何依赖；4 项 Go 间接模块与 3 项 web 预发布/大版本仅记录（见发布说明）。
- 合规：12 个合规文件非空、51 篇 Markdown 相对链接 214 / 外链 82 / missing 0、许可清单与锁文件逐项一致（mismatches 0）。

### Docs

- 版本钉与 quickstart / self-hosting / demo / roadmap 示例、README 中英最新动态更新到 v0.2.71（22 个文件，`pubspec.yaml` 为 `0.2.71+65`）。

## [0.2.70] - 2026-12-21

Usability and structure batch: the host session-environment load and plugin session-environment write paths now explain failures in Chinese with a next step, and the workspace/terminal forwarding plus prompt-cancel bookkeeping moved out of `channel/manager.go` without changing exported behavior.

### Usability

- 宿主「加载会话环境失败」与插件页「插件 X 写会话环境失败」不再直接拼接 `errorText(error)`：新增 `sessionEnvFailureText.ts`（`apps/web/src/features/plugin-host/sessionEnvFailureText.ts`，72 行，导出 `sessionEnvLoadFailureText()` / `pluginSessionEnvWriteFailureText()`），区分网络不可达或超时（确认网关进程在运行、网络可达后刷新重试）、登录状态失效（重新登录）、插件越权或键归属校验失败（确认该键已在插件 `env.schema` 中声明并启用对应插件）、会话不存在或已结束（重新选择会话后再打开插件）、会话终端或网关 5xx（确认工作环境在线后重试），兜底保留原文并提示刷新页面与查看网关日志；`AutoAIHostApp.tsx`（1126 行）与 `HostPluginPane.tsx`（209 行）两处接线。
- 新增 `sessionEnvFailureText.test.ts`（6 测 / 20 断言），先红后绿；`bun x tsc --noEmit` 通过；相关目录（`src/features/plugin-host`）复跑 328 测 / 60 文件通过（1032 断言）。

### Changed

- Structure: `apps/server/internal/channel/manager.go` 563 → 422 行，拆出 `manager_workspace_host.go`（100 行）与 `manager_prompt_cancel.go`（57 行）：工作环境/终端转发（`DesktopManager`、`LinuxHost`、`EnsureWorkspace`、`Ensure`、`EnsureDevice`、`EnsurePlatformDesktop`、`AllocateBotPublishPort`、`ReleaseWorkspace`、`Release`、`OnlineTerminals`、`TerminalLabel`、`SetProvisioner`）与 prompt 取消登记（`registerPromptCancel`、`unregisterPromptCancel`、`cancelActivePrompt`）独立成文件，导出符号集合不变（108 = 108，diff 0）；新增 `manager_workspace_host_test.go`（57 行，3 个测试）与 `manager_prompt_cancel_test.go`（47 行，1 个测试），`gofmt -l` 空、`go vet`、`go test ./internal/...`（34 个包 ok）全绿，并在 `env -i` 下复跑通过。
- 合规：许可清单与当前锁文件逐项核对一致（Cargo.lock 370 包 / 直接依赖 26 行、Go 12 项、Bun 直接依赖 14 行、Flutter 锁 60 条 = hosted 56 + sdk 4，mismatches 0），`docs/licenses/third-party-inventory.md` 基线复核到 v0.2.70 发布前（修正 TypeScript 7.1.2 / react-router-dom 7.18.8 版本说明）。

### Docs

- 版本钉与 quickstart / self-hosting / demo / roadmap 示例、README 中英最新动态更新到 v0.2.70（21 个版本钉文件，`pubspec.yaml` 为 `0.2.70+64`）。

## [0.2.69] - 2026-12-21

Usability and structure batch: the plugin-host login page and voice call now explain failures in Chinese with a next step, and the realtime payload helpers moved out of `botruntime/realtime_driver.go` without changing exported behavior.

### Usability

- 插件宿主登录页失败不再直接展示后端英文原文或静默回退：新增 `loginErrorText()`（`apps/web/src/features/plugin-host/widgets/loginErrorText.ts`，26 行），区分取消授权 / `access_denied`（重新点击登录并在授权页点「允许」）、登录状态过期或 `invalid state`（关闭页面重新登录）、登录服务换票异常（稍后重试并提示管理员检查 SSO / Google 登录配置）、网络异常与超时（检查网络并确认网关已启动后刷新），兜底带「登录失败 + 重试」；`HostLoginPage.tsx` 接入（201 行）。
- 语音通话失败不再把 `NotAllowedError` 等浏览器原始异常直接显示：新增 `voiceCallFailureText()`（`apps/web/src/features/plugin-host/bot-timeline/voiceCallFailureText.ts`，33 行），区分麦克风权限被拒（地址栏允许后重试）、未找到设备、被其他程序占用、非 HTTPS / 浏览器不支持、连接失败、语音服务未配置或 5xx，兜底保留「通话失败」并提示检查权限与网络；`voiceCallController.ts` 状态回调与异常分支两处接入（116 行）。
- 新增 `loginErrorText.test.ts`（3 测 / 14 断言）与 `voiceCallFailureText.test.ts`（3 测 / 14 断言），均先红后绿；`bun x tsc --noEmit` 通过；相关目录（`src/features/plugin-host`）复跑 322 测 / 59 文件通过。

### Changed

- Structure: `apps/server/internal/botruntime/realtime_driver.go` 570 → 423 行，拆出 `realtime_payload.go`（159 行）：Realtime 协议帧的纯函数助手（`isCancelledResponseStatus`、`isDuplexWrapperResponse`、`clipRealtimeText`、`isDuplexCapacity`、`deltaText`、`textFromContent`、`realtimePayloadError`、`realtimeTools`、`realtimeDialURL`、`firstStr`）独立成文件，连接生命周期（`realtimeDriver` 方法与 `closeRealtimeSocket`）仍留在原文件；包内非测试导出符号集合不变（17 = 17，diff 0 字节；`go doc -short` 16 = 16，diff 0 字节），新增 `realtime_payload_test.go`（102 行，5 个测试），`gofmt -l` 空、`go vet ./...`、`go test ./internal/...`（34 个包 ok）全绿，并在 `env -i` 下复跑通过。

### Docs

- 版本钉与 quickstart / self-hosting / demo / roadmap 示例、README 中英最新动态更新到 v0.2.69（21 个版本钉文件，`pubspec.yaml` 为 `0.2.69+63`）。

## [0.2.68] - 2026-12-21

Usability and structure batch: embedded plugin pages and workbench file/folder opening now explain failures in Chinese with a next step, and the desktop terminal handlers moved out of `desktop/module.go` without changing exported behavior.

### Usability

- 插件内容页（embed）iframe 加载失败不再只显示「插件页面加载失败：{英文原文}」：新增 `pluginFrameLoadFailureText()`（`apps/web/src/features/plugin-host/widgets/pluginFrameLoadFailureText.ts`，35 行），区分 401 登录失效（重新登录后刷新页面）、403 无权限（确认插件已启用并联系管理员）、404 入口或插件不存在（刷新页面或从插件商店重装）、请求超时、无法连接网关、5xx 服务暂时不可用，兜底保留原始细节并提示重试；`PluginEmbedHost.tsx` 接入（307 行），错误空态支持点击重试（重新拉取插件页面地址）。
- 聊天里打开文件 / 定位目录失败不再直接弹 `error.message`：新增 `workbenchFileOpenFailureText()`（`apps/web/src/features/workbench/workbenchFileOpenFailureText.ts`，40 行），按 `open` / `reveal` 区分文件或目录不存在（刷新文件列表/文件树后重试）、登录失效、无权限、超时、网关不可达与 5xx；`ChatRepoFacade.ts` 两处接入（69 行），其中「文件不存在」仍保留警告级别提示。
- 新增 `pluginFrameLoadFailureText.test.ts`（3 测 / 11 断言）与 `workbenchFileOpenFailureText.test.ts`（3 测 / 12 断言），均先红后绿；`bun x tsc --noEmit` 通过；相关目录复跑 319 测 / 58 文件通过。

### Changed

- Structure: `apps/server/internal/desktop/module.go` 551 → 329 行，拆出 `module_terminals.go`（233 行）：终端列表/新建（`handleTerminals`、`handleCreateTerminal`）、按 ID 改名/解绑/自更新（`handleTerminalByID`）、`listTerminalMaps`、`terminalToMap`、`OnUserReady`、`seedPlatformDesktop` 独立成文件；包内非测试导出符号集合不变（292 = 292，diff 0），新增 `module_terminals_test.go`（68 行，4 个测试），`gofmt` / `go vet` / `go test ./internal/desktop/...` 全绿，并在 `env -i` 下复跑通过。

### Docs

- 版本钉与 quickstart / self-hosting / demo / roadmap 示例、README 中英最新动态更新到 v0.2.68（21 个版本钉文件，`pubspec.yaml` 为 `0.2.68+62`）。

## [0.2.67] - 2026-12-21

Usability and structure batch: the assistant bot timeline first-screen load and avatar image picking now explain the cause and next step in Chinese, and the session replay/view helpers moved out of `session/module.go` without changing exported behavior.

### Usability

- 助手本尊时间线首屏「加载岗位时间线」失败不再把后端英文原文直接塞进空态：新增 `botRailLoadErrorText()`（`apps/web/src/features/plugin-host/bot-timeline/botRailLoadErrorText.ts`，38 行），区分 401 登录失效（重新登录后再打开会话）、403 无权限（确认会话归属）、404 会话不存在/已归档（从左侧重新选择或刷新页面）、429 频繁（稍等）、请求超时、网络不可达、5xx 服务暂时不可用，其他错误保留原文并提示重试/刷新后查看网关日志；`HostBotTimeline.tsx` 首屏错误空态接入（465 行）。
- 助手设置里选择头像失败不再只弹英文原始异常（如 `The source image could not be decoded.`）：新增 `avatarPickFailureText()`（`apps/web/src/features/plugin-host/widgets/avatarPickFailureText.ts`，26 行），区分图片过大（压缩后仍超限 → 换更小图片，建议 200KB 以内）、格式不受支持/文件无法解码（换 JPG/PNG）、浏览器无法处理或内存不足（换小图重试），并统一提示可点「移除」使用文字头像；`HostBotProfileSection.tsx` 头像读取失败处接入（155 行）。
- 新增 `botRailLoadErrorText.test.ts`（3 测 / 12 断言）与 `avatarPickFailureText.test.ts`（3 测 / 9 断言），均先红后绿；`bun x tsc --noEmit` 通过；相关目录复跑 122 测 / 25 文件通过。

### Changed

- Structure: `apps/server/internal/session/module.go` 582 → 367 行，拆出 `session_view.go`（225 行）：会话回放 `handleReplay`、会话列表视图 `sessionListItemFromDB`、工作空间胶囊 `attachWorkspaceCapsule`、运行态判断 `isSessionTurnRunning` 与时间解析 `parseSessionTimeMillis` 独立成文件；包内导出符号集合不变（6 = 6，diff 0），新增 `session_view_test.go`（45 行，3 个测试），`gofmt` / `go vet` / `go test ./internal/session` 全绿。

### Docs

- 版本钉与 quickstart / self-hosting / demo / roadmap 示例、README 中英最新动态更新到 v0.2.67（21 个版本钉文件，`pubspec.yaml` 为 `0.2.67+61`）。

## [0.2.66] - 2026-12-21

Usability and structure batch: bot timeline entry detail and task form submission failures now explain the cause and next step in Chinese, Linux host publish-port allocation and provisioner selection moved out of `linuxhost/host.go` without changing exported behavior, and the third-party license summary no longer lists a stale duplicate `@types/bun` row.

### Usability

- 助手本尊时间线里「加载时间线条目详情」失败不再直接显示原始错误：新增 `botTimelineDetailErrorText()`（`apps/web/src/features/plugin-host/bot-timeline/botTimelineDetailErrorText.ts`，38 行），区分 401 登录失效（重新登录）、403 无权限（确认会话归属）、404 条目已归档/清理（关闭后刷新时间线）、429 频繁（稍等）、超时、网络不可达、5xx 服务暂时不可用，其他错误保留原文并提示查看网关日志；`HostBotTimeline.tsx` 详情加载失败处接入。
- 助手时间线里的问答表单「提交回答」失败不再只显示原始错误：新增 `botTaskFormFailureText()`（`apps/web/src/features/plugin-host/bot-timeline/botTaskFormFailureText.ts`，41 行），除上述分类外另区分 404 会话或提问已不存在（关闭面板重新打开会话）与 409 已被回答/已过期（刷新会话查看最新状态），兜底文案提示可重试「提交」或点击「跳过」；`HostBotImForm.tsx` 提交失败处接入。
- 新增 `botTimelineDetailErrorText.test.ts`（3 测 / 13 断言）与 `botTaskFormFailureText.test.ts`（3 测 / 13 断言），均先红后绿；`bun x tsc --noEmit` 通过。

### Changed

- Structure: `apps/server/internal/linuxhost/host.go` 618 → 483 行，拆出 `host_provision.go`（151 行）：bot 发布端口分配与供给器选择（`AllocateBotPublishPort`、`listPublishPorts`、`resolveProvisioner`、`assignFirstProvisioner`、`stickyRemoteProvisioner`、`waitStickyWorker`、`ProvisionerFor`）独立成文件；新增未导出 `isLocalNode()` 统一空节点与 `LocalNodeID` 判断并复用于两处；包内导出符号集合不变（18 = 18，diff 0），新增 `host_provision_test.go`（71 行，4 个测试），`gofmt` / `go vet` / `go test ./internal/linuxhost` 全绿。

### Docs

- 合规：`docs/third-party-licenses.md` 删除重复且过期的 `@types/bun 1.4.5` 行（根 `package.json` 已钉 `^1.5.0`、`bun.lock` 实装 `1.5.0`）；全仓 52 篇 md 相对链接 194 / 外链 24 / missing 0，第三方许可表 23 行与 go.mod / Cargo / package.json / bun.lock 全部一致。
- 版本钉与 quickstart / self-hosting / demo / roadmap 示例、README 中英最新动态更新到 v0.2.66（21 个版本钉文件，`pubspec.yaml` 为 `0.2.66+60`）。

## [0.2.65] - 2026-12-21

Usability and structure batch: assistant settings option lists (workspace, model, channel, wake, bot list) and bot IM history/attachment load failures now explain the cause and next step in Chinese, and the voice bridge client-control normalization moved out of `voice/hub.go` without changing exported behavior.

### Usability

- 助手设置里的工作环境 / 模型服务商 / channel 插槽 / wake 插槽 / 助手列表加载失败不再把后端英文原文直接塞进下拉空态或 toast：新增 `botOptionFailureText()`（`apps/web/src/features/plugin-host/widgets/botOptionFailureText.ts`，59 行），区分 401 登录失效（重新登录）、403 无权限（联系管理员）、404 接口不存在（网关可能过旧）、429 频繁（稍等）、请求超时、网络不可达、5xx 服务暂时不可用，以及模型列表的两个已知空态（缺 llm 插件 / 无会话可借终端 → 网关默认模型说明），其他错误保留原文并给排查入口；`HostBotList.tsx` 四处选项加载与助手列表刷新 toast 接入。
- 助手本尊 IM 面板的历史消息与附件读取失败不再只显示原始错误：新增 `botImFailureText()`（`apps/web/src/features/plugin-host/bot-timeline/botImFailureText.ts`，46 行），区分登录失效、无会话权限、404（历史会话不存在 / 附件被移动或删除）、超时、网络不可达、5xx；`HostBotImPane.tsx` 历史加载与附件 Blob 读取两处接入。
- 新增 `botOptionFailureText.test.ts`（5 测 / 19 断言）与 `botImFailureText.test.ts`（5 测 / 11 断言），均先红后绿；`bun x tsc --noEmit` 通过。

### Changed

- Structure: `apps/server/internal/voice/hub.go` 636 → 222 行，拆出 `bridge.go`（438 行）：单会话语音媒体桥（`Bridge` 类型、客户端/上游生命周期、控制帧、handoff、关闭）独立成文件；新增未导出 `normalizeVoiceControlType()` 归一化 `voice.barge_in` / `voice.commit` / `voice.close` 双别名；包内导出符号集合不变（33 = 33，diff 0），新增 `bridge_control_test.go`（26 行，`TestNormalizeVoiceControlType`），`gofmt` / `go vet` / `go test ./internal/voice` 全绿。

### Docs

- 版本钉与 quickstart / self-hosting / demo / roadmap 示例、README 中英最新动态更新到 v0.2.65（21 个版本钉文件，`pubspec.yaml` 为 `0.2.65+59`）。

## [0.2.64] - 2026-12-20

Usability and structure batch: assistant pause/resume, delete and workspace-migration failures now explain the cause and next step in Chinese, bot runtime-sync helpers moved out of `bot_serve.go` without changing exported behavior, and the v0.2.63 CHANGELOG line-count typo (`workspace_cwd.go` baseline 650, not 652) is corrected.

### Usability

- 助手列表的暂停/恢复、删除、迁移工作区失败不再只拼接后端原始错误：新增 `botActionFailureText()`（`apps/web/src/features/plugin-host/widgets/botActionFailureText.ts`，58 行），区分 401 登录失效（重新登录）、403 无权限（确认维护权限 / 管理员）、404 助手不存在（刷新列表）、工作区不可用（重新选择工作区）、409 冲突（刷新）、助手忙碌（稍后重试）、429 频繁（稍等）、网络不可达/超时、5xx 服务暂时不可用，其他错误保留原文并给排查入口；`HostBotList.tsx` 的 `togglePause` / `removeBot` / `migrateWorkspace` 三处 catch 接入。
- 新增 `botActionFailureText.test.ts`（5 测 / 23 断言，先红后绿）；`bun x tsc --noEmit` 通过。

### Changed

- Structure: `apps/server/internal/channel/bot_serve.go` 647 → 445 行，拆出 `bot_runtime_sync.go`（212 行）：bot 运行时常驻刷新（`SyncBotRuntime`、`kickBotRuntimeSync`、`runBotRuntimeSync`、`syncBotServeRuntime`、`rememberBotBundle`、`cachedBotBundle`、`noteUserSpoke`、`patchBotServeEnv` 等）独立成文件；包内导出符号集合不变（108 = 108，缺失 0），新增 `bot_runtime_sync_test.go`（22 行，`TestBotRuntimeNeedsFullSyncEmptyAndUnrelated`），`gofmt` / `go vet` / `go test ./internal/channel` 全绿。

### Docs

- 修正 v0.2.63 CHANGELOG 中 `workspace_cwd.go` 基线行数笔误（650 → 529，原写 652）；版本钉与 quickstart / self-hosting / demo / roadmap 示例、README 中英最新动态更新到 v0.2.64（21 个版本钉文件，`pubspec.yaml` 为 `0.2.64+58`）。

## [0.2.63] - 2026-12-20

Usability, contributor and structure batch: merged external contribution PR #18 adding `--json` output to `scripts/smoke.sh` (documented with copy-paste examples), context-usage panel load failures now explain the cause and next step in Chinese, and workspace cwd search helpers moved out of `workspace_cwd.go` without changing exported behavior.

### Added

- `scripts/smoke.sh --json`（PR #18，外部贡献者 @chenxiaokeng666-prog，squash 合入 `fb653f1`）：stdout 只输出单个 JSON（`ok/pass/fail/skip/checks`），错误走 stderr，退出码语义不变；`scripts/check-smoke-defaults.sh` 新增 `--json` 结构与计数校验、以及默认文本模式未受影响的回归断言。

### Usability

- 「上下文用量」面板加载失败不再直接展示后端原始错误：新增 `contextUsageFailureText()`（`apps/web/src/features/plugin-host/widgets/contextUsageFailureText.ts`，29 行），区分 401 登录失效（重新登录）、403 无权限（确认会话归属与账号）、404 会话已不存在（重新打开会话）、网络不可达/超时、5xx 服务暂时不可用，其他错误保留原文并给排查入口；`HostContextUsage.tsx` catch 接入。
- 新增 `contextUsageFailureText.test.ts`（4 测 / 10 断言，先红后绿）；`bun x tsc --noEmit` 通过。
- `docs/self-hosting.md` / `docs/self-hosting.en.md` 补 `smoke.sh --json` 可复制示例（`scripts/smoke.sh --deploy-dir /opt/autoai-deploy --json | jq -e '.ok and .fail == 0'`）与字段/退出码说明。

### Changed

- Structure: `apps/server/internal/runtimepkg/workspace_cwd.go` 650 → 529 行，拆出 `workspace_cwd_search.go`（133 行）：工作目录文件名/内容搜索（`handleWorkspaceCwdSearch`、`filenameGlobPattern`、`cwdNameMatches`、`cwdContentMatches` 等）独立成文件；包内导出符号集合不变（19 = 19，缺失 0），新增 `workspace_cwd_search_test.go`（`TestFilenameGlobPatternEscapesGlobAndNonASCII`），`gofmt` / `go vet` / `go test ./internal/runtimepkg` 全绿。

### Docs

- 版本钉与 quickstart / self-hosting / demo / roadmap 示例、README 中英最新动态更新到 v0.2.63（21 个版本钉文件，`pubspec.yaml` 为 `0.2.63+57`）。

## [0.2.62] - 2026-12-20

Usability, test-stability and structure batch: plugin collection-list edits and the assistant workspace "add local / add cloud desktop" failures now explain the cause and next step in Chinese, a time-bomb test fixture was switched to relative time, and plugin-git sync/seed state moved out of `installed.go`.

### Fixed

- Web tests: `apps/web/src/features/plugin-host/botListApi.test.ts` 的 `formatBotWakeParts` 用例不再写死绝对未来时刻（`nextWakeAt`），改为相对当前时间的 `futureIso()`（默认 +45 分钟），避免该时刻过后测试自动变红。

### Usability

- 插件设置里的 managed-list 集合编辑器（`ManagedListEditor.tsx`）加载 / 保存 / 删除失败不再直接显示后端原文：新增 `managedListFailureText()`（`apps/web/src/features/plugin-center/managedListFailureText.ts`），按动作给出「加载条目失败：」「保存条目失败：」「删除条目失败：」前缀，并区分 401 登录失效、403 无权限、404 网关缺少接口（升级网关或重新部署）、409 数据冲突（刷新后重试）、429 过于频繁、网络不可达、5xx 暂时不可用、系统权限不足；加载失败块新增「重试加载」按钮，必填项校验仍按用户输入提示、不套用失败指引。
- 助手设置的「工作环境」里「添加本机」/「新建 Ubuntu 云桌面」失败不再只显示后端原文：新增 `hostWorkspaceAddFailureText()`（`apps/web/src/features/plugin-host/widgets/hostWorkspaceAddFailureText.ts`），按添加类型给出「添加本机失败：」「添加云桌面失败：」前缀，并区分 401/403/404/超时/网络/5xx/权限与兜底；`HostBotWorkspaceSection.tsx` 两处 catch 接入。
- 新增 `managedListFailureText.test.ts`（6 测 / 21 断言）与 `hostWorkspaceAddFailureText.test.ts`（5 测 / 16 断言），先红后绿；`bun x tsc --noEmit` 通过。

### Changed

- Structure: `apps/server/internal/plugingit/installed.go` 652 → 493 行，拆出 `installed_sync_state.go`（167 行）：`syncSet`（对齐集合指纹与失败重试）、`seedSet`（初始安装状态）及 `syncFingerprintPath` / `readSyncFingerprint` / `writeSyncFingerprint` 独立成文件；包内导出符号集合不变（85 = 85，缺失 0），`gofmt` / `go vet` / `go test ./internal/plugingit` 全绿。

### Docs

- 版本钉与 quickstart / self-hosting / demo / roadmap 示例、README 中英最新动态更新到 v0.2.62（21 个版本钉文件，`pubspec.yaml` 为 `0.2.62+56`）。

## [0.2.61] - 2026-12-20

Usability and structure batch: plugin-center workspace loading and assistant setting-item save/action/QR-poll/assistant-list failures now explain the cause and next step in Chinese with a retry action, and the assistant sleep staging helpers moved out of `life.go` without changing exported behavior.

### Usability

- 插件中心「工作环境」加载失败不再静默成空列表：新增 `workspaceLoadFailureText()`（`apps/web/src/features/plugin-center/workspaceLoadFailureText.ts`，30 行），区分 401 登录失效（重新登录）、403 无权限（确认账号是否被移除或联系管理员授权）、404 网关缺少接口（先升级网关或重新部署）、网络不可达（确认网关进程与网络后重试）、5xx 服务暂时不可用（稍后重试并查网关日志），其他错误保留原文并给排查入口；`WorkspaceManager.tsx` 新增 `loadError`/`reloadNonce` 状态，失败块（`role="alert"`）带「重试加载」按钮，重试成功后自动清除，加载中空态不再与错误叠加。
- 助手「设置项」保存 / 执行动作 / 刷新二维码状态 / 加载助手列表失败不再只显示后端原文：新增 `settingItemFailureText()`（`apps/web/src/features/plugin-center/settingItemFailureText.ts`，51 行），按动作给出「保存设置失败：」「执行操作失败：」「刷新二维码状态失败：」「加载助手列表失败：」前缀，并区分 401 登录失效、403 无权限（确认是否该助手维护者 / 联系管理员授权）、404 插件或设置项已不存在（刷新页面或重开设置）、429 操作过于频繁、网络不可达、5xx 服务暂时不可用、系统权限不足；未知错误保留原文并给排查入口。`SettingItem.tsx` 5 处 catch 全部接入。
- 新增 `workspaceLoadFailureText.test.ts`（4 测）与 `settingItemFailureText.test.ts`（5 测），共 9 个用例 / 42 次断言，先红后绿；`bun x tsc --noEmit` 通过。

### Changed

- Structure: `apps/server/internal/bots/life.go` 661 → 545 行，拆出 `life_sleep.go`（133 行）：`pendingSleep` 暂存结构、`Sleep` / `StageSleep` / `NextPark` / `ClearStagedSleep` 等暂存 sleep 相关逻辑独立成模块；`CommitSleep` 改为调用具名助手 `takePendingSleep()` 取出并删除暂存项（调用方仍持 `sleepMu`）。包内导出符号集合不变（133 = 133，缺失 0），新增 `life_sleep_test.go`（`TestTakePendingSleep`：命中取出并删除 / 缺失返回 ok=false / nil map 返回 ok=false），`gofmt` / `go vet` / `go test ./internal/bots` 全绿。

### Docs

- 版本钉与 quickstart / self-hosting / demo / roadmap 示例、README 中英最新动态更新到 v0.2.61（21 个版本钉文件，`pubspec.yaml` 为 `0.2.61+55`）；`helpDocsErrorText` 与 `sessionChangesErrorText` 的 404 文案不再写死旧版本号（改为「支持该接口的较新版本」）。

## [0.2.60] - 2026-12-20

Usability and structure batch: session-change and help panels now explain load failures in Chinese with a retry action, and session runtime helpers moved out of `session.go` without changing exported behavior.

### Usability

- 会话「变更」页签加载失败不再静默显示「没有改动」：新增 `sessionChangesErrorText()`（`apps/web/src/features/plugin-host/sessionChangesErrorText.ts`），区分 404 会话不存在或网关未升级、401 登录失效、403 无权限、429 请求过于频繁、5xx 查网关日志、网络不可达与未知错误保留原文；失败块带「重试」按钮，成功后自动清除，加载中空态不再与错误叠加。
- 帮助页签「已装插件」用法加载失败同样给出中文原因与下一步，并明确「平台文档（内置）仍可正常查看」，新增 `helpDocsErrorText()`（`apps/web/src/features/help/helpDocsErrorText.ts`）与重试按钮；两处共用 `.host-inline-error` / `.host-inline-error-btn` 样式。
- 两处各新增 4 个单测（共 34 次断言，先红后绿），`bun x tsc --noEmit` 通过。

### Changed

- Structure: `apps/server/internal/agentloop/session.go` 685 → 538 行，拆出 `session_runtime.go`（175 行）：运行时环境合并、运行时快照应用、技能名加载与工作区/记忆刷新独立成模块；新增具名助手 `runtimeSpecSkillNames()`（技能名投影，永不为 nil）与 `applyRuntimeEnvPatch()`（跳过模型记录键、空白值删除、原地修改）。包内导出符号集合不变（51 = 51，缺失 0），新增 `session_runtime_test.go`（先红后绿）。

### Docs

- 版本钉与 quickstart / self-hosting / demo / roadmap 示例、README 中英最新动态更新到 v0.2.60（21 个版本钉文件，`pubspec.yaml` 为 `0.2.60+54`）；云桌机群面板 404 文案不再写死版本号。
## [0.2.59] - 2026-12-20

Usability and structure batch: the desk fleet panel now explains load failures in Chinese with a retry action instead of silently showing an empty list, and host state-file handling moved into its own module without changing exported behavior.

### Usability

- 云桌物理机机群面板加载失败不再静默成「暂无远程 Worker」：新增 `deskFleetLoadErrorText()`（`apps/web/src/features/plugin-center/deskFleetLoadErrorText.ts`），区分 404 网关版本过旧（升级到 v0.2.59+ 后重试）、401/403 需重新登录或管理员权限、429 请求过于频繁、5xx 查网关日志、网络不可达与未知错误保留原文；`DeskFleetPanel` 错误块带「重试」按钮，成功刷新后自动清除。
- 新增 `deskFleetLoadErrorText.test.ts`（5 测、19 次断言，先红后绿）。

### Changed

- Structure: `apps/server/internal/linuxhost/host.go` 661 → 618 行，拆出 `host_state.go`（55 行）：读/写用户品类云桌状态文件与 `StateOf` 独立；新增 `normalizeHostStateFile()` 统一裁剪 `DeviceID`/`NodeID`/`Site`/`PublishHost` 首尾空白。包内导出符号集合不变（61 = 61，缺失 0），新增 `host_state_test.go`（2 测，先红后绿）。

### Docs

- 版本钉与 quickstart / self-hosting / demo / roadmap 示例、README 中英最新动态更新到 v0.2.59（21 个版本钉文件，`pubspec.yaml` 为 `0.2.59+53`）。

## [0.2.58] - 2026-12-20

Usability and structure batch: assistant plugin page load/delist failures now explain cause and next step in Chinese with a retry action, and browser CDP session/access helpers moved out of `browser_desktop.go`.

### Usability

- 助手「插件」页加载失败不再只显示后端原文：新增 `pluginSectionFailureText()`（`apps/web/src/features/plugin-center/pluginSectionFailureText.ts`），覆盖 401 登录失效（重新登录）/ 403 无权限（确认是否该助手维护者，联系管理员授权）/ 404 插件或仓库已不存在（刷新列表）/ 409 或已归档（刷新列表确认最新状态）/ 网络不可达（确认网络与网关后重试）/ 5xx 服务暂时不可用（稍后重试并查网关日志）；未知错误保留原文并给排查入口。
- 下架插件失败提示接入同一映射；加载失败的提示块新增「重试加载」按钮。
- 新增 `pluginSectionFailureText.test.ts`（4 测、15 次断言，先红后绿）。

### Changed

- Structure: `apps/server/internal/agentloop/tools/browser_desktop.go` 721 → 530 行，拆出 `browser_desktop_session.go`（214 行）：CDP 会话注册表、`cdpAccessFor()` 与浏览器会话键/清理逻辑独立成模块。
- 新增 `normalizeBrowserSessionID()` / `browserSessionPrefix()` 纯函数统一会话 id 归一化；包内导出符号集合不变（75 = 75，缺失 0），新增 `browser_desktop_session_test.go`（2 测，先红后绿）。

### Docs

- 版本钉与 quickstart / self-hosting / demo / roadmap 示例、README 中英最新动态更新到 v0.2.58（21 个版本钉文件，`pubspec.yaml` 为 `0.2.58+52`）。

## [0.2.57] - 2026-12-20

Usability and structure batch: feedback submit and recent-list failures now explain the cause and next step in Chinese, and assistant path helpers moved out of the kernel env file.

### Usability

- 「帮助 → 提交反馈」失败不再只弹英文原文：新增 `feedbackFailureText()`（`apps/web/src/features/help/feedbackFailureText.ts`，60 行），把 401（登录失效；已填写的标题和正文保留在页面上）/ 403（提交/查看权限，联系部署管理员）/ 404（网关不提供反馈接口，检查或升级部署）/ 429（提交过于频繁）/ 400/422（标题或正文不符合要求，按 200 / 20000 字上限精简）/ 网络（无法连接网关）/ 5xx（反馈服务暂时不可用，稍后重试并查网关日志 feedback 报错）翻成中文原因 + 下一步；未知错误保留原文并给排查入口。
- 「最近提交」列表加载失败不再静默吞掉：`HelpFeedbackForm.tsx` 显示 `feedbackFailureText('list', …)` 提示并提供「重试」按钮；提交 catch 同样接入该模块。
- 新增 `feedbackFailureText.test.ts`（5 测、41 次断言，先红后绿）。

### Changed

- Structure: `apps/server/internal/kernel/env.go` 638 → 564 行。助手路径与平台布尔键（`MemoryTemplate`、`MemoryRel`、`BotSkillsRel`、`BotAgentsRel`、`AssistantCWD`、`MemoryPath`、`BotIDFromMemoryPath`、`EnvFlag`）拆到 `env_paths.go`（101 行），新增 `normalizeBotID()` / `botWorkspaceRel()` 两个纯函数统一 id 归一化（空串、`.`/`..`、含 `/` 或 `` 一律视为非法）。导出符号集合不变（26 = 26，缺失 0）。新增 `env_paths_test.go`（4 测，先红后绿）。

### Docs

- 版本钉与 quickstart / self-hosting / demo / roadmap 示例、README 中英最新动态更新到 v0.2.57（21 个版本钉文件，`pubspec.yaml` 为 `0.2.57+51`）。
- 修正上一批报告口径：发布说明实测 **2384 字符 / 3726 字节**（原写 `2384 B`，单位有误，内容一致性结论不变）；pkg100v 验收日志自本批起固定输出 `SUMMARY failures=0 …` 汇总行。

## [0.2.56] - 2026-12-20

Usability and structure batch: merge/close merge-request failures now explain what to do next, agent loop text/usage helpers moved into their own file, and the open-source/compliance audit was rerun.

### Usability

- 「合并请求」页的「合并 / 关闭」失败不再只弹英文原文：新增 `mergeRequestActionFailureText()`（`apps/web/src/features/plugin-center/mergeRequestActionFailureText.ts`，49 行），把 401（登录失效，重新登录）/ 403（合并仅维护者可做、关闭需维护者或提交人）/ 404（可能已被合并、关闭或删除，刷新列表）/ 405 与冲突（让提交人先解决冲突）/ 网络（无法连接插件群组服务）/ 5xx（暂时不可用，稍后重试并查网关日志）翻成中文原因 + 下一步；未知错误保留原文并给排查入口。`MergeRequestsView.tsx` 的 `merge()` / `close()` catch 已接入。
- 新增 `mergeRequestActionFailureText.test.ts`（3 测、23 expect，先红后绿）。

### Changed

- Structure: `apps/server/internal/agentloop/loop.go` 702 → 600 行。纯文本 / 用量辅助函数（`envelopeWithoutImages`、`failedReasonText`、`isMaxTokensStop`、`assistantFinalText`、`firstNonEmpty`、`intFromUsage`）拆到 `loop_support.go`（113 行），并新增 `normalizeStopReason()` 统一 stopReason 判定；主循环与 Session 状态仍留在 `loop.go`。导出符号集合不变（52 = 52，缺失 0）。新增 `loop_support_test.go`（6 测，先红后绿）。

### Docs

- 版本钉与 quickstart / self-hosting / demo / roadmap 示例、README 中英最新动态更新到 v0.2.56；README 中英相对链接 91 个（含图片）0 缺失。
- 修正 `autobot-p57-report.md` 与 `autobot-p57-docker-report.md`：README 链接口径（审计 83 vs 独立解析 91，均 0 缺失）、Dependabot/traffic 403 归属 `c-audit.txt`、测试密钥字面量脱敏为 `<32 字符测试密钥>`。

## [0.2.55] - 2026-12-20

Usability, structure and open-source hygiene batch: plugin install/update/remove failures now say what to fix, the runner stream reader moved into its own file, and the repo gained a CODEOWNERS file.

### Usability

- 插件卡片「安装 / 更新 / 删除」失败不再只弹「操作失败：<原始英文>」：新增 `pluginActionFailureText()`（`apps/web/src/features/plugin-center/pluginActionFailureText.ts`，54 行），把商店 404（插件不存在）/ 409（已在当前助手安装）/ 登录失效 / 无权限 / 拉取插件仓库失败（DNS、连接拒绝、超时）/ 磁盘写入失败 / 网关 5xx / 无法连接网关等映射成中文「原因 + 下一步」（刷新商店、改点更新、重新登录、找管理员开权限、检查网关网络与 DNS、清理磁盘、查看网关日志）；未知错误保留原文并给排查入口。`usePluginActions()` 的 catch 统一接入（原 `userFacingError` 通用映射不再用于该路径）。
- 新增 `pluginActionFailureText.test.ts`（3 测、20 expect，先红后绿）。

### Changed

- Structure: `apps/server/internal/runner/process.go` 752 → 626 行。runner 子进程 stdout 的 ACP 帧解析、stderr 透传与读取失败归类拆到 `process_stream.go`（154 行），并把 stopReason / error message 判定收敛为 `acpStopReasonIsError()` 与 `acpErrorMessage()` 两个可单测的小函数；进程生命周期、写帧与 Close/kill 仍在 `process.go`。导出符号集合不变（20 = 20，缺失 0）。新增 `process_stream_test.go`（2 测，先红后绿）。

### Docs

- Open-source hygiene: 新增 `.github/CODEOWNERS`（默认评审人 `@songzhang-coder`）；`LICENSE` / `NOTICE` / `SECURITY.md` / `CONTRIBUTING.md` / `CODE_OF_CONDUCT.md` / issue 模板 / PR 模板 / `CHANGELOG` / third-party notices 审计均存在，README 中英相对链接 83 个 0 缺失。
- 版本钉与 self-hosting/quickstart/demo/roadmap 示例更新到 v0.2.55；README 中英最新动态更新到 v0.2.55（仅 Release 链接，不改动社区 issues）。
- 修正上一批报告口径：`autobot-p56-report.md` 补「P57 E1 修正」（pins 绿灯 17 条 PASS 行 / 门禁自报 18、新增助手仅 `findTerminalIndex` 与 `removeTerminalAt`、11:45–11:52 CI 排查新增的 3 个 `/tmp/p56-*` 已清理）。

## [0.2.54] - 2026-12-20

Usability and structure batch: plugin events that fail now explain what to do next, and the desktop terminal store was split into focused files.

### Usability

- 插件事件失败不再只弹英文原文：新增 `pluginEventErrorText()`（`apps/web/src/features/plugin-host/pluginEventErrorText.ts`，62 行），把「没有插件处理该事件 / 登录过期 / 无权限 / 与进行中的同名操作冲突 / 网关超时 / 连不上网关 / 目标插件已被卸载」等映射成中文原因与下一步（安装或启用插件、重新登录、确认网关进程与网络、稍后重试、查看网关日志）；未知英文原因保留原文并补排查建议，已是中文的消息原样返回。`emitFromUi()`（界面点击触发）与 `notifyEventFailed()`（后台订阅者失败）两条路径统一接入（`pluginEvents.ts` 2 处）。
- 新增 `pluginEventErrorText.test.ts`（5 测、17 expect，先红后绿）。

### Changed

- Structure: `apps/server/internal/desktop/terminals.go` 732 → 483 lines. 终端持久化（`terminalsFile` / `terminalStore` / load / save / 旧云终端行清理）与行查找/删除拆到 `terminal_store.go`（97 行，新增 `findTerminalIndex` / `removeTerminalAt`，`RenameTerminal` 与 `DeleteTerminal` 共用）；改名/删除/解绑与平台托管判定、令牌吊销拆到 `terminal_admin.go`（175 行）。导出方法签名不变，包内导出符号缺失 0（新增 2 个未导出助手）。新增 `terminal_store_test.go`（3 测，先红后绿）。
- 版本钉与 self-hosting/quickstart/demo/roadmap 示例更新到 v0.2.54（21 个版本钉文件 / 47 处）；README 中英最新动态更新到 v0.2.54（仅 Release 链接，不改动社区 issues）。
- 修正上一批报告口径：`autobot-p55-report.md` 的导出集合实测应为 17 → 19（新增 `ChatMessage` 与 `extractToolPreviewFromEvent`，缺失 0）。

## [0.2.53] - 2026-12-20

Usability and structure batch: creating a chat session now explains what to fix when it fails, and the transcript parser moved into two focused companion modules.

### Usability

- 新建会话失败不再只说「创建会话失败」：新增 `sessionCreateErrorText()`（`apps/web/src/features/plugin-host/sessionCreateErrorText.ts`，44 行），按已知原因给出中文下一步——登录过期（重新登录）/ 无权限 / 同名会话已存在 / 网关过旧（升级网关后重试）/ 超时 / 无法连接网关（确认网关进程与网络）/ 设备离线（「添加本机」里确认设备在线）；拿不到会话 ID 时提示先选工作环境；已是中文的消息保留原文。`HostChat.tsx` 的 `onEnsureSession` 失败分支与空会话 ID 分支统一走该函数（此前会被当成上传失败）。
- 新增 `sessionCreateErrorText.test.ts`（3 测、15 expect，先红后绿）。

### Changed

- Structure: `apps/web/src/features/chat/ws/ChatTranscriptParse.ts` 495 → 317 行；消息内容块读取抽到 `chatTranscriptBlocks.ts`（45 行），工具摘要/配对与下一轮预览抽到 `ChatTranscriptPreview.ts`（159 行）。原公开导出（`getMessageContentBlocks` / `buildToolPairMap` / `toolInputSummary` / `ToolPairMap` / `ContentBlock` 等）在两个新模块继续导出并由 `ChatTranscriptParse` 重导出，调用方与行为不变。新增 `ChatTranscriptPreview.test.ts`（8 测、94 expect 含参数化，先红后绿）。

### Docs

- 版本钉与 self-hosting/quickstart/demo/roadmap 示例更新到 v0.2.53（`git diff --numstat` 实测：47 处替换 / 21 个版本钉文件）；README 中英最新动态更新到 v0.2.53（仅 Release 链接，不改动社区 issues）。
- 修正 P54 文档口径差异：`chatStreamErrorText.ts` 43 行、`ChatTranscriptStore.ts` 422 行、版本钉 diff 22 个文件 / 51 处新增 / 47 处删除、`bash -n` 实测 32 个 `.sh`。

### Verified

- `gofmt -l` clean; `go vet` 0; `go test ./...` 36 ok / 10 no test files / 0 fail; `bun test` PASS（实测计数见发布报告）; `tsc --noEmit` 0; `build:web` OK; `bash -n` 全部 `.sh` clean; `check-docker-config.sh` fail=0; `check-smoke-defaults.sh` PASS; `check-version-pins.sh` PASS (0.2.53); five workflow YAML files valid.

## [0.2.52] - 2026-12-20

Usability and structure batch: chat (WebSocket) error frames now map to actionable Chinese next steps, and the transcript timeline builder moved into a tested companion module.

### Usability

- 聊天通道错误帧不再直接显示英文原文：新增 `chatStreamErrorText()`（`apps/web/src/features/plugin-host/chatStreamErrorText.ts`，43 行），把 `{error:true,message}` 里的 `session not found` / `session is not attached` / `linux host unavailable` / `unauthenticated` / `forbidden` / `plugin action runtime is not configured` / 超时 / 网络错误映射为中文原因与下一步，未知消息保留原文并补排查建议；`webHostRuntime.ts` 错误帧统一走该函数。
- 新增 `chatStreamErrorText.test.ts`（2 测、14 expect，先红后绿）。

### Changed

- Structure: `apps/web/src/features/chat/ws/ChatTranscriptStore.ts` 527 → 422 行；时间线展示 Agent 解析、事件比较与 main 时间线分块移到 `ChatTranscriptTimeline.ts`（162 行），新增纯函数 `resolveTranscriptDisplayAgent` / `compareTranscriptTimelineEvents` / `groupMainTimelineBlocks` / `buildMainTimelineBlocks`；`TranscriptTimelineEvent` 仍从原模块 re-export，行为与导出/签名不变。新增 `ChatTranscriptTimeline.test.ts`（3 测、16 expect，先红后绿）。

### Docs

- 版本钉与 self-hosting/quickstart/demo/roadmap 示例更新到 v0.2.52（实测 diff 口径：22 个文件 / 51 处新增 / 47 处删除，其中 21 个版本钉文件 + CHANGELOG.md）；README 中英最新动态更新到 v0.2.52（仅 Release 链接，不改动社区 issues）。

### Verified

- `gofmt -l` clean; `go vet` 0; `go test ./...` 36 ok / 10 no test files / 0 fail; `bun test` 551 pass / 9 skip / 0 fail (560 tests / 97 files / 1729 expect); `tsc --noEmit` 0; `build:web` OK; `bash -n` 32 files clean（`git ls-files '*.sh'` 实测）; `check-docker-config.sh` fail=0; `check-smoke-defaults.sh` PASS; `check-version-pins.sh` PASS (0.2.52); five workflow YAML files valid.

## [0.2.51] - 2026-12-20

Usability and structure batch: workspace (remote-control) failures now explain the next action in Chinese, and `agentloop/session.go` keeps its permission bookkeeping in a tested companion file.

### Usability

- 远控设置里的工作环境操作失败不再直接弹后端原文：新增 `workspaceFailureText(action, error)`（`apps/web/src/features/plugin-center/workspaceFailureText.ts`），覆盖「设备离线 / 设备已不在账号下 / 登录失效 / 无权限 / 系统权限不足 / 无法连接网关」并给出下一步；打开远控、启用桌面、更新 runtime、解绑、改名、添加本机、添加云桌面 7 处接线（toast 与行内错误一致）。
- 新增 `workspaceFailureText.test.ts`（2 测、12 expect，先红后绿）。

### Changed

- Structure: `apps/server/internal/agentloop/session.go` 770 → 685 行；权限挂起载荷的拷贝/排序/ID 枚举与权限应答处理移到 `session_permission.go`（127 行），新增纯函数 `clonePermissionData` / `pendingPermissionSnapshot` / `pendingPermissionIDs`（重放顺序按 requestId 稳定）。新增 `session_permission_test.go`（2 测，先红后绿）。导出方法与签名不变。

### Docs

- 版本钉与 self-hosting/quickstart/demo/roadmap 示例更新到 v0.2.51；README 中英最新动态更新到 v0.2.51（仅 Release 链接，不改动社区 issues）。

### Verified

- `gofmt -l` clean; `go vet` 0; `go test ./...` 36 ok / 10 no test files / 0 fail; `bun test` 546 pass / 9 skip / 0 fail (555 tests / 95 files / 1699 expect); `tsc --noEmit` 0; `build:web` OK (10.11s); `bash -n` 18 files clean; `check-docker-config.sh` fail=0; `check-smoke-defaults.sh` PASS; `check-version-pins.sh` PASS (0.2.51); five workflow YAML files valid.

## [0.2.50] - 2026-12-20

Usability and structure batch: plugin page failures now explain the next Git/settings action in Chinese with a settings retry button, and the assistant rail is split into a list body plus tested form/list models.

### Usability

- 插件「提交合并请求」失败不再只显示英文 Git 输出：新增 `mergeRequestFailureText()`（`apps/web/src/features/plugin-center/pluginFailureText.ts`），对「不是 Git 仓库 / 未配置可推送远端 / 推送鉴权失败 / 远端已有新提交」给出下一步中文指引，其它失败保留原因并提示检查网络、远端与权限；`MyPluginsView` 提交失败 toast 接入。
- 插件设置加载失败新增行内「重试加载」按钮，并把错误经 `settingsLoadFailureText()` 转成「插件设置加载失败：…；可点击『重试加载』重新读取…」，`SettingsView` 接入。
- 新增 `pluginFailureText.test.ts`（2 测、8 expect，先红后绿）。

### Changed

- Structure: `apps/web/src/features/plugin-host/widgets/HostBotList.tsx` 831 → 791 lines. 助手左栏列表体拆到 `HostBotListBody.tsx`（76 行）；显示条件抽到 `hostBotListModel.ts`（9 行，+13 行测试）；列表项 ↔ 表单值 ↔ 创建/更新载荷与校验/错误文案抽到 `hostBotSettingsForm.ts`（112 行，+49 行测试）。导出 `useHostBotList`、`HOST_BOT_DRAWER_ID` 与类型签名不变。

### Docs

- 版本钉与 self-hosting/quickstart/demo/roadmap 示例更新到 v0.2.50；README 中英最新动态更新到 v0.2.50（仅 Release 链接，不改动社区 issues）。

### Verified

- `gofmt -l` clean; `go vet` 0; `go test ./...` all pass; `bun test` all pass (544 pass / 9 skip / 0 fail); `tsc --noEmit` 0; `build:web` OK; `bash -n` clean; `check-docker-config.sh` fail=0; `check-smoke-defaults.sh` PASS; `check-version-pins.sh` PASS (0.2.50); five workflow YAML files valid.

## [0.2.49] - 2026-12-20

Usability and structure batch: model settings now show a three-step first-use guide and a retry action when loading fails, and `ChatSession` keeps its scroll timeline behavior in focused model files.

### Usability

- 模型设置首次上手：新增 `ModelSettingsOnboarding`（`apps/web/src/features/llm-config/modelSettingsOnboarding.tsx`），在还没有保存服务商时展示三步指引——添加服务商并填 Base URL/模型名/API Key、保存后「测试连通性」再「设为默认」、回会话发消息验证且密钥只保存在网关服务端。新增 `modelSettingsOnboarding.test.ts`（1 测，6 expect）。
- 模型设置加载失败可直接重试：错误区新增「重试加载」按钮（表单打开或加载中不显示），点击重新拉取服务商与状态；文案仍使用原有 `modelSettingsErrorMessage` 中文映射。

### Changed

- Structure: `apps/web/src/features/chat/session/ChatSession.ts` 917 → 850 lines. 滚动策略拆到 `chatSessionScroll.ts`（88 行：贴底/强制滚底/上翻历史锚点与 `ChatSessionScroller`）；后端 units 时间线组装拆到 `chatSessionTimelineModel.ts`（30 行）；新增 `chatSessionScroll.test.ts`（28 行，3 测）与 `chatSessionTimelineModel.test.ts`（29 行，2 测）。`ChatSession` 导出与公开方法签名不变。

### Docs

- 版本钉与 self-hosting/quickstart/demo/roadmap 示例更新到 v0.2.49。

### Verified

- `gofmt -l` clean; `go vet` 0; `go test ./...` all pass; `bun test` all pass (539 pass / 9 skip / 0 fail); `tsc --noEmit` 0; `build:web` OK; `bash -n` clean; `check-docker-config.sh` fail=0; `check-smoke-defaults.sh` PASS; `check-version-pins.sh` PASS (0.2.49); five workflow YAML files valid.

## [0.2.48] - 2026-12-20

Usability and structure batch: the archived-sessions box now explains its empty state and failed restores become inline retry hints, and the assistant settings modal is split into focused profile/workspace/avatar/search files without changing exports.

### Usability

- 已归档会话空态可发现：左栏「已归档」按钮在空列表时不再禁用，点击可打开归档箱并显示说明「暂无已归档会话：在聊天输入框旁点击『归档』后，会话会出现在这里，可随时恢复。」，按钮辅助文案也说明可点击查看。
- 恢复失败可就地重试：归档箱某条恢复失败时保留该条记录，行内展示完整失败原因与「可点击『重试』再次恢复。」，按钮文案切换为「重试」；成功后再移出列表。新增 `archivedSessionsEmptyHint()`、`archivedRestoreButtonLabel()`、`archivedRestoreFailureText()`（`hostSessionArchiveModel.ts`）与空态/失败重试单测（`hostSessionArchiveModel.test.ts`、`HostSessionArchiveControls.test.ts`）。

### Changed

- Structure: `apps/web/src/features/plugin-host/widgets/HostBotSettingsModal.tsx` 921 → 574 lines. 资料分区拆到 `HostBotProfileSection.tsx`（156 行）；工作环境分区与弹窗内添加本机/云桌面拆到 `HostBotWorkspaceSection.tsx`（215 行）；头像与图片读取拆到 `HostBotAvatar.tsx`（44 行，原路径继续 re-export `HostBotAvatar`）；搜索状态/快捷键拆到 `useBotSettingsSearch.ts`（53 行）与纯函数 `botSettingsSearchModel.ts`（25 行）；新增 `botSettingsSearchModel.test.ts`（30 行，3 测）。`HostBotWorkspaceOption` 原路径继续 re-export，其余导出符号与签名不变。

### Docs

- 版本钉与 self-hosting/quickstart/demo/roadmap 示例更新到 v0.2.48。

### Verified

- `gofmt -l` clean; `go vet` 0; `go test ./...` all pass; `bun test` all pass (533 pass / 9 skip / 0 fail); `tsc --noEmit` 0; `build:web` OK; `bash -n` clean; `check-docker-config.sh` fail=0; `check-smoke-defaults.sh` PASS; `check-version-pins.sh` PASS (0.2.48); five workflow YAML files valid.

## [0.2.47] - 2026-12-20

Usability and structure batch: remaining raw English HTTP/status errors in host panels now become actionable Chinese, desk node statuses are localized, and `AutoAIHostApp.tsx` is split into focused plugin-column component/hooks with pure model tests.

### Usability

- 失败响应统一中文：新增 `responseErrorText()`（`apps/web/src/shared/api.ts`）读取响应信封 message 并走 `apiErrorMessage` 映射，非 JSON 响应（HTML 错误页等）按 HTTP 状态给可操作中文；`apiErrorMessage` 兜底不再拼接英文 `statusText`（如 `Bad Request` / `Internal Server Error`），改为提示确认输入、重试或查看网关日志。`DeskFleetPanel` 的请求失败与操作提示改走 `responseErrorText` / `userFacingError`，`DirPickerDialog` 与 `usePluginActions` 的失败文案改走 `userFacingError`。
- 云桌物理机机群面板节点状态本地化：新增 `deskNodeStatusLabel()`（`apps/web/src/features/plugin-center/deskFleetModel.ts`），`ready`→「就绪」、`draining`→「排水迁移中」、`offline`→「离线」、`retired`→「已退役」，未知状态原样保留、空值显示「未知状态」；面板不再直接展示英文状态值。
- 新增 5 个单测：`apiResponseError.test.ts`（3 测：JSON 403、HTML 502、纯文本 400 不外泄英文）与 `deskFleetModel.test.ts`（2 测）。

### Changed

- Structure: `apps/web/src/features/plugin-host/AutoAIHostApp.tsx` 1384 → 1125 lines. 右侧插件列拆到 `HostPluginColumn.tsx`（222 行）；缩略窗/图标/跨助手常驻页签纯函数拆到 `hostPluginColumnModel.ts`（51 行）；插件列状态 hook 拆到 `useHostPluginTabs.ts`（92 行）；助手列表/唤醒状态 hook 拆到 `useHostBotsState.ts`（157 行）；新增 `hostPluginColumnModel.test.ts`（72 行，5 测）。导出符号 `AutoAIHostApp` 不变。

### Docs

- 版本钉与 self-hosting/quickstart/demo/roadmap 示例更新到 v0.2.47。

### Verified

- `gofmt -l` clean; `go vet` 0; `go test ./...` all pass; `bun test` all pass (528 pass / 9 skip / 0 fail); `tsc --noEmit` 0; `build:web` OK; `bash -n` clean; `check-docker-config.sh` fail=0; `check-smoke-defaults.sh` PASS; `check-version-pins.sh` PASS (0.2.47); five workflow YAML files valid.

## [0.2.46] - 2026-12-20

Usability and structure batch: session archive and restore now have reachable host UI entry points with actionable error messages and sidebar restore, and the voice realtime upstream file is split into focused event/tool files.

### Usability

- 会话归档/恢复闭环：新增聊天 composer「归档」按钮（`HostSessionArchiveButton`）与左栏「已归档」恢复弹层（`HostArchivedSessionsButton`），真实调用 `sessionListApi.archiveSession/restoreSession`，失败经 `sessionArchiveError` 展示可操作中文；归档项持久化在本地归档列表，恢复成功后移出。新增 `sessionArchiveStore.ts`（122 行）、`hostSessionArchiveModel.ts`（68 行）、`HostSessionArchiveControls.tsx`（143 行）及 8 个单测/组件测试；修正 `sessionListApi.ts` 归档注释与真实入口一致。

### Changed

- Structure: `apps/server/internal/voice/upstream.go` 756 → 485 lines. 事件循环与上游事件处理拆到 `upstream_events.go`（250 行）；工具 schema 与 `realtimeToolsPayload()` 拆到 `upstream_tools.go`（39 行）；新增 `upstream_tools_test.go`（21 行）。5 个导出符号（`Upstream`、`UpstreamCallbacks`、`ImageSession`、`ErrDuplexBusy`、`OpenUpstream`）不变。

### Docs

- 版本钉与 self-hosting/quickstart/demo/roadmap 示例更新到 v0.2.46。

### Verified

- `gofmt -l` clean; `go vet` 0; `go test ./...` all pass; `bun test` all pass; `tsc --noEmit` 0; `build:web` OK; `bash -n` clean; `check-docker-config.sh` fail=0; `check-smoke-defaults.sh` PASS; `check-version-pins.sh` PASS (0.2.46); five workflow YAML files valid.

## [0.2.45] - 2026-12-20

Usability and structure batch: session archive and restore failures now explain HTTP errors and raw server messages in actionable Chinese, and the compaction engine is split into focused budget/tool-result/restore files.

### Usability

- 会话列表归档/恢复失败不再直接显示 `归档会话失败: Internal Server Error` 或 `恢复会话失败: 404`：新增 `sessionArchiveError()`（`apps/web/src/features/chat/sessionArchiveError.ts`，16 行）统一走 `apiErrorMessage` 生成可操作中文，`sessionListApi.ts` 两处失败路径读取响应信封 message 后接入；新增 4 个单测（`sessionArchiveError.test.ts`，42 行）。

### Changed

- Structure: `apps/server/internal/agentloop/compact.go` 761 → 397 lines. 工具结果预算/微压缩拆到 `compact_micro.go`（187 行）；压缩后恢复（读文件、技能账本、env 辅助）拆到 `compact_restore.go`（203 行）；提取 `truncateToolResultText()` 统一超预算截断并补 `compact_micro_test.go`（31 行）。导出符号（`ClampToCompactCeiling`）不变。

### Docs

- 版本钉与 self-hosting/quickstart/demo/roadmap 示例更新到 v0.2.45。

### Verified

- `gofmt -l` clean; `go vet` 0; `go test ./...` all pass; `bun test` all pass; `tsc --noEmit` 0; `build:web` OK; `bash -n` clean; `check-docker-config.sh` fail=0; `check-smoke-defaults.sh` PASS; `check-version-pins.sh` PASS (0.2.45); five workflow YAML files valid.

## [0.2.44] - 2026-12-20

Usability and structure batch: attachment upload failures now explain oversized files and raw server messages in actionable Chinese, and the bot IM projection code is split out of the oversized store file.

### Usability

- 宿主面板附件上传失败不再直接显示 `upload failed: 413` 或后端英文原文：新增 `uploadErrorText()`（17 行）统一翻译 HTTP 状态与信封 message，HTTP 413 / `http: request body too large` 提示「上传内容过大，请压缩文件、减少附件数量后重试。」，并保留批量上传已成功的文件数。新增 4 个单测（27 行），`shared/api` 错误映射补 2 条断言；`HostChat` 附件上传经 `uploadWorkspaceFiles` 接入。

### Changed

- Structure: `apps/server/internal/common/store/bot_im.go` 728 → 340 lines. IM 投影（`ProjectBotIm`/`ProjectBotImForSync` 及项目函数）拆到 `bot_im_project.go`（398 行）；`botImEventType` 收敛历史迁移与实时投影两处重复的事件类型取值，并补 `ProjectBotIm`/`ProjectBotImForSync` 测试（`bot_im_project_test.go` 57 行）。4 个导出符号（`BotImMessage`、`BotImPage`、`ProjectBotIm`、`ProjectBotImForSync`）不变。

### Docs

- 版本钉与 self-hosting/quickstart/demo/roadmap 示例更新到 v0.2.44。

### Verified

- `gofmt -l` clean; `go vet` 0; `go test ./...` all pass; `bun test` all pass; `tsc --noEmit` 0; `build:web` OK; `bash -n` clean; `check-docker-config.sh` fail=0; `check-smoke-defaults.sh` PASS; `check-version-pins.sh` PASS (0.2.44); five workflow YAML files valid.

## [0.2.43] - 2026-12-20

Usability and structure batch: host panel upload/delete failures now explain network problems in Chinese instead of showing raw `Failed to fetch`, and the oversized bot store is split by responsibility.

### Usability

- 宿主面板的上传附件、删除唤醒、删除周期失败时统一用 `hostActionError()` 输出「动作：可操作中文原因」。断网或网关重启时提示「无法连接网关：请确认网关进程在运行、网络可达，然后重试。」，不再把 `上传失败: TypeError: Failed to fetch` 直接丢给用户（4 个新单测；4 处调用点接入：上传 2 处、删除唤醒 1 处、删除周期 1 处，共 3 类动作）。

### Changed

- Structure: `apps/server/internal/common/store/bots.go` 748 → 436 lines. 插槽工具拆到 `bots_slots.go`（83 行），唤醒/工作钟拆到 `bots_wake.go`（240 行）；`ParseChannelSlots` 与 `EncodeChannelSlots` 重复的清洗规则收敛为 `normalizeChannelSlots`（表驱动测试），54 个导出符号不变。

### Docs

- 版本钉与 self-hosting/quickstart/demo/roadmap 示例更新到 v0.2.43。

### Verified

- `gofmt -l` clean; `go vet` 0; `go test ./...` all pass; `bun test` all pass; `tsc --noEmit` 0; `build:web` OK; `bash -n` clean; `check-docker-config.sh` fail=0; `check-smoke-defaults.sh` PASS; `check-version-pins.sh` PASS (0.2.43); five workflow YAML files valid.

## [0.2.42] - 2026-12-20

Usability and structure batch: chat action failures explain network problems in Chinese instead of showing `TypeError: Failed to fetch`, and the oversized user-device file is split by responsibility.

### Added

- Usability: 会话撤回、历史加载、工具详情、历史回放失败时统一用 `chatActionError()` 输出「动作：可操作中文原因」。断网或网关重启时提示「无法连接网关：请确认网关进程在运行、网络可达，然后重试。」，不再把英文 `TypeError: Failed to fetch` 直接抛给用户（4 个新单测；`ChatSession` 5 处调用点）。

### Changed

- Structure: `apps/server/internal/desktop/user_devices.go` 798 → 303 lines. 按职责拆为 `user_devices_claim.go`（258 行）、`user_devices_platform.go`（221 行）、`user_devices_install.go`（44 行）；`EnsurePlatformLinuxDevice` 两段重复的「设备优先、票回退」查询收敛为 `findPlatformDevice`（表驱动测试），导出符号 18 个不变。

### Docs

- Version pins and self-hosting/quickstart/demo examples move to v0.2.42.

### Verified

- `gofmt -l` clean; `go vet` 0; `go test ./...` all pass; `bun test` all pass; `tsc --noEmit` 0; `build:web` OK; `bash -n` clean; `check-docker-config.sh` fail=0; `check-smoke-defaults.sh` PASS; `check-version-pins.sh` PASS (0.2.42); five workflow YAML files valid.

## [0.2.41] - 2026-12-20

Usability and structure batch: a gateway that cannot be reached now says so in the onboarding card instead of hanging on “正在读取模型状态…”, the ACP tool-progress helpers leave the oversized usage file, and the v0.2.40 line count in the docs is corrected.

### Added

- Usability: first-run onboarding step 1 (配置模型) now distinguishes “still reading” from “read failed”. When `/api/llm/status` cannot be loaded (gateway down, network unreachable, expired session) the card shows “无法读取模型状态：请确认网关进程在运行、网络可达，再点「重试」” plus a 重试 button, and keeps the last successful conclusion instead of flickering; the configured state now says whether it came from 设置页 or 环境变量 (`modelStatusStepText`, 4 new unit tests wired into `OnboardingCard`).

### Changed

- Structure: `apps/server/internal/channel/acp_usage.go` 749 → 438 lines. The ACP tool-progress group (`acpActiveTool`, start/progress/finish, progress ticker, snapshot helpers) moved to `acp_tool_progress.go` (323 lines) with exported behavior unchanged, and the two inline elapsed-second clamps were folded into `acpToolElapsedSecondsSince` (zero start / clock skew → 0), covered by `acp_tool_progress_test.go`.
- Docs: version pins and self-hosting/quickstart/demo examples move to `v0.2.41`.

### Fixed

- Docs: the v0.2.40 changelog, release notes and GitHub Release body said `AutoAIHostApp.tsx` went 1587 → 1386 (−201); the measured value from `git show HEAD~1:… | wc -l` vs `git show HEAD:… | wc -l` is 1587 → 1381 (−206). Corrected in the repo changelog, both local reports, the release notes, and the published v0.2.40 Release body.

### Verified

- `gofmt -l` clean; `go test ./...` all packages pass; `bun test` all pass; `tsc --noEmit` 0; `build:web` OK; `bash -n` clean; `check-docker-config.sh` fail=0; `check-smoke-defaults.sh` PASS; `check-version-pins.sh` PASS (0.2.41); five workflow YAML files valid.

## [0.2.40] - 2026-12-20

Usability and structure batch: model settings failures now explain network/login problems instead of showing raw fetch errors, and the host window-global bridge moves out of the oversized host app.

### Added

- Usability: Model settings (load / save / set-default / delete / connectivity test) now maps network failures to “无法连接网关：请确认网关进程在运行、网络可达，然后重试。” and expired sessions to “登录状态已失效，请刷新页面重新登录” instead of showing raw `Failed to fetch`; readable server validation messages stay untouched (`modelSettingsErrorMessage`, 4 new unit tests, wired into `ModelSettingsPanel`).

### Changed

- Structure: `apps/web/src/features/plugin-host/AutoAIHostApp.tsx` 1587 → 1381 lines. The `window.autoai*` login/chat/permission/session-env bridges moved to `hostWindowBindings.ts` (309 lines: `installHostWindowBridge`, `installHostPermissionBridge`, `installHostSessionMetaBridge`) with cleanup on unmount; exported component and wire behavior unchanged, guarded by `hostWindowBindings.test.ts` (6 tests).
- Docs: version pins and self-hosting/quickstart/demo examples move to `v0.2.40`.

### Verified

- `gofmt -l` clean; `go test ./...` all packages pass; `bun test` all pass; `tsc --noEmit` 0; `build:web` OK; `bash -n` clean; `check-docker-config.sh` fail=0; `check-smoke-defaults.sh` PASS; `check-version-pins.sh` PASS (0.2.40); five workflow YAML files valid.

## [0.2.39] - 2026-12-20

Onboarding and structure batch: the add-local-machine guide now explains failed online probes and clipboard failures instead of going quiet, and the ACP timeline helpers leave the oversized stdout dispatcher.

### Added

- Usability: when the “添加本机” online probe times out, the guide now lists ordered checks (install command completed, gateway address/port reachable from that machine, latest one-time token used) and keeps the “重新检测” action; stopping the probe explains how to resume or continue to create the assistant (`apps/web/src/features/llm-config/onboardingHints.ts`, 4 unit tests, wired into `OnboardingCard`).
- Usability: copying an install command now reports success or failure per platform; on failure it tells the user to select the command manually and explains that browsers only allow clipboard writes on HTTPS/localhost.

### Changed

- Structure: `apps/server/internal/channel/stdout_dispatch.go` 788 → 511 lines. ACP transcript/index helpers moved to `acp_transcript.go` (294 lines) and both user-prompt and held-assistant envelopes now share `acpTranscriptItemData`; exported symbols and wire behavior unchanged, guarded by `acp_transcript_test.go` (2 tests).
- Docs: version pins and self-hosting/quickstart/demo examples move to `v0.2.39`.

### Verified

- `gofmt -l` clean; `go test ./...` all packages pass; `bun test` all pass; `tsc --noEmit` 0; `build:web` OK; `bash -n` clean; `check-docker-config.sh` fail=0; `check-smoke-defaults.sh` PASS; `check-version-pins.sh` PASS (0.2.39); five workflow YAML files valid.

## [0.2.38] - 2026-12-20

Usability and structure batch: connectivity-test failures now explain what to fix, the assistant settings dialog sheds its duplicated channel/wake slot sections, and safe patch dependency upgrades land.

### Added

- Usability: model provider connectivity-test failures now show an actionable next-step hint under the raw provider error — 401/403 → API key and model permissions; 404 → Base URL `/v1` path and model name; 429 → retry/quota; DNS / connection refused / timeout / TLS / model-not-found each get targeted guidance, with a generic Base URL + API key + model checklist fallback (`apps/web/src/features/llm-config/probeResultHint.ts`, 7 unit tests, wired into `ModelSettingsPanel`).
- Docs: `docs/faq.md` (zh/en) adds “测试连通性失败了，先改哪里” / “The connectivity test failed — what should I check first?”.

### Changed

- Structure: `apps/web/src/features/plugin-host/widgets/HostBotSettingsModal.tsx` 984 → 921 lines. The duplicated channel/wake slot multi-select sections moved to `HostBotSlotSection.tsx` (98 lines, `kind`-driven copy); the modal now keeps two calls, exported surface unchanged. Guarded by `hostBotSlotSection.test.ts` (2 tests).
- Deps: `apps/web` `marked` `^18.4.1` → `^18.4.2`, `react-router-dom` `7.18.7` → `7.18.8` (patch upgrades, `bun test` + `tsc` green). Vite 8 / `@vitejs/plugin-react` 6 majors and the `@vscode/codicons` prerelease are intentionally not taken in this batch.
- Docs: version pins and self-hosting/quickstart/demo examples move to `v0.2.38`.

### Verified

- `gofmt -l` clean; `go test ./...` all packages pass; `bun test` all pass; `tsc --noEmit` 0; `build:web` OK; `bash -n` clean; `check-docker-config.sh` fail=0; `check-smoke-defaults.sh` PASS; `check-version-pins.sh` PASS (0.2.38); five workflow YAML files valid.


## [0.2.37] - 2026-12-20

Version-pin hygiene and usability batch: a new gate stops release version pins from drifting (the P38 verification caught two stale pins), the first-run guide points at the model settings page, the FAQ now describes the bundled runtime correctly, and the largest web file gets smaller again.

### Added

- Gate: `scripts/check-version-pins.sh` (also wired into `.github/workflows/ci.yml` and `docs/release-checklist.md`). It asserts the `@auto-ai/agent-linux-x64` optional dependency equals `packages/agent-linux-x64/package.json`, all six `package.json` versions agree, `bun.lock` workspace/optional versions agree, Cargo.toml/Cargo.lock `autoai-runtime` agree, `pubspec.yaml` is `X.Y.Z+N`, desk-worker `workerVersion` agrees, `Dockerfile ARG RUNTIME_VERSION` and the compose default agree, and the previous release number only survives in test fixtures.
- Fix: `packages/agent/package.json` optional dependency and `bun.lock` were left at `0.2.35` (P38 verification FAIL #7); they now track the release version. Stale `Dockerfile`/`docker-compose.yml` defaults (`0.2.26`) are fixed too and covered by the new gate.

### Changed

- Usability: `scripts/quickstart.sh` step 2 now opens `http://127.0.0.1:<port>/settings/models` and says model changes take effect immediately (no gateway restart); editing `.env` is presented as the alternative that does need a restart. Covered by a unit test.
- Usability: `docs/faq.md` (zh/en) no longer claims the image lacks the runtime binary — it documents the bundled `linux/amd64` + `linux/arm64` runtime and that `/api/runtime/version` answers right after `docker run`. Covered by a unit test.
- Structure: `apps/web/src/features/plugin-host/AutoAIHostApp.tsx` 1695 → 1587 lines. The chat-column composer (status banner, wake panel, meta ring buttons, input) moved to `HostComposerArea.tsx` (151 lines); the owner/task/wake/migration derivation moved to `hostComposerAreaModel.ts` (39 lines) with `hostComposerAreaModel.test.ts` (4 tests). Exported surface of `AutoAIHostApp.tsx` unchanged (only `AutoAIHostApp`).
- Deps: `apps/server` `go mod tidy` dropped stale `go.sum` leftovers (`go.yaml.in/yaml/v3 v3.0.5`, `golang.org/x/text v0.43.0`); `go.mod` unchanged, `go build ./...` OK. `bun outdated` is empty.
- Docs: version pins and self-hosting/quickstart/demo examples move to `v0.2.37`.

### Verified

- `gofmt -l` clean; `go test ./...` all packages pass; `bun test` all pass; `tsc --noEmit` 0; `build:web` OK; `bash -n` clean; `check-docker-config.sh` fail=0; `check-smoke-defaults.sh` PASS; `check-version-pins.sh` PASS; five workflow YAML files valid.

## [0.2.36] - 2026-12-19

Usability and structure batch: the web client now turns execution-end, workspace and plugin runtime errors into next-step Chinese guidance, login pages explain which sign-in methods are configured, and the largest web file is split by responsibility.

### Added

- Web: `API_ERROR_HINTS` now maps `session is not attached`, `linux host unavailable`, `plugin action runtime is not configured` and `invalid token` to actionable Chinese (open "添加本机" / confirm the device is online / enable the plugin / sign in again). Unit tests cover all four.
- Web: `loginMethodsHint()` (`widgets/loginPageModel.ts`) explains the configured sign-in methods, the local development login, and — when nothing is configured — exactly which environment variables to set and to restart the gateway. Covered by 3 unit tests.

### Changed

- Structure: `apps/web/src/features/plugin-host/AutoAIHostApp.tsx` 1886 → 1695 lines. The per-tab plugin pane render moved to `HostPluginPane.tsx` (208 lines); session-owner / migration helpers moved to `hostSessionOwner.ts` (62 lines) with `hostSessionOwner.test.ts` (5 tests) and are now used by both the host app and the pane. Exported surface of `AutoAIHostApp.tsx` unchanged (only `AutoAIHostApp`).
- Docs: version pins and self-hosting/quickstart/demo examples move to `v0.2.36`.

### Verified

- `gofmt -l` clean; `go test ./...` 46 packages (36 ok + 10 no-test, 0 FAIL); `bun test` all pass; `tsc --noEmit` 0; `build:web` OK; `bash -n` clean; `check-docker-config.sh` fail=0; `check-smoke-defaults.sh` PASS; five workflow YAML files valid.

## [0.2.35] - 2026-12-19

Usability and structure batch: runtime artifact checks now explain auth failures and old gateways instead of a generic "cannot confirm" message; the terminal view/label helpers are split out with unit tests.

### Added

- Web: `runtimeArtifactReadinessText()` now turns `HTTP 401`/`HTTP 403` into a re-login/permission hint and `HTTP 404` into "gateway is too old for artifact status" guidance that still includes `bun run build:runtime` and the Release fallback. Tests cover both branches.

### Changed

- Structure: `apps/server/internal/desktop/terminals.go` 818 → 732 lines; terminal view/label helpers (`TerminalLabel`, `viewOf`, `clientDisplayLabel`, `isAutoTerminalName`) moved to `terminal_view.go` (92 lines) with `terminal_view_test.go` (88 lines). Behavior unchanged.
- Docs: version pins and self-hosting/quickstart/demo examples move to `v0.2.35`.

### Verified

- `gofmt -l` clean; `go test ./...` 46 packages (36 ok + 10 no-test, 0 FAIL); `bun test` all pass; `tsc --noEmit` 0; `build:web` OK; `bash -n` clean; `check-docker-config.sh` fail=0; `check-smoke-defaults.sh` PASS; five workflow YAML files valid.
## [0.2.34] - 2026-12-19

Hotfix release: the gateway no longer exposes the build-time placeholder `dev` as `gatewayVersion`, so a normal Release deployment stops telling users that the runtime artifact version mismatches the gateway.

### Fixed

- Gateway: `desktop.Module.SetBuildVersion()` now runs values through `normalizeBuildVersion()` — trims whitespace, drops a leading `v`/`V`, and treats placeholder values (`dev`, `unknown`, `0.0.0-dev`, `0.0.0`, case-insensitive) as empty. CI-built server assets do not inject `-X main.version`, so their binary version is `dev`; exposing that value made `GET /api/runtime/version` return `gatewayVersion: "dev"` and made `runtimeArtifactVersionNotice()` warn about a runtime/gateway mismatch on every Release deployment. Such builds now omit `gatewayVersion` entirely.
- Tests: `TestSetBuildVersionIgnoresPlaceholderAndStripsVPrefix` covers `dev`/`DEV`/`unknown`/`0.0.0-dev` collapsing to empty, `v0.2.33` → `0.2.33`, whitespace trimming, and the `/api/runtime/version` response of a `dev` build containing no `gatewayVersion`.

### Changed

- Docs: version pins and self-hosting/quickstart/demo examples move to `v0.2.34`.

### Verified

- `gofmt -l` clean; `go test ./...` 46 packages (36 ok + 10 no-test, 0 FAIL); `bun test` 450 pass / 9 skip / 0 fail; `tsc --noEmit` 0; `build:web` OK; `bash -n` clean; `check-docker-config.sh` fail=0; `check-smoke-defaults.sh` PASS; five workflow YAML files valid.
## [0.2.33] - 2026-12-19

Usability, structure and dependency batch: the gateway now reports its own build version on `/api/runtime/version`, so the web UI can warn when an installed runtime artifact is older than the gateway; the channel host-RPC file is split into a tested session/push module; and a patch-level YAML dependency bump.

### Added

- Gateway: `desktop.Module.SetBuildVersion()` is wired from `main` so `GET /api/runtime/version` returns `gatewayVersion` alongside the artifact `version` (blank build versions are ignored, values are trimmed). Tests: `TestHandleRuntimeVersionIncludesGatewayVersion`, `TestSetBuildVersionTrimsAndSkipsBlank`.
- Web: `runtimeArtifactVersionNotice()` compares the runtime artifact version with the gateway version and, when they differ, emits `注意：runtime 制品版本 X 与网关版本 Y 不一致，升级后请重新部署该平台的 runtime 制品（bun run build:runtime，或从 GitHub Release 下载并校验 SHA256），否则新会话仍会跑旧 runtime。`; the readiness text appends it so a stale artifact no longer silently runs old runtimes after an upgrade. Tests cover mismatch, match, unknown gateway and the readiness text.
- Tests: `apps/server/internal/channel/host_rpc_session_test.go` covers `pluginCallPayload` — identity fields, trimmed `toolType`, progress `chunk` with empty fields omitted, and result `error`.

### Changed

- Structure: `apps/server/internal/channel/host_rpc.go` (823 → 443 lines) moved session operations and plugin/session push handlers (`session/list/wake` tool adapters, long-task creation, channel/plugin push, `pluginCallPayload`) into `host_rpc_session.go` (401 lines); behavior unchanged.
- Dependencies: `go.yaml.in/yaml/v3` `v3.0.5` → `v3.0.6` (patch-level; test-only modules and minor bumps deferred and recorded). No open issues/PRs; Dependabot alerts API remains disabled for the repo (403); no Cargo toolchain in this environment.
- Docs: version pins and self-hosting/quickstart/demo examples move to `v0.2.33`.

### Verified

- `go test ./...` 36 packages ok + 10 no-test packages (46 total); `gofmt -l` clean; `go build ./...` clean; `bun test` 450 pass / 9 skip / 0 fail (459 tests across 69 files); `tsc --noEmit` 0; `build:web` OK (8.95 s); `bash -n` 17 shell scripts clean; `check-docker-config.sh` fail=0; `check-smoke-defaults.sh` PASS; five workflow YAML files valid.
- pkg100v: published `v0.2.32` GHCR image re-tested by pull+run only (healthz 7/7, home sha `b3d14b5e…`, runtime `0.2.32` + sha `26f84c32…`, login cycle, 0 container errors) and fully cleaned up (containers/network/image/temp files removed, remote sudo file `PW_EXISTS=no`).

## [0.2.32] - 2026-12-19

Usability, structure and dependency batch: web failures now surface actionable Chinese messages instead of raw status strings, a failed runtime-artifact query is no longer mistaken for a missing artifact, and the gateway's session/WebSocket handlers move into their own tested file.

### Added

- Web: shared API helpers `apiErrorMessage()` / `userFacingError()` map failures to actionable Chinese guidance — login expired (401), no permission (403), missing session (404), too many requests (429), gateway starting/unavailable (502–504), server error (5xx), and `无法连接网关：请确认网关进程在运行、网络可达，然后重试。` for network errors; readable server messages are preserved instead of being replaced.
- Web: `runtimeArtifactStatus` gains an `error` field, so the runtime readiness text distinguishes `无法确认 … 制品状态（HTTP n）` (and `无法连接网关 …`) from a genuinely **missing** artifact; the onboarding card, host-bot settings modal and workspace manager now show the error state with its own styling and `role="alert"`.
- Tests: `apps/web/src/shared/api.test.ts` (5 tests: known-code mapping, readable message passthrough, non-JSON 502/404 guidance, `parseApiEnvelope` throwing the friendly message, `userFacingError` network mapping); `runtimeArtifactStatus.test.ts` asserts HTTP 503 yields `无法确认 …503` **without** `bun run build:runtime` / `curl -fsSL` suggestions and that a network failure yields `无法连接网关`; `gateway_session_test.go` covers WS value shaping, switch/listen/unlisten guards and a draft session not creating a session.

### Changed

- Structure: `apps/server/internal/gateway/gateway.go` (831 → 515 lines) moved the session/WebSocket handlers (`handleSwitchSession`, `handleListenSession`, `handleUnlistenSession`, `channelReadyUser`, `sessionIDFromWSPayload`, `stringFromWSValue`, `sessionMetaPayload`, `focusChannelSession`, …) into `gateway_session.go` (332 lines); behavior unchanged.
- Dependencies: `golang.org/x/text` `0.43.0` → `0.45.0` (patch-level module bump; full gates re-run). No open issues/PRs, Dependabot alerts API remains disabled for the repo, no Cargo toolchain in this environment.
- Docs: version pins and self-hosting examples move to `v0.2.32`.

### Verified

- `go test ./...` 36 packages ok + 10 no-test packages (46 total); `gofmt -l` clean; `go build ./...` clean; `bun test` 447 pass / 9 skip / 0 fail (456 tests across 69 files); `tsc --noEmit` 0; `build:web` OK (9.17 s); `check-docker-config.sh` 13 PASS; `check-smoke-defaults.sh` 10 PASS; `bash -n` on shell scripts and five workflow YAML files valid.
- pkg100v: published `v0.2.31` GHCR image re-tested by pull+run only (healthz 7/7, home sha `e106569f…`, runtime `0.2.31` + sha `4abfd88b…`, login cycle, 0 container errors) and fully cleaned up (containers/network/image/temp files removed, remote sudo file `PW_EXISTS=no`).

## [0.2.31] - 2026-12-19

Documentation correction, usability and structure batch: fix the v0.2.30 line-count typo, ship one copy-paste download + SHA256 verification command for missing runtime artifacts, align runtime verification docs, and split the ACP context-usage helpers with tests.

### Added

- Web: missing-runtime guidance now emits **one copy-paste command** that downloads both the runtime binary and its `.json` manifest and verifies SHA256 — `sha256sum` on Linux, `shasum -a 256` on macOS, `Get-FileHash -Algorithm SHA256` on Windows PowerShell. Tests cover all three platforms, shell escaping, and assert no token-ish strings leak into the copy.
- Tests: `TestApplyACPUsageUpdateSetsContextOccupancy` and `TestResetACPContextUsageKeepsInflowAndClearsOccupancy` lock the ACP context-usage behavior after the split.

### Changed

- Docs: README (zh/en), quickstart (zh/en) and self-hosting (zh/en) now include runtime artifact SHA256 verification snippets consistent with the in-product guidance.
- Structure: `apps/server/internal/channel/acp_usage.go` (842 → 749 lines) moved `ensureACPUsageStateLocked`, `acpContextUsed`, `resetACPContextUsage`, `acpContextUsagePayload` and `applyACPUsageUpdate` into `acp_usage_context.go` (95 lines); behavior unchanged.
- Docs: correct the v0.2.30 split line count from 728 to 721 in the changelog, release notes and GitHub Release body.
- Docs: version pins and self-hosting examples move to `v0.2.31`.

### Verified

- `go test ./...` 36 packages ok + 10 no-test files (46 total); `gofmt -l` clean; `bun test` 441 pass / 9 skip / 0 fail (450 tests across 68 files); `tsc --noEmit` 0; `build:web` OK; `check-docker-config.sh` 13 PASS; `check-smoke-defaults.sh` 10 PASS; `bash -n` scripts and five workflow YAML files valid.
- Dependency/security audit: no open issues/PRs; Dependabot alerts API remains disabled for the repo; no new dependency changes in this batch.

## [0.2.30] - 2026-12-19

Usability and maintenance batch: the missing-runtime guidance now also tells you how to verify the downloaded artifact's SHA256, dependencies move to current patch/minor releases, and the largest browser tool file is split into a focused view module.

### Added

- Web: missing-runtime-artifact guidance appends a copyable SHA256 check for the downloaded binary — `sha256sum` on Linux, `shasum -a 256` on macOS, and PowerShell `Get-FileHash -Algorithm SHA256` + `ConvertFrom-Json` for the expected value from the sibling `.json` manifest; tests cover all three platforms and assert no token-ish strings leak into the copy.
- Tests: `TestAXValue` covers the accessibility-node value shape used by `BrowserObserve` after the view split.

### Changed

- Dependencies: TypeScript `7.0.2` → `7.1.2` and `@types/bun` `1.4.5` → `1.5.0`; Go `github.com/stretchr/testify` `1.11.1` → `1.12.1` and `github.com/jackc/puddle/v2` `2.2.3` → `2.2.4` (patch/minor only, full gates re-run).
- Structure: `apps/server/internal/agentloop/tools/browser_desktop.go` (906 → 721 lines) moved its observe/screenshot payload shaping (`browserObs`, `observe`, `axValue`, `browserShot`, `screenshot`, `browserShrink`) into `browser_desktop_view.go`; behavior unchanged.
- Docs: version pins and self-hosting examples move to `v0.2.30`.

### Verified

- `go test ./...` 36 packages ok + 10 no-test files (46 total); `gofmt -l` clean; `bun test` 440 pass / 9 skip / 0 fail (449 tests across 68 files); `tsc --noEmit` 0; `build:web` OK; `check-docker-config.sh` 13 PASS; `check-smoke-defaults.sh` 10 PASS; `bash -n` scripts and five workflow YAML files valid.
- Dependency audit: no open issues/PRs (Dependabot alerts API disabled for the repo); `go list -m -u all` remaining candidates are indirect tooling/test modules (`golang.org/x/mod`, `golang.org/x/text`, `golang.org/x/tools`, `github.com/kr/pretty`, `github.com/stretchr/objx`, `go.yaml.in/yaml/v3`) and were intentionally left for a future batch; `bun outdated` clean after the bump; no Cargo toolchain in this environment (Cargo.lock version only).
- Ops snapshot: stars 0 / forks 0 / open issues+PRs 0; 33 Releases with 311 cumulative downloads; latest `v0.2.29` (15 assets); gateway PID alive; DB `web_sessions=0`, accounts/models/bots/sessions 0; 142 backup files.

## [0.2.29] - 2026-12-19

Dependency hygiene and arm64 end-to-end verification: Dependabot updates are confirmed in main, the arm64 workflow now registers the image's built-in runtime and creates a session on a real arm64 runner, and the missing-runtime guidance ships copyable download commands.

### Added

- CI: `arm64-verify.yml` now creates a user device token via `POST /api/runtime/devices`, starts the image's built-in `autoai-runtime-linux-arm64` inside the container, waits for `connected deviceId=rt-…`, asserts the device is visible in `/api/runtime/devices`, and creates a session via `POST /api/sessions` (asserts 200 / `ok` / non-empty `sessionId`, then logs out); container log errors must stay at 0.
- Web: the missing-runtime-artifact guidance now includes a copyable `mkdir -p` + `curl` command that downloads both the runtime binary and its `.json` manifest from the latest GitHub Release; tests assert the command, URL and Windows `.exe` names.
- Tests: `normalizeRuntimePlatform` alias coverage (`macos`/`Mac`/`WIN32`/`AMD64`/`aarch64`, plus unsupported OS/arch errors).

### Changed

- Structure: runtime artifact path helpers (`RuntimeArtifactPath`, `availableRuntimePlatforms`, `normalizeRuntimePlatform`) moved from `apps/server/internal/desktop/runtime_install.go` to `runtime_artifact.go`, keeping the install handlers focused.
- Docs: roadmap and self-hosting examples pin `v0.2.29`; community/compliance audit confirms issue/PR templates, SECURITY, NOTICE, LICENSE, CODE_OF_CONDUCT and 100 relative links are present.

### Verified

- Dependabot: no open PRs; #4 (apple-cf 0.12), #6 (cpal 0.18) and #9 (typescript 7.0.2) are closed as up-to-date and the versions are already in `main`.
- Go `go test ./...` 36 packages ok + 10 no-test files (46 total); `gofmt -l` clean; `bun test` 439 pass / 9 skip / 0 fail (448 tests); `tsc --noEmit` 0; `build:web` OK; `check-docker-config.sh` 13/13; `check-smoke-defaults.sh` 10/10; `bash -n scripts/*.sh` and five workflow YAML files valid.

## [0.2.28] - 2026-12-19

Distribution integrity and cross-platform runtime release: GHCR manifest lists no longer carry buildx provenance helper manifests, the macOS/Windows runtime artifacts are executed on real runners before upload, and the missing-artifact guidance links straight to the downloadable Release asset.

### Added

- CI: the `release-assets` runtime job now runs the freshly built artifact's `--version` on the real macOS (`macos-26-intel`, `macos-latest`) and Windows (`windows-latest`) runners and fails if the printed version does not match the release tag; the output is written to the job summary.
- Scripts: `scripts/check-ghcr-image.sh` asserts the manifest list contains no `unknown/*` platform (buildx provenance helper manifests) in addition to the `linux/amd64` + `linux/arm64` expectation.
- Web: the missing-runtime-artifact guidance in the plugin center now includes the direct GitHub Release download URL (`.../releases/latest/download/<artifact>`) and uses `autoai-runtime-windows-x64.exe` (plus `.json`) on Windows.

### Changed

- CI: `docker-image.yml` sets `provenance: false` on `docker/build-push-action` so the published image index platform set is exactly `linux/amd64` + `linux/arm64`.
- Gates: `scripts/check-docker-config.sh` additionally requires `provenance: false` in the image workflow and the no-unknown assertion in the GHCR check script (13 checks total).
- Docs: `docs/self-hosting.md` / `.en.md` state that the image index must contain only the two platforms and that the check script fails on provenance helper manifests.

### Fixed

- Structure: `apps/server/internal/channel/manager.go` split into `manager.go` (session lifecycle / message routing) and `manager_prompt.go` (prompt enqueue/execution and control messages), with new `manager_prompt_test.go` covering queued-progress phase gating.

### Verified

- Go `go test ./...` 36 packages ok; `gofmt -l .` clean; `bun test` 0 fail; `tsc --noEmit` 0 errors; `build:web` OK; `scripts/check-docker-config.sh` 13/13 PASS; `scripts/check-smoke-defaults.sh` PASS; `bash -n scripts/*.sh` clean.
- Release: GHCR `v0.2.28` manifest list contains only `linux/amd64` + `linux/arm64`; macOS x64/arm64 and Windows x64 runtime `--version` printed `autoai-runtime 0.2.28` on real runners.

## [0.2.27] - 2026-12-19

Distribution verification and operations release: an arm64 CI workflow runs the published image and Release runtime on a real GitHub arm64 runner, `scripts/smoke.sh` discovers deployment directories instead of reading stale repo defaults, and the runtime gains `--version`.

### Added

- CI: new `.github/workflows/arm64-verify.yml` (push to `main` and tags `v*`; optional `workflow_dispatch`) runs on GitHub's arm64 runner (`ubuntu-24.04-arm`). It pulls the published GHCR image (retrying while the release image is being pushed), runs it on a temporary network/port, and verifies `/healthz` 200 with 7 modules, `/api/runtime/version?os=linux&arch=arm64` (real version + sha256), `/` 200 with the image's `index.html` hash, the local login cycle, and zero container-log `ERROR`s. A second job downloads the Release `autoai-runtime-linux-arm64` (+`.json`), checks the manifest sha256, and smokes `--version` / `--help`; results are written to the job summary.
- Runtime: `autoai-runtime --version` prints `autoai-runtime <version>` (covered by a CLI parse test).

### Changed

- Scripts: `scripts/smoke.sh` gains `--deploy-dir DIR` plus `AUTOBOT_DEPLOY_DIR` / `AUTOBOT_CHECK_DIR` / `AUTOBOT_PIDFILE` / `AUTOBOT_LOG_FILE` / `AUTOBOT_STATIC_DIR` / `AUTOBOT_SERVER_FILE` / `AUTOBOT_RUNTIME_FILE`. Without explicit flags it auto-discovers quickstart's `.autobot/quickstart-gateway.pid` or a sibling `../autoai-deploy/gateway.pid`, then reads the deployment's `logs/gateway.log` and `../autoai-check` server/web/runtime — no more silently comparing against stale repo defaults. When no deployment is found and no `--pidfile`/`--log` was passed, it prints a clear Chinese error and exits 2.
- CI: the `web` job runs `scripts/check-smoke-defaults.sh` (syntax, exit-code/message contract, discovery keys) and `bash -n` for it; `apps/web/src/shared/smokeScript.test.ts` covers the same contract.
- Docs: `docs/release-checklist.md` and `docs/self-hosting.md` / `.en.md` document `scripts/smoke.sh --deploy-dir <dir>` and the exit-2 behavior.

### Fixed

- Scripts: running `scripts/smoke.sh` from a repo checkout no longer reports a false runtime FAIL/SKIP against the repository's old artifacts when a sibling deployment exists (P28 verification note).

### Verified

- Go `go test ./...` 36 packages ok; `gofmt -l .` clean; web `bun test` 434 pass / 9 skip / 0 fail before the new smoke test (new total recorded in the P29 report); `tsc --noEmit` 0 errors; `build:web` OK; `scripts/check-docker-config.sh` 13/13 PASS; `scripts/check-smoke-defaults.sh` PASS.
- Structure: `apps/server/internal/agentloop/llm/openai.go` split into `openai.go` (stream/dispatch) and `openai_encode.go` (request encoding), with new `openai_encode_test.go`; public behavior unchanged.

## [0.2.26] - 2026-12-19

Image and distribution release: the container image now bakes in the runtime for the target architecture and is published as a `linux/amd64` + `linux/arm64` manifest list, so `docker run` can create sessions without `bun run build:runtime` on either architecture.

### Added

- Docker: the image now ships `autoai-runtime-<platform>` plus its `.json` manifest under `/app/.ws-agents/runtime-artifacts/` (`amd64 → linux-x64`, `arm64 → linux-arm64`), so `/api/runtime/version` returns a real version and "local machine" sessions work right after `docker run`. Build-time sources: `docker/runtime/<platform>/` in the build context (offline/reproducible) or the matching GitHub Release asset for `ARG RUNTIME_VERSION`; the manifest `sha256` is verified with `sha256sum -c` and the manifest `version` must equal `RUNTIME_VERSION`. `scripts/fetch-runtime-for-docker.sh` populates `docker/runtime/<platform>/` from a local directory or a Release (hash and version checked); `docker-compose.yml` forwards `AUTOBOT_RUNTIME_VERSION` as `RUNTIME_VERSION`.
- CI: `docker-image.yml` now builds the runtime natively on `ubuntu-22.04` (linux-x64) and `ubuntu-22.04-arm` (linux-arm64) in a matrix, injects both into the Docker build context, and pushes a multi-arch manifest list (`linux/amd64,linux/arm64`) via `docker/setup-qemu-action` + `docker/setup-buildx-action` + `docker/build-push-action` (QEMU only touches the final Debian stage; the Web/Go stages cross-compile with `GOOS`/`GOARCH`). The `amd64` `type=docker` archive (`autobot-image-<version>.tar.gz`) is still attached to the Release, and the build sets `RUNTIME_REQUIRED=1` so a missing artifact fails instead of silently shipping a runtime-less image.
- Scripts: `scripts/check-ghcr-image.sh` verifies the published GHCR manifest anonymously (HTTP status, digest, platform list, expected digest/platforms); `scripts/fetch-runtime-for-docker.sh` prepares offline image builds.
- Docs: §4.6 documents the multi-arch image, the baked runtime and the OCI-Accept manifest check; §4.4/§4.5 explain the arm64 story (runtime asset `linux-arm64`, and that arm64 hosts should use Compose/image paths because the Release server binary is amd64); §7 gained a row for "could not download the runtime artifact" builds; README quickstart now says `linux/amd64` + `linux/arm64` and "works out of the box".

### Changed

- `scripts/check-docker-config.sh`: new gates for the baked runtime (`ARG RUNTIME_VERSION`, `/app/.ws-agents/runtime-artifacts`, `arm64 → linux-arm64`, `COPY docker/runtime/`, `libasound2`, entrypoint/machine-id), the multi-arch workflow (`platforms: linux/amd64,linux/arm64`, `ubuntu-22.04-arm`, per-platform artifact upload/download), the two new scripts (executable + `bash -n`) and the OCI-Accept wording in both self-hosting guides; the `FROM oven/bun:<ver> AS webbuild` check now tolerates `--platform=$BUILDPLATFORM`.
- Tests: `apps/web/src/shared/dockerConfig.test.ts` covers the baked runtime (platform mapping, sha256/version verification, artifact env), the multi-arch image workflow, and the OCI-Accept requirement of the GHCR check script.

### Fixed

- Docker: the image now ships `docker/entrypoint.sh` as `ENTRYPOINT`. The runtime derives its `deviceId` from a machine identifier (`/etc/machine-id`); a slim Debian image has no systemd, so `/etc/machine-id` is missing and "add this machine" failed inside the container with `无法计算 deviceId: 缺少机器标识`. The entrypoint writes a container-stable UUID to `/etc/machine-id` (and `/var/lib/dbus/machine-id`) before `exec "$@"`, so local-runtime registration and session creation work inside the container once the local runtime is added; it only warns when the file cannot be written. Gated by `scripts/check-docker-config.sh` and `apps/web/src/shared/dockerConfig.test.ts`.
- Docker: the runtime stage now installs `libasound2`. The runtime binary links `libasound.so.2`; without the library the baked runtime cannot start on Debian slim, and the installer's ALSA step fails with `sudo: command not found` (the image ships no `sudo`). `scripts/check-docker-config.sh` and `apps/web/src/shared/dockerConfig.test.ts` gate the dependency.
- Docs: `docs/self-hosting.md` / `.en.md` §4.4 said container images were "not enabled yet" and the 0.2.25 notes named `macos-15-intel`; corrected after the v0.2.25 release (the darwin-x64 runner is `macos-26-intel` because `apple-metal` needs the macOS 26 SDK; §4.6 documents the published GHCR image).
- Docs: GHCR manifest verification needs `Accept: application/vnd.oci.image.index.v1+json` — with only the docker v2 media type the registry answers 404; the guides, the new script and the config gate now all say so.

### Verified

- Go `go test ./...` 36 packages ok; `gofmt -l .` clean; web `bun test` 434 pass / 9 skip / 0 fail; `tsc --noEmit` 0 errors; `build:web` OK; `scripts/check-docker-config.sh` 13/13 PASS (`fail=0`).
- v0.2.26 release assets: server, web, **five** runtime platforms (linux-x64, linux-arm64, darwin-x64, darwin-arm64, windows-x64, each with `.json`) plus the image archive (`.tar.gz` + `.sha256`) and `SHA256SUMS.txt`; CI `ci` / `flutter` / `release-assets` / `docker-image` all success; the GHCR manifest lists `linux/amd64` and `linux/arm64`.
- Image built from this release commit and run on the packaging host (`pkg100v`, Docker): `/healthz` 7 modules ok, `/` hash equals the release `index.html`, `/api/runtime/version` returns a real runtime version, local login cycle and session creation work, container log has 0 `ERROR`; published multi-arch image verified after the Release (see the P28 report).

## [0.2.25] - 2026-12-19

GitHub distribution release: container images are published to GitHub Container Registry for every tag, the release workflow builds the runtime for Linux x64, macOS x64/arm64 and Windows x64 from one matrix, and the self-hosting docs/README explain how to deploy the prebuilt image (including an offline archive).

### Added

- CI: new `.github/workflows/docker-image.yml` builds the repository `Dockerfile` on every `v*` tag and pushes `ghcr.io/songzhang-coder/autobot` (`:vX.Y.Z`, `:X.Y.Z`, `:latest`, `linux/amd64`) using the built-in `GITHUB_TOKEN` (`permissions: contents: read, packages: write`), prints the image digest to the job summary, and attaches `autobot-image-<version>.tar.gz` (+`.sha256`) to the same Release for air-gapped or private-registry use.
- CI: the `release-assets` runtime job is now a matrix — `ubuntu-22.04` (linux-x64), `macos-26-intel` (darwin-x64; `apple-metal` requires the macOS 26 SDK), `macos-latest` (darwin-arm64) and `windows-latest` (windows-x64) — with per-platform artifacts merged into a single `SHA256SUMS.txt` by one upload job; `scripts/upload-release-assets.sh --runtime-file` is repeatable so one call uploads every platform (binary + `.json` manifest).
- Docs: `docs/self-hosting.md` / `.en.md` §4.6 "Deploying with a prebuilt image (GHCR)" — pull + digest, `docker run` example, upgrade/rollback, offline archive verification, and GHCR package visibility; §1.1 deployment-path table gained the image row; `README.md` / `README.en.md` and the quickstarts point at it, including `docker pull ghcr.io/songzhang-coder/autobot:latest`.

### Changed

- Gateway: the missing-runtime-artifact error now lists the platforms already present in the artifact directory (for example `当前已就位：darwin-arm64, linux-x64, windows-x64`), so users can see what is available instead of guessing.
- `scripts/check-docker-config.sh`: also enforces the image workflow permissions and the three pushed tags, and that both self-hosting guides contain a copy-pasteable `docker pull ghcr.io/songzhang-coder/autobot` command.

### Fixed

- Docs: `docs/self-hosting.en.md` gained the §4.4 "One-command Docker Compose deployment" section that §1.1 already linked to (the Chinese guide shipped it in 0.2.24, the English guide did not).

### Verified

- Go `go test ./...` 36 packages ok; `gofmt -l .` clean; web `bun test` 430 pass / 9 skip / 0 fail; `tsc --noEmit` 0 errors; `build:web` OK; `scripts/check-docker-config.sh` 8/8 PASS (`fail=0`).
- v0.2.25 release assets are CI-built for server, web and four runtime platforms (+`.json` manifests, SHA256SUMS) plus the container image archive; after deployment `scripts/smoke.sh` 7/7 and `scripts/verify-release-assets.sh --tag v0.2.25` 6/6 PASS.
- Container image verified on the packaging host (`pkg100v`, Docker): `/healthz` 7 modules ok, `/` hash equals the release `index.html`, local login cycle works, container log has 0 `ERROR`.

## [0.2.24] - 2026-12-19

Onboarding walkthrough and deployment documentation release: `scripts/quickstart.sh` honours `WS_PORT` from the environment, self-hosting docs cover Docker Compose, Release-artifact deployment and common deployment problems end to end, README/quickstart link the three deployment paths, and the `web_sessions` vs `users` metric semantics are documented.

### Added

- Docs: `docs/self-hosting.md` / `docs/self-hosting.en.md` now spell out three deployment paths in §1.1 — **one-command Docker Compose** (§4.4: env table, backup, upgrade, rollback, measured on P23/P24), **prebuilt GitHub Release artifacts** (§4.5, with `VER=0.2.24`, the `chmod +x` pitfall, and upgrade/rollback steps), and **source + systemd** (§3/§5.2) — plus a §7 "Common deployment problems" table (12 rows: image pull/DNS, unhealthy, permission denied, invalid model config, `/healthz`, 401 loop, WebSocket disconnects, missing runtime artifact, device offline, installer restarting a managed runtime, `POST /api/bots` 400, UTC logs).
- Docs: `README.md` / `README.en.md` and `docs/quickstart.md` / `docs/quickstart.en.md` now point at the three paths (§1.1/§4.4/§4.5/§7) and the production warning to disable `WS_LOCAL_LOGIN`.
- Docs: `docs/faq.md` (zh + en) explains why a local instance can show `web_sessions=1` with `users=0` — `web_sessions` is browser login state (local-dev row created/deleted by login/logout), while `users` is written only by Google / enterprise OIDC first login (`loginUser → insertUserIfAbsent`); the ops snapshot script docstring and output labels carry the same note.
- Docs: `docs/demo.md` and README screenshots were re-captured on an isolated v0.2.23 instance (own port `8765` and PostgreSQL data dir, `WS_LOCAL_LOGIN=1`, empty state) with provenance notes; no secrets or real accounts shown.

### Fixed

- `scripts/quickstart.sh`: `WS_PORT` from the environment now overrides the value in `.env` for the gateway port, health check, printed URL and the injected `WS_PORT=""` on background start; `--help` documents it. Covered by a new static test (`apps/web/src/shared/quickstartPort.test.ts`).

### Verified

- Walkthrough: followed README/quickstart from a clean clone in an isolated directory (port `8765`, PostgreSQL data dir `55439`, temporary data), recording and fixing blockers; the isolated tree was torn down afterwards.
- Web unit tests 430 pass / 9 skip / 0 fail (new `quickstartPort.test.ts`); `tsc --noEmit` 0 errors; `build:web` OK.
- Go `go test ./...` 36 packages ok; `gofmt -l .` clean.
- v0.2.24 release assets are CI-built (server/web/runtime/runtime.json/SHA256SUMS); `scripts/smoke.sh` 7/7 and `scripts/verify-release-assets.sh --tag v0.2.24` 6/6 PASS after deployment.
- Prebuilt runtime assets remain linux-x64 only.

## [0.2.23] - 2026-12-19

Usability follow-up release: runtime artifact readiness is visible before an install command is generated, first-run model guidance is live and appears before the first failed turn, common errors are actionable Chinese copy, and docs/quickstart match the current UI.

### Added

- Web: the "添加本机" (Add local machine) dialog now pre-checks the runtime artifact for the detected platform read-only and shows checking / ready (with version) / missing. The install command is generated only after the artifact is ready; when missing it shows `bun run build:runtime` or the GitHub Release download guidance instead of a copied command that later 404s (`features/plugin-center/runtimeArtifactStatus.ts`, `WorkspaceManager.tsx`).
- Web: a persistent "尚未配置默认模型：现在发送会失败" banner above the composer with a **去配置** (configure) shortcut to Models settings (`ModelStatusBanner.tsx`); it refreshes every 8 seconds and on window focus and disappears once a default provider is configured, so users no longer wait for the first turn to fail.
- Web: the first-run onboarding card refreshes `/api/llm/status` live (every 5 seconds and on window focus), so configuring a default provider in Models settings flips step 1 to done without a page reload.

### Changed

- Unreadable errors now point at the next action in Chinese: Go gateway missing runtime artifact errors include the expected file name, `bun run build:runtime`, the Release download, and the target directory (`internal/desktop/runtime_install.go`); PostgreSQL open/ping/migrate failures explain `DATABASE_URL` / `PG_*`, that the database must be running, and the account/port/permission checks (`internal/common/store/store.go`). No secrets are printed.
- Docs: `README.md` / `README.en.md` / `docs/quickstart.md` / `docs/quickstart.en.md` describe the model banner, live onboarding status, artifact readiness, and a troubleshooting row for missing runtime artifacts; `docs/roadmap.md` records P25 and the v0.2.23 status.

### Verified

- Web unit tests 426 pass / 9 skip / 0 fail (new `runtimeArtifactStatus.test.ts` and `modelStatusBanner.test.ts`); `tsc --noEmit` 0 errors; `build:web` OK.
- Go `go test ./...` 36 packages ok (new `runtime_artifact_path_test.go`, `store_open_test.go`); `gofmt -l .` clean.
- v0.2.23 release assets are CI-built (server/web/runtime/runtime.json/SHA256SUMS); `scripts/smoke.sh` 7/7 and `scripts/verify-release-assets.sh --tag v0.2.23` PASS after deployment.
- Prebuilt runtime assets are linux-x64 only (the release workflow builds on ubuntu-22.04); Windows/macOS runtimes still need `cargo build` on those platforms (see roadmap).

## [0.2.22] - 2026-12-19

Docker one-command experience repair: `docker compose up --build` works again from a clean checkout, Bun pins are unified on 1.4.5 across Dockerfile/CI/package metadata, and the eighteenth behavior-preserving structure refactor.

### Fixed

- Docker build (`Dockerfile`): removed the `# syntax=docker/dockerfile:1` frontend directive (it is unused and fails image-metadata validation on restricted/mirrored registries), added the missing `COPY scripts scripts` (the `build:web` script needs `scripts/build-web.ts`), and bumped the webbuild stage to `oven/bun:1.4.5` (TypeScript 7's `@typescript/typescript-linux-x64` platform package is missing under Bun 1.3.11, so `tsc` failed inside the image).
- `scripts/build-web.ts` now accepts `--skip-install` or `AUTOBOT_BUILD_WEB_SKIP_INSTALL=1` to skip the inner `apps/web` `bun install`; the Dockerfile uses `AUTOBOT_BUILD_WEB_SKIP_INSTALL=1 bun run build:web` because the workspace root already ran `bun install --frozen-lockfile` (the inner install failed with `An unknown error occurred (Unexpected)` inside the container). Local default behavior is unchanged.

### Changed

- Bun version pins unified on 1.4.5: `.github/workflows/ci.yml` (`bun-version`), `package.json` (`packageManager` and `engines.bun`), docs/quickstart prerequisites, and the quickstart script's version hint; `bun install --frozen-lockfile` still passes.
- `scripts/check-docker-config.sh` (wired into CI, also covered by `apps/web/src/shared/dockerConfig.test.ts`) statically verifies: no `# syntax=` directive, `COPY scripts scripts`, Dockerfile bun version == `packageManager` == workflow `bun-version`, the skip-install flag is passed to `build:web`, and `docker compose config` succeeds when Docker is available.
- Docker/quickstart docs (`README.md`, `README.en.md`, `docs/quickstart.md`, `docs/quickstart.en.md`) now document the toolchain pin and skip-install behavior.
- Structure (Go, behavior-preserving): `internal/agentloop/compact.go` 887 → 761 lines; `messagesToLLM`, `userMessageEmptyForLLM` and `coalesceToolRounds` moved to `compact_messages.go`, with new edge-case unit tests (`compact_messages_test.go`).
- Structure (web, behavior-preserving): `features/chat/session/ChatSession.ts` 971 → 916 lines; terminal/progress/session-error parsing and progress-action decisions moved to `chatSessionEvents.ts`, with new unit tests (`chatSessionEvents.test.ts`).

### Verified

- Web unit tests 422 pass / 9 skip / 0 fail; `tsc --noEmit` 0 errors; `build:web` OK (including with `AUTOBOT_BUILD_WEB_SKIP_INSTALL=1`).
- Go `go test ./...` 36 packages ok (no failures); `gofmt -l .` clean.
- `bash scripts/check-docker-config.sh` PASS; `bun install --frozen-lockfile` OK.
- v0.2.22 release assets are CI-built (server/web/runtime/runtime.json/SHA256SUMS); `scripts/smoke.sh` 7/7 and `scripts/verify-release-assets.sh --tag v0.2.22` PASS.
- Docker image build itself was not re-run on the cloud desktop (no local Docker daemon); the three fixes mirror the validated workaround from the pkg100v Docker run recorded in `autobot-p23-docker-report.md`, and the main session will re-verify on pkg100v.

## [0.2.21] - 2026-12-19

Compliance and growth release: refreshed third-party license inventory and a full Contributor Covenant, docs refreshed to v0.2.20 with re-captured screenshots, and the seventeenth behavior-preserving structure refactor.

### Added

- Third-party license summary (`docs/third-party-licenses.md`, license types and project names only) linked from `NOTICE`, `CONTRIBUTING.md` and the license docs; third-party inventory refreshed against the current Go modules / `Cargo.lock` / `bun.lock`.
- Full Contributor Covenant 2.1 `CODE_OF_CONDUCT.md`.
- Chinese community announcement for v0.2.20 covering model settings, default-provider deletion guidance, readable errors and local-machine preflight.

### Changed

- `README.md`, `README.en.md`, `docs/demo.md` and `docs/launch.md` updated to v0.2.20 capabilities (AES-256-GCM key storage without echo, default provider switching/deletion, understandable model errors, read-only runtime-artifact preflight); workbench/model-settings/onboarding screenshots re-captured on the v0.2.20 deployment.
- Structure (Go, behavior-preserving): `internal/voice/upstream.go` 808 → 757 lines; `formatUpstreamError`, `realtimeDialURL`, codec helpers, `responseStatus`, `imageItemID` and `isSoftUpstreamError` moved to `upstream_format.go`, with new unit tests.
- Structure (web, behavior-preserving): `features/plugin-center/WorkspaceManager.tsx` 529 → 463 lines; terminal row normalization and action predicates moved to `workspaceManagerModel.ts`, with new tests.

### Verified

- Web unit tests 397 pass / 9 skip / 0 fail; `tsc --noEmit` 0 errors; `build:web` OK.
- Go `go test ./...` 36 packages ok (no failures); `gofmt -l .` clean.
- v0.2.21 release assets are CI-built (server/web/runtime/runtime.json/SHA256SUMS); `scripts/smoke.sh` 7/7 and `scripts/verify-release-assets.sh --tag v0.2.21` PASS.

## [0.2.20] - 2026-12-19

Maintenance release: default-model provider UX polish, readable `model_error` reporting in the chat timeline, more reliable Flutter CI, and the sixteenth behavior-preserving structure refactor.

### Fixed

- Model settings: deleting the default provider while other providers exist is blocked with an actionable message (set another provider as default first, or delete the only default to clear the selection); the default provider shows a 当前默认 badge and per-card default hint, and deleting the only default clears the selection with a warning instead of a bare 400. Backend allows deleting the sole default and reports `configured:false, source:"none"` afterwards.
- Chat timeline: `turn.terminal` failures with `reason=model_error` now show readable Chinese copy (server `failedReasonText` and web `humanizeSessionError` share the exact wording for `model_error` / `empty_output` / `prompt_too_long` / `rate_limited`), prefer `resultText` when present, and append a system bubble without duplicating an identical error already delivered by the server as a system message.

### Changed

- Flutter CI: cache Gradle/pub directories via `actions/cache`, retry `flutter pub get` and `flutter build apk --debug` up to 3 times, and prefer official Google/Maven Central repositories with Aliyun mirrors kept as fallback, reducing failures from transient mirror 502s.
- Structure (Go, behavior-preserving): `internal/bots/module.go` 762 → 626 lines; session-env/access/wake helpers moved to `module_helpers.go`, with new unit tests.
- Structure (web, behavior-preserving): `features/plugin-host/bot-timeline/projectBotEntries.ts` 502 → 420 lines; rail text/flatten helpers moved to `projectBotEntriesFormat.ts` (re-exported from the original module), with new tests.

### Verified

- Web unit tests 392 pass / 9 skip / 0 fail; `tsc --noEmit` (web and root) 0 errors; `build:web` OK.
- Go `go test ./...` 36 packages ok (no failures); `gofmt -l .` clean.
- v0.2.20 release assets are CI-built (server/web/runtime/runtime.json/SHA256SUMS); `scripts/smoke.sh` 7/7 and `scripts/verify-release-assets.sh --tag v0.2.20` PASS.

## [0.2.19] - 2026-12-19

Maintenance release: local-machine install preflight for missing runtime artifacts, plus the fifteenth behavior-preserving structure refactor.

### Added

- Local-machine onboarding now performs a read-only runtime artifact preflight (`GET /api/runtime/version?os=…&arch=…`) before creating a device ticket or showing install commands. If the gateway lacks the current platform artifact, it shows actionable guidance (`bun run build:runtime` or place the Release `autoai-runtime-<os>-<arch>` + `.json` under `.ws-agents/runtime-artifacts/`) instead of letting users copy a command that later fails with `runtime binary not found`. Applied to both the onboarding card and the new-assistant workspace panel.

### Changed

- Structure (Go, behavior-preserving): `internal/agentloop/session.go` 842 → 770 lines; env/usage cloning, scheduler-bot MCP filtering, and LLM config helpers moved to `session_helpers.go`, with new unit tests.
- Structure (web, behavior-preserving): `features/plugin-host/webHostRuntime.ts` 568 → 539 lines; user/location/websocket/reconnect helpers moved to `webHostRuntimeModel.ts`, with new tests.

### Verified

- Web unit tests 374 pass / 9 skip / 0 fail; `tsc --noEmit` (web and root) 0 errors; `build:web` OK.
- Go `go test ./...` 36 packages ok (no failures); `gofmt -l .` clean.
- Isolated end-to-end run with a fake provider: local login → fake provider/default → device ticket + runtime online → assistant created → first message returned a readable `turn.terminal` `model_error` (connection refused, no real LLM spend) → bot/device deleted and the temporary PG/gateway/runtime stack removed.
- v0.2.19 release assets are all CI-built (server/web/runtime/runtime.json/SHA256SUMS); `scripts/smoke.sh` 7/7 and `scripts/verify-release-assets.sh --tag v0.2.19` PASS.


## [0.2.18] - 2026-12-19

Maintenance release: verify the ubuntu-22.04 CI runtime as the sole release standard, plus the fourteenth behavior-preserving structure refactor.

### Changed

- Release standard hardened: CI-built artifacts are the **only** publish/deploy standard. The `runtime` job must build on `ubuntu-22.04` (glibc 2.35); ubuntu-24.04 binaries require GLIBC_2.38/2.39 and cannot run on 22.04 hosts. Release/deploy docs now state this explicitly, and `scripts/verify-release-assets.sh --tag vX.Y.Z` must pass after rollout.
- Host requirement corrected to **glibc >= 2.35** for prebuilt runtimes (README / README.en / quickstart / self-hosting).
- Structure (Go, behavior-preserving): `internal/common/store/session_history.go` 760 → 552 lines; title/summary/replay-paging pure helpers moved to `session_history_format.go`, with new unit tests.
- Structure (web, behavior-preserving): `features/plugin-host/hostContentTabs.ts` 645 → 408 lines; shelf/layout operations moved to `hostContentTabsLayout.ts` (re-exported from the original module), with new tests.

### Verified

- Web unit tests 366 pass / 9 skip / 0 fail; `tsc --noEmit` (web and root) 0 errors; `build:web` OK.
- Go `go test ./...` 36 packages ok (no failures); `gofmt -l .` clean.
- v0.2.18 release assets are all CI-built (server/web/runtime/runtime.json/SHA256SUMS); `scripts/smoke.sh` 7/7 PASS and `scripts/verify-release-assets.sh --tag v0.2.18` PASS with the deployed CI runtime.


## [0.2.17] - 2026-12-19

Maintenance release: aligned CI/local runtime build differences with a CI-artifact release standard and hard release-to-deploy verification, plus the thirteenth structure refactor and apple-cf 0.12.0.

### Added

- `scripts/verify-release-assets.sh`: read-only hard check that the deployed `server`, `runtime`, `runtime.json` hashes and the deployed web `index.html` all match the GitHub Release assets and `SHA256SUMS.txt` (exit 1 with clear mismatch message).
- Release workflow toolchains pinned for reproducibility: Go `1.26.12`, Bun `1.4.5`, Rust `1.96.0`.

### Changed

- Release standard (documented in `docs/release-checklist.md` / `docs/self-hosting*.md`): CI-built release artifacts are the canonical artifacts for both publishing and deployment; deploy the downloaded Release files and run `scripts/verify-release-assets.sh --tag vX.Y.Z` after rollout. Local rebuilds are a fallback and must be re-uploaded so Release and deployment hashes match.
- Dependency: bumped `apple-cf` from 0.11.7 to 0.12.0 (Dependabot `dependabot/cargo/apps/runtime/apple-cf-0.12.0`), verified with `cargo test --features headless --locked`.
- Structure (Go, behavior-preserving): `internal/bots/life.go` 869 → 663 lines; wake/sleep/cron/alarm pure helpers moved to `life_helpers.go`, with new unit tests.
- Structure (web, behavior-preserving): `features/plugin-host/bot-timeline/HostBotTimeline.tsx` 554 → 466 lines; `ImBubble` and timeline model helpers moved to `hostBotTimelineModel.tsx`, with new tests.

### Verified

- Web unit tests 361 pass / 9 skip / 0 fail; `tsc --noEmit` (web and root) 0 errors; `build:web` OK.
- Go `go test ./...` 36 packages ok (no failures); `gofmt -l .` clean; `cargo test --features headless --locked` passes.
- `scripts/smoke.sh` run against the deployed v0.2.17 gateway: all 7 checks PASS; `scripts/verify-release-assets.sh --tag v0.2.17` PASS; release assets downloaded and verified against `SHA256SUMS.txt`.


## [0.2.16] - 2026-12-19

Maintenance release: Linux x64 runtime build in the release-assets workflow, plus the twelfth behavior-preserving structure refactor.

### Added

- `.github/workflows/release-assets.yml` now has a `runtime` job (needs `assets`) that installs Rust stable + `pkg-config`/`libasound2-dev`, builds the Linux x64 runtime with `scripts/publish-runtime-artifact.sh`, and idempotently uploads `autoai-runtime-linux-x64` + `.json` while merging them into `SHA256SUMS.txt` on the matching GitHub Release.
- `scripts/upload-release-assets.sh` gained `--runtime-only`: uploads runtime + manifest and merges their checksums into the existing release `SHA256SUMS.txt` (preserving server/web entries), for CI use.

### Changed

- Structure (Go, behavior-preserving): `internal/runner/process.go` 983 → 753 lines; pipe/exit error formatting, JSON id helpers, permission request helpers, and prompt payload helpers moved to `process_format.go` (244 lines), with new unit tests.
- Structure (web, behavior-preserving): `features/chat/ws/ChatTranscriptSnapshot.ts` 592 → 454 lines; tool duration/status/summary/result formatting helpers moved to `ChatTranscriptToolFormat.ts` (154 lines, `formatToolDurationMs` re-exported), with new tests.

### Verified

- Web unit tests 356 pass / 9 skip / 0 fail; `tsc --noEmit` (web and root) 0 errors; `build:web` OK.
- Go `go test ./...` 36 packages ok (no failures); `gofmt -l .` clean.
- `scripts/smoke.sh` run against the deployed v0.2.16 gateway: all 7 checks PASS; release assets (including CI-built runtime) downloaded and verified against `SHA256SUMS.txt`.


## [0.2.15] - 2026-12-19

Maintenance release: automated release asset workflow, eleventh behavior-preserving structure refactor, and download-first onboarding docs.

### Added

- `.github/workflows/release-assets.yml`: on `v*` tag push or manual `workflow_dispatch` (tag input), builds server + web with repository `GITHUB_TOKEN` (`permissions: contents: write`) and idempotently uploads `autobot-server-linux-x64`, `autobot-web-<version>.tar.gz`, `SHA256SUMS.txt` to the matching GitHub Release.
- `scripts/upload-release-assets.sh` gained `--no-runtime` (CI mode), `--token-env` (read token from env, never printed), and `--wait-release-seconds` (wait for the release to exist after a tag push).
- Quickstart (zh/en) now has an "Option D: download prebuilt artifacts" 5-minute path (download → `sha256sum -c SHA256SUMS.txt` → place into `dist/server/agent-go`, `dist/web/`, `.ws-agents/runtime-artifacts/` → start); FAQ adds three download/CI-assets/verification questions.

### Changed

- Release flow: CI `release-assets` uploads server/web/SHA256SUMS; the Linux runtime and `.json` manifest are built locally and supplemented with `scripts/upload-release-assets.sh --version <ver> --tag <tag>`, which refreshes `SHA256SUMS.txt`. Documented in `docs/release-checklist.md` and `docs/self-hosting*.md`.
- Structure (Go, behavior-preserving): `internal/channel/stdout_dispatch.go` 908 → 807 lines; usage formatting and transcript helpers moved to `stdout_dispatch_format.go`, with new unit tests.
- Structure (web, behavior-preserving): `features/plugin-host/botListApi.ts` 597 → 432 lines; wake/format helpers moved to `botListFormat.ts` (re-exported from `botListApi.ts`), with new tests.

### Verified

- Web unit tests 351 pass / 9 skip / 0 fail; `tsc --noEmit` (web and root) 0 errors; `build:web` OK.
- Go `go test ./...` 36 packages ok (no failures); `gofmt -l .` clean.
- `scripts/smoke.sh` run against the deployed v0.2.15 gateway: all 7 checks PASS; release assets downloaded and verified against `SHA256SUMS.txt`.


## [0.2.14] - 2026-12-19

Maintenance release: downloadable prebuilt release artifacts and the tenth behavior-preserving structure refactor.

### Added

- `scripts/upload-release-assets.sh`: builds the release bundle (`autobot-server-linux-x64`, `autoai-runtime-linux-x64` plus `.json` manifest, `autobot-web-<version>.tar.gz`, `SHA256SUMS.txt`) and uploads it to a GitHub Release by id or tag. Idempotent (same name + size → skip; size differs → delete and re-upload), reads the token from a file without printing it.
- v0.2.13 release assets were retroactively uploaded, so users can download prebuilt server/runtime/web artifacts instead of building locally.
- Docs: `docs/self-hosting.md` / `docs/self-hosting.en.md` gained a "download prebuilt artifacts" section; quickstart (zh/en), `docs/release-checklist.md`, and README (zh/en) link and describe the download/verify flow.

### Changed

- Structure (Go, behavior-preserving): `internal/channel/acp_usage.go` 998 → 844 lines; token/usage estimation pure helpers moved to `acp_usage_tokens.go` (168 lines), with new unit tests.
- Structure (web, behavior-preserving): `features/plugin-host/hostContentTabs.ts` 792 → 647 lines; layout persistence/parsing helpers moved to `hostContentTabsStorage.ts`, with new tests.

### Verified

- Web unit tests 346 pass / 9 skip / 0 fail; `tsc --noEmit` (web and root) 0 errors; `build:web` OK.
- Go `go test ./...` 36 packages ok (no failures); `gofmt -l .` clean.
- `scripts/smoke.sh` run against the deployed v0.2.14 gateway: all 7 checks PASS; release assets downloaded from GitHub and verified against `SHA256SUMS.txt`.


## [0.2.13] - 2026-12-19

Maintenance release: self-hosting and operations guide, plus the ninth behavior-preserving structure refactor.

### Added

- `docs/self-hosting.md` and `docs/self-hosting.en.md`: self-hosting guide covering environment variable reference (names, purposes, placeholder examples only), a hardened systemd unit, Nginx reverse proxy with WebSocket and HTTPS, backup/upgrade/rollback steps (referencing `scripts/smoke.sh` and `docs/release-checklist.md`), security notes, and troubleshooting. Linked from README / README.en / quickstart (zh + en).

### Changed

- Structure (Go, behavior-preserving): `internal/common/store/session_events.go` 872 → 476 lines; session replay/compaction/context pure helpers moved to `session_replay.go` (406 lines), with new tests in `session_replay_helpers_test.go`.
- Structure (web, behavior-preserving): `features/plugin-host/widgets/HostBotList.tsx` 987 → 831 lines; provider/slot option loading and pure parsing helpers moved to `hostBotListOptions.ts`, with new tests in `hostBotListOptions.test.ts`.

### Verified

- Web unit tests 342 pass / 9 skip / 0 fail; `tsc --noEmit` (web and root) 0 errors; `build:web` OK.
- Go `go test ./...` 36 packages ok (no failures); `gofmt -l .` clean.
- `scripts/smoke.sh` run against the deployed v0.2.13 gateway: all 7 checks PASS; login cycle, `/api/llm/status` encryption status, DB, env permissions, and post-marker logs verified.


## [0.2.12] - 2026-12-19

Maintenance release: automatic read-only online detection after adding a local machine, onboarding troubleshooting docs, and the eighth behavior-preserving structure refactor.

### Added

- Onboarding card: after generating a local-machine install command, it polls `GET /api/runtime/terminals` every 3 seconds for up to 5 minutes (read-only, timers cleaned up on unmount/close). When any terminal reports `online:true` it shows a green "device detected online" notice and switches the primary button to "Create assistant"; manual "Stop checking" / "Check again" and proceeding while offline remain available. Pure polling logic lives in `onboardingTerminalProbe.ts` with mock-API + fake-timer tests (online transition, timeout, stop/unmount cleanup, transient fetch errors).

### Changed

- Docs: `docs/quickstart.md`, `docs/quickstart.en.md`, and `docs/faq.md` (Chinese + English) now explain how to confirm a local machine came online and how to troubleshoot a device that stays offline.
- Structure (Go, behavior-preserving): `internal/common/store/bots.go` 903 → 748 lines; wake block parsing/encoding/due/merge/time helpers moved to `bot_wake.go` (162 lines), with new unit tests in `bot_wake_test.go`.
- The new-assistant workspace empty state already guides users to "Add local machine" / refresh after online; verified unchanged.

### Verified

- Web unit tests 339 pass / 9 skip / 0 fail; `tsc --noEmit` (web and root) 0 errors; `build:web` OK.
- Go `go test ./...` 36 packages ok (no failures).
- `scripts/smoke.sh` run against the deployed v0.2.12 gateway: all 7 checks PASS; login cycle, `/api/llm/status` encryption status, DB, env permissions, and post-marker logs verified.


## [0.2.11] - 2026-12-19

Maintenance release: read-only release smoke check and checklist, seventh behavior-preserving structure refactor, and synchronized deployment verification.

### Added

- `scripts/smoke.sh`: read-only post-deploy self-check (no DB writes, no login, no restarts). Verifies `/healthz` 200 + ok, `GET /` sha256 against local `index.html`, `/settings/models` 200, `/api/nope` 404, `/api/runtime/version?os=linux&arch=x64` version/sha256 against the local runtime artifact, unauthenticated `/api/llm/status` 401, pidfile process alive with `agent-go` cmdline, and reports log-tail `level=ERROR|panic|FATAL` counts (optional `--max-log-errors` threshold). Exits non-zero on any FAIL.
- `docs/release-checklist.md`: pre-release, release, build/deploy, post-deploy verification, and rollback checklist; linked from README / README.en / CONTRIBUTING / quickstart.
- CI: web job now validates `bash -n scripts/smoke.sh` in addition to `scripts/quickstart.sh`.

### Changed

- Structure (web, behavior-preserving): `features/plugin-host/widgets/HostBotSettingsModal.tsx` 1,104 → 972 lines; pure helpers moved to `botSettingsModel.ts` (settings toc, search catalog/filter, dialog title/search placeholder, empty-hit detection, submit-disabled state) with 9 new test groups in `botSettingsModel.test.ts`.
- Structure (Go, behavior-preserving): `internal/channel/host_rpc.go` 927 → 824 lines; form routing, session summary/paging/time formatting, and `channel.reply` delivery helpers moved to `host_rpc_format.go`, with new unit tests in `host_rpc_format_test.go`.

### Verified

- Web unit tests 334 pass / 9 skip / 0 fail; `tsc --noEmit` (web and root) 0 errors; `build:web` OK.
- Go `go test ./...` 36 packages ok (no failures).
- `scripts/smoke.sh` run against the deployed v0.2.11 gateway: all 7 checks PASS (healthz, index hash match, `/settings/models` 200, `/api/nope` 404, runtime version/sha256 match, unauthenticated 401, pidfile process alive).


## [0.2.10] - 2026-12-19

Maintenance release: sixth behavior-preserving structure refactor, real-LLM isolated end-to-end verification, and a bilingual FAQ.

### Added

- `docs/faq.md`: bilingual FAQ covering local-login safety, model configuration and secret encryption, adding a machine (`--no-restart` and ticket hygiene), Docker limitations, runtime artifact sources, and common error troubleshooting; linked from README and README.en.

### Changed

- Structure (behavior-preserving): `internal/bots/module.go` 923 → 762 lines; JSON serialization/validation helpers moved to `module_json.go`, with 6 new unit tests (`module_json_test.go`).
- Structure (web): `features/plugin-host/AutoAIHostApp.tsx` extracts `widgets/HostSidebarRail.tsx`, `hostAuthGate.tsx`, `hostDismissFlags.ts`, and `useDismissibleFlag.ts`, with new unit tests.

### Verified

- Web unit tests all pass (0 fail); `tsc --noEmit` (web and root) 0 errors; `build:web` OK.
- Go `go test ./...` 36 packages ok (no failures).
- Isolated end-to-end run with a real model reply (temporary PostgreSQL on 56432 + gateway on 18766 + runtime started directly with `AUTOAI_CONFIG`): login → device ticket → runtime online (`rt-ab4be26213411de7`) → assistant created → `/ws` listen + prompt → real assistant reply (`channel.reply` "收到回复") and `turn.terminal`; request-to-terminal ~1.26s, 0 `session.error`, events persisted to `agent.session_events` (54 rows). No live port (18080 / 15432) or host process was touched; all temporary processes, data and directories were removed afterwards.


## [0.2.9] - 2026-12-19

Maintenance release: fifth behavior-preserving structure refactor, plus an isolated end-to-end verification of the core flow (device ticket → runtime registration → assistant → first message).

### Changed

- Structure (behavior-preserving): `internal/channel/manager.go` 1,108 → 912 lines; turn cancellation/finalization moved to `manager_turn_mode.go` (135 lines) and browser event fan-out (`NotifyBrowserSessionMeta` and broadcast helpers) to `manager_broadcast.go` (80 lines).
- Structure (web): `features/plugin-host/widgets/HostBotList.tsx` 1,261 → 987 lines; the avatar rail card moved to `HostBotRailItem.tsx` (294 lines) and its pure helpers (`clamp`, `railCardPlacement`, `railItemDutyBrief`, `railItemStatusLabel`, `railItemWorkspaceLabel`) to `hostBotRailItemModel.ts`, with 9 new unit tests.

### Verified

- Web unit tests 319 pass / 9 skip / 0 fail; `tsc --noEmit` (web and root) 0 errors; `build:web` OK.
- Go `go test ./...` 36 packages ok (no failures).
- Isolated end-to-end run (temporary PostgreSQL on 55432 + gateway on 18765 + runtime started directly with `AUTOAI_CONFIG`): device ticket created, runtime registered online (`rt-ab4be26213411de7`), assistant created, `/ws` listen received `session.snapshot` / `session.ready`, the first message was delivered and answered with a structured `session.error` (no model provider configured in the isolated environment), and the event was persisted to `agent.session_events`. No live port (18080 / 15432) or host process was touched; all temporary processes, data and directories were removed afterwards.

## [0.2.8] - 2026-12-19


### Changed

- Structure (behavior-preserving): `internal/channel/manager.go` 1,296 → 1,108 lines; session workspace resolution (`writeAttachEnv`, `FixSessionWorkspace`, `migrateSessionWorkspaceDevice`, `resolveSessionWorkspaceDevice`, `onlineUserWorkspaceDevice`) moved to `manager_session_workspace.go` (111 lines), and turn runtime tracking (`IsSessionTurnRunning`, `SessionTurnRuntimeSnapshot`, `trackTurnRuntime`, `clearTurnRuntime`) moved to `manager_turn_runtime.go` (98 lines).
- Structure (web): `features/plugin-host/AutoAIHostApp.tsx` 2,104 → 1,951 lines; the home view moved to `widgets/HostHome.tsx` (104 lines) and pure helpers (`SessionBucket`, `emptyBucket`, `errorText`, `hostEntryView`, `authIdentity`, `selectedWorkspaceId`, `dutyBrief`) to `autoAIHostAppModel.ts` (56 lines), with a new unit test file.

### Docs

- README (zh/en) top rewritten: one-line positioning, CI / release / license badges, 30-second highlights, workbench screenshot, and a prominent quickstart entry.
- New `docs/quickstart.md` and `docs/quickstart.en.md`: the 5-minute path from install (script / Docker / manual) → sign-in → model setup → add a local machine → create an assistant → send the first message, plus troubleshooting.

### Verified

- Web unit tests 310 pass / 9 skip / 0 fail; `tsc --noEmit` (web and root) 0 errors; `build:web` OK.
- Go `go test ./...` 36 packages ok (no failures).

## [0.2.7] - 2026-12-19

Patch release fixing local development re-login after logout (no gateway restart needed) and continuing the behavior-preserving structure refactor with ACP format helpers.

### Fixed

- Local login (`WS_LOCAL_LOGIN=1`): `POST /api/auth/logout` deletes the `local-dev` web session, which previously left `/api/auth/local/login` returning 401 until the gateway restarted. `/api/auth/local/login` now idempotently re-creates/refreshes the `local-dev` session (still only when `WS_LOCAL_LOGIN=1`) before issuing the cookie, so logout → local login → logout → local login works repeatedly. Startup initialization shares the same helper.

### Changed

- `internal/channel`: pure ACP tool/result/diff formatting helpers (`acpToolUseMessage`, `acpToolResultMessage`, `acpKindToToolName`, `acpToolDisplayName`, `acpToolInput`, `acpRawOutputText`, `acpDiffBlockText`, etc.) moved from `stdout_dispatch.go` into `stdout_dispatch_acp_format.go`; behavior and signatures are unchanged. Added table tests for the extracted helpers.

### Verified

- Go unit test covers two consecutive logout → `/api/auth/local/login` (302 + cookie) → `/api/auth/me` (`localLogin=true`, `user.id=local`) cycles, session expiry re-creation, and that the endpoint stays 404 when `WS_LOCAL_LOGIN` is disabled.
- Live deployment: curl cycle and browser logout → login both succeed without restarting the gateway.

## [0.2.6] - 2026-12-19

Patch release with the second behavior-preserving structure refactor (compact tool-result helpers and history wire helpers), refreshed login/assistant screenshots, and UI spot checks.

### Changed

- `internal/agentloop`: tool_use/tool_result normalization helpers (`sealMissingToolResults`, `groupMessagesByAPIRound`, `truncateHeadForPTLRetry`, block filters) moved from `compact.go` into `compact_tool_results.go`; behavior and signatures are unchanged. Added table tests for the extracted helpers.
- `internal/common/store`: history wire slimming helpers (tool title/input trimming, context-usage resolution) moved from `session_events.go` into `session_events_wire.go`; exported API and response shape are unchanged.
- Refreshed `docs/images/login.png` and `docs/images/new-assistant.png` to match the current UI.

### Verified

- Local-login notice close button: click hides the banner and writes `autobot.localLoginNotice.dismissed=1`; clearing the key restores it on reload.
- Provider presets fill only protocol/base URL/model fields, never keys, and never save automatically (provider list and `agent.llm_providers` stay empty).

## [0.2.5] - 2026-12-19

Patch release with the first behavior-preserving structure refactor of the Go gateway, refreshed UI screenshots, and documentation updates.

### Changed

- `internal/gateway`: static/SPA handlers (root, static files, downloads, SPA fallback and path helpers) moved from `gateway.go` into `static.go`; routes, responses, caching headers and log behavior are unchanged. Added table tests for the static route helpers.
- `internal/desktop`: shell and PowerShell installer renderers (`renderInstallSH`, `renderInstallPS1`) moved from `runtime_install.go` into `runtime_install_sh.go` and `runtime_install_ps1.go`; generated install scripts are byte-for-byte unchanged.
- Refreshed `docs/images/onboarding.png`, `model-settings.png`, `model-provider-form.png` and `workbench-empty.png` to match the current UI (local-login notice bar, "添加本机" onboarding action, encrypted-storage status line, provider presets).

## [0.2.4] - 2026-12-19

Patch release adding credential-encryption visibility, provider presets, the local-login security notice, and broader rotation/migration tests.

### Added

- `GET /api/llm/status` now includes an `encryption` object (`enabled`, `keyVersion`, `plaintextCompatible`) describing the key configuration without exposing any key or ciphertext. The web model settings status card shows one line for the encryption state (encrypted vs. plaintext-compatibility warning).
- `llm-secrets-migrate` now re-encrypts old-version ciphertext to the current key version in encrypt mode (key rotation), keeping repeated runs idempotent; fail-closed key configuration is covered by integration tests.
- Quick presets in the **Add provider** form (OpenAI 兼容 / DeepSeek / Anthropic / 自定义): clicking one fills only protocol, base URL and a suggested model name — never API keys — and never saves automatically; users can still edit every field.
- `GET /api/auth/me` now returns a `localLogin` boolean reflecting the runtime `WS_LOCAL_LOGIN` state (no other configuration is exposed). While local-login mode is enabled, the logged-in workbench shows a dismissible yellow banner warning that it is for local evaluation only and must not be exposed publicly or used in production.

### Changed

- `docs/llm-providers-secrets.md` documents the status API field, rotation re-encryption and the expanded test coverage (secretbox status helpers, multi-version key rotation, migrate tool dry-run/encrypt/idempotency/decrypt/rotation).
- `docs/llm-config.md` (plus README / README.en) documents provider presets, the status-card encryption line and the current credential-encryption behavior.

## [0.2.3] - 2026-12-19

Patch release introducing provider credential encryption at rest (`internal/secretbox`), the `llm-secrets-migrate` backfill helper, and a precise gitleaks allowlist for CI.

### Added

- Static encryption for model provider credentials: `internal/secretbox` (AES-256-GCM, `AUTOBOT_SECRET_KEY` / multi-version `AUTOBOT_SECRET_KEYS`, `enc:v1:...` format with provider/field AAD) and `llm-secrets-migrate` helper (`--dry-run`, encrypt, `--decrypt` rollback). `agent.llm_providers` writes are sealed and reads transparently decrypt; legacy plaintext remains readable and unconfigured keys fall back to plaintext with a one-time warning.

### Changed

- `docs/llm-providers-secrets.md` now documents the implemented format, environment variables, migration commands and test coverage.
- CI secret scanning now ships a `.gitleaks.toml` that allowlists only documented package paths and environment variable names, keeping default rules and full-history scanning.

## [0.2.2] - 2026-12-19

Patch release collecting the P3 usability/community work: onboarding add-local-machine flow, community files, public launch overview and provider secret-encryption design.

### Added

- First-run onboarding now offers a direct **Add local machine** action that generates install commands with `--no-restart` and one-time-token safety guidance, and leads into creating the first assistant.
- Community files: YAML issue forms (bug report / feature request), PR template checklist, GitHub Security Advisory guidance in `SECURITY.md`, and CONTRIBUTING links.
- Public launch overview in `docs/launch.md` and provider secret encryption design in `docs/llm-providers-secrets.md` (design only; no schema/code change).

### Changed

- `llm-providers-secrets.md` documents the recommended AES-256-GCM encryption, key rotation and backfill plan for `agent.llm_providers` credentials.
- README links updated for launch overview, roadmap and provider-secrets design.
- Refreshed the onboarding screenshot to include the **Add local machine** action.

## [0.2.1] - 2026-12-19

Patch release for the `/settings/models` deep link, UI screenshots, and CI Docker Compose config validation.

### Added

- `/settings/models` deep link: a React route opens the standalone model settings dialog directly (closing returns to `/`); works even without an existing assistant.
- UI screenshots in `docs/images/`: first-run onboarding card, model settings dialog, and add-provider form, referenced from the Chinese and English READMEs.

### Fixed

- Gateway static serving now returns the SPA `index.html` (200, `text/html`, `no-store`) for `/settings/models` and other extensionless HTML navigation, instead of 404. Missing assets, `/api/*`, `/downloads`, path traversal attempts, and non-HTML requests still return 404; covered by gateway tests.

### Changed

- CI web job now validates `docker compose -f docker-compose.yml config`.

## [0.2.0] - 2026-12-19

Third public release: zero-config local login, model provider management (API + UI + standalone entry + onboarding), Docker Compose quick start, and v0.1.x-era install/brand improvements.

### Added

- Model configuration API: `GET/POST/PUT /api/llm/providers`, `DELETE /api/llm/providers/{id}`, `POST /api/llm/providers/{id}/default`, `POST /api/llm/providers/{id}/test`, and `GET /api/llm/status`, backed by `agent.llm_providers` (migration 065). Responses expose only `hasApiKey`/`hasAuthToken`, never the secrets.
- Web model settings page: a new **Models** tab in assistant settings shows the active default source/provider and supports provider create/edit/delete, default switching, and connectivity tests. Secrets are never displayed.
- Standalone model settings entry (available with no assistant) and a dismissible three-step first-run onboarding card on the empty workbench; the new-assistant model selector now reads providers from the model settings API (falling back to the llm plugin).
- Docker quick start: multi-stage `Dockerfile` (web + Go gateway), `docker-compose.yml` (gateway + PostgreSQL with local demo login), `.dockerignore`, and README instructions.
- Public roadmap in `docs/roadmap.md`, linked from the Chinese and English READMEs.
- `scripts/quickstart.sh`: one-command local setup (dependency checks, `.env` bootstrap, managed local dev PostgreSQL, on-demand web/server/runtime builds, local login and model hints; `--dry-run`, `--no-runtime`, `--force-build`).

### Fixed

- Auth: with `WS_LOCAL_LOGIN=1`, the gateway now auto-provisions/refreshes the `local-dev` web session during auth initialization and logs a clear local-development-only warning. Behavior is unchanged when `WS_LOCAL_LOGIN` is not `1` (no session row is created, no warning is logged).

### Changed

- Default model resolution now prefers a database-backed default provider (hot lookup, no gateway restart) over the `LLM_*` environment variables, falling back to env when no DB default exists. Error messages now point to the settings page.
- Simplified the README quick start to lead with `scripts/quickstart.sh`; manual steps remain under "Manual setup (advanced)".
- Updated the `autoai-logo-lockup.png` wordmark to autobot while keeping the file name and 1078x323 dimensions.
- CI: added a `bash -n scripts/quickstart.sh` syntax check to the web job.

## [0.1.2] - 2026-12-19

Maintenance release for the autobot rename and canonical repository URL (the TypeScript 7 and cpal 0.18 migrations were shipped in v0.1.1).

### Changed

- Renamed the product to autobot across the web UI, documentation, package metadata, mobile strings, and the server login-return page.
- Pointed repository, clone, package, and changelog URLs to `https://github.com/songzhang-coder/autobot`.

## [0.1.1] - 2026-12-19

Second public release: installer hardening, docs/compliance updates, dependency upgrades, and TypeScript 7 / cpal 0.18 migrations.

### Added

- Docs: add real local-deployment screenshots in `docs/images/` and a reproducible quick-start demo in `docs/demo.md`, linked from the Chinese and English READMEs.

### Changed

- Docs: note that an incomplete default model config (`LLM_*`) fails at gateway startup with `default model config invalid` instead of only on the first turn; an all-empty `LLM_*` still starts and reports "未配置模型…" on the first turn.
- Docs/compliance: add the Flutter mobile license inventory (`apps/mobile/pubspec.lock`, 56 hosted packages: BSD-3-Clause 50 / MIT 3 / Apache-2.0 3), expand `NOTICE` with H.264/AVC and WebRTC patent/export notices and Independent JPEG Group attribution, and document the engineering compliance self-assessment in `docs/licenses/` (not legal advice; see `NOTICE`).
- Docs: document installer verification scope — the Linux installer has 14 installer unit tests, static audit, and isolated validation; the Windows/macOS installers only have static/text-assertion unit tests, and real-machine installation and the real restart path remain unverified.
- Dependencies: upgrade `react-router-dom` 7.18.1 → 7.18.7 (#11), `@types/bun` 1.3.11 → 1.4.5 (#12), and `screencapturekit` 11.1.2 → 12.0.2 (#10).
- Migrated the web toolchain to TypeScript 7.0.2 (#9): removed the unsupported `baseUrl` option, made the `@/*` path alias relative, and aligned TypedArray generics and `fetch` body types.
- Upgraded `cpal` 0.15.3 → 0.18.2 (#6) and adapted `apps/runtime/src/audio/cpal_io.rs` to the cpal 0.18 API (device descriptions, `SampleRate` alias, `StreamConfig` by value).

### Fixed

- Linux installer: guard `loginctl enable-linger` behind a non-interactive user-systemd check (`/run/user/$UID/systemd/private`, `</dev/null`, bounded timeout) so hosts without D-Bus/polkit (for example CentOS 7) skip linger and fall back to `nohup` instead of blocking on a password prompt; verify the runtime process/unit is alive after start and print a `runtime.log` tail and exit non-zero on failure instead of reporting success; preflight glibc >= 2.34 before downloading (systems such as CentOS 7 with glibc 2.17 are rejected with a clear error; undetectable glibc is allowed).

### Removed

- Removed internal-only `.auto/test/` fixtures and enterprise `deploy/gitlab/` compose examples; updated docs/tests references accordingly.

## [0.1.0] - 2026-12-18

First public open-source release.

### Added

- **Go WebSocket gateway (`agent-go`)**: `/ws` realtime channels, assistant/bot
  and session management, PostgreSQL persistence (`agent` and `taskindex`
  schemas with automatic migrations), and HTTP APIs for auth, sessions,
  plugins, and runtime devices.
- **Agent runtimes**: in-process AgentLoop for OpenAI/Anthropic-compatible
  model providers, plus a Cursor ACP backend that connects to a user-installed
  Cursor CLI.
- **Web workbench** (React + Vite): chat and assistant settings, plugin store
  and plugin settings, file tabs, remote-control workspace, and built-in help.
- **Headless runtime (`autoai-runtime`, Rust)**: `exec` / `fs` / `pty` / `proc`
  / `search` / `rc` / `computer` data plane, outbound `/ws/device` connection,
  remote-control v2, WebRTC media path, audio capture, and X11/CDP input on
  supported targets.
- **Remote MCP and plugin platform**: plugin contract and SDK packages, plugin
  kernel, skill support, and an optional GitLab-backed plugin store.
- **Authentication**: Google OAuth, enterprise OIDC SSO, and a local
  development login (`WS_LOCAL_LOGIN=1`).
- **Execution environments**: local-machine and SSH runtime installation,
  plus optional build scripts for Ubuntu cloud-desktop and Kylin V10 desktop
  images.
- **Flutter mobile client** (`apps/mobile`): Android-first bot main-session
  chat and a local remote-control foreground service (iOS target present with
  a stubbed runtime channel).
- **Build and CI tooling**: `build:web` / `build:server` / `build:runtime`
  scripts, RPM-layout launcher packages, install scripts for Linux/Windows,
  GitHub Actions CI (gitleaks, Go, Web, Rust) and Dependabot updates.
- **Open-source project files**: MIT `LICENSE`, `NOTICE`, bilingual READMEs,
  `CONTRIBUTING.md`, `CODE_OF_CONDUCT.md`, `SECURITY.md`, issue/PR templates.
- Third-party license inventory summary (`docs/licenses/third-party-inventory.md`)
  with regeneration steps and a non-legal-advice notice; CC-BY-4.0 attribution
  added to `NOTICE`.
- MIT `LICENSE` file for `packages/agent` (the file was already listed in the
  package `files` field but missing from the tree).
- `license`, `repository` metadata in `apps/runtime/Cargo.toml`.
- Flutter client CI workflow (`.github/workflows/flutter.yml`).
- CI hardening: the Go test step now runs under bash with pipefail so failures
  are not masked by tee; per-job `timeout-minutes` added for the ci and
  flutter workflows.
- `autoai-runtime --config PATH` (highest-priority config path) and
  `--no-env-overrides`: explicit isolation from inherited `AUTOAI_CONFIG` /
  `AUTOAI_RUNTIME_URL` / `AUTOAI_RUNTIME_TOKEN`, with a warning when those
  variables are ignored.
- Windows install script switches `-NoRestart`, `-DryRun`, `-ConfigPath`, and
  `--no-restart` support for the macOS install branch.

### Documentation

- Added this `CHANGELOG.md`.
- Documented runtime config precedence and how to run an isolated second
  runtime without taking over the host workspace (`docs/runtime-host.md`,
  `README.md`, `README.en.md`).
- Documented Windows/macOS installer safety switches and backup behavior.

### Fixed

- Isolated runtimes no longer silently ignore `--config` or pick up inherited
  host runtime environment variables; `--config` / `--no-env-overrides` now
  ignore `AUTOAI_CONFIG` / `AUTOAI_RUNTIME_URL` / `AUTOAI_RUNTIME_TOKEN` and
  print a warning, preventing accidental host-workspace takeover and
  `Connection reset` reconnect loops.
- Default model validation now rejects a non-`cursor` default model without
  `LLM_API_KEY` or `LLM_AUTH_TOKEN` at startup/check time with a clear message,
  instead of letting a message turn call the upstream and surface only an
  HTTP 401.
- Windows and macOS install branches now back up existing `config.json`,
  binaries and the macOS `.app` bundle as `*.bak.<timestamp>` before
  overwriting. They stop only the runtime identified by this config's pidfile
  and matching binary path / `AUTOAI_CONFIG`, removing global
  `Get-Process -Name autoai-runtime | Stop-Process`, `pkill -f` and
  unconditional `launchctl bootout`; a macOS LaunchAgent plist pointing at a
  different config is refused instead of overwritten.
- The Linux install script (also used for Android) backs up the existing
  `config.json` and runtime binary as `*.bak.<timestamp>` before overwriting,
  stops only the runtime recorded in this config's pidfile (after checking the
  command line is `autoai-runtime` and `AUTOAI_CONFIG` matches), never runs a
  global `systemctl --user stop` or broad `pkill -f`, and supports
  `--no-restart`, `--dry-run`, and `--config PATH`.
- Desktop idle sweep now skips quietly when Docker is unavailable (Docker CLI
  missing or daemon/socket unreachable), logging at debug level instead of a
  `WARN docker ps` every 5 minutes.
- Web unit tests for bot task timestamps are timezone-independent (they build
  local ISO timestamps instead of fixed UTC strings), so they pass in the
  system default timezone and under `TZ=UTC`.

### Security

- Outbound telemetry integrations (OpenTelemetry, GrowthBook, Sentry) are
  removed or stubbed; the default deployment does not report usage data.

[Unreleased]: https://github.com/songzhang-coder/autobot/compare/v0.2.23...HEAD
[0.2.23]: https://github.com/songzhang-coder/autobot/compare/v0.2.22...v0.2.23
[0.2.22]: https://github.com/songzhang-coder/autobot/compare/v0.2.21...v0.2.22
[0.2.21]: https://github.com/songzhang-coder/autobot/compare/v0.2.20...v0.2.21
[0.2.20]: https://github.com/songzhang-coder/autobot/compare/v0.2.19...v0.2.20
[0.2.19]: https://github.com/songzhang-coder/autobot/compare/v0.2.18...v0.2.19
[0.2.18]: https://github.com/songzhang-coder/autobot/compare/v0.2.17...v0.2.18
[0.2.17]: https://github.com/songzhang-coder/autobot/compare/v0.2.16...v0.2.17
[0.2.16]: https://github.com/songzhang-coder/autobot/compare/v0.2.15...v0.2.16
[0.2.15]: https://github.com/songzhang-coder/autobot/compare/v0.2.14...v0.2.15
[0.2.14]: https://github.com/songzhang-coder/autobot/compare/v0.2.13...v0.2.14
[0.2.13]: https://github.com/songzhang-coder/autobot/compare/v0.2.12...v0.2.13
[0.2.12]: https://github.com/songzhang-coder/autobot/compare/v0.2.11...v0.2.12
[0.2.11]: https://github.com/songzhang-coder/autobot/compare/v0.2.10...v0.2.11
[0.2.9]: https://github.com/songzhang-coder/autobot/releases/tag/v0.2.9
[0.2.8]: https://github.com/songzhang-coder/autobot/releases/tag/v0.2.8
[0.2.7]: https://github.com/songzhang-coder/autobot/releases/tag/v0.2.7
[0.2.6]: https://github.com/songzhang-coder/autobot/releases/tag/v0.2.6
[0.2.5]: https://github.com/songzhang-coder/autobot/releases/tag/v0.2.5
[0.2.4]: https://github.com/songzhang-coder/autobot/releases/tag/v0.2.4
[0.2.3]: https://github.com/songzhang-coder/autobot/releases/tag/v0.2.3
[0.2.2]: https://github.com/songzhang-coder/autobot/releases/tag/v0.2.2
[0.2.1]: https://github.com/songzhang-coder/autobot/releases/tag/v0.2.1
[0.2.0]: https://github.com/songzhang-coder/autobot/releases/tag/v0.2.0
[0.1.2]: https://github.com/songzhang-coder/autobot/releases/tag/v0.1.2
[0.1.1]: https://github.com/songzhang-coder/autobot/releases/tag/v0.1.1
[0.1.0]: https://github.com/songzhang-coder/autobot/releases/tag/v0.1.0
