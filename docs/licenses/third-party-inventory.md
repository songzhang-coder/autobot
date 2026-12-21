# 第三方依赖许可证汇总清单

> **非法律意见声明**：本文件是工程侧对依赖清单的自动化汇总与初步分类，**不构成法律意见**，也不能替代针对具体分发方式（源码、二进制、镜像、移动端安装包）或司法辖区的专业法律意见。已完成工程合规自查结论，见文末「合规自查结论与分发义务」及仓库根 `NOTICE`；如有具体专利、出口或再分发疑问，请咨询专业律师。

- 基线：`d549702554bbf90237f986097bfb51a8c4b14c87`（2026-12-21 P81 复核，基线 commit）：Go 12 项（6 直接 + 6 间接）、Cargo 直接依赖 31 行（锁文件 370 个包 / 341 个唯一包名）、Bun 直接依赖 14 行、Flutter 锁 60 条（hosted 56 + sdk 4）与当前 `apps/server/go.mod` / `apps/runtime/Cargo.lock` / `bun.lock` / `apps/mobile/pubspec.lock` 逐项比对一致（Bun：TypeScript 7.1.2、react-router-dom 7.18.8、`@types/react` 19.3.4、`@types/react-dom` 19.3.0；Go 与 Flutter 依赖无变化）。2026-12-20 P58 曾补入 Go 间接依赖 `testify`、`go.yaml.in/yaml/v3` 并更新 Cargo/Bun 版本（`apple-cf` 0.12.0、`cpal` 0.18.2、`screencapturekit` 12.0.2）。
- 范围：`apps/runtime/Cargo.lock`（Rust）、`apps/server/go.mod` / `go.sum`（Go）、`apps/web/package.json` 与根 `package.json` / `bun.lock`（Bun/JS）、`apps/mobile/pubspec.yaml` / `pubspec.lock`（Flutter 移动端）；Rust 侧包含内嵌源码 `apps/runtime/third_party/termios`（`termios 0.2.2`，MIT，经 Cargo `[patch.crates-io]` 供 `portable-pty → serial-unix` 使用，已计入 370 个 Cargo 包，原 `LICENSE` 随源码保留并在根 `NOTICE` 署名）。
- 不在本表范围：构建机工具链与 SDK 本身（Go/Bun/Rust/Flutter SDK/Android SDK/Gradle 等；Flutter SDK/引擎声明见 Flutter 章节提示）、用户自行安装的 Cursor CLI 等专有二进制。
- 本文件只保留汇总结论；自动生成的逐包全文（HTML/CSV）体积较大，不提交到仓库，按 [README.md](README.md) 的命令在本地重现。

## 结论摘要

| 生态 | 清单位置 | 包数 | 许可结论 |
|---|---|---:|---|
| Rust（runtime） | `apps/runtime/Cargo.lock` | 370（含本项目 `autoai-runtime` 1 个） | 其余 369 个全部为宽松许可（MIT / Apache-2.0 / BSD / ISC / Zlib / Unlicense / Unicode-3.0 / CDLA-Permissive-2.0）；无 GPL / AGPL / SSPL。`r-efi` 提供 `MIT OR Apache-2.0 OR LGPL-2.1-or-later` 三选一，可按非 LGPL 分支使用。`openh264` / `openh264-sys2` 为 BSD-2-Clause，产物已静态包含从源码编译的 OpenH264；H.264/AVC 专利不随 BSD 授予，专利/分发结论见「合规自查结论与分发义务」。`jpeg-encoder` 含 IJG 条款需保留致谢（已入 `NOTICE`）。 |
| Go（网关） | `apps/server/go.mod` | 6 直接 + 6 间接 | 全部宽松：BSD-3-Clause / BSD-2-Clause / MIT / Apache-2.0，无 copyleft。 |
| Web / Bun | 根 `package.json`、`apps/web/package.json`、`bun.lock` | 直接依赖 14（含工作区根 devDependencies）；本地安装树 111 个包 | 全部为 MIT / ISC / Apache-2.0 / BSD-3-Clause / CC-BY-4.0；无 GPL / AGPL。`@vscode/codicons` 与 `caniuse-lite` 为 CC-BY-4.0，**需保留署名**（已写入仓库根 `NOTICE`）。 |
| Flutter 移动端 | `apps/mobile/pubspec.yaml` / `pubspec.lock` | 60 条：hosted 包 56 + SDK 包 4 | 56 个 hosted 包全部宽松：BSD-3-Clause 50 / MIT 3 / Apache-2.0 3；无 MPL/LGPL/GPL 等限制性许可、无未知许可。SDK 包来自 Flutter SDK（`source: sdk`）；发布 APK/IPA 仍需保留 Flutter 引擎/SDK 与构建工具（Android NDK/Gradle/AGP/Kotlin）的声明。 |

## Rust（`apps/runtime`）

统计命令：`cargo metadata --manifest-path apps/runtime/Cargo.toml --format-version 1 --locked --all-features`（覆盖 `Cargo.lock` 全部 370 个包；`--all-features` 包含 `headless` / `x11` / `audio` 与各目标平台可选依赖）。

内嵌源码说明：`termios 0.2.2`（MIT，Copyright (c) 2015 David Cuddeback）来自 `apps/runtime/third_party/termios`（上游 `dcuddeback/termios-rs`），通过 `[patch.crates-io]` 覆盖 crates.io 版本以兼容 Android；其 `LICENSE` 随源码保留，根 `NOTICE` 已加入署名。该包在上表 370 个 Cargo 包与 369 个外部包中按 `MIT` 计 1 个。

### 许可证表达式分布（369 个外部包）

| 许可证表达式（SPDX） | 包数 |
|---|---:|
| `MIT OR Apache-2.0` | 205 |
| `MIT` | 37 |
| `Apache-2.0 OR MIT` | 34 |
| `Unicode-3.0` | 18 |
| `MIT/Apache-2.0` | 16 |
| `Unlicense OR MIT` | 9 |
| `Zlib OR Apache-2.0 OR MIT` | 9 |
| `Apache-2.0 WITH LLVM-exception OR Apache-2.0 OR MIT` | 5 |
| `Apache-2.0` | 3 |
| `BSD-3-Clause` | 3 |
| `Apache-2.0/MIT` | 2 |
| `MIT OR Zlib OR Apache-2.0` | 2 |
| `BSD-3-Clause OR MIT OR Apache-2.0` | 2 |
| `BSD-2-Clause` | 2 |
| `MIT OR Apache-2.0 OR LGPL-2.1-or-later` | 2 |
| `ISC` | 2 |
| `Unlicense/MIT` | 2 |
| `CDLA-Permissive-2.0` | 2 |
| `BSD-2-Clause OR Apache-2.0 OR MIT` | 2 |
| `0BSD OR MIT OR Apache-2.0` | 1 |
| `ISC AND (Apache-2.0 OR ISC)` | 1 |
| `ISC AND (Apache-2.0 OR ISC) AND Apache-2.0 AND MIT AND BSD-3-Clause AND (Apache-2.0 OR ISC OR MIT) AND (Apache-2.0 OR ISC OR MIT-0)` | 1 |
| `CC0-1.0 OR MIT-0 OR Apache-2.0` | 1 |
| `(Apache-2.0 OR MIT) AND BSD-3-Clause` | 1 |
| `MIT OR Apache-2.0 OR BSD-1-Clause` | 1 |
| `(MIT OR Apache-2.0) AND IJG` | 1 |
| `BSD-2-Clause OR MIT OR Apache-2.0` | 1 |
| `Apache-2.0 AND ISC` | 1 |
| `Apache-2.0 OR ISC OR MIT` | 1 |
| `(MIT OR Apache-2.0) AND Unicode-3.0` | 1 |
| `Zlib` | 1 |

### 直接依赖（`Cargo.toml` 声明的 31 个依赖；`windows` 在锁文件中同时存在两个版本）

| 包 | 版本 | 许可证 |
|---|---|---|
| `aes-gcm` | 0.10.3 | Apache-2.0 OR MIT |
| `apple-cf` | 0.12.0 | MIT OR Apache-2.0 |
| `base64` | 0.22.1 | MIT OR Apache-2.0 |
| `bytes` | 1.12.2 | MIT |
| `cpal` | 0.18.2 | Apache-2.0 |
| `futures-util` | 0.3.34 | MIT OR Apache-2.0 |
| `getrandom` | 0.2.17 | MIT OR Apache-2.0 |
| `globset` | 0.4.22 | Unlicense OR MIT |
| `grep-regex` | 0.1.15 | Unlicense OR MIT |
| `grep-searcher` | 0.1.18 | Unlicense OR MIT |
| `hkdf` | 0.12.4 | MIT OR Apache-2.0 |
| `ignore` | 0.4.35 | Unlicense OR MIT |
| `jpeg-encoder` | 0.6.1 | (MIT OR Apache-2.0) AND IJG |
| `libc` | 0.2.191 | MIT OR Apache-2.0 |
| `openh264` | 0.9.10 | BSD-2-Clause |
| `png` | 0.17.16 | MIT OR Apache-2.0 |
| `portable-pty` | 0.8.1 | MIT |
| `rusqlite` | 0.44.0 | MIT |
| `rustls` | 0.23.46 | Apache-2.0 OR ISC OR MIT |
| `screencapturekit` | 12.0.2 | MIT OR Apache-2.0 |
| `serde` | 1.0.229 | MIT OR Apache-2.0 |
| `serde_json` | 1.0.157 | MIT OR Apache-2.0 |
| `sha2` | 0.10.9 | MIT OR Apache-2.0 |
| `time` | 0.3.55 | MIT OR Apache-2.0 |
| `tokio` | 1.54.1 | MIT |
| `tokio-tungstenite` | 0.26.2 | MIT |
| `tokio-util` | 0.7.20 | MIT |
| `tungstenite` | 0.26.2 | MIT OR Apache-2.0 |
| `webrtc` | 0.12.0 | MIT OR Apache-2.0 |
| `windows` | 0.61.3 | MIT OR Apache-2.0 |
| `windows` | 0.62.2 | MIT OR Apache-2.0 |
| `x11rb` | 0.13.2 | MIT OR Apache-2.0 |

### 需关注的非典型表达式

| 包 | 版本 | 表达式 | 说明 |
|---|---|---|---|
| `openh264` / `openh264-sys2` | 0.9.10 | `BSD-2-Clause` | `Cargo.toml` 开启 `features = ["source"]`，从源码编译 Cisco OpenH264。许可证本身宽松，但 H.264 涉及专利池授权（见下节）。 |
| `webrtc` 及 `webrtc-*` 系列 | `webrtc 0.12.0` / `webrtc-data 0.10.0` / `webrtc-dtls 0.11.0` / `webrtc-ice 0.12.0` / `webrtc-mdns 0.8.0` / `webrtc-media 0.9.0` / `webrtc-sctp 0.11.0` / `webrtc-srtp 0.14.0` / `webrtc-util 0.10.0` | `MIT OR Apache-2.0` | 纯 Rust webrtc.rs 实现，无 copyleft；音视频编码仍可能依赖 openh264。 |
| `jpeg-encoder` | 0.6.1 | `(MIT OR Apache-2.0) AND IJG` | 同时受 IJG 条款约束，分发文档需保留 Independent JPEG Group 致谢。 |
| `r-efi` | 5.3.0 / 6.0.0 | `MIT OR Apache-2.0 OR LGPL-2.1-or-later` | 三选一许可；按 MIT 或 Apache-2.0 使用即可，无需承担 LGPL 义务。 |
| `webpki-roots` | 0.26.11 / 1.0.12 | `CDLA-Permissive-2.0` | 数据类宽松许可（Mozilla 根证书列表数据），允许再分发。 |
| `cpal` / `gethostname` / `waitgroup` | `cpal 0.18.2` / `gethostname 1.1.0` / `waitgroup 0.1.2` | `Apache-2.0` | 单一 Apache-2.0，保留 LICENSE / NOTICE 即可。 |

## Go（`apps/server`）

许可证以 Go 模块缓存中对应版本 `LICENSE` 文件核对（`$(go env GOMODCACHE)`）。

### 直接依赖

| 模块 | 版本 | 许可证 |
|---|---|---|
| `github.com/google/uuid` | v1.6.0 | BSD-3-Clause |
| `github.com/gorilla/websocket` | v1.5.3 | BSD-2-Clause |
| `github.com/jackc/pgx/v5` | v5.13.0 | MIT |
| `github.com/robfig/cron/v3` | v3.0.1 | MIT |
| `github.com/santhosh-tekuri/jsonschema/v5` | v5.3.1 | Apache-2.0 |
| `golang.org/x/sync` | v0.25.0 | BSD-3-Clause |

### 间接依赖

| 模块 | 版本 | 许可证 |
|---|---|---|
| `github.com/jackc/pgpassfile` | v1.0.0 | MIT |
| `github.com/jackc/pgservicefile` | v0.0.0-20240606120523-5a60cdf6a761 | MIT |
| `github.com/jackc/puddle/v2` | v2.2.4 | MIT |
| `github.com/stretchr/testify` | v1.12.1 | MIT |
| `go.yaml.in/yaml/v3` | v3.0.6 | MIT 或 Apache-2.0（双许可） |
| `golang.org/x/text` | v0.45.0 | BSD-3-Clause |

## Web / Bun

### 直接依赖

| 包 | 版本 | 范围 | 许可证 |
|---|---|---|---|

| `@vscode/codicons` | 0.0.45 | web 生产依赖 | CC-BY-4.0（图标/字体资源；代码部分 MIT） |
| `marked` | 18.4.2 | web 生产依赖 | MIT |
| `qrcode` | 1.5.4 | web 生产依赖 | MIT |
| `react` | 19.3.1 | web 生产依赖 | MIT |
| `react-dom` | 19.3.1 | web 生产依赖 | MIT |
| `react-router-dom` | 7.18.8 | web 生产依赖 | MIT |
| `@types/qrcode` | 1.5.6 | web 开发依赖 | MIT |
| `@types/react` | 19.3.4 | web 开发依赖 | MIT |
| `@types/react-dom` | 19.3.0 | web 开发依赖 | MIT |
| `@vitejs/plugin-react` | 4.7.0 | web 开发依赖 | MIT |
| `typescript` | 7.1.2 | web 开发依赖 | Apache-2.0 |
| `vite` | 6.4.6 | web 开发依赖 | MIT |
| `@types/bun` | 1.5.0 | 根开发依赖 | MIT |
| `typescript` | 7.1.2 | 根开发依赖 | Apache-2.0 |

### 传递依赖（本地安装树统计）

以 `bun.lock` 条目为准、对照 `bun install` 后的 `node_modules/.bun/*` 各包 `package.json` 的 `license` 字段统计（2026-12-19，已安装 111 个包/版本组合；锁文件另有 68 条未安装的平台可选二进制条目，均为 `esbuild`/`@typescript/typescript-*`/`lightningcss` 等平台的 MIT 或 Apache-2.0 构建产物）：

| 许可证 | 数量 |
|---|---:|
| MIT | 93 |
| ISC | 12 |
| Apache-2.0 | 3 |
| BSD-3-Clause | 1 |
| CC-BY-4.0 | 2（`@vscode/codicons`、`caniuse-lite`） |

未发现 GPL / AGPL / SSPL 等强 copyleft 许可。`caniuse-lite` 仅用于构建期（browserslist），其 CC-BY-4.0 数据署名仍建议保留在 `NOTICE`。

## Flutter 移动端（`apps/mobile/pubspec.lock`）

统计日期：2026-12-18（2026-12-19 与 2026-12-21 P73 复核 `pubspec.lock` 均无变化）；基线 `8b15e83`。`pubspec.lock` 共 **60** 个条目：**hosted 包 56 个** + **SDK 包 4 个**（`flutter`、`flutter_test`、`flutter_web_plugins`、`sky_engine`，`source: sdk`，版本 `0.0.0`，不计入 pub.dev hosted 包统计）。

### 许可证分布（56 个 hosted 包）

数据来源：`https://pub.dev/api/packages/<name>/score` 的 `license:*` 标签（2026-12-18 逐个限速查询）。`path_provider_linux 2.2.2` 与 `path_provider_windows 2.3.0` 的 score 标签为空，已下载对应 pub.dev 版本归档并核对 `LICENSE` 文件，确认均为 `BSD-3-Clause`（Copyright 2013 The Flutter Authors）。

| SPDX 表达式 | 包数 |
|---|---:|
| `BSD-3-Clause` | 50 |
| `MIT` | 3 |
| `Apache-2.0` | 3 |
| **合计** | **56** |

- **含 MPL / LGPL / GPL / AGPL / SSPL 等限制性或强 copyleft 许可的包：无。**
- **未知许可证的包：无**（2 个 score 元数据缺标签的包已通过归档 `LICENSE` 确认为 BSD-3-Clause）。
- 全部 hosted 包为宽松许可（MIT / BSD-3-Clause / Apache-2.0）；按 MIT/BSD/Apache-2.0 义务保留版权与许可声明即可。

### 直接依赖核对（与 `apps/mobile/pubspec.yaml`）

| 包 | 版本 | 声明 | 许可证 |
|---|---|---|---|
| `flutter` | 0.0.0 | direct main（sdk） | Flutter SDK（BSD-3-Clause） |
| `cupertino_icons` | 1.0.9 | direct main | MIT |
| `http` | 1.6.0 | direct main | BSD-3-Clause |
| `web_socket_channel` | 3.0.3 | direct main | BSD-3-Clause |
| `shared_preferences` | 2.5.6 | direct main | BSD-3-Clause |
| `url_launcher` | 6.3.3 | direct main | BSD-3-Clause |
| `provider` | 6.1.5+1 | direct main | MIT |
| `flutter_test` | 0.0.0 | direct dev（sdk） | Flutter SDK（BSD-3-Clause） |
| `flutter_lints` | 5.0.0 | direct dev | BSD-3-Clause |
| `shared_preferences_android` | 2.4.28 | direct overridden（`dependency_overrides` 钉版本） | BSD-3-Clause |

其余 48 个 hosted 传递依赖见上述汇总（全部为 BSD-3-Clause / MIT / Apache-2.0 之一）。SDK/引擎声明提示：4 个 SDK 包来自 Flutter SDK 本身，Flutter 引擎与 SDK 采用 BSD-3-Clause 并包含其自有第三方 `NOTICE`；发布 APK/IPA 时需保留 Flutter 生成的许可声明（如 `NOTICES` / `LicenseRegistry` 输出）以及 Android 构建工具链（NDK、Gradle、AGP、Kotlin）自身的许可声明，本表不逐项列出 SDK/工具链内部组件。

## 合规自查结论与分发义务

> 本节为工程自查结论与分发义务说明，**非法律意见**；涉及具体国家/地区专利、出口管制或加密法规时，请咨询专业律师。结论对应 2026-12-21 P81 复核的 `d549702554bbf90237f986097bfb51a8c4b14c87`（基线 commit，短哈希 `d5497025`）代码；产物侧事实沿用 2026-12-19 首次核对记录（v0.2.20 Linux x64 CI 构建产物，runtime `b696d136…`，23,285,424 B，静态含 OpenH264 的结论此后各版本一致，分发义务不变）。

1. **OpenH264 / H.264（高关注项，已自查并给出保守结论）**
   - **事实**：`apps/runtime/Cargo.toml` 无条件依赖 `openh264 = { version = "0.9", features = ["source"] }`（`Cargo.lock` 锁定 `openh264 0.9.10` / `openh264-sys2 0.9.10`，`BSD-2-Clause`）；`apps/runtime/src/rc/h264.rs` 的 `H264Enc` 使用 `OpenH264API::from_source()` 编码；`headless` feature 启用 `webrtc`，其媒体路径也会使用 H.264。
   - **产物只读验证**（现成 `bun run build:runtime` 产物 `apps/runtime/target/release/autoai-runtime` / 部署制品 v0.2.20 `autoai-runtime-linux-x64`，23,285,424 B，sha256 `b696d136…`，2026-12-19 复核）：`ldd` 仅见 `libc/libstdc++/libasound/libgcc_s/libm`，无外部 OpenH264 动态库；二进制含 `WelsCreateSVCEncoder`、`WelsDestroySVCEncoder` 等符号与 `[OpenH264]`、`CWelsH264SVCEncoder`、`openh264-0.9.10` 字符串。结论：**该可分发二进制静态包含从源码编译的 OpenH264 代码与 H.264/AVC 编码器实现**。
   - **许可/专利结论**：OpenH264 代码为 BSD-2-Clause（允许再分发并需保留版权与许可声明），但 **BSD 许可不授予 H.264/AVC 专利许可**；Cisco 对其官方预编译 OpenH264 二进制提供的专利代缴安排**不覆盖**第三方从源码自行编译并随 `autoai-runtime` 分发的二进制。
   - **分发义务**：在需要 AVC/H.264 专利许可的国家/地区或场景分发/使用含该编码器的二进制（Linux/Windows/Android 包等）前，分发者与用户应自行评估并取得适用的 AVC/H.264 专利池许可（如 Via LA / MPEG LA 等），或自行采用不含 H.264 的实现；本项目不授予专利许可、不代缴专利费、不作担保。仓库根 `NOTICE` 已增加 H.264/AVC 与 WebRTC 专利及出口合规声明。
   - **代码取舍**：本轮保持 `openh264` 功能不删除、不改运行时代码；`NOTICE`/文档声明作为 v0.1.0 之后的 main 文档更新（`CHANGELOG [Unreleased]`）。后续如希望降低专利风险，可另行评估把 OpenH264 改为 Cargo 可选 feature / 构建期 opt-out 或提供不含 H.264 编码的构建变体（本任务未实施）。
2. **WebRTC / DTLS / SRTP 与出口/加密声明**：`webrtc 0.12.0` 及 `webrtc-*`（`MIT OR Apache-2.0`，`headless` feature 启用）为纯 Rust 实现，无 copyleft；保留 MIT/Apache-2.0 声明即可。其包含 DTLS/SRTP 加密功能，分发者/用户需自行评估所在司法辖区的出口管制、进口限制与加密声明/备案义务；编解码专利风险与 OpenH264 条一致。
3. **IJG（`jpeg-encoder 0.6.1`）**：表达式 `(MIT OR Apache-2.0) AND IJG`；已在根 `NOTICE` 加入独立致谢语句："This software is based in part on the work of the Independent JPEG Group." 分发时保留 `NOTICE` 即可。
4. **CC-BY-4.0 署名（`@vscode/codicons`、`caniuse-lite`）**：已写入根 `NOTICE`（Microsoft Codicons / Alexis Deveria 及贡献者）；分发 Web 构建、二进制或镜像时保留 `NOTICE`。
5. **LGPL 可选分支（`r-efi 5.3.0 / 6.0.0`）**：三选一表达式，当前按 MIT 或 Apache-2.0 使用，不承担 LGPL 义务；若未来更改 feature/许可分支需重新评估。
6. **Flutter 移动端（已纳入扫描）**：56 个 hosted 包全部为宽松许可（BSD-3-Clause 50 / MIT 3 / Apache-2.0 3），无限制性或未知许可；需保留 Flutter SDK/引擎自带 BSD-3-Clause 与第三方 `NOTICE`（APK 内由 Flutter 许可注册表呈现）以及 Android 构建工具（NDK/Gradle/AGP/Kotlin）声明。
7. **总体分发义务**：分发源码或二进制时保留根 `LICENSE`、`NOTICE` 与 `docs/licenses/` 清单；本目录为工程整理，不构成法律意见，如有具体分发/司法辖区疑问请咨询专业律师。
