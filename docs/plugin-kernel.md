# 插件内核架构方案

目标：内核只提供**机制**，业务语义全部在插件里。内核有两种通信机制——**环境变量**与**事件**；插件给模型的贡献只有三种——**环境变量、MCP、技能**。新需求靠插件组合这些机制满足，内核代码保持不动。

## 1. 不变式

1. **内核只认机制**：内核代码里出现的插件名、插件私有键名、事件名（平台生命周期事件除外）为零。
2. **给模型的只有三样**：环境变量、MCP、技能。提示词由环境变量承载。
3. **设置与会话字段同一条路径**：界面触发脚本，脚本信封里的 `envPatch` 覆盖环境变量；区别只在写入的作用域。
4. **一份解析结果**：Agent 运行时、工具通道、Web 宿主、动作执行读同一份 `Bundle`。
5. **一套授权**：脚本、iframe、Agent 进程、事件投递经同一个 `Bundle.Allow` 判定。
6. **密钥留在服务端**：密钥键的明文只进归属插件的动作进程与 Agent 进程环境。

## 2. 分层

```text
┌─────────────────────── 插件（GitLab 仓库，每个一个） ───────────────────────┐
│ 给模型：skills/ · .mcp.json · 动作写入的环境变量                            │
│ 给界面：views · 会话字段 · 设置表单 · 动作 · 事件订阅                       │
└────────────────────────────────────┬────────────────────────────────────────┘
                                     │ 契约（schema 生成 Go / TS 类型 + SDK）
┌────────────────────────────────────┴────────────────────────────────────────┐
│ 内核 kernel/                                                                 │
│  resolver   用户 × 终端 → Bundle（插件@commit、授权、订阅表）                │
│  env        两层环境：助手级 · 会话级；读写、归属、密钥、变化通知            │
│  events     发出 · 订阅匹配 · 投递（通知 / 请求）                            │
│  grants     能力表，唯一判定入口                                             │
│  executor   动作进程协议（stdin 请求 / stdout 信封 / stderr 进度）           │
└──────────────┬────────────────────────────────────────┬─────────────────────┘
               │ RuntimeSpec（env · MCP · skills）      │ 宿主 RPC
┌──────────────┴──────────────┐          ┌──────────────┴──────────────────────┐
│ 运行时适配器                │          │ 传输适配器                          │
│  agentloop · cursor-acp     │          │  Web WS · iframe                    │
└──────────────┬──────────────┘          └─────────────────────────────────────┘
┌──────────────┴──────────────────────────────────────────────────────────────┐
│ 终端面：Exec · Files · Pty · Screen · Browser(CDP) · Computer · OS 信息      │
└─────────────────────────────────────────────────────────────────────────────┘
```

### 已装插件与工作空间

- **数据库是已装插件的唯一来源**：表 `bot_plugins` 记每个助手装了哪些插件、版本、商店 `main` 的提交，以及该提交的声明文件（清单、`ui.json`、`env.schema`、`.mcp.json`、技能入口文档、图标）。插件列表、页签、设置与会话字段只读这张表，终端离线也照常显示。助手第一次读取已装插件时，平台装上商店里带 `default` 主题的插件（每个助手一次）。还没有助手的用户，旧的 `user_plugins` 留到其第一个助手承接。
- **插件文件在终端工作空间**：每个终端的工作空间 `autoai-plugins/<botId>/<name>/` 是插件仓库的 git 克隆。终端就绪时平台按绑定到这台终端的助手对齐：新目录还没有、且旧的 `autoai-plugins/<name>` 提交一致时，用旧目录作本地来源；否则按记录的提交从商店对齐。
- **商店归平台**：`GET /api/plugins/store` 直接列 GitLab 插件群组下未归档的仓库并读各仓库 `main` 上的清单，标出已装的；插件中心与首登推荐都用它。
- **安装 / 更新 / 卸载改表**：`POST /api/plugins/{name}/install|update`、`DELETE /api/plugins/{name}`（带 `?bot=&terminal=`）先写这个助手的表，再对齐该终端；对齐失败的原因经 `GET /api/plugins/installed` 的 `syncError` 返回。
- **路径只在内核生成一次**：`RuntimeSpec` 里的技能目录与 `AUTOAI_PLUGIN_ROOT_*` / `AUTOAI_SKILL_DIR_*` 都是「终端工作空间根 + `autoai-plugins/<botId>/<name>`」，工作空间根取自终端登记信息。
- **插件页签**：页面文件按记录的提交从商店仓库读取，与声明文件同一版本。页签目录按当前助手拉取，切换助手时换成该助手自己的架子；同一助手内切会话不重建 iframe；宿主向所有已打开的插件页（含输入框上方的 form 面板）下推整份 `context`（新 `sessionId` 与该会话可见 env），插件按自身机制决定刷新哪些数据：文件树按 `sessionId` 重列、命令行按会话主机变量 / 终端重连、远控按设备切流、待决策与提问按 `sessionId` 换数据、自测按 `CWD` 重载。同会话内 env 变更下推 `env.changed` 增量，页签激活态变化下推 `context.visible`。
- **助手**：`GET/POST /api/bots`、`GET/PATCH/DELETE /api/bots/{id}`。一人多行，每行绑定一条活着的会话（`bots.session_id`），写同一个 `sessions.bot_id`。`GET /api/sessions` 只列 `bot_id` 为空的记录。时间线一行对应一次入队，标题由 `Beat` 决定：`intro` 开工、`wake` 醒来、`resume` 恢复；空串是你开口。`POST /api/bots` 建一行并入队开工（`channelType=intro`、`Beat=intro`）：介绍自己，按岗位职责开始工作。`DELETE /api/bots/{id}` 删这一行并归档它绑定的会话（含名下长任务）。助手写 `SESSION_KEEPALIVE`，拿全套工具。短任务在本会话做，长任务本尊 `CreateSession` + `WakeSession`：创建的会话写同一个 `sessions.bot_id`，`GET /api/bots` 的 `tasks` 列出它们，时间线按轮次一行、长任务按创建时间插在轮次之间，点开弹窗看执行，进行中可停止，输入纠正当前回合。长任务 `turn.ended` 给本尊入队 `Beat=wake`，正文带 `ViewSession {id}`。醒来 `ViewSession`。用户填的岗位职责写 `PROMPT_SESSION_RULES`。空的 `PROMPT_BASELINE` 写这份长短分工；做完后 `Emit session.sleep` 覆盖助手块。生命写在 `bots`（`status` / 一条 `next_wake_at` / 分块 `wake_text`）：模型覆盖、插件 append 追加；平台 2 秒认领到期行并以 `Beat=wake` 入队；`PATCH status=paused` 停自主入队。普通会话没有闹钟。已装插件与持久环境按助手：主会话和 `sessions.bot_id` 指向它的长任务共用这一份。入站未带 `sessionId` 时落到最近更新的那条助手。

## 3. 机制一：环境变量

### 3.1 两层作用域

| 作用域 | 存储 | 典型写入 | 读出 |
|---|---|---|---|
| 助手级（助手 × 插件归属的键） | DB `bot_env`（每键一行，值为 JSON） | 设置表单、动作信封 `envPatch.user` | 该助手的主会话与长任务（作为会话级的底） |
| 会话级 | DB `session_overrides` | 会话字段 `onChange` 脚本、任何动作的 `envPatch`、事件订阅者 | 本会话 |

会话视图 = 助手级 ⊕ 会话级（会话级覆盖助手级）。

### 3.2 归属、平台键与密钥

- **归属与类型**：插件在 `ui.json` 用 `env.schema` 指向一份 JSON Schema（`env.schema.json`），`properties` 的每个键就是插件持有的环境变量，值类型按 `type`：字符串、数字、布尔、数组、对象。只有归属插件与用户能写；同名键按插件名顺序由前者持有，后者进 `Bundle.Errors`。会话级只存字符串键，密钥与数组 / 对象只存用户级。
- **平台键**：契约枚举 `ReservedEnvKey`，每个键对应一项写入能力：

| 键 | 含义 | 写入 |
|---|---|---|
| `CWD` | 会话工作目录 | 用户与任何插件 |
| `WS_WORKSPACE_DEVICE`、`WS_WORKSPACE_DEVICE_LABEL` | 绑定终端 | 用户 |
| `WS_PERMISSION_MODE`、`WS_AGENT_MODE` | 会话权限占位（固定 default）、Cursor 运行模式（agent/ask） | 用户 |
| `LLM_PROVIDER`、`LLM_BASE_URL`、`LLM_MODEL`、`LLM_API_KEY`、`LLM_AUTH_TOKEN` | Agent 使用的模型 | 持有能力 `session.model` 的插件 |
| `SESSION_KEEPALIVE` | 为开时本轮结束后保持 runner | 用户与任何插件 |

CreateSession（HTTP 与 session MCP）在发出 `session.created` 之前写入 `SESSION_KEEPALIVE`。会话列表只列 `bot_id` 为空的普通会话。

- **密钥**：`env.schema` 里标 `x-secret: true` 的键或数组条目里的字段是密钥（平台键 `LLM_API_KEY`、`LLM_AUTH_TOKEN` 固定为密钥）。设置表单读接口按 schema 把密钥位置换成掩码；写入时值仍为掩码的位置保留原值（数组条目按 `x-itemId` 对应）。
- **写入**：会话级经 `Kernel.WriteSessionEnv(caller, patch)`，用户级经 `Kernel.WriteUserEnv(plugin, patch)`（只有插件动作的 `envPatch.user` 写用户级）；内核按归属、`env.schema` 类型与平台键规则判定。设置表单提交的值只能是 `settings.keys`，由 `settings.action` 写回；插件能写自己 `env.schema` 的全部键；schema 已删且当前无归属的键可用空值删除。会话级写入后广播 `env.changed`。

### 3.3 三种视图

| 视图 | 给谁 | 内容 |
|---|---|---|
| `SessionEnv` | 浏览器、插件页、模型上下文 | 平台键与已归属的非密钥字符串键（用户级打底、会话级覆盖） |
| `PluginEnv(plugin)` | 动作进程（stdin `env`） | `SessionEnv` 里本插件可见的键 + 本插件用户级全部键（密钥明文，数组 / 对象为 JSON 文本）+ 网关回调键 `AUTOAI_HTTP_ORIGIN` / `AUTOAI_SESSION_ID` / `AUTOAI_USER_ID`；按终端投递时 `AUTOAI_SESSION_ID` 换成用户级令牌 `AUTOAI_USER_TOKEN`，`WS_WORKSPACE_DEVICE` / `WS_WORKSPACE_DEVICE_LABEL` 为这一台终端 |
| `RuntimeSpec.Env` | Agent 进程环境 | 会话视图 + 模型键（含密钥明文）+ 插件目录键与 `AUTOAI_*` |

运行时只读会话级 `LLM_*` 启动 Agent；会话级 `LLM_PROVIDER` 为空时用部署配置的默认模型。`LLM_API_KEY`、`LLM_AUTH_TOKEN` 只交给运行时，不进 `SessionEnv` 与 `PluginEnv`。

### 3.4 提示词

运行时把 `SessionEnv` 的非密钥键渲染成上下文里的「Session environment」段。插件要告诉模型的状态写成环境变量（如 `CWD`、`REMOTE_HOST`），变量的含义与用法写在插件技能里。

`PROMPT_BASELINE`、`PROMPT_SESSION_RULES`、`PROMPT_ENVIRONMENT`、`PROMPT_SKILLS_NOTE`、`PROMPT_TOOLS_NOTE` 是平台提示词分段键：会话级写入 `session_overrides` 后进入 `SessionEnv`，agentloop 按段替换/追加进系统提示，cursor-acp 把基线、岗位职责与附加说明 prepend 到每轮 prompt。助手岗位职责写在主会话的 `PROMPT_SESSION_RULES`；助手常驻工作基线写在同一会话的 `PROMPT_BASELINE`。prompt 插件可编辑用户级五段，会话级覆盖用户级。

## 4. 机制二：事件

### 4.1 发出

任何一方都能发事件：插件页（SDK `emit`）、宿主界面、模型（平台 MCP `autoai-host` 的 `Emit` 工具 `{event, payload, mode}`，`mode` 默认 `request`）、Agent 侧脚本（明文 HTTP `POST /api/sessions/{id}/events`，请求头 `X-AutoAI-Session-Id`）、平台自身（如 Cursor 原生提问发 `question`）。

```ts
const r = await emit('file.open', { file: 'a/b.go', line: 12 }, { mode: 'request' })
```

### 4.2 订阅

插件在 `ui.json` 声明：

```json
"on": [
  { "event": "file.open", "action": "open", "when": { "file": ["*"] }, "order": 10 },
  { "event": "folder.open", "action": "reveal" },
  { "event": "turn.started", "action": "syncModel" }
]
```

- `when`：对事件参数的字符串字段做 glob 匹配，全部字段命中才算匹配。
- 提问用户走 `Reply type=form` / `Emit question` → `channel.reply`；打开文件由宿主本窗投递。
- 订阅者动作收到 stdin `input = 事件参数`，信封 `result` 即请求结果，`envPatch` 照常写环境。

### 4.3 投递

| 方式 | 语义 |
|---|---|
| `notify` | 投给全部匹配的订阅者，不等结果 |
| `request` | 交给一个订阅者并返回其结果。界面发起且有多个候选时弹「打开方式」由用户选；其余场景按 `order`、插件名取第一个。无订阅者时返回 `no_subscriber`，由发送方处理 |

匹配只在内核：`Bundle.Subscribers(event, payload) []Subscription`。界面发起的事件经宿主 RPC `event.emit` 到网关取候选，宿主选定后经 `plugin.action` 执行；服务端发起的事件由内核直接执行。

### 4.4 事件名

内核只发平台生命周期通知：`session.created`、`session.user_message`、`turn.started`、`turn.ended`、`terminal.ready`、`plugin.settings.changed`、`env.changed`、`bundle.changed`。会话信封经 `/ws` 投给已登记通道：web 与插件 listen 同口、同表，listen 命中即收全量类型。其余事件名与参数是插件之间的约定，登记在 SDK `events.ts`（带类型的提示，内核不读）：

| 事件 | 参数 → 结果 | 发出方 | 订阅方 |
|---|---|---|---|
| `session.created` | `{sessionId}` | 平台在新建会话并写入标签后 | 要给新会话写环境的插件 |
| `terminal.ready` | `{event}` | 平台在终端上线、插件克隆对齐之后，按终端投递 | 要在每台终端常驻服务的插件（如 `<your-plugin-repo>` 的安装 runner） |
| `plugin.settings.changed` | `{event, keys}` | 平台在插件设置保存成功后，投到这个助手绑定的终端 | 被保存插件自己的订阅者：设置变了要立刻生效 |
| `session.user_message` | `{text}` | 平台在浏览器 prompt 入队前 | 要在用户开口时改调度的插件 |
| `turn.ended` | `{channel, source}` | 平台在本轮成功结束后、决定是否关闭 runner 前；`channel` 与 `source` 都是入站通道名 | 助手本尊：急件把 `bots.next_wake_at` 拨到现在，否则保留已有工作钟或下一档 cron；名下长任务（beat 不是 dream）给本尊入队 `Beat=wake` |
| `session.sleep` | `{seconds?, until?, text?}` | 模型 `Emit` | 助手本尊覆盖 `assistant` 唤醒词块并定一次闹钟；不改插件块与 cron；`seconds` 为 0 则取消模型一次意图 |
| `session.cron` | `{id?, expr?, tz?, text?, clear?}` | 模型 `Emit` | 助手本尊登记站立 cron（写入 `bots.wake_cron`，开轮保留）；5 段 expr；空 expr 删该 id；`clear:true` 清空；立刻重拨 `next_wake_at`；不收工 |
| `file.open` | `{file, line?}` | 聊天文件链接、插件页 | files；按 `when` 订阅特定文件的插件 |
| `folder.open` | `{dir}` | 插件页 | files |
| `url.open` | `{url}` | 聊天链接、插件页 | 无订阅者时宿主用系统浏览器打开 |
| `question` | `{title?, questions}` → decide.add 结果；立刻返回 | 模型 `Emit`、Cursor 原生提问 | 与 `Reply type=form` 同形：登记待决策 + `channel.reply`；作答后 wake |
| `view.open` | `{plugin, view?}` | 模型 `Emit` | 订阅者返回上下文（如绑定终端）；远控页签由用户打开 |
| 插件自定义事件（如 `remote.exec`） | 见该插件技能 | 模型 `Emit` | 声明订阅的插件 |

### 4.5 按终端投递（不依赖会话）

平台生命周期里有两类事件按**终端**投递，不需要开会话：

| 事件 | 何时发 | 投给谁 |
|---|---|---|
| `terminal.ready` | 终端上线（首次接入、断线重连、机器重启后重连），且该终端工作空间的插件克隆已对齐到已装版本之后 | 这一个终端 |
| `plugin.settings.changed` | 用户在当前助手的设置里保存某插件设置成功（`settings.action` 执行完、助手级环境已写入）之后 | 这个助手绑定的终端；离线不补发，靠它上线时的 `terminal.ready` 覆盖。只触发被保存插件自己的订阅者 |

订阅写法与其它事件相同：

```json
"on": [
  { "event": "terminal.ready", "action": "ensureRunner" },
  { "event": "plugin.settings.changed", "action": "ensureRunner" }
]
```

动作请求仍是协议 v1，差异只有四处：`session` 为 `null`；`terminal.workspace` 为该终端工作区根绝对路径；`input` 带 `event`（设置事件还带 `keys`）；`env` 里的 `WS_WORKSPACE_DEVICE` / `WS_WORKSPACE_DEVICE_LABEL` 是这一台终端的 ID 与展示名，且没有会话级键与 `AUTOAI_SESSION_ID`。信封的 `envPatch.user` 照常写入；`envPatch.session` 忽略且不报错。

投递语义等同 `notify`：不等结果、不阻塞任何会话。同一（插件, 终端）串行执行，正在跑时新事件合并为再跑一次（最多排队 1 个）；超时用动作声明的 `timeoutMs`；失败不重试；终端离线时直接丢弃。动作里用 `setsid` / `start_new_session` 拉起的脱离进程在动作退出、会话删除或中断后都不会被平台按会话标记回收。

可观测性与手动重放：

- `GET /api/plugins/{name}/terminal-calls[?terminal=<id>]` → 每个终端、每个事件最近一次调用的 `{terminal, event, action, status, startedAt, finishedAt, result, error}`（`status` 为 `running` / `done` / `error`）。
- `POST /api/plugins/{name}/terminal-events/{event}?terminal=<id|all>`：手动重放（如用户删了 runner 要重装），返回 `{dispatched}`。插件中心「本地」页签据此显示调用状态与错误原文。

## 5. 给模型的三样：RuntimeSpec

```go
type RuntimeSpec struct {
    Bundle Bundle
    Env    map[string]string  // 3.3 的 RuntimeSpec.Env
    MCP    []mcp.ServerConfig // 各插件 .mcp.json，${VAR} 按 Env 展开
    Skills []RuntimeSkill     // 各插件 skills/
    Model  RuntimeModel       // 会话级 LLM_* 解析出的模型与凭据，只交给运行时进程
}

func (s RuntimeSpec) SessionContext() string // CWD 与插件会话字段键渲染成「Session environment」段

func (k *Kernel) BuildRuntimeSpec(ctx context.Context, b Bundle, sessionID string) (RuntimeSpec, error)
```

| 项 | agentloop | cursor-acp |
|---|---|---|
| Env | 进程环境；`SessionContext()` 并入系统提示词 | cursor-agent 进程环境；基线、岗位职责与 `SessionContext()` 加在每轮 prompt 前 |
| MCP | 进程内连接；另接平台 `autoai-host`（Emit，本机走回环）与插件 `.mcp.json` 声明的远程 server | 经 ACP `session/new` / `load` / `resume` 的 `mcpServers` 交付，同样含 `autoai-host`；插件 MCP 名为 `autoai-<name>`；终端侧 `AUTOAI_HTTP_ORIGIN` 读安装配置 |
| Skills | 技能索引 + Skill 工具 | 写进 `.cursor/skills/` |

模型调用插件动作统一走 `Emit` 发事件，事件名与 payload 写在插件技能里；OpenUrl / Browser* / Computer* 是终端面原语，平台在 `/api/mcp/computer` 常驻提供，desktop 插件在 `.mcp.json` 声明接入把它交给模型；页签由用户打开，调用不自动开页签。跨会话列出 / 创建 / 查看历史 / 入队由平台 `/api/mcp/session` 提供，session 插件在 `.mcp.json` 声明接入。CreateSession 接受 `keepalive` 并写入 `SESSION_KEEPALIVE`；从助手本尊调用时把新会话的 `sessions.bot_id` 写成该助手并默认 keepalive，ListSessions 列出名下长任务。PromptSession / WakeSession / AppendSession 与 WS `prompt` / `wake` / `append` 同语义：开口可 Steer；唤醒忙则等闲再开；`append` 追加块并把闹钟拨到现在（空闲约 2 秒内醒）；返回 `sessionId` 与 `runId`（append 回 `appended`）。

助手生命：工作钟 `bots.next_wake_at`（一次跟进 / cron / 急件）。一次唤醒词按块存在 `wake_text`（JSON）；站立周期在 `wake_cron`（JSON 数组，开轮保留）。`Emit session.sleep` 只覆盖 `assistant` 块并定工作钟（`seconds` / `until` / `text`；缺时间约 6 小时；`seconds: 0` 取消模型一次工作意图，保留插件块与 cron）。`Emit session.cron` 登记 / 改 / 删周期并重拨工作钟。插件 `append` 向通道名块追加；空闲则 tick 立刻以 wake 入队；忙则块留下。平台每 2 秒认领工作钟到期行。wake 开轮清空工作块并按 cron 重拨工作钟。名下长任务 `turn.ended`（beat 不是 `dream`）给本尊追加 `task:<id>` 并 kick wake。回合结束 `EnsureWake`：急件把工作钟拨到现在；否则保留已有工作钟或拨下一档 cron。`PATCH nextWakeAt` 空串清空工作钟与全部一次块（cron 不动）。paused 时自主 wake / append / cron 失败返回。做梦由做梦插件按自己的间隔叫醒一条常驻长任务（`wakeTarget=worker`、`beat=dream`），议程在插件里；该回合不改本尊工作钟，结束也不把本尊踢醒。`beat=dream` 打到本尊会话时入队失败。

会话通道走 `/ws`（Cookie 登记 `channel=web` 或 Flutter `channel=mobile`，Runner 必带 `?channel=<插件名>`；`?listen=*` 订该用户全部会话）。`channel.ready` 为 `{userId, connectionId, channel, user?, contributions?}`。上行 `listen` / `unlisten` / `prompt` / `wake` / `append` / `abort` / `permission` / `plugin.action` 对所有连接同一套。入站：`prompt`（steer）与 `append`（追加下次醒来）；`wake` 空闲开轮、忙则等闲再开。生命钟入队走 wake。清单 `autoai.runtime.listen` 为动作 id 时，Host 保持该动作进程（退出再拉起）：通道与唤醒插槽绑定可同时生效，每个装了该 listen 插件的助手一份进程，只注入这个助手自己的 `AUTOAI_CHANNEL_BINDINGS`（入站复制）与 `AUTOAI_WAKE_BINDINGS`（入站各自 append）；两种都未绑时 `bot` 与 `dream` 按每助手起 listen，其余等绑定后再起。每条 listen 只对齐自己的插件克隆。`intro` / `scheduled` / `resume` 是 Beat，不是通道参与方。

## 6. 给界面的部分

| 贡献 | 作用 |
|---|---|
| `views` | 插件页（独立源 iframe），经宿主 RPC 访问平台 |
| 会话字段 | 契约仍保留；宿主贡献恒空，选择类 UI 改由各插件 views 页签承担 |
| 设置表单 | `settings: {keys, action}`：当前助手的设置弹窗按 `env.schema` 渲染 `keys` 列出的键，初值取这个助手的 `bot_env`（密钥为掩码），经 `GET /api/user/env/{plugin}?bot=&terminal=` 读取；`PUT` 把掩码换回原值后执行 `action`（入参 `{values}`），信封 `envPatch.user` 写入这个助手的 `bot_env`；保存成功后投到该助手绑定的终端 |
| `channelSlots` | `{ action }`：动作返回 `{ slots: [{ id, title, status? }] }`；宿主拼全局 id `plugin/slotId`，助手设置「通道」多选绑定，写 `bots.channel_slots`（可多助手同绑）；每个装了该插件的助手一份 listen，只注入这个助手的 `AUTOAI_CHANNEL_BINDINGS`；入站 WS 复制到每一份绑定 |
| `wakeSlots` | `{ action }`：形同 channelSlots；助手设置「唤醒」多选绑定，写 `bots.wake_slots`（可多助手同绑）；listen 注入全部 `AUTOAI_WAKE_BINDINGS`；入站各自 `append` 唤醒词 |
| `actions` | 脚本，由上面三者与事件订阅触发 |
| `on` | 事件订阅（第 4.2 节） |

## 7. executor：动作进程协议

- **命令**：清单按终端系统声明 `command: {default, windows, android}`，工作目录为插件克隆，超时由内核结束进程。
- **请求**（stdin 一行 JSON）：`{v, action, input, session:{id, cwd, workspace} | null, terminal:{id, os, workspace}, env, form?}`；`env` 为 `PluginEnv`。按终端投递的动作 `session` 为 `null`。
- **信封**（stdout 最后一个非空行）：`{v, result, envPatch: {session?, user?}, error}`；`envPatch` 以插件身份经 `WriteEnv` 写入；按终端投递的动作忽略 `envPatch.session`。
- **网关回调键**：有会话时动作 stdin `env` 带 `AUTOAI_HTTP_ORIGIN`、`AUTOAI_SESSION_ID`、`AUTOAI_USER_ID`；按终端投递时带 `AUTOAI_HTTP_ORIGIN`、`AUTOAI_USER_ID` 与用户级令牌 `AUTOAI_USER_TOKEN`，不带会话 ID。
- **进度**：stderr 按行 `{"progress": ...}`。
- 会话字段、设置表单、插件页按钮、事件订阅都经 `ExecutePluginAction` 一个入口。

## 8. grants

```go
func (b Bundle) Allow(caller string, cap Capability, target string) error
```

| 能力 | 覆盖面 |
|---|---|
| `workspace.read/write/delete/search` | iframe 文件桥 |
| `process.pty` | iframe 交互终端 |
| `host.view` | 远控画面 |
| `host.plugins` | 插件中心：代发插件接口、调用其它插件的动作 |
| `session.model` | 写 `LLM_*` |
| `session.ingress` | 经 `POST /api/channel/ingress` 以本插件名为通道投递正文 |
| `session.voice` | （遗留能力名；通话面已改读会话 `LLM_*`） |
| （设备 cap `audio`） | 本机声卡读写在 **autoai-runtime**；`POST /api/sessions/voice/loopback` 下发 `runtime.audio.open`，经 `/ws/device/audio` 挂入 `/ws/voice`。Omni 经 Realtime 工具 `ask_bot` 交接 Bot |

## 9. 插件迁移对照

| 插件 | 迁移后 |
|---|---|
| llm | `env.schema`：`LLM_PROVIDERS`（JSON 数组，含 chat / Cursor / Realtime；`apiKey` 标密钥）、`LLM_PROVIDER_ID`；设置表单用 `save_settings`；`turn.started` 执行 `syncModel`，写会话级 `LLM_*`（Realtime 通话 / 快速模式同读）；清单声明 `session.model`；Android 用 bash 实现，JSON 处理用模板 [`json.sh`](../apps/server/internal/agentloop/plugins/platformplugin/skill/templates/json.sh)，生成插件时放到插件的 `scripts/json.sh` |
| voice / voice-sip | 已删除；Realtime 通话在 llm；Agent 侧 voice MCP 已移除 |
| desktop | `.mcp.json` 声明平台 computer MCP（OpenUrl / Browser* / Computer*）；订阅 `view.open`（`when.plugin: desktop`）返回绑定终端；远控页签由用户打开；会议桌面入会配合 runtime loopback |
| session | `.mcp.json` 声明平台 session MCP（ListSessions / CreateSession / ViewSession / PromptSession / WakeSession）；CreateSession 写 `SESSION_*` 标签；ListSessions 按角色、分组过滤；PromptSession / WakeSession 给同用户另一条会话开口或唤醒；技能教模型用 `mcp__session__*` 列出、创建、查看、入队同用户其它会话 |
| prompt | 用户级编辑 `PROMPT_*` 五段；会话级（含助手岗位职责）由平台写入，与本插件是否安装无关 |
| decide | `Reply type=form` / `decide.add` 登记待决策；页签拍板后 WakeSession 投回 |
| files | 订阅 `file.open`、`folder.open`；技能让模型 `Emit` 同名事件 |
| plugin | 商店、安装、更新、卸载调平台接口；插件页用 `emit('folder.open' / 'url.open')`；设置页按 6 节渲染各插件设置表单 |
| git | `listRepositories` / `saveSettings` 按 `GIT_REPOS` 写终端 SSH/insteadOf；设置表单用 `save_settings`；clone/commit/push 用 Bash |
| 主机 | 会话字段动作把所选主机写入会话环境变量；设置表单用 `save_settings.py`；订阅资产列表与执行事件，技能让模型 `Emit` |
| jenkins | `env.schema` 即原设置键；设置表单用 `save_settings.py` |

插件脚本发事件用协议库 `autoai_action.emit(event, payload, mode)`：经会话环境里的 `AUTOAI_HTTP_ORIGIN`（安装写入、各终端直读）与 `AUTOAI_SESSION_ID` 调第 4.1 节的明文 HTTP 接口。

## 10. 删除清单

- `kernel/points.go`、契约 `ExtensionPoint` / `Provide`、`autoai.provides`。
- `runtime.go` 的 computer MCP 注入；`RuntimeSpec.Prompt`、`ui.json` `prompt`。
- 动作字段 `agent` / `inputSchema` / `readonly` 与自动生成的 `plugin__<插件>__<动作>` 工具、`plugin_question.go` 的提问工具。
- `user_plugin_settings`（迁入 `user_env`）、`settings.schema.json`（并入 `env.schema`）、动作信封 `settingsPatch`、请求里的 `settings`、`runtimepkg/settings_secrets.go` 与 `{{settings.*}}` 展开。
- `runtimepkg/host_mcp.go` 与 `agentloop/tools/plugin_runtime.go` 里把动作暴露成工具的部分。
- 宿主 RPC `point.open`、SDK `openWith`、贡献快照 `providers` / `bindings`（改为 `subscriptions`）。

## 11. 守护与验收

| 检查 | 方式 |
|---|---|
| 内核无插件名、无业务事件名 | `扫描内核插件名` 扫描插件名、`env.schema` 键与 `events.ts` 事件名 |
| 事件 | `kernel/events_test.go`：`when` 匹配、`order` 排序、两种投递、授权 |
| 环境 | `kernel/env_test.go`：两层覆盖、归属、平台键能力、密钥只进两种视图 |
| 运行时等价 | 同一 Bundle 分别经两个适配器，断言环境、MCP、技能逐项相同 |
| 密钥不外泄 | 端到端抓浏览器网络与工作区 `.cursor/`，断言无密钥明文 |

## 12. 执行计划

每个阶段新机制上线时，同一提交里删掉它取代的旧代码（第 10 节对应条目），系统里始终只有一条路径。阶段收尾固定动作：`go test ./...`、`cd apps/web && bun test`、`bun run build:web`、`bun run build:server` → 提交 → 发布涉及的插件 → 回归 → 提示用户在插件中心点「更新」。

### E1 事件机制（替换打开类扩展点）

| 层 | 改动 |
|---|---|
| 契约 | schema 加 `Subscription {event, action, when?, order?}`、`ui.json` `on`；生成 Go / TS 类型 |
| 内核 | 新建 `kernel/events.go`：`Bundle.Subscribers(event, payload)`、`when` glob 匹配、排序；加载时校验订阅动作存在；`events_test.go` |
| 网关 | 宿主 RPC `event.emit`（返回候选或直接执行结果）；明文 HTTP `POST /api/sessions/{id}/events`（会话头）；`plugin.action` 执行订阅者 |
| Web / SDK | `protocol.ts` 加 `event.emit`、SDK `emit`；`pluginPoints.ts` 换成 `pluginEvents.ts`（候选多个时弹「打开方式」）；`chatFileLinkClick.ts`、`ChatRepoFacade.ts` 改发事件；`同步 `packages/plugin-sdk` 到各插件` |
| 插件 | files 订阅 `file.open` / `folder.open`；plugin 插件页改 `emit`；`autoai_action.py` 加 `emit` |
| 删除 | `point.open`、`openWith`、贡献快照 `providers` 的打开类条目、三个打开类扩展点常量 |
| 回归 | 聊天点文件链接打开编辑器；插件中心「编辑」在「文件」页签打开目录；链接走系统浏览器 |

### E2 两层环境与密钥（替换插件设置存储）

| 层 | 改动 |
|---|---|
| 契约 | `ui.json` `env.schema`（取代 `env.owns` 与 `settings.schema.json`）；信封 `envPatch: {session?, user?}`；请求去掉 `settings` |
| DB | 迁移 020：建 `user_env(owner_user_id, key, value jsonb)`；把 `user_plugin_settings` 官方插件顶层字段按新键名搬入（llm `providers` → `LLM_PROVIDERS`，git `repos` → `GIT_REPOS`，其余同名或按迁移 SQL 改写）；删旧表 |
| 内核 | `kernel/env.go` 取代 `state.go`：`WriteUserEnv` / `ReadUserEnv`、`env_secrets.go` 按 schema 掩码与掩码保留、三种视图；`env_test.go` |
| 网关 | `/api/user/plugin-settings/{ns}` 换成 `/api/user/env/{plugin}`；`settings_secrets.go`、`{{settings.*}}` 展开与 `autoai.prompt` 删掉，`.mcp.json` 只按环境展开 `${VAR}` |
| 插件 | git、jenkins、llm 等的 `settings.schema.json` 改为 `env.schema.json`，脚本读 `env`；`autoai_action.py` 的 `Reply(result, session_env, user_env)`；插件中心设置页走 `/api/user/env` |
| 回归 | 插件中心设置页读写（密钥显示掩码、未改的密钥保留）；插件动作拿到凭据；浏览器网络无密钥明文 |

### E3 设置表单与会话字段统一走脚本；llm 写 `LLM_*`（替换 `model.provider@1`）

| 层 | 改动 |
|---|---|
| 契约 | `ui.json` `settings: {keys, action}`（`action` 必填）；会话字段 `action` 必填（选中时执行，入参 `{value, item}`），去掉 `onChangeAction`、`content.copy`、`content.current`；能力 `session.model` |
| 内核 | `LLM_*` 只由持有 `session.model` 的插件写会话级；`model.go` 只读会话级 `LLM_*`，`LLM_PROVIDER` 为空时用部署默认；`LLM_API_KEY` / `LLM_AUTH_TOKEN` 不进任何视图；加载期校验会话字段、取数、设置的动作都已声明；`SettingsInput` 把掩码换回原值交给设置动作；`WriteUserEnv` 只收插件写入 |
| 网关 | `ExecutePrompt` 在建运行时之前依次执行 `turn.started` 订阅者，失败则本轮不开始；`PUT /api/user/env/{plugin}` 执行 `settings.action`；删 `session-field/onchange` 路由 |
| Web | 会话字段选中即执行字段 `action`，执行期间显示所选值并转圈；会话环境随 `session.env.changed` 广播更新 |
| 插件 | 模板 `save_settings.py` / `save_settings.sh` / `json.sh`；git、jenkins、llm 用它；llm 的 `syncModel` 动作；主机选择脚本写会话级主机变量 |
| 删除 | `points.go` 的 `model.provider@1`、契约 `ModelProviderItem`、`env_keys.go`、`session_field_onchange.go`、Web 的 copy / current / onChange 逻辑 |
| 回归 | 设置页保存经脚本；会话底栏切换服务商后下一轮使用新模型（agentloop 与 cursor 各一次）；修改 Key 后下一轮生效；仓库、分支、主机选择；记录每轮开始前的耗时 |

### E4 给模型只剩三样（替换动作工具、提问与 computer 扩展点、提示词贡献）

| 层 | 改动 |
|---|---|
| 内核 | `RuntimeSpec` 收为 `Env / MCP / Skills / Model`，`SessionContext()` 渲染会话选择；去掉 computer MCP 注入与 `Prompt`；贡献快照 `subscriptions` 取代 `providers` / `bindings` |
| 网关 | `autoai-host` 只剩 `Emit`；`Emit` 经 `EmitEvent` 投递；`/api/mcp/computer` 提供 OpenUrl / Browser* / Computer*；Cursor `ask_question` 改发 `question` 请求事件 |
| 插件 | decide 登记待决策；desktop `.mcp.json` 声明 computer MCP；files 打开文件由宿主本窗投递；主机插件订阅自己的资产与执行事件；plugin 的商店页与首登推荐都调平台 `GET /api/plugins/store` |
| 删除 | `points.go` 整个文件、契约 `ExtensionPoint` / `Provide` / `autoai.provides`、动作字段 `agent` / `inputSchema` / `readonly`、Web「在页签中查看」工具绑定 |
| 回归 | 新会话工具列表只含平台工具与插件 MCP；`Emit question` 表单提交与取消；Computer* 可用；`Emit` 打开远控与文件；首登推荐与商店列表 |

### E5 收尾

| 项 | 改动 |
|---|---|
| 守护 | 事件名扫描；运行时等价测试改为比较 `Env / MCP / Skills`；端到端密钥扫描 |
| 契约版本 | 统一为 v3：`plugin-v3.schema.json`、`apiVersion: "3"` |
| 文档与技能 | 插件中心技能 `SKILL.md` / `reference.md` / `templates/` 按新契约重写 |
| 执行端 | 本机/SSH 安装 `autoai-runtime` 后验证事件、设置、表单（见 docs/runtime-host.md） |

### 风险与对策

| 风险 | 对策 |
|---|---|
| 网关与插件版本必须同步，间隔期功能缺失 | 每阶段先发布插件并立即回归；网关与插件连续发布，随后提示用户在插件中心点「更新」 |
| `turn.started` 同步执行增加每轮时延 | llm 脚本只在 `LLM_PROVIDER_ID` 或 `LLM_PROVIDERS` 变化时写入；回归时记录每轮开始前耗时 |
| 生产数据迁移 | 迁移前 `docker exec autoai-postgres pg_dump` 备份 `user_plugin_settings` 与 `session_overrides` |

### 第一方 IM（Telegram）listen 插件示例

R12 提供可跑的 mock 骨架 `scripts/mock-im/telegram_channel_plugin.py`（纯 Python 3 标准库），
生产版按同一形态声明 `autoai.runtime.listen` 动作即可：进程常驻，按 `AUTOAI_CHANNEL_BINDINGS`
找到绑定的助手，把入站转给网关，出站读 `channel.reply` 回写 IM。

| 项 | 约定 |
|---|---|
| 触发 | 插件清单 `autoai.runtime.listen`；动作随助手绑定保持运行（退出再拉起） |
| 入站 | `POST {gateway}/api/channel/im/inbound`，身份用 Runner 的 `X-AutoAI-Session-Id` 或 Web 会话 Cookie；载荷 `{channel:"telegram", botId, senderId, messageId, chatId, text}`，`messageId` 用 `update_id` 保证幂等 |
| 出站 | 订阅/读取本通道 `channel.reply`（mock 用 `--reply-file` JSONL 模拟），调用 Telegram `sendMessage` 回同一 `chat_id` |
| 凭据字段 | `TELEGRAM_BOT_TOKEN`（必需，**加密插件环境变量**，写入 `user_plugin_settings` 密文，不落明文盘、不打印、不进 argv；测试用占位符）；`TELEGRAM_API_BASE`（可选，默认 `https://api.telegram.org`）；`HTTPS_PROXY`（可选） |
| 配对/白名单 | 网关侧完成：未配对回 202 + 配对码，主人经 `POST /api/channel/im/pairing/approve` 批准后放行；撤销后 403 `blocked`；超频 429 `rate_limited`；审计表只存哈希 |
| 本地示例 | `python3 scripts/mock-im/telegram_channel_plugin.py --mock-url http://127.0.0.1:<mock端口> --gateway-url http://127.0.0.1:<网关端口> --bot-id <botId> --token-file /tmp/r12-*.token --cookie-file /tmp/r12-*.cookie --reply-file /tmp/r12-replies.jsonl` |

真实 Telegram 联调阻塞：**Telegram Bot Token**；到达后只需把 `--mock-url` 换成真实 API 基址并注入
`TELEGRAM_BOT_TOKEN`，其余信任链与审计复用网关现有实现（详见 `docs/v2.md` §25）。
