package bots

import (
	"net/http"

	"autoai/agent/internal/common/httpx"
	"autoai/agent/internal/common/store"
)

// BotTemplateTool 模板对 v2 runtime 工具的前提声明（对齐 apps/runtime/src/v2bot/tools.rs）。
// DefaultEnabled 反映 runtime 缺省值：read_file/write_file/list_dir/stat 默认开，exec 默认关。
type BotTemplateTool struct {
	Name           string `json:"name"`
	Required       bool   `json:"required"`
	DefaultEnabled bool   `json:"defaultEnabled"`
	Note           string `json:"note"`
	ConfigHint     string `json:"configHint"`
}

// BotTemplate 场景模板：只读内置数据源，供 Web「从模板开始」预填新建助手表单与展示说明。
// wakeCron 与 PATCH /api/bots/{id} 的 wakeCron 形状一致（store.WakeCronEntry）。
type BotTemplate struct {
	ID            string                `json:"id"`
	Name          string                `json:"name"`
	Desc          string                `json:"desc"`
	Category      string                `json:"category"`
	PromptSkills  []string              `json:"promptSkills"`
	WakeCron      []store.WakeCronEntry `json:"wakeCron"`
	Tools         []BotTemplateTool     `json:"tools"`
	MemoryHints   []string              `json:"memoryHints"`
	PreviewSample string                `json:"previewSample"`
	Boundaries    []string              `json:"boundaries"`
	CreateHints   []string              `json:"createHints"`
}

// handleBotTemplates GET /api/bot-templates：只读返回内置模板列表（Web 登录可读）。
func (m *Module) handleBotTemplates(w http.ResponseWriter, r *http.Request) {
	if !httpx.Method(w, r, http.MethodGet) {
		return
	}
	items := builtinBotTemplates()
	total := len(items)
	httpx.List(w, items, httpx.ListMeta{Total: &total})
}

// builtinBotTemplates 返回内置模板的深拷贝，调用方修改切片不会污染内置数据。
func builtinBotTemplates() []BotTemplate {
	out := make([]BotTemplate, 0, len(builtinBotTemplateData))
	for _, item := range builtinBotTemplateData {
		out = append(out, cloneBotTemplate(item))
	}
	return out
}

func cloneBotTemplate(item BotTemplate) BotTemplate {
	item.PromptSkills = append([]string(nil), item.PromptSkills...)
	item.WakeCron = append([]store.WakeCronEntry(nil), item.WakeCron...)
	item.Tools = append([]BotTemplateTool(nil), item.Tools...)
	item.MemoryHints = append([]string(nil), item.MemoryHints...)
	item.Boundaries = append([]string(nil), item.Boundaries...)
	item.CreateHints = append([]string(nil), item.CreateHints...)
	return item
}

var builtinTemplateCreateHints = []string{
	"模板只预填「名称」与「岗位职责」两个现有表单字段；工作环境与模型仍需你选择。",
	"周期唤醒 wakeCron 当前新建表单没有输入框：创建后请用 PATCH /api/bots/{id} 的 wakeCron 设置（建议值见模板）。",
	"工具、记忆提示与能力边界以说明文字展示，不会写入未支持的字段。",
}

var builtinBotTemplateData = []BotTemplate{
	{
		ID:       "daily-briefing",
		Name:     "每日简报",
		Desc:     "每天按时把工作区内的进展与待办整理成一页简报，供你快速过目。",
		Category: "daily",
		PromptSkills: []string{
			"每次唤醒先阅读工作区内的文件（AGENTS.md、TODO 与简报文件、最近记录），只依据实际读到的内容整理，不编造进展。",
			"输出三段中文简报：已完成、进行中、待办与风险；每段不超过 3 条，每条一句话。",
			"没有新内容时直接写「今日无新增」，不要凑字数。",
			"可选：用 write_file 把简报写入工作区 briefing.md（覆盖保存时需显式 overwrite=true）。",
		},
		WakeCron: []store.WakeCronEntry{
			{ID: "daily", Expr: "0 9 * * *", TZ: "Asia/Shanghai", Text: "每日简报"},
		},
		Tools: []BotTemplateTool{
			{
				Name:           "read_file",
				Required:       true,
				DefaultEnabled: true,
				Note:           "读取工作区内的记录文件（≤256KB，受 workspace 边界限制）。",
			},
			{
				Name:           "list_dir",
				Required:       true,
				DefaultEnabled: true,
				Note:           "列出工作区目录（depth 1–3，最多 500 条，不跟随 symlink）。",
			},
			{
				Name:           "write_file",
				Required:       false,
				DefaultEnabled: true,
				Note:           "可选：写入 briefing.md；默认不覆盖，需 overwrite=true，单次 ≤256KB。",
			},
			{
				Name:           "stat",
				Required:       false,
				DefaultEnabled: true,
				Note:           "查看文件类型/大小/修改时间。",
			},
		},
		MemoryHints: []string{
			"可把固定的简报风格、关注项目写在 workspace 的 MEMORY.md；v2 runtime 每轮只读注入前 4000 字符，需手工维护。",
		},
		PreviewSample: "【每日简报 · 示例】\n已完成\n- 整理完本周需求清单（示例）\n进行中\n- 核对发布说明（示例）\n待办与风险\n- 补充测试记录（示例）",
		Boundaries: []string{
			"定时唤醒由 wakeCron 驱动（5 段 cron，默认 Asia/Shanghai）；当前新建助手表单不支持填写 wakeCron，创建后需通过 PATCH /api/bots/{id} 设置或绑定唤醒插槽。",
			"若 bot 运行在 v2 runtime 节点：node.permissionPolicy 默认 deny，需在节点配置为 readonly（只读工具）或 ask/allow 后才能调用工具；exec 保持默认关闭。",
			"不发送 Telegram/企微/Webhook 通知：简报只在本会话回复与工作区文件里，不主动外发。",
			"没有自动记忆写入：MEMORY.md 需手工维护。",
		},
		CreateHints: builtinTemplateCreateHints,
	},
	{
		ID:       "price-watch",
		Name:     "网页价格监测",
		Desc:     "按周期用 curl 抓取你指定的商品页面，记录价格变化并在会话里说明涨跌。",
		Category: "monitor",
		PromptSkills: []string{
			"每次唤醒读取工作区里的监测清单（AGENTS.md 或 prices.md），对清单中的每个 URL 用 exec 调用 curl 抓取页面；argv 必须是数组，例如 [\"curl\",\"-sS\",\"--max-time\",\"20\",\"<URL>\"]。",
			"从抓取结果中提取现价与币种，把价格、时间与来源 URL 追加写入工作区 prices.md（write_file；覆盖旧文件需 overwrite=true）。",
			"与上一次记录比较，用量化方式说明涨跌与幅度；抓取失败、页面被拦截或解析不到价格时如实说明原因，不编造价格。",
		},
		WakeCron: []store.WakeCronEntry{
			{ID: "price-check", Expr: "0 9,21 * * *", TZ: "Asia/Shanghai", Text: "价格巡检"},
		},
		Tools: []BotTemplateTool{
			{
				Name:           "exec",
				Required:       true,
				DefaultEnabled: false,
				Note:           "默认关闭：需在 runtime 配置 tools.exec.enabled=true，并把 curl 加入 tools.exec.allow；只接受 argv 数组（无 shell 插值），cwd 限定工作区，不是安全沙箱。",
				ConfigHint:     `tools.exec.enabled=true, tools.exec.allow=["curl"]（配置段："tools": {"exec": {"enabled": true, "allow": ["curl"], "timeoutSec": 20}}）`,
			},
			{
				Name:           "write_file",
				Required:       true,
				DefaultEnabled: true,
				Note:           "把价格历史写入工作区文件；默认不覆盖，需 overwrite=true 才覆盖，单次 ≤256KB。",
			},
			{
				Name:           "read_file",
				Required:       false,
				DefaultEnabled: true,
				Note:           "读取监测清单与历史价格记录。",
			},
		},
		MemoryHints: []string{
			"把要监测的商品页 URL、目标价与涨跌阈值写在工作区 AGENTS.md（或 MEMORY.md）；v2 runtime 只读注入 MEMORY.md 前 4000 字符，需手工维护。",
		},
		PreviewSample: "【价格巡检 · 示例】\n- 商品 A：199.00 元（上次 209.00，下降 10.00 / 4.8%）\n- 商品 B：抓取失败：HTTP 403（页面可能限制抓取，未记录价格）",
		Boundaries: []string{
			"必须开启 exec：v2 runtime 的 tools.exec.enabled 默认关闭，需显式设为 true 并把 curl 加入 tools.exec.allow（只接受 argv 数组，无 shell 插值）。",
			"exec 不是安全沙箱：只对可信 bot 开启；只允许 allow 列表里的程序，命令 cwd 限定在工作区内，超时会被 kill，stdout/stderr 各自截断。",
			"v2 runtime 节点 node.permissionPolicy 默认 deny，需设为 ask（执行前在浏览器确认）或 allow 才能运行 exec；只读工具需 readonly 及以上。",
			"只能抓取公网可达、无需登录且不依赖 JS 渲染的页面；登录页、反爬或动态渲染页面可能抓不到，失败时如实说明，不编造价格。",
			"不推送消息：未实现 Telegram/Webhook/IM 通知，价格变化只写入工作区文件并在会话回复中说明。",
			"没有自动记忆写入：监测清单（URL/阈值）需手工写在工作区 AGENTS.md 或 MEMORY.md。",
		},
		CreateHints: append(append([]string(nil), builtinTemplateCreateHints...),
			"若使用 v2 runtime 节点，请先在节点配置中开启 tools.exec.enabled 并 allow curl，再把 permissionPolicy 设为 ask 或 allow。",
		),
	},
	{
		ID:       "github-watch",
		Name:     "GitHub 值守",
		Desc:     "按周期查看公开 GitHub 仓库的 issue、PR 与最近提交，汇总需要你处理的事项。",
		Category: "dev",
		PromptSkills: []string{
			"每次唤醒用 exec 调用 curl 访问 GitHub REST API 获取你关注的仓库状态；argv 必须是数组，例如 [\"curl\",\"-sS\",\"--max-time\",\"20\",\"-H\",\"Accept: application/vnd.github+json\",\"https://api.github.com/repos/<owner>/<repo>/issues?state=open&per_page=20\"]。",
			"把新出现的 issue/PR、等待你回复的讨论与明显失败按优先级列成中文清单，每条附编号与链接；没有变化时写「无新增」。",
			"可选：把本次摘要写入工作区 github-watch.md（write_file；覆盖需 overwrite=true）。",
			"请求失败（限流、404、网络不可达）时如实说明状态码与原因，不猜测内容。",
		},
		WakeCron: []store.WakeCronEntry{
			{ID: "weekday-check", Expr: "0 9 * * 1-5", TZ: "Asia/Shanghai", Text: "GitHub 值守巡检"},
		},
		Tools: []BotTemplateTool{
			{
				Name:           "exec",
				Required:       true,
				DefaultEnabled: false,
				Note:           "默认关闭：需在 runtime 配置 tools.exec.enabled=true，并把 curl（可选 git）加入 tools.exec.allow；只接受 argv 数组（无 shell 插值），不是安全沙箱。",
				ConfigHint:     `tools.exec.enabled=true, tools.exec.allow=["curl", "git"]（配置段："tools": {"exec": {"enabled": true, "allow": ["curl", "git"], "timeoutSec": 20}}）`,
			},
			{
				Name:           "read_file",
				Required:       false,
				DefaultEnabled: true,
				Note:           "读取工作区里的关注清单与上次摘要。",
			},
			{
				Name:           "write_file",
				Required:       false,
				DefaultEnabled: true,
				Note:           "可选：写入 github-watch.md；默认不覆盖，需 overwrite=true。",
			},
		},
		MemoryHints: []string{
			"把要值守的仓库（owner/repo）与关注项写在工作区 AGENTS.md（或 MEMORY.md）；需手工维护，v2 runtime 只读注入 MEMORY.md 前 4000 字符。",
		},
		PreviewSample: "【GitHub 值守 · 示例】\n- #123 新 issue：登录页在移动端错位（等待回复）\n- #124 PR 待评审：补充导入脚本测试\n- CI：main 最近一次运行成功（示例数据）",
		Boundaries: []string{
			"必须开启 exec：v2 runtime 的 tools.exec.enabled 默认关闭，需显式设为 true 并把 curl（可选 git）加入 tools.exec.allow（只接受 argv 数组，无 shell 插值）。",
			"只靠 wakeCron 周期轮询：未实现 Webhook 事件触发，也不是实时推送；两次唤醒之间的新事件要等下次巡检才发现。",
			"exec 子进程会清空环境变量（只注入 PATH），当前模板不保存、也不注入 GitHub Token；默认只适合公开仓库匿名 API（GitHub 匿名限流约 60 次/小时），私有仓库或更高配额需自行评估配置，不要把 token 写入仓库文件。",
			"v2 runtime 节点 node.permissionPolicy 默认 deny，需设为 ask（执行前在浏览器确认）或 allow 才能运行 exec；只读工具需 readonly 及以上。",
			"不发送 Telegram/企微/Webhook 通知：发现只在本会话回复与工作区文件里。",
			"没有自动记忆写入：关注清单需手工写在工作区 AGENTS.md 或 MEMORY.md。",
		},
		CreateHints: append(append([]string(nil), builtinTemplateCreateHints...),
			"若使用 v2 runtime 节点，请先在节点配置中开启 tools.exec.enabled 并 allow curl（可选 git），再把 permissionPolicy 设为 ask 或 allow。",
		),
	},
}
