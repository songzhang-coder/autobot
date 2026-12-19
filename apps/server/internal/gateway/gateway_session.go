package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"autoai/agent/internal/access"
	"autoai/agent/internal/auth"
	"autoai/agent/internal/common/app"
	"autoai/agent/internal/common/store"
	"autoai/agent/internal/common/wsx"
	sessionsvc "autoai/agent/internal/session"
)

// focusChannelSession 附着会话上下文，并把该连接接到这个 session 上。
func (s *Server) focusChannelSession(ctx context.Context, p access.Principal, sessionID, connID string, writeJSON func(any) error) (app.SessionAttachResult, error) {
	if strings.TrimSpace(sessionID) != "" && strings.TrimSpace(connID) != "" {
		s.ctx.Runtime.FocusChannelSession(sessionID, connID)
	}
	result, err := s.ctx.Runtime.AttachSession(ctx, app.SessionAttachRequest{
		UserID:    p.UserID,
		SessionID: sessionID,
		Mode:      app.SessionAttachBrowser,
	})
	if err != nil {
		return app.SessionAttachResult{}, err
	}
	meta, err := s.sessionMetaPayload(ctx, result.SessionID, result.UserID, map[string]any{
		"sessionId": result.SessionID,
		"userId":    result.UserID,
	})
	if err != nil {
		return app.SessionAttachResult{}, err
	}
	_ = writeJSON(wsx.NewSnapshot(result.SessionID, result.UserID, "session.snapshot", meta))
	_ = writeJSON(wsx.NewSnapshot(result.SessionID, result.UserID, "session.ready", map[string]any{
		"sessionId": result.SessionID,
		"userId":    result.UserID,
	}))
	if result.SessionID != "" && strings.TrimSpace(connID) != "" && result.SessionID != strings.TrimSpace(sessionID) {
		s.ctx.Runtime.FocusChannelSession(result.SessionID, connID)
	}
	return result, nil
}

func (s *Server) handleSwitchSession(ctx context.Context, payload []byte, p access.Principal, connID string, writeJSON func(any) error) (bool, string) {
	var msg map[string]any
	if err := json.Unmarshal(payload, &msg); err != nil {
		return false, ""
	}
	if stringFromWSValue(msg["type"], "") != "switchSession" {
		return false, ""
	}
	sessionID := strings.TrimSpace(stringFromWSValue(msg["sessionId"], ""))
	userID := strings.TrimSpace(stringFromWSValue(msg["userId"], ""))
	if userID == "" {
		userID = p.UserID
	}
	if userID != p.UserID {
		_ = writeJSON(map[string]any{"error": true, "message": "userId 与当前登录用户不一致"})
		return true, ""
	}
	if sessionID == "" {
		// 空 sessionId 的 switchSession = 切到「新建草稿」：只回一个空草稿快照，
		// 不落库、不建会话。会话只能由 POST /api/sessions 显式创建，
		// 避免「本来没有会话」被顺手建出一条调用方并不知情的会话。
		draft := map[string]any{
			"sessionId": "",
			"userId":    userID,
			"draft":     true,
		}
		_ = writeJSON(wsx.NewSnapshot("", userID, "session.snapshot", draft))
		_ = writeJSON(wsx.NewSnapshot("", userID, "session.ready", draft))
		return true, ""
	}
	result, err := s.focusChannelSession(ctx, p, sessionID, connID, writeJSON)
	if err != nil {
		_ = writeJSON(map[string]any{"error": true, "message": err.Error()})
		return true, ""
	}
	return true, result.SessionID
}

// listenChannelSession 附着会话并把该 session 加入投递集合，不踢掉已订阅的其它会话。
func (s *Server) listenChannelSession(ctx context.Context, p access.Principal, sessionID, connID string, writeJSON func(any) error) (app.SessionAttachResult, error) {
	if strings.TrimSpace(sessionID) != "" && strings.TrimSpace(connID) != "" {
		s.ctx.Runtime.ListenChannelSession(sessionID, connID)
	}
	result, err := s.ctx.Runtime.AttachSession(ctx, app.SessionAttachRequest{
		UserID:    p.UserID,
		SessionID: sessionID,
		Mode:      app.SessionAttachBrowser,
	})
	if err != nil {
		return app.SessionAttachResult{}, err
	}
	meta, err := s.sessionMetaPayload(ctx, result.SessionID, result.UserID, map[string]any{
		"sessionId": result.SessionID,
		"userId":    result.UserID,
	})
	if err != nil {
		return app.SessionAttachResult{}, err
	}
	_ = writeJSON(wsx.NewSnapshot(result.SessionID, result.UserID, "session.snapshot", meta))
	_ = writeJSON(wsx.NewSnapshot(result.SessionID, result.UserID, "session.ready", map[string]any{
		"sessionId": result.SessionID,
		"userId":    result.UserID,
	}))
	if result.SessionID != "" && strings.TrimSpace(connID) != "" {
		s.ctx.Runtime.ListenChannelSession(result.SessionID, connID)
	}
	return result, nil
}

func (s *Server) handleListenSession(ctx context.Context, payload []byte, p access.Principal, connID string, writeJSON func(any) error) (bool, string) {
	var msg map[string]any
	if err := json.Unmarshal(payload, &msg); err != nil {
		return false, ""
	}
	if stringFromWSValue(msg["type"], "") != "listen" {
		return false, ""
	}
	sessionID := strings.TrimSpace(stringFromWSValue(msg["sessionId"], ""))
	if sessionID == "" {
		return true, ""
	}
	if sessionID == app.ChannelListenAll {
		s.ctx.Runtime.ListenChannelSession(app.ChannelListenAll, connID)
		return true, ""
	}
	userID := strings.TrimSpace(stringFromWSValue(msg["userId"], ""))
	if userID == "" {
		userID = p.UserID
	}
	if userID != p.UserID {
		_ = writeJSON(map[string]any{"error": true, "message": "userId 与当前登录用户不一致"})
		return true, ""
	}
	result, err := s.listenChannelSession(ctx, p, sessionID, connID, writeJSON)
	if err != nil {
		_ = writeJSON(map[string]any{"error": true, "message": err.Error()})
		return true, ""
	}
	return true, result.SessionID
}

func (s *Server) handleUnlistenSession(payload []byte, connID string) bool {
	var msg map[string]any
	if err := json.Unmarshal(payload, &msg); err != nil {
		return false
	}
	if stringFromWSValue(msg["type"], "") != "unlisten" {
		return false
	}
	sessionID := strings.TrimSpace(stringFromWSValue(msg["sessionId"], ""))
	if sessionID != "" && strings.TrimSpace(connID) != "" {
		s.ctx.Runtime.UnlistenChannelSession(sessionID, connID)
	}
	return true
}

// authorizeSession 通道上行消息指定的会话须属于当前调用方。
func (s *Server) authorizeSession(ctx context.Context, p access.Principal, sessionID string) error {
	_, err := access.Session(ctx, s.ctx.Store, p, sessionID)
	return err
}

// sessionIDFromWSPayload 从浏览器上行消息读取目标 sessionId（必填）。
func sessionIDFromWSPayload(payload []byte) (string, error) {
	var msg map[string]any
	if err := json.Unmarshal(payload, &msg); err != nil {
		return "", errors.New("invalid json payload")
	}
	sessionID := strings.TrimSpace(stringFromWSValue(msg["sessionId"], ""))
	if sessionID == "" {
		return "", errors.New("sessionId is required")
	}
	return sessionID, nil
}

// channelReadyUser 从 Cookie 会话拼出与 /api/auth/me 同形的 user 对象。
func (s *Server) channelReadyUser(r *http.Request, userID string) map[string]any {
	fallback := map[string]any{
		"id":   userID,
		"user": userID,
		"name": userID,
	}
	if r == nil || s.ctx == nil || s.ctx.Store == nil {
		return fallback
	}
	cookie, err := r.Cookie("ws_auth")
	if err != nil || strings.TrimSpace(cookie.Value) == "" {
		return fallback
	}
	uid, provider, ok := auth.ResolveWebSessionMeta(strings.TrimSpace(cookie.Value))
	if !ok {
		return fallback
	}
	normalized, normErr := app.NormalizeWorkspaceUserID(uid)
	if normErr != nil {
		return fallback
	}
	profile, _ := auth.GetUser(r.Context(), s.ctx.Store, normalized)
	return auth.UserAPIMap(normalized, provider, profile)
}

// sessionMetaPayload 组装附着首包：env、compact 历史首屏、sessionUsage、当前 turn 运行态。
// 运行态在历史之后读取：期间到达的实时事件已投递到连接，前端在首包之后按序应用。
func (s *Server) sessionMetaPayload(ctx context.Context, sessionID, userID string, base map[string]any) (map[string]any, error) {
	meta := base
	if meta == nil {
		meta = map[string]any{}
	}
	if strings.TrimSpace(sessionID) == "" {
		return meta, nil
	}
	sessionID = strings.TrimSpace(sessionID)
	userID = strings.TrimSpace(userID)

	env, err := s.ctx.Store.GetSessionOverrideEnv(ctx, userID, sessionID)
	if err != nil {
		return nil, fmt.Errorf("load session env: %w", err)
	}

	history := store.NewSessionHistory(s.ctx.Store)
	_, botMainErr := s.ctx.Store.GetBotBySession(ctx, userID, sessionID)
	botMain := botMainErr == nil
	var (
		view    map[string]string
		page    store.SessionEventsPage
		usage   map[string]any
		envErr  error
		pageErr error
	)
	var wg sync.WaitGroup
	// 助手本尊 IM 气泡历史走 HTTP rail 一页；附着只带 env / 回合态，直播由 WS 增量叠进同一列表。
	parallel := 2
	if !botMain {
		parallel = 3
	}
	wg.Add(parallel)
	go func() {
		defer wg.Done()
		bundle, err := s.kernel.ResolveSession(ctx, userID, sessionID, env)
		if err != nil {
			envErr = err
			return
		}
		view, envErr = s.kernel.SessionEnv(ctx, bundle, env)
	}()
	if !botMain {
		go func() {
			defer wg.Done()
			page, pageErr = history.LoadCompactedReplayPage(ctx, userID, sessionID, store.CompactedReplayPageOptions{
				Limit: 50,
			})
		}()
	}
	go func() {
		defer wg.Done()
		got, usageErr := sessionsvc.ResolveSessionUsage(ctx, history, userID, sessionID)
		if usageErr == nil {
			usage = got
		}
	}()
	wg.Wait()
	if envErr != nil {
		return nil, envErr
	}
	if pageErr != nil {
		return nil, fmt.Errorf("load session history: %w", pageErr)
	}
	meta["env"] = view
	if botMain {
		// 本尊 IM 另走 HTTP；执行页签靠 ensureReplayHistory 再拉 units。
		meta["messages"] = []map[string]any{}
		meta["messageCount"] = 0
		meta["hasMore"] = false
		meta["nextBefore"] = ""
	} else {
		// 长任务与执行页签同形：附着首包下发已聚合 units，前端只渲染。
		units := page.Units
		if units == nil {
			units = []map[string]any{}
		}
		meta["units"] = units
		meta["messages"] = []map[string]any{}
		meta["messageCount"] = page.MessageCount
		meta["hasMore"] = page.HasMore
		meta["nextBefore"] = page.NextBefore
	}
	if cu, cuErr := s.ctx.Store.GetSessionContextUsage(ctx, sessionID); cuErr == nil && cu != nil {
		meta["contextUsage"] = cu
	} else if !botMain && page.ContextUsage != nil {
		meta["contextUsage"] = page.ContextUsage
	}
	if usage != nil {
		meta["sessionUsage"] = usage
	}
	// Cursor Review 口径：附着首包带上本会话文件编辑工具改过的路径。
	operated := []string{}
	if paths, err := s.ctx.Store.GetSessionCodeChangePaths(ctx, userID, sessionID); err == nil && paths != nil {
		operated = paths
	}
	meta["operatedFiles"] = operated

	running, phase, toolName, _, startedAt := s.ctx.Runtime.SessionTurnRuntimeSnapshot(sessionID)
	meta["running"] = running
	if running {
		meta["phase"] = phase
		if toolName != "" {
			meta["toolName"] = toolName
		}
		if !startedAt.IsZero() {
			meta["startedAt"] = startedAt.UTC().Format(time.RFC3339Nano)
		}
	}
	return meta, nil
}

func stringFromWSValue(value any, fallback string) string {
	if text, ok := value.(string); ok && strings.TrimSpace(text) != "" {
		return strings.TrimSpace(text)
	}
	return fallback
}
