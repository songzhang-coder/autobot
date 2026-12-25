package tools

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

// SessionListParams 列出本用户会话。
type SessionListParams struct {
	Limit  int
	Offset int
}

// SessionCreateParams 创建空会话；SessionID 可选（客户端预生成幂等）。
type SessionCreateParams struct {
	SessionID string
	Keepalive bool
}

// SessionViewParams 查看指定会话的 compact 消息历史。
type SessionViewParams struct {
	SessionID string
	Limit     int
	Before    string
	After     string
}

// SessionPromptParams 给同用户另一条会话入队正文（开口或唤醒共用）。
type SessionPromptParams struct {
	SessionID string
	Text      string
	// Wait 只对 Prompt 生效：等目标会话这一轮跑完才返回，响应里带它最后一句助手正文；
	// 这一轮的结果直接给调用方，不再回报助手本尊。
	Wait bool
}

// SessionOps 跨会话操作，由宿主注入（channel.Manager → Store / AttachSession）。
// 所有方法按 userID 做同用户归属；目标会话不存在或不属于该用户时返回与 HTTP 相同的「未找到」口径。
// Prompt / Wake / Append 与 WS 的 type=prompt / type=wake / type=append 同语义：
// 开口可 Steer；本尊唤醒忙则追加下次醒来块；append 只追加块不开轮。
type SessionOps struct {
	List   func(ctx context.Context, userID string, p SessionListParams) ([]map[string]any, error)
	Create func(ctx context.Context, userID string, p SessionCreateParams) (map[string]any, error)
	View   func(ctx context.Context, userID string, p SessionViewParams) (map[string]any, error)
	Prompt func(ctx context.Context, userID string, p SessionPromptParams) (map[string]any, error)
	Wake   func(ctx context.Context, userID string, p SessionPromptParams) (map[string]any, error)
	Append func(ctx context.Context, userID string, p SessionPromptParams) (map[string]any, error)
}

// SessionTools 返回 session MCP：ListSessions / CreateSession / ViewSession / PromptSession / WakeSession / AppendSession。
func SessionTools() []Tool {
	return []Tool{listSessionsTool{}, createSessionTool{}, viewSessionTool{}, promptSessionTool{}, wakeSessionTool{}, appendSessionTool{}}
}

type listSessionsTool struct{}

func (listSessionsTool) Name() string { return "ListSessions" }
func (listSessionsTool) Description() string {
	return "List sessions. Each item has id, title, status, and timestamps. " +
		"From a long task, the assistant session is included and marked assistant true. " +
		"From an ordinary session, lists this user's sessions."
}
func (listSessionsTool) InputSchema() map[string]any {
	return objectSchema(map[string]any{
		"limit":  map[string]any{"type": "integer", "description": "max items to return (default server page size)"},
		"offset": map[string]any{"type": "integer", "description": "skip this many items from the newest"},
	}, nil)
}
func (listSessionsTool) ConcurrencySafe() bool { return true }
func (listSessionsTool) ReadOnly() bool        { return true }

func (listSessionsTool) Call(ctx context.Context, input map[string]any, tc *Context) Result {
	if tc == nil || tc.SessionOps.List == nil {
		return Result{Content: "session list is not configured for this session", IsError: true}
	}
	userID := strings.TrimSpace(tc.UserID)
	if userID == "" {
		return Result{Content: "user id is required", IsError: true}
	}
	items, err := tc.SessionOps.List(ctx, userID, SessionListParams{
		Limit:  intInput(input, "limit", 0),
		Offset: intInput(input, "offset", 0),
	})
	if err != nil {
		return Result{Content: err.Error(), IsError: true}
	}
	if items == nil {
		items = []map[string]any{}
	}
	return Result{Content: truncateResult(jsonResult(map[string]any{"sessions": items, "count": len(items)}))}
}

type createSessionTool struct{}

func (createSessionTool) Name() string { return "CreateSession" }
func (createSessionTool) Description() string {
	return "Create a new session and return its sessionId."
}
func (createSessionTool) InputSchema() map[string]any {
	return objectSchema(map[string]any{
		"sessionId": map[string]any{"type": "string", "description": "optional UUID; omit to let the server allocate one"},
		"keepalive": map[string]any{"type": "boolean", "description": "SESSION_KEEPALIVE: keep the runner after the turn"},
	}, nil)
}
func (createSessionTool) ConcurrencySafe() bool { return false }
func (createSessionTool) ReadOnly() bool        { return false }

func (createSessionTool) Call(ctx context.Context, input map[string]any, tc *Context) Result {
	if tc == nil || tc.SessionOps.Create == nil {
		return Result{Content: "session create is not configured for this session", IsError: true}
	}
	userID := strings.TrimSpace(tc.UserID)
	if userID == "" {
		return Result{Content: "user id is required", IsError: true}
	}
	out, err := tc.SessionOps.Create(ctx, userID, SessionCreateParams{
		SessionID: stringInput(input, "sessionId"),
		Keepalive: boolInput(input, "keepalive"),
	})
	if err != nil {
		return Result{Content: err.Error(), IsError: true}
	}
	return Result{Content: jsonResult(out)}
}

type viewSessionTool struct{}

func (viewSessionTool) Name() string { return "ViewSession" }
func (viewSessionTool) Description() string {
	return "Read another session's history and collect the result after a long task ended. " +
		"Use when a scheduled prompt names ViewSession. Pass sessionId from CreateSession."
}
func (viewSessionTool) InputSchema() map[string]any {
	return objectSchema(map[string]any{
		"sessionId": map[string]any{"type": "string", "description": "target session id"},
		"limit":     map[string]any{"type": "integer", "description": "max messages in this page"},
		"before":    map[string]any{"type": "string", "description": "pagination cursor: load older messages"},
		"after":     map[string]any{"type": "string", "description": "pagination cursor: load newer messages"},
	}, []string{"sessionId"})
}
func (viewSessionTool) ConcurrencySafe() bool { return true }
func (viewSessionTool) ReadOnly() bool        { return true }

func (viewSessionTool) Call(ctx context.Context, input map[string]any, tc *Context) Result {
	if tc == nil || tc.SessionOps.View == nil {
		return Result{Content: "session view is not configured for this session", IsError: true}
	}
	userID := strings.TrimSpace(tc.UserID)
	sessionID := stringInput(input, "sessionId")
	if userID == "" {
		return Result{Content: "user id is required", IsError: true}
	}
	if sessionID == "" {
		return Result{Content: "sessionId is required", IsError: true}
	}
	out, err := tc.SessionOps.View(ctx, userID, SessionViewParams{
		SessionID: sessionID,
		Limit:     intInput(input, "limit", 0),
		Before:    stringInput(input, "before"),
		After:     stringInput(input, "after"),
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) || isSessionNotFound(err) {
			return Result{Content: "session not found", IsError: true}
		}
		return Result{Content: err.Error(), IsError: true}
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return Result{Content: err.Error(), IsError: true}
	}
	return Result{Content: truncateResult(string(raw))}
}

type promptSessionTool struct{}

func (promptSessionTool) Name() string { return "PromptSession" }
func (promptSessionTool) Description() string {
	return "Open a turn on another session of this user (same as WS type=prompt): empty Beat, can Steer when busy. " +
		"With wait=true, block until that session's turn ends and return its last assistant text in result; that turn reports nothing back to the assistant. " +
		"Use for human-like mid-turn correction. For plugin/decision next-turn delivery, use WakeSession."
}
func (promptSessionTool) InputSchema() map[string]any {
	return objectSchema(map[string]any{
		"sessionId": map[string]any{"type": "string", "description": "target session id"},
		"text":      map[string]any{"type": "string", "description": "opening text for that session"},
		"wait":      map[string]any{"type": "boolean", "description": "when true, wait for the target turn to finish and include its last assistant text as result"},
	}, []string{"sessionId", "text"})
}
func (promptSessionTool) ConcurrencySafe() bool { return false }
func (promptSessionTool) ReadOnly() bool        { return false }

func (promptSessionTool) Call(ctx context.Context, input map[string]any, tc *Context) Result {
	return callSessionIngress(ctx, input, tc, "prompt", func(ops SessionOps) func(context.Context, string, SessionPromptParams) (map[string]any, error) {
		return ops.Prompt
	})
}

type wakeSessionTool struct{}

func (wakeSessionTool) Name() string { return "WakeSession" }
func (wakeSessionTool) Description() string {
	return "Continue a session. Pass sessionId and text. " +
		"Wakes that session with the text (same as WS type=wake, Beat=wake). " +
		"On an assistant session that is busy, appends the text into that channel's next-wake block."
}
func (wakeSessionTool) InputSchema() map[string]any {
	return objectSchema(map[string]any{
		"sessionId": map[string]any{"type": "string", "description": "target session id"},
		"text":      map[string]any{"type": "string", "description": "wake text for that session's next turn"},
	}, []string{"sessionId", "text"})
}
func (wakeSessionTool) ConcurrencySafe() bool { return false }
func (wakeSessionTool) ReadOnly() bool        { return false }

func (wakeSessionTool) Call(ctx context.Context, input map[string]any, tc *Context) Result {
	return callSessionIngress(ctx, input, tc, "wake", func(ops SessionOps) func(context.Context, string, SessionPromptParams) (map[string]any, error) {
		return ops.Wake
	})
}

type appendSessionTool struct{}

func (appendSessionTool) Name() string { return "AppendSession" }
func (appendSessionTool) Description() string {
	return "Append text into an assistant session's next-wake focus for this channel (same as WS type=append). " +
		"Does not open a turn. Use when the bot is busy or the message should wait until the next scheduled wake."
}
func (appendSessionTool) InputSchema() map[string]any {
	return objectSchema(map[string]any{
		"sessionId": map[string]any{"type": "string", "description": "target assistant session id"},
		"text":      map[string]any{"type": "string", "description": "text to append into this channel's next-wake block"},
	}, []string{"sessionId", "text"})
}
func (appendSessionTool) ConcurrencySafe() bool { return false }
func (appendSessionTool) ReadOnly() bool        { return false }

func (appendSessionTool) Call(ctx context.Context, input map[string]any, tc *Context) Result {
	return callSessionIngress(ctx, input, tc, "append", func(ops SessionOps) func(context.Context, string, SessionPromptParams) (map[string]any, error) {
		return ops.Append
	})
}

func callSessionIngress(
	ctx context.Context,
	input map[string]any,
	tc *Context,
	kind string,
	pick func(SessionOps) func(context.Context, string, SessionPromptParams) (map[string]any, error),
) Result {
	if tc == nil {
		return Result{Content: "session " + kind + " is not configured for this session", IsError: true}
	}
	fn := pick(tc.SessionOps)
	if fn == nil {
		return Result{Content: "session " + kind + " is not configured for this session", IsError: true}
	}
	userID := strings.TrimSpace(tc.UserID)
	sessionID := stringInput(input, "sessionId")
	text := stringInput(input, "text")
	if userID == "" {
		return Result{Content: "user id is required", IsError: true}
	}
	if sessionID == "" {
		return Result{Content: "sessionId is required", IsError: true}
	}
	if text == "" {
		return Result{Content: "text is required", IsError: true}
	}
	out, err := fn(ctx, userID, SessionPromptParams{SessionID: sessionID, Text: text, Wait: kind == "prompt" && boolInput(input, "wait")})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) || isSessionNotFound(err) {
			return Result{Content: "session not found", IsError: true}
		}
		return Result{Content: err.Error(), IsError: true}
	}
	return Result{Content: jsonResult(out)}
}

func isSessionNotFound(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "session not found") || strings.Contains(msg, "not found")
}
