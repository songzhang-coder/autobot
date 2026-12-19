package store

import (
	"encoding/json"
	"strings"
)

// botImEventType 统一取事件类型：优先 session_events.event_type，缺失时回落到 payload.type。
// 历史迁移与实时投影共用，避免两处各写一份空白处理逻辑。
func botImEventType(row SessionEventRecord, payload map[string]any) string {
	typ := strings.TrimSpace(row.EventType)
	if typ == "" {
		typ = strings.TrimSpace(stringFromAny(payload["type"]))
	}
	return typ
}

// ProjectBotIm 把 channel.reply / item.completed 收成 IM 气泡；助手正文只认 channel.reply。
// 实时物化走这条：item.completed 的 assistant 条不进 IM（避免与 Reply / 内心独白重复）。
func ProjectBotIm(sessionID string, rows []SessionEventRecord) []BotImMessage {
	return projectBotIm(sessionID, rows, "")
}

// ProjectBotImForSync 一次性灌表：首条 channel.reply 之前的 assistant item.completed 也收成助手气泡。
// 无 Reply 时整段 transcript 助手正文都算历史对用户说话。
func ProjectBotImForSync(sessionID string, rows []SessionEventRecord) []BotImMessage {
	legacyBefore := botImLegacyAssistantBefore(rows)
	return projectBotIm(sessionID, rows, legacyBefore)
}

func botImLegacyAssistantBefore(rows []SessionEventRecord) string {
	before := ""
	foundReply := false
	for _, row := range rows {
		payload := map[string]any{}
		if raw := strings.TrimSpace(row.PayloadJSON); raw != "" {
			_ = json.Unmarshal([]byte(raw), &payload)
		}
		typ := botImEventType(row, payload)
		if typ != "channel.reply" {
			continue
		}
		foundReply = true
		at := botImEventAt(row)
		if at == "" {
			continue
		}
		if before == "" || at < before {
			before = at
		}
	}
	if !foundReply {
		// 尚未出现 Reply：整段历史助手正文都迁进 IM。
		return "9999-12-31T23:59:59Z"
	}
	return before
}

func botImEventAt(row SessionEventRecord) string {
	payload := map[string]any{}
	if raw := strings.TrimSpace(row.PayloadJSON); raw != "" {
		_ = json.Unmarshal([]byte(raw), &payload)
	}
	at := strings.TrimSpace(stringFromAny(payload["ts"]))
	if at == "" {
		at = strings.TrimSpace(stringFromAny(payload["timestamp"]))
	}
	if at == "" {
		at = strings.TrimSpace(row.CreatedAt)
	}
	return at
}

func projectBotIm(sessionID string, rows []SessionEventRecord, legacyAssistantBefore string) []BotImMessage {
	sessionID = strings.TrimSpace(sessionID)
	legacyAssistantBefore = strings.TrimSpace(legacyAssistantBefore)
	out := make([]BotImMessage, 0)
	seen := map[string]struct{}{}
	push := func(msg BotImMessage) {
		id := strings.TrimSpace(msg.ID)
		if id == "" {
			return
		}
		if _, ok := seen[id]; ok {
			return
		}
		seen[id] = struct{}{}
		out = append(out, msg)
	}
	for _, row := range rows {
		payload := map[string]any{}
		if raw := strings.TrimSpace(row.PayloadJSON); raw != "" {
			_ = json.Unmarshal([]byte(raw), &payload)
		}
		typ := botImEventType(row, payload)
		data, _ := payload["data"].(map[string]any)
		if data == nil {
			data = map[string]any{}
		}
		at := strings.TrimSpace(stringFromAny(payload["ts"]))
		if at == "" {
			at = strings.TrimSpace(stringFromAny(payload["timestamp"]))
		}
		if at == "" {
			at = strings.TrimSpace(row.CreatedAt)
		}
		switch typ {
		case "channel.reply":
			if msg, ok := projectBotImReply(sessionID, data, at); ok {
				push(msg)
			}
		case "item.completed":
			if msg, ok := projectBotImItem(sessionID, data, at, legacyAssistantBefore); ok {
				push(msg)
			}
		}
	}
	return out
}

func projectBotImReply(sessionID string, data map[string]any, at string) (BotImMessage, bool) {
	kind := strings.ToLower(strings.TrimSpace(stringFromAny(data["kind"])))
	switch kind {
	case "text":
		text := strings.TrimSpace(stringFromAny(data["text"]))
		if text == "" {
			return BotImMessage{}, false
		}
		lead := text
		if len([]rune(lead)) > 80 {
			lead = string([]rune(lead)[:80])
		}
		return BotImMessage{
			ID:   "reply-text:" + sessionID + ":" + at + ":" + lead,
			Role: "assistant",
			Type: "text",
			Text: text,
			At:   at,
		}, true
	case "form":
		callID := strings.TrimSpace(stringFromAny(data["callId"]))
		if callID == "" {
			return BotImMessage{}, false
		}
		title := strings.TrimSpace(stringFromAny(data["title"]))
		if title == "" {
			title = "提问"
		}
		questions := data["questions"]
		if questions == nil {
			questions = []any{}
		}
		meta := map[string]any{
			"title":     title,
			"callId":    callID,
			"questions": questions,
		}
		if boolFromAny(data["answered"]) {
			meta["answered"] = true
		}
		return BotImMessage{
			ID:   "reply-form:" + sessionID + ":" + callID,
			Role: "assistant",
			Type: "form",
			Text: title,
			Meta: meta,
			At:   at,
		}, true
	case "image", "video", "audio", "file":
		path := strings.TrimSpace(stringFromAny(data["absPath"]))
		if path == "" {
			path = strings.TrimSpace(stringFromAny(data["path"]))
		}
		if path == "" {
			return BotImMessage{}, false
		}
		name := strings.TrimSpace(stringFromAny(data["title"]))
		if name == "" {
			name = strings.TrimSpace(stringFromAny(data["name"]))
		}
		if name == "" {
			name = path
		}
		mime := strings.TrimSpace(stringFromAny(data["mime"]))
		msgType := botImMediaType(kind, mime, name)
		media := map[string]any{"path": path, "name": name, "mime": mime}
		if size, ok := data["size"]; ok {
			media["bytes"] = size
		}
		return BotImMessage{
			ID:    "reply-media:" + sessionID + ":" + kind + ":" + path + ":" + at,
			Role:  "assistant",
			Type:  msgType,
			Text:  name,
			Media: media,
			At:    at,
		}, true
	default:
		return BotImMessage{}, false
	}
}

func projectBotImItem(sessionID string, data map[string]any, at, legacyAssistantBefore string) (BotImMessage, bool) {
	msg, _ := data["message"].(map[string]any)
	if msg == nil {
		msg = map[string]any{}
	}
	itemKind := strings.TrimSpace(stringFromAny(data["itemKind"]))
	// 工具条即便误盖了 beat 也不进 IM；真正的 wake/dream/resume 只来自 itemKind=user。
	if itemKind == "tool_use" || itemKind == "tool_result" {
		return BotImMessage{}, false
	}
	if historyMessageIsToolPayload(msg) {
		return BotImMessage{}, false
	}
	text := historyMessagePlainText(msg)
	beat := strings.TrimSpace(stringFromAny(data["beat"]))
	scheduled := boolFromAny(data["scheduledTrigger"])
	indexKey := strings.TrimSpace(stringFromAny(data["index"]))
	if indexKey == "" {
		indexKey = at
	}
	if scheduled || beat != "" || looksLikeWakePrompt(text) {
		if text == "" && beat == "" {
			return BotImMessage{}, false
		}
		if beat == "" && looksLikeWakePrompt(text) {
			beat = "wake"
		}
		return BotImMessage{
			ID:   "notice:" + sessionID + ":" + indexKey,
			Role: "notice",
			Type: "notice",
			Text: text,
			Meta: map[string]any{"title": botRailBeatTitle(beat)},
			At:   at,
		}, true
	}
	msgType := historyMessageType(msg)
	if msgType == "" {
		msgType = strings.TrimSpace(stringFromAny(data["itemKind"]))
	}
	if msgType == "user" {
		if text == "" {
			return BotImMessage{}, false
		}
		shown := botImNormalizeUserText(text, boolFromAny(msg["isMeta"]))
		if shown == "" {
			return BotImMessage{}, false
		}
		return BotImMessage{
			ID:   "user:" + sessionID + ":" + indexKey,
			Role: "user",
			Type: "text",
			Text: shown,
			At:   at,
		}, true
	}
	// 历史迁移：Reply 出现前，transcript 里的助手正文就是对用户说的话。
	if msgType == "assistant" && legacyAssistantBefore != "" && text != "" {
		atKey := strings.TrimSpace(at)
		if atKey == "" || atKey >= legacyAssistantBefore {
			return BotImMessage{}, false
		}
		return BotImMessage{
			ID:   "assistant:" + sessionID + ":" + indexKey,
			Role: "assistant",
			Type: "text",
			Text: text,
			At:   at,
		}, true
	}
	return BotImMessage{}, false
}

func botImMediaType(kind, mime, name string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "image":
		return "image"
	case "video":
		return "video"
	case "audio":
		return "voice"
	case "file":
		return "file"
	}
	mime = strings.ToLower(strings.TrimSpace(mime))
	name = strings.ToLower(strings.TrimSpace(name))
	if strings.HasPrefix(mime, "image/") {
		return "image"
	}
	if strings.HasPrefix(mime, "video/") {
		return "video"
	}
	if strings.HasPrefix(mime, "audio/") {
		return "voice"
	}
	return "file"
}

func botImNormalizeUserText(text string, isMeta bool) string {
	if isMeta {
		return ""
	}
	body := strings.TrimSpace(text)
	if body == "" {
		return ""
	}
	if strings.HasPrefix(body, "Base directory for this skill:") {
		return ""
	}
	if strings.Contains(body, "<skill-loaded>") && strings.Contains(body, "</skill-loaded>") {
		stripped := body
		for strings.Contains(stripped, "<skill-loaded>") && strings.Contains(stripped, "</skill-loaded>") {
			start := strings.Index(stripped, "<skill-loaded>")
			end := strings.Index(stripped[start:], "</skill-loaded>")
			if end < 0 {
				break
			}
			end = start + end + len("</skill-loaded>")
			stripped = strings.TrimSpace(stripped[:start] + stripped[end:])
		}
		if stripped == "" {
			return ""
		}
		body = stripped
	}
	return botImCompactFormAnswer(body)
}

func botImCompactFormAnswer(text string) string {
	body := strings.TrimSpace(text)
	if body == "" {
		return body
	}
	lines := strings.Split(body, "\n")
	head := strings.TrimSpace(lines[0])
	if !botImFormAnswerHead(head) {
		return body
	}
	var groups []string
	var cur string
	has := false
	for _, line := range lines[1:] {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "- ") {
			if has {
				groups = append(groups, cur)
			}
			cur = strings.TrimSpace(trim[2:])
			has = true
			continue
		}
		if has {
			cur = cur + "\n" + line
		}
	}
	if has {
		groups = append(groups, cur)
	}
	answers := make([]string, 0, len(groups))
	for _, group := range groups {
		ans := botImGroupAnswer(group)
		if ans != "" {
			answers = append(answers, ans)
		}
	}
	if len(answers) == 0 {
		return head
	}
	var b strings.Builder
	b.WriteString(head)
	for _, ans := range answers {
		b.WriteByte('\n')
		b.WriteString("- ")
		b.WriteString(ans)
	}
	return b.String()
}

func botImFormAnswerHead(line string) bool {
	s := strings.TrimSpace(line)
	if s == "我的回答：" || strings.HasPrefix(s, "我对待决策事项的决定") {
		return true
	}
	return strings.HasPrefix(s, "我对「") && strings.HasSuffix(s, "的回答：")
}

func botImGroupAnswer(segment string) string {
	s := strings.TrimSpace(segment)
	if i := strings.LastIndex(s, "："); i >= 0 {
		return strings.TrimSpace(s[i+len("："):])
	}
	if i := strings.LastIndex(s, ":"); i >= 0 {
		return strings.TrimSpace(s[i+1:])
	}
	return ""
}
