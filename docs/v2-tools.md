# v2 runtime 工具集与安全边界（M2.4）

> 适用范围：`apps/runtime` 的 `v2-bot` feature（`v2bot::tools`）。v0.2.x 的构建与行为不受影响。
> 相关：`docs/v2.md`（v2 分支约定与配置样例）。

## 1. 目标与默认值

离线 runtime 的 bot 在本机直接执行工具（不再经网关 `Desktop` RPC）。M2.4 在 M1 的 `read_file`
基础上扩展出「离线 bot 真能干活」的最小工具集，并把权限边界写进代码与配置：

- 配置缺失（没有 `v2bot.tools` 块）时保持 M1 兼容行为：`read_file` 开，`write_file`/`list_dir`/`stat`
  默认开，`exec` **默认关闭**。
- 任何工具都只在 `workspaceRoot` 内工作；`tool_specs(policy)` 只把已启用工具发给模型，
  `run_tool(policy, name, args)` 再对每次调用二次校验（防模型伪造 `name` 或绕过 schema）。

## 2. 工具清单

| 工具 | 参数 | 默认 | 边界 |
|---|---|---|---|
| `read_file` | `path` | 开 | workspace 内；≤ 256 KB；UTF-8；拒绝绝对路径/`..`/逃逸 symlink（canonicalize 展开后必须仍在 workspace 内） |
| `write_file` | `path`, `content`, `overwrite?` | 开（`allowWrite=false` 关） | workspace 内；单次 ≤ `maxWriteBytes`（默认 256 KB）；默认不覆盖，`overwrite=true` 才覆盖；同目录临时文件 + `rename` 原子写；目标已存在且为 symlink 时拒绝；不自动创建父目录 |
| `list_dir` | `path?`, `depth?` | 开（`allowListDir=false` 关） | workspace 内；`depth` 1–3（缺省 1，超限按 3）；按路径排序返回 `path/type/size`；条目上限 `maxListEntries`（默认 500），超出标 `truncated`；不跟随 symlink 目录 |
| `stat` | `path` | 开（`allowStat=false` 关） | workspace 内；只返回 `type/size/mtime`，不读文件内容 |
| `exec` | `argv: []`, `cwd?`, `timeoutSec?` | **关** | 见 §3 |

## 3. exec 的边界（默认关闭，且不是安全沙箱）

开启方式：配置里显式写

```json
"tools": {
  "exec": {
    "enabled": true,
    "allow": ["printf", "git"],
    "timeoutSec": 10,
    "maxOutputBytes": 65536,
    "path": "/usr/local/bin:/usr/bin:/bin"
  }
}
```

约束（缺一不可）：

1. **默认关闭**：`tools.exec.enabled` 缺省 `false`；关闭时 `tool_specs` 不包含 `exec`，`run_tool` 直接返回
   `tool exec is disabled (tools.exec.enabled=false)`，不会执行任何命令。
2. **仅 argv 数组**：参数必须是 `argv: ["程序", "参数1", ...]`，不接受 shell 字符串，不做 shell 插值/拼接，
   不启动 `/bin/sh -c`。
3. **命令 allowlist**：`argv[0]` 必须**精确等于** `tools.exec.allow[]` 中的某一项（不匹配路径前缀、不做通配），
   否则拒绝（`command not allowed by tools.exec.allow: …`）。
4. **cwd 限制**：`cwd` 相对 workspace，经 `resolve_workspace_path` 校验（拒绝绝对路径、`..`、逃逸 symlink），
   缺省为 workspace 根；不存在或不是目录时拒绝。
5. **环境清理**：`env_clear()` 后只注入 `PATH`（`tools.exec.path`；未配置时使用平台默认
   `/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin`）。不继承 `HOME`、`OPENAI_API_KEY`
   等任何父进程环境，避免把模型密钥带给子进程。
6. **超时 kill**：`timeoutSec`（单次调用可降到更小，但不能超过 `tools.exec.timeoutSec`，缺省 10，clamp 1–300）；
   超时后 kill 子进程并返回错误（`timed out after Ns and was killed`）。
7. **输出上限**：stdout / stderr 各自截断到 `maxOutputBytes`（缺省 64 KB，clamp 1–10 MB），
   返回 `{exitCode, stdout, stderr, stdoutTruncated, stderrTruncated}`；非 0 退出码作为正常结果返回（不抛错），
   由模型/上层决定后续动作。

> **警告：exec 不是安全沙箱。** 它只是「默认关闭 + allowlist + argv 数组 + workspace cwd + 超时 + 输出上限」的
> 低风险约束，不做容器、命名空间、seccomp、用户隔离，也无法阻止被允许的程序本身执行任意操作
> （例如允许 `git` 时 `git` 可以读写它有权访问的路径）。**只对可信 bot 开启**；`--v2-check-config` 在
> `exec.enabled=true` 时会打印 `WARNING: tools.exec.enabled=true — exec 不是安全沙箱，只对可信 bot 开启；命令限制在 allow 列表与 workspace 内`。

## 4. 配置项（`v2bot.tools`）

| 字段 | 默认 | clamp | 说明 |
|---|---|---|---|
| `allowWrite` | `true` | — | 是否向模型暴露 `write_file` |
| `allowListDir` | `true` | — | 是否暴露 `list_dir` |
| `allowStat` | `true` | — | 是否暴露 `stat` |
| `maxWriteBytes` | `262144`（256 KB） | 1 – 16 MB | `write_file` 单次内容上限 |
| `maxListEntries` | `500` | 1 – 10000 | `list_dir` 条目上限（超出标 `truncated`） |
| `exec.enabled` | `false` | — | 是否启用 `exec` |
| `exec.allow` | `[]` | — | 允许的 `argv[0]` 名称（去重、去空） |
| `exec.timeoutSec` | `10` | 1 – 300 | 单次命令超时 |
| `exec.maxOutputBytes` | `65536`（64 KB） | 1 – 10 MB | stdout/stderr 各自截断上限 |
| `exec.path` | 平台默认 | — | 注入子进程的 `PATH` |

`v2bot.tools` / `v2bot.tools.exec` 不是对象、或 `exec.allow` 不是字符串数组时，配置解析直接报错（`v2bot.tools must be an object` 等）。

## 5. `--v2-check-config` 摘要

`--v2-check-config` 会输出工具策略摘要（脱敏，不含任何密钥）：

```text
tools.read=true write=true list=true stat=true maxWriteBytes=262144 maxListEntries=500
tools.exec.enabled=false allow=[] timeoutSec=10 maxOutputBytes=65536
```

`exec.enabled=true` 时追加一行 `WARNING: …`（见 §3）。

## 6. 与 agent 的关系

- `agent::run_wake` 每轮用 `tools::tool_specs(&cfg.tools)` 组请求；工具结果仍按 4k 字符截断后回灌模型并写入 `messages`。
- 请求里看不到的工具，即使模型伪造 tool_call 也会被 `run_tool` 拒绝（`unknown tool …` / `tool … is disabled`），
  错误以 `ERROR: …` 文本回灌给模型，不会执行。
- 本切片不新增审计表（沿用日志与 `messages` 表中工具结果行）。

## 7. 测试与平台

- 单元测试在 `apps/runtime/src/v2bot/tools.rs`：read symlink 越界、write 覆盖/上限/原子写/symlink 目标、
  list_dir 排序/depth/截断/不跟随 symlink、stat、exec 默认关/allowlist/cwd 越界/超时 kill/输出截断/env_clear。
- 集成测试 `apps/runtime/tests/v2bot_tools.rs`：TL1 写后读（mock LLM 全离线）、TL2 exec 关闭不执行、
  TL3 越界路径拒绝、CFG 配置默认/clamp、CLI check-config 摘要与警告。
- 测试只用临时目录与无害命令（`true`/`printf`/`env`/`sleep`），不访问网络、不修改仓库；`v2-ci` 仅在 `ubuntu-latest` 运行，
  Windows/macOS 未纳入 CI（symlink 相关用例带 `#[cfg(unix)]`）。
