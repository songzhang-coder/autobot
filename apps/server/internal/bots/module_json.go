package bots

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"autoai/agent/internal/common/httpx"
	"autoai/agent/internal/common/store"
	"autoai/agent/internal/kernel"
)

func (m *Module) botJSON(ctx context.Context, b store.Bot) map[string]any {
	return m.botJSONTasks(ctx, b, m.readSessionEnv(ctx, b.OwnerUserID, b.SessionID), m.botTasks(ctx, b))
}

func (m *Module) botJSONTasks(ctx context.Context, b store.Bot, env map[string]string, tasks []map[string]any) map[string]any {
	if tasks == nil {
		tasks = []map[string]any{}
	}
	if env == nil {
		env = map[string]string{}
	}
	device := strings.TrimSpace(env[kernel.KeyTerminal])
	if strings.EqualFold(device, "docker") {
		device = ""
	}
	label := strings.TrimSpace(env[kernel.KeyTerminalLabel])
	subtaskIDs := kernel.ParseSubtaskModelProviderIDs(env[kernel.KeySubtaskModelProviderID])
	if subtaskIDs == nil {
		subtaskIDs = []string{}
	}
	if providers, err := m.userLLMProviders(ctx, b.OwnerUserID, b.ID); err == nil {
		subtaskIDs = filterKnownProviderIDs(providers, subtaskIDs)
	}
	slots := store.ParseChannelSlots(b.ChannelSlots)
	if slots == nil {
		slots = []string{}
	}
	wakeSlots := store.ParseWakeSlots(b.WakeSlots)
	if wakeSlots == nil {
		wakeSlots = []string{}
	}
	subtaskLlmSlots := store.ParseSubtaskLlmSlots(b.SubtaskLlmSlots)
	if subtaskLlmSlots == nil {
		subtaskLlmSlots = []string{}
	}
	return map[string]any{
		"id":                      b.ID,
		"userId":                  b.OwnerUserID,
		"title":                   b.Title,
		"sessionId":               b.SessionID,
		"duty":                    strings.TrimSpace(env[kernel.KeyPromptSessionRules]),
		"llmSlot":                 strings.TrimSpace(b.LlmSlot),
		"subtaskLlmSlots":         subtaskLlmSlots,
		"modelProviderId":         strings.TrimSpace(env[kernel.KeyModelProviderID]),
		"subtaskModelProviderIds": subtaskIDs,
		"workspaceDevice":         device,
		"workspaceDeviceLabel":    label,
		"channelSlots":            slots,
		"wakeSlots":               wakeSlots,
		"fastMode":                b.FastMode,
		"status":                  b.Status,
		"migrating":               m.isBotMigrating(b.ID),
		"nextWakeAt":              b.NextWakeAt,
		"wakeText":                store.BotWakeFocus(b.WakeText),
		"wakeBlocks":              store.ParseWakeBlocks(b.WakeText),
		"wakeCron":                store.ParseWakeCron(b.WakeCron),
		"avatarUrl":               b.AvatarURL,
		"createdAt":               b.CreatedAt,
		"updatedAt":               b.UpdatedAt,
		"tasks":                   tasks,
	}
}

const botAvatarMaxLen = 200_000

func validateBotAvatar(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	if len(raw) > botAvatarMaxLen {
		return errors.New("avatar too large")
	}
	if !strings.HasPrefix(raw, "data:image/") {
		return errors.New("avatar must be a data:image URL")
	}
	return nil
}

func (m *Module) botTasks(ctx context.Context, b store.Bot) []map[string]any {
	if m.ctx == nil || m.ctx.Store == nil {
		return []map[string]any{}
	}
	rows, err := m.ctx.Store.ListBotWorkSessions(ctx, b.OwnerUserID, b.ID, b.SessionID)
	if err != nil {
		return []map[string]any{}
	}
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.SessionID)
	}
	return m.workTasksJSON(rows, b.SessionID, m.storedWorkStats(ctx, b.OwnerUserID, ids))
}

// storedWorkStats 读取已落盘的长任务状态。读失败时列表仍返回，三项为 0。
func (m *Module) storedWorkStats(ctx context.Context, owner string, sessionIDs []string) map[string]store.SessionWorkStats {
	out := map[string]store.SessionWorkStats{}
	if m == nil || m.ctx == nil || m.ctx.Store == nil || len(sessionIDs) == 0 {
		return out
	}
	got, err := m.ctx.Store.ListSessionWorkStatsByIDs(ctx, owner, sessionIDs)
	if err != nil {
		return out
	}
	return got
}

func (m *Module) workTasksJSON(rows []store.SessionSummaryRecord, mainSessionID string, statsByID map[string]store.SessionWorkStats) []map[string]any {
	out := []map[string]any{}
	mainSessionID = strings.TrimSpace(mainSessionID)
	for _, row := range rows {
		if strings.TrimSpace(row.SessionID) == mainSessionID {
			continue
		}
		title := strings.TrimSpace(row.Title)
		if title == "" {
			title = strings.TrimSpace(row.FirstPrompt)
		}
		running := false
		if m.ctx != nil && m.ctx.Runtime != nil {
			running = m.ctx.Runtime.IsSessionTurnRunning(row.SessionID)
		}
		startedAt := strings.TrimSpace(row.CreatedAt)
		endedAt := ""
		if !running {
			endedAt = strings.TrimSpace(row.UpdatedAt)
		}
		stats := statsByID[row.SessionID]
		item := map[string]any{
			"sessionId":    row.SessionID,
			"title":        title,
			"status":       row.Status,
			"createdAt":    row.CreatedAt,
			"updatedAt":    row.UpdatedAt,
			"startedAt":    startedAt,
			"running":      running,
			"durationMs":   stats.ActiveDurationMs,
			"totalTokens":  stats.TotalTokens,
			"additions":    stats.Additions,
			"deletions":    stats.Deletions,
			"changedFiles": len(stats.Paths),
		}
		if endedAt != "" {
			item["endedAt"] = endedAt
		}
		out = append(out, item)
	}
	return out
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func statusOfBot(w http.ResponseWriter, err error) {
	if errors.Is(err, sql.ErrNoRows) {
		httpx.Error(w, http.StatusNotFound, err)
		return
	}
	httpx.Error(w, http.StatusInternalServerError, err)
}
