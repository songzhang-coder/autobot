package channel

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"autoai/agent/internal/access"
	"autoai/agent/internal/common/app"
	"autoai/agent/internal/common/httpx"
	"autoai/agent/internal/common/store"
	"autoai/agent/internal/kernel"
)

type ingressBody struct {
	Channel   string            `json:"channel"`
	Text      string            `json:"text"`
	SessionID string            `json:"sessionId"`
	BotID     string            `json:"botId"`
	Attrs     map[string]string `json:"attrs"`
	Plain     bool              `json:"plain"`
}

func (m *IngressModule) handleIngress(w http.ResponseWriter, r *http.Request) {
	p, ok := access.Require(m.ctx, w, r, access.Web, access.Runner)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		httpx.Error(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
		return
	}
	var body ingressBody
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	runID, err := m.ingest(r.Context(), p, body)
	if err != nil {
		httpx.Error(w, ingressStatus(err), err)
		return
	}
	httpx.Success(w, map[string]any{"runId": runID})
}

func (m *IngressModule) ingest(ctx context.Context, p access.Principal, body ingressBody) (string, error) {
	channel := strings.TrimSpace(body.Channel)
	text := body.Text
	if channel == "" {
		return "", errIngress("channel is required")
	}
	if strings.TrimSpace(text) == "" {
		return "", errIngress("text is required")
	}
	if sid := strings.TrimSpace(body.SessionID); sid != "" {
		if _, err := access.Session(ctx, m.ctx.Store, p, sid); err != nil {
			return "", err
		}
	}
	if !app.IsUserUIChannel(channel) {
		if err := m.allowIngress(ctx, p.UserID, strings.TrimSpace(body.BotID), channel); err != nil {
			return "", err
		}
	}
	sessionID, err := m.resolveIngressSession(ctx, p, strings.TrimSpace(body.SessionID), strings.TrimSpace(body.BotID))
	if err != nil {
		return "", err
	}
	if !body.Plain {
		text = wrapInbound(channel, text, body.Attrs)
	}
	// M4.7：助手归属 v2 节点时把正文作为 turn.prompt 交给节点执行，回复经 channel.reply 回流；
	// 未分配节点（relayed=false）保持既有本地 backend 路径不变。
	if relayed, runID, err := m.relayIngress(ctx, p.UserID, sessionID, channel, text, body.Attrs); relayed {
		return runID, err
	}
	if mgr, ok := m.ctx.Runtime.(*Manager); ok && !mgr.botEternalEligible(ctx, p.UserID, sessionID) {
		_ = mgr.runLifecycle(ctx, p.UserID, sessionID, kernel.EventSessionUserMessage, map[string]any{"text": text}, false)
	}
	runID, err := m.ctx.Runtime.EnqueuePrompt(ctx, app.PromptEnqueueRequest{
		UserID:      p.UserID,
		SessionID:   sessionID,
		ChannelType: channel,
		Text:        text,
		Beat:        "",
		Meta:        map[string]any{"channel": channel},
	})
	if err != nil {
		return "", err
	}
	return runID, nil
}

func (m *IngressModule) allowIngress(ctx context.Context, user, botID, plugin string) error {
	if m.kernel == nil {
		return errors.New("kernel is required")
	}
	botID = strings.TrimSpace(botID)
	if botID == "" && m.ctx != nil && m.ctx.Store != nil {
		bots, err := m.ctx.Store.ListBots(ctx, user)
		if err != nil {
			return err
		}
		var last error
		for _, b := range bots {
			if err := m.allowIngress(ctx, user, b.ID, plugin); err == nil {
				return nil
			} else {
				last = err
			}
		}
		if last != nil {
			return last
		}
		// 没有任何助手时是缺少助手（400），不是插件未安装（403）。
		return errIngress("assistant is required")
	}
	p, err := m.kernel.Installed(ctx, user, botID, plugin)
	if err != nil {
		return err
	}
	b := kernel.Bundle{Plugins: []kernel.Plugin{p}}
	if err := b.Allow(plugin, kernel.CapSessionIngress, ""); err != nil {
		return err
	}
	return nil
}

func (m *IngressModule) resolveIngressSession(ctx context.Context, p access.Principal, sessionID, botID string) (string, error) {
	if sessionID == "" {
		id, err := m.botSession(ctx, p.UserID, botID)
		if err != nil {
			return "", err
		}
		sessionID = id
	}
	if _, err := access.Session(ctx, m.ctx.Store, p, sessionID); err != nil {
		return "", err
	}
	return sessionID, nil
}

func (m *IngressModule) pickBot(ctx context.Context, user, botID string) (store.Bot, error) {
	if m.ctx == nil || m.ctx.Store == nil {
		return store.Bot{}, errors.New("store is required")
	}
	if botID != "" {
		b, err := m.ctx.Store.GetBot(ctx, user, botID)
		if err == nil {
			return b, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return store.Bot{}, err
		}
	}
	rows, err := m.ctx.Store.ListBots(ctx, user)
	if err != nil {
		return store.Bot{}, err
	}
	if len(rows) == 0 {
		return store.Bot{}, errIngress("assistant is required")
	}
	return rows[0], nil
}

func (m *IngressModule) botSession(ctx context.Context, user, botID string) (string, error) {
	b, err := m.pickBot(ctx, user, botID)
	if err != nil {
		return "", err
	}
	if sid := strings.TrimSpace(b.SessionID); sid != "" {
		if live, err := m.ctx.Store.LiveSessionID(ctx, user, sid); err == nil && live != "" {
			return live, nil
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
	}
	if m.ctx.Runtime == nil {
		return "", errors.New("runtime is required")
	}
	result, err := m.ctx.Runtime.AttachSession(ctx, app.SessionAttachRequest{
		UserID: user,
		Mode:   app.SessionAttachRecord,
	})
	if err != nil {
		return "", err
	}
	bound, err := m.ctx.Store.BindBotSession(ctx, user, b.ID, result.SessionID)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(bound.SessionID), nil
}

type ingressError struct{ msg string }

func errIngress(msg string) error { return ingressError{msg: msg} }

func (e ingressError) Error() string { return e.msg }

func ingressStatus(err error) int {
	if err == nil {
		return http.StatusOK
	}
	if st := access.Status(err); st != http.StatusInternalServerError {
		return st
	}
	var denied kernel.ErrNotGranted
	if errors.As(err, &denied) {
		return http.StatusForbidden
	}
	var missing kernel.ErrPluginNotInstalled
	if errors.As(err, &missing) {
		return http.StatusForbidden
	}
	var bad ingressError
	if errors.As(err, &bad) {
		return http.StatusBadRequest
	}
	return http.StatusBadRequest
}
