package kernel

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"autoai/agent/internal/agentloop/plugins"
	"autoai/agent/internal/plugincontract"
)

// 事件投递方式：通知投给全部订阅者、不要结果；请求交给一个订阅者并返回其结果。
const (
	EventNotify  = "notify"
	EventRequest = "request"
)

// EventTurnStarted 平台在每轮开始前同步投递的通知：订阅者依次执行完、写入的环境生效后才开始本轮。
const EventTurnStarted = "turn.started"

// EventTurnEnded 本轮结束后同步投递；失败不影响已完成的回合。助手本尊随后 EnsureWake；长任务随后给本尊入队 wake。
const EventTurnEnded = "turn.ended"

// EventSessionSleep 覆盖助手 assistant 唤醒词块并定闹钟：空闲立刻写入；回合进行中暂存，turn 结束再写入。
const EventSessionSleep = "session.sleep"

// EventSessionCron 登记 / 改 / 删站立 cron 唤醒；立刻写入 wake_cron 并重拨 next_wake_at；不收工。
const EventSessionCron = "session.cron"

// EventSessionDuty 助手本尊把岗位职责写回 PROMPT_SESSION_RULES。
const EventSessionDuty = "session.duty"

// EventSessionCreated 新建会话记录后投递，供插件写会话标签。
const EventSessionCreated = "session.created"

// EventSessionUserMessage 通道入站了一条用户开口（入队前）。
const EventSessionUserMessage = "session.user_message"

// EventReplySent 一条用户可见消息已真正发出（网页、手机、IM 都已落库推送）。
// 参数带 sessionId、kind、text、title；插件在 ui.json on 里订阅它做记录或后续处理。
const EventReplySent = "reply.sent"

// EventWakeReplyBefore 唤醒出站真正发出前同步投递给订阅者（请求模式，第一个订阅者）。
// 参数带 sessionId、kind、text、title；订阅者返回的 text 非空时成为发出正文——回复把关插件订阅它改写。
const EventWakeReplyBefore = "wake.reply.before"

// EventTerminalReady 终端上线（首次接入、断线重连、机器重启后重连）且插件克隆已对齐之后，
// 平台按终端投递：只投给这一个终端，动作拿到 terminal.workspace 与 WS_WORKSPACE_DEVICE。
const EventTerminalReady = "terminal.ready"

// EventPluginSettingsChanged 某个插件的设置保存成功（settings.action 执行完、用户级环境已写入）之后，
// 平台按终端投递给该用户全部在线终端；只投给被保存的那个插件自己的订阅者。
const EventPluginSettingsChanged = "plugin.settings.changed"

// IsTerminalEvent 事件是否按终端投递。
func IsTerminalEvent(event string) bool {
	event = strings.TrimSpace(event)
	return event == EventTerminalReady || event == EventPluginSettingsChanged
}

// Subscriber 一条匹配事件的订阅：插件在 ui.json on 里声明的动作。
type Subscriber struct {
	Event  string `json:"event"`
	Plugin string `json:"plugin"`
	Action string `json:"action"`
	View   string `json:"view,omitempty"`
	Title  string `json:"title,omitempty"`
	Order  int    `json:"order"`
}

// Subscribers 订阅了该事件且 when 与参数匹配的插件动作，按 order、插件名排序。
func (b Bundle) Subscribers(event string, payload map[string]any) []Subscriber {
	return SubscribersOf(b.Packages(), event, payload)
}

// SubscribersOf 同 Bundle.Subscribers，作用于已解析的插件包。
func SubscribersOf(pkgs []plugins.Package, event string, payload map[string]any) []Subscriber {
	event = strings.TrimSpace(event)
	var out []Subscriber
	for _, pkg := range pkgs {
		for _, sub := range pkg.UI.On {
			if sub.Event != event || !whenMatches(sub.When, payload) {
				continue
			}
			out = append(out, Subscriber{
				Event:  event,
				Plugin: pkg.Name,
				Action: sub.Action,
				View:   strings.TrimSpace(pkg.Manifest.AutoAI.Runtime.Actions[sub.Action].View),
				Title:  firstNonEmpty(sub.Title, pkg.Manifest.DisplayName()),
				Order:  sub.Order,
			})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Order != out[j].Order {
			return out[i].Order < out[j].Order
		}
		return out[i].Plugin < out[j].Plugin
	})
	return out
}

// whenMatches when 的每个字段都须命中：参数里该字段是字符串，且匹配其中任一 glob（* 跨路径分隔符，大小写不敏感）。
func whenMatches(when map[string]plugincontract.StringList, payload map[string]any) bool {
	for field, globs := range when {
		value, ok := payload[field].(string)
		if !ok {
			return false
		}
		hit := false
		for _, g := range globs {
			if globRegexp(g).MatchString(value) {
				hit = true
				break
			}
		}
		if !hit {
			return false
		}
	}
	return true
}

func globRegexp(glob string) *regexp.Regexp {
	var sb strings.Builder
	sb.WriteString("(?is)^")
	for _, r := range glob {
		switch r {
		case '*':
			sb.WriteString(".*")
		case '?':
			sb.WriteString(".")
		default:
			sb.WriteString(regexp.QuoteMeta(string(r)))
		}
	}
	sb.WriteString("$")
	return regexp.MustCompile(sb.String())
}

// checkSubscriptions 订阅须指向本插件已声明的动作。
func checkSubscriptions(p Plugin) error {
	actions := p.Package.Manifest.AutoAI.Runtime.Actions
	for _, sub := range p.Package.UI.On {
		if _, ok := actions[sub.Action]; !ok {
			return fmt.Errorf("订阅 %s 的动作 %s 未在 runtime.actions 声明", sub.Event, sub.Action)
		}
	}
	return nil
}

// checkListen runtime.listen 指向的动作须已声明。
func checkListen(p Plugin) error {
	id := strings.TrimSpace(p.Package.Manifest.AutoAI.Runtime.Listen)
	if id == "" {
		return nil
	}
	if _, ok := p.Package.Manifest.AutoAI.Runtime.Actions[id]; !ok {
		return fmt.Errorf("runtime.listen 动作 %s 未在 runtime.actions 声明", id)
	}
	return nil
}
