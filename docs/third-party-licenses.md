# 第三方依赖许可摘要（Third-Party Licenses）

> 本文件是面向贡献者与分发者的**许可类型摘要**（只列项目名/包名与许可证类型），不是逐包全文清单，也不构成法律意见。
> 完整汇总与合规自查结论见 [licenses/third-party-inventory.md](licenses/third-party-inventory.md)，重新扫描命令见 [licenses/README.md](licenses/README.md)，仓库根声明见 [NOTICE](../NOTICE)。

统计基线：`a0fec62a`（2026-12-25 P102 复核，基线 commit：Go 6 直接 + 6 间接、Cargo 锁文件 373 包 / 338 个唯一包名、Bun 直接依赖 14、Flutter 60 条，与当前锁文件逐项一致；口径与 [licenses/third-party-inventory.md](licenses/third-party-inventory.md) 相同）。

## 结论一览

| 生态 | 清单来源 | 包数 | 许可类型 | 强 copyleft |
|---|---|---:|---|---|
| Rust（runtime） | `apps/runtime/Cargo.lock` | 373（含本项目 1 个） | MIT / Apache-2.0 / BSD-2/3-Clause / ISC / Zlib / Unlicense / Unicode-3.0 / CDLA-Permissive-2.0 等宽松许可 | 无（`r-efi` 为 `MIT OR Apache-2.0 OR LGPL-2.1-or-later` 三选一，按 MIT/Apache-2.0 分支使用） |
| Go（网关） | `apps/server/go.mod` | 6 直接 + 6 间接 | BSD-3-Clause / BSD-2-Clause / MIT / Apache-2.0 | 无 |
| Web / Bun | 根 `package.json`、`apps/web/package.json`、`bun.lock` | 直接依赖 14；安装树 111 个包 | MIT（93）/ ISC（12）/ Apache-2.0（3）/ BSD-3-Clause（1）/ CC-BY-4.0（2） | 无 |
| Flutter 移动端 | `apps/mobile/pubspec.lock` | 60 条（hosted 56 + SDK 4） | BSD-3-Clause（50）/ MIT（3）/ Apache-2.0（3） | 无 |

## Rust（`apps/runtime`）

373 个包（372 个外部包）全部为宽松许可，无 GPL / AGPL / SSPL。主要表达式：`MIT OR Apache-2.0`（212）、`Apache-2.0 OR MIT`（35）、`MIT`（31）、`Unicode-3.0`（18）、`MIT/Apache-2.0`（16）、`Unlicense OR MIT`（9）、`Zlib OR Apache-2.0 OR MIT`（9），其余为 BSD / ISC / Zlib / CDLA 等单表达式。

内嵌源码：`termios 0.2.2`（MIT，Copyright (c) 2015 David Cuddeback）位于 `apps/runtime/third_party/termios`，经 Cargo `[patch.crates-io]` 覆盖 crates.io 版本（兼容 Android）；当前 `portable-pty 0.9.0` 使用 `serial2`，该 patch 在 `Cargo.lock` 中记为 `[[patch.unused]]`、未进入依赖图，不计入 373 个包；原 `LICENSE` 随源码保留，并在根 `NOTICE` 署名。

需要保留署名或特别说明的直接依赖：

| 项目 | 版本 | 许可证 | 说明 |
|---|---|---|---|
| OpenH264（`openh264` / `openh264-sys2`） | 0.9.10 | BSD-2-Clause | 产物从源码静态编译；BSD 不授予 H.264/AVC 专利，分发含编码器的二进制前请阅读 `NOTICE` 的 H.264/AVC 专利声明 |
| `jpeg-encoder` | 0.6.1 | (MIT OR Apache-2.0) AND IJG | 需保留 Independent JPEG Group 致谢（已写入 `NOTICE`） |
| `webrtc` / `webrtc-*` | `webrtc 0.12.0` 等 | MIT OR Apache-2.0 | 纯 Rust 实现；含 DTLS/SRTP，需自行评估出口/加密合规 |
| `cpal` / `gethostname` / `waitgroup` | `cpal 0.18.2` 等 | Apache-2.0 | 保留 LICENSE / NOTICE |
| `webpki-roots` | 0.26.11 / 1.0.12 | CDLA-Permissive-2.0 | 数据类宽松许可 |

其余直接依赖（均为 MIT / Apache-2.0 / BSD / Unlicense 类）：`apple-cf` 0.12.0、`base64` 0.23.1（锁中另有传递依赖 0.22.1）、`bytes` 1.12.2、`futures-util` 0.3.34、`globset` 0.4.22、`grep-regex` 0.1.15、`grep-searcher` 0.1.18、`ignore` 0.4.35、`libc` 0.2.191、`png` 0.17.16、`portable-pty` 0.9.0、`rustls` 0.23.49、`screencapturekit` 12.0.2、`serde_json` 1.0.157、`sha2` 0.11.3（锁中另有传递依赖 0.10.9）、`tokio` 1.54.1、`tokio-tungstenite` 0.26.2、`tokio-util` 0.7.20、`tungstenite` 0.26.2、`windows` 0.61.3 / 0.62.2、`x11rb` 0.13.2。

## Go（`apps/server`）

| 项目 | 版本 | 许可证 |
|---|---|---|
| `github.com/google/uuid` | v1.6.0 | BSD-3-Clause |
| `github.com/gorilla/websocket` | v1.5.3 | BSD-2-Clause |
| `github.com/jackc/pgx/v5` | v5.13.0 | MIT |
| `github.com/robfig/cron/v3` | v3.0.1 | MIT |
| `github.com/santhosh-tekuri/jsonschema/v5` | v5.3.1 | Apache-2.0 |
| `golang.org/x/sync` | v0.25.0 | BSD-3-Clause |
| `github.com/jackc/pgpassfile` | v1.0.0 | MIT |
| `github.com/jackc/pgservicefile` | v0.0.0-20240606120523-5a60cdf6a761 | MIT |
| `github.com/jackc/puddle/v2` | v2.2.4 | MIT |
| `github.com/stretchr/testify` | v1.12.1 | MIT |
| `go.yaml.in/yaml/v3` | v3.0.6 | MIT 或 Apache-2.0（双许可，按需选择） |
| `golang.org/x/text` | v0.45.0 | BSD-3-Clause |

## Web / Bun

直接依赖（14 个）：

| 项目 | 版本 | 许可证 |
|---|---|---|
| `@vscode/codicons` | 0.0.45 | CC-BY-4.0（图标/字体；代码 MIT）— 需保留署名 |
| `caniuse-lite`（传递/构建期） | — | CC-BY-4.0 — 需保留署名 |
| `marked` | 18.4.2 | MIT |
| `qrcode` | 1.5.4 | MIT |
| `react` / `react-dom` | 19.3.1 | MIT |
| `react-router-dom` | 7.18.8 | MIT |
| `@types/qrcode` | 1.5.6 | MIT |
| `@types/react` | 19.3.4 | MIT |
| `@types/react-dom` | 19.3.0 | MIT |
| `@types/bun`（根） | 1.5.0 | MIT |
| `@vitejs/plugin-react` | 4.7.0 | MIT |
| `typescript`（web 与根） | 7.1.2 | Apache-2.0 |
| `vite` | 6.4.6 | MIT |

传递依赖（安装树 111 个包/版本组合）：MIT 93、ISC 12、Apache-2.0 3、BSD-3-Clause 1、CC-BY-4.0 2；无 GPL / AGPL / SSPL。

## Flutter 移动端（`apps/mobile`）

`pubspec.lock` 共 60 条：hosted 包 56 个（BSD-3-Clause 50 / MIT 3 / Apache-2.0 3）+ Flutter SDK 包 4 个（`flutter`、`flutter_test`、`flutter_web_plugins`、`sky_engine`，BSD-3-Clause，随 Flutter SDK 分发）。发布 APK/IPA 时需保留 Flutter 引擎/SDK 的许可声明与 Android 构建工具链（NDK/Gradle/AGP/Kotlin）自身声明。

## 分发义务速查

1. 保留根 `LICENSE`（MIT）、`NOTICE` 与本目录清单。Docker 镜像（`/app/LICENSE`、`/app/NOTICE`）与 Release 的 `autobot-web-<version>.tar.gz`（包根目录 `LICENSE`、`NOTICE`）已随分发物携带这两份文书。
2. 保留 `@vscode/codicons`、`caniuse-lite` 的 CC-BY-4.0 署名与 `jpeg-encoder` 的 IJG 致谢（均已写入 `NOTICE`）。
3. 分发含 OpenH264 的 runtime 二进制前，自行评估 H.264/AVC 专利许可与 WebRTC/DTLS 的出口/加密声明义务（详见 `NOTICE` 与 `licenses/third-party-inventory.md`）。
4. 本仓库不附带 Cursor CLI 等专有 Agent 二进制，其许可由用户自行安装的发行版覆盖。
