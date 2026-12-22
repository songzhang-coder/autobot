# 场景模板（bot templates）

> 对应切片 R7 / O7a（模板列表与选择）与 R19 / O7b（试运行预览与故事索引）。模板是**只读内置数据**，用于 Web 工作台「从模板开始」预填新建助手表单，不代表额外能力或承诺。
> 相关：[v2 约定](v2.md)、[v2 runtime 工具集与安全边界](v2-tools.md)、[v2 节点](v2-node.md)、[5 分钟上手](quickstart.md)。

## 1. 接口

| 方法 | 路径 | 鉴权 | 说明 |
|---|---|---|---|
| `GET` | `/api/bot-templates` | Web 登录（Cookie） | 返回内置模板列表，只读 |
| `GET` | `/api/bot-templates/{id}/preview` | Web 登录（Cookie） | 返回该内置模板的确定性 **mock** 试运行预览，只读、不调用模型 |

- 响应沿用标准信封：`{"ok":true,"data":[...],"total":3}`（`content-type: application/json`）。
- 未登录或无 Cookie：`401 {"error":true,"message":"unauthenticated"}`（由 `access.Handle` 统一拦截）。
- 非 GET：`405 {"error":true,"message":"method not allowed"}`。
- 数据源：`apps/server/internal/bots/templates.go`（注册见 `apps/server/internal/bots/module.go`）。
- 每次请求返回深拷贝，调用方修改返回值不会污染内置数据。

### 2.1 试运行预览接口

`GET /api/bot-templates/{id}/preview` 仅对内置模板开放，响应为标准信封 `{"ok":true,"data":{...}}`：

| 字段 | 类型 | 说明 |
|---|---|---|
| `templateId` | string | 模板 id（`daily-briefing` / `price-watch` / `github-watch`） |
| `name` | string | 模板名称 |
| `firstPrompt` | string | 首轮提示样例（按模板数据确定性拼装） |
| `wakeCron` | object[] | 建议周期唤醒，形状同 `PATCH /api/bots/{id}` |
| `tools` | object[] | 所需工具权限声明（`name/required/defaultEnabled/note/configHint`） |
| `assistantOutput` | string | 一段 mock 助手输出（来自模板 `previewSample`） |
| `mock` | boolean | 恒为 `true`，表示这不是模型真实输出 |
| `previewNote` | string | 固定标注，包含「试运行预览，未调用模型」 |

- 该接口**不调用 LLM、不访问网络、不写数据库、不创建 bot、不触发真实唤醒**；相同模板每次返回完全一致的内容（确定性）。
- 未知模板 id：`404 {"error":true,"message":"未找到模板：<id>（内置模板为 daily-briefing / price-watch / github-watch）"}`（中文可读）。
- 未登录：`401 {"error":true,"message":"unauthenticated"}`；非 GET：`405 {"error":true,"message":"method not allowed"}`；路径不是 `/{id}/preview`：404 中文说明。
- 数据源：`apps/server/internal/bots/templates_preview.go`。

## 2. 模板字段

| 字段 | 类型 | 说明 |
|---|---|---|
| `id` | string | 稳定 slug（如 `daily-briefing`），便于文档/脚本引用 |
| `name` | string | 展示名称，也是预填到新建表单「名称」的值 |
| `desc` | string | 一句话说明 |
| `category` | string | 分类键：`daily`（日程）/ `monitor`（监测）/ `dev`（研发），Web 映射为中文标签 |
| `promptSkills` | string[] | 岗位要求，会写入新建表单的「岗位职责」 |
| `wakeCron` | object[] | 建议周期唤醒，形状与 `PATCH /api/bots/{id}` 的 `wakeCron` 一致：`{id, expr, tz, text}`（5 段 cron，`tz` 缺省 `Asia/Shanghai`） |
| `tools` | object[] | 对 v2 runtime 工具的前提声明：`{name, required, defaultEnabled, note, configHint}`；`defaultEnabled` 对照 `apps/runtime/src/v2bot/tools.rs`（`read_file`/`write_file`/`list_dir`/`stat` 默认开，`exec` 默认关） |
| `memoryHints` | string[] | 工作区记忆文件（默认 `MEMORY.md`）的维护提示；**当前没有自动写入记忆的能力** |
| `previewSample` | string | 静态输出示例（不是实时运行结果，也不调用模型） |
| `boundaries` | string[] | 能力边界与权限前提，写入「岗位职责」并在弹窗中醒目标示 |
| `createHints` | string[] | 创建说明：哪些字段会预填、哪些只能创建后设置 |

## 3. 内置模板（共 3 个）

### 3.1 每日简报（`daily-briefing`，分类 `daily`）

- **做什么**：每天按时把工作区内的进展与待办整理成三段中文简报（已完成 / 进行中 / 待办与风险）。
- **建议周期**：`0 9 * * *`（Asia/Shanghai，每天 09:00）。
- **工具前提**：`read_file`、`list_dir`（必需，默认已开启）；`write_file`、`stat`（可选，默认已开启）。**不需要 `exec`**（保持默认关闭）。
- **能力边界**：
  - 定时唤醒依赖 `wakeCron`；当前新建表单没有 `wakeCron` 输入框，创建后需通过 `PATCH /api/bots/{id}` 设置（见 §4）或绑定唤醒插槽。
  - 若 bot 运行在 v2 runtime 节点：`node.permissionPolicy` 默认 `deny`，需配置为 `readonly`（放行只读工具）或 `ask`/`allow` 后才能调用工具。
  - 不发送 Telegram / 企微 / Webhook 通知；结果只在本会话回复与工作区文件里。
  - 没有自动记忆写入：`MEMORY.md` 需手工维护（v2 runtime 每轮只读注入前 4000 字符）。

### 3.2 网页价格监测（`price-watch`，分类 `monitor`）

- **做什么**：按周期读取工作区监测清单，用 `exec` 调用 `curl` 抓取商品页面，把价格与时间写入工作区 `prices.md` 并说明涨跌。
- **建议周期**：`0 9,21 * * *`（Asia/Shanghai，每天 09:00 与 21:00）。
- **工具前提**：
  - `exec`：**必需，但默认关闭**。必须在 runtime 配置中显式开启 `tools.exec.enabled=true`，并把 `curl` 加入 `tools.exec.allow`：
    ```json
    "tools": {
      "exec": {
        "enabled": true,
        "allow": ["curl"],
        "timeoutSec": 20
      }
    }
    ```
  - `write_file`：必需，默认已开启（默认不覆盖，需 `overwrite=true`）。
  - `read_file`：可选，默认已开启。
- **权限前提**：`exec` 只接受 argv 数组（无 shell 插值），`cwd` 限定在 workspace 内，超时会被 kill，stdout/stderr 各自截断；**exec 不是安全沙箱，只对可信 bot 开启**。v2 runtime 节点 `node.permissionPolicy` 默认 `deny`，需设为 `ask`（执行前在浏览器确认）或 `allow` 才能运行 `exec`。
- **能力边界**：
  - 只能抓取公网可达、无需登录且不依赖 JS 渲染的页面；登录页、反爬或动态渲染页面可能抓不到，失败时如实说明，**不编造价格**。
  - **不推送消息**：未实现 Telegram / Webhook / IM 通知，价格变化只写入工作区文件并在会话回复中说明。
  - **没有自动记忆写入**：监测清单（URL/阈值）需手工写在工作区 `AGENTS.md` 或 `MEMORY.md`。

### 3.3 GitHub 值守（`github-watch`，分类 `dev`）

- **做什么**：按周期用 `exec` 调用 `curl` 访问 GitHub REST API，汇总公开仓库的 issue、PR 与待处理事项。
- **建议周期**：`0 9 * * 1-5`（Asia/Shanghai，工作日 09:00）。
- **工具前提**：
  - `exec`：**必需，但默认关闭**。需显式开启 `tools.exec.enabled=true`，并把 `curl`（可选 `git`）加入 `tools.exec.allow`：
    ```json
    "tools": {
      "exec": {
        "enabled": true,
        "allow": ["curl", "git"],
        "timeoutSec": 20
      }
    }
    ```
  - `read_file` / `write_file`：可选，默认已开启。
- **能力边界**：
  - **只靠 `wakeCron` 周期轮询**：未实现 Webhook 事件触发，也不是实时推送；两次唤醒之间的新事件要等下次巡检才发现。
  - `exec` 子进程会清空环境变量（只注入 `PATH`），模板不保存、也不注入 GitHub Token；默认只适合公开仓库匿名 API（GitHub 匿名限流约 60 次/小时），私有仓库或更高配额需自行评估配置，**不要把 token 写入仓库文件**。
  - v2 runtime 节点 `node.permissionPolicy` 默认 `deny`，需设为 `ask` 或 `allow` 才能运行 `exec`。
  - **不发送 Telegram / 企微 / Webhook 通知**；**没有自动记忆写入**（关注清单手工维护）。

> 三个模板的 `previewSample` 都是**静态示例文本**，用于说明输出格式，不是模型真实运行结果，也不代表已经连上真实数据。
>
> **3 个真实故事索引**（README 中英文同名小节）：
> - 每日简报 → [`daily-briefing`](#31-每日简报daily-briefing分类-daily)，见 [README.md](../README.md) 的「从模板开始：3 个真实故事」
> - 网页价格监测 → [`price-watch`](#32-网页价格监测price-watch分类-monitor)（**必须先开启 `exec` 并 allow `curl`**）
> - GitHub 值守 → [`github-watch`](#33-github-值守github-watch分类-dev)（**需要 `exec` + `curl`（可选 `git`）；公开仓库匿名限流约 60 次/小时，不存 Token、无 Webhook**）

## 4. 如何从模板创建

1. 登录 Web 工作台，在左栏助手轨末尾（或主页列表）点 **「从模板开始」**。
2. 弹窗会列出 3 个模板；选中后可查看岗位要求、周期唤醒说明、工具前提、记忆提示、能力边界与输出示例。
3. 可点 **「试运行预览」** 查看确定性 mock 预览（首轮提示样例、周期唤醒、工具权限声明、mock 助手输出与「试运行预览，未调用模型」标注）；预览不写库、不建 bot、不触发真实唤醒。看完可点「返回模板说明」或直接 **「用此模板创建」**。
4. 点 **「用此模板新建助手」**：模板只预填新建表单里的 **名称** 与 **岗位职责**（`promptSkills` + `boundaries`）；工作环境与模型仍需你自行选择。
5. 周期唤醒不在新建表单里（不会伪造控件）：创建后通过接口设置，例如把每日简报设为每天 09:00：
   ```bash
   curl -sS -X PATCH "$GATEWAY/api/bots/<botId>" \
     -H 'content-type: application/json' -b cookies.txt \
     -d '{"wakeCron":[{"id":"daily","expr":"0 9 * * *","tz":"Asia/Shanghai","text":"每日简报"}]}'
   ```
   模板里的 `wakeCron` 字段与这里的请求体形状一致，可直接复制 `expr`/`tz`/`text`。
6. 若 bot 跑在 v2 runtime 节点上，按模板的工具前提修改 runtime 配置里的 `v2bot.tools` 与 `v2bot.node.permissionPolicy`，然后重启/重载节点（详见 [v2-tools.md](v2-tools.md)、[v2-node.md](v2-node.md)）。

## 5. 已知边界（不做或尚未实现）

- 没有模板变量替换；试运行预览是**确定性 mock**（不调用 LLM、不访问网络），用于展示首轮提示与输出格式，不能替代真实运行。
- 模板不会自动写入记忆、不会自动创建 IM 通道或 Webhook。
- 不保存任何凭据（GitHub Token、模型 Key 等）；模板里需要网络抓取的场景都显式依赖 `exec`，并默认关闭。
- Web 弹窗只支持选择与说明展示，不能编辑模板；新增模板需修改服务端内置数据源与文档。
