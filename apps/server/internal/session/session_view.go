package session

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"autoai/agent/internal/access"
	"autoai/agent/internal/common/httpx"
	commonstore "autoai/agent/internal/common/store"
)

// handleReplay 从 Go DB 读取折叠后的 v3 envelope（默认 compact），供 UI 历史回放。
func (m *Module) handleReplay(w http.ResponseWriter, r *http.Request) {
	if !httpx.Method(w, r, http.MethodGet) {
		return
	}
	scope, ok := access.RequireSession(m.ctx, w, r, r.URL.Query().Get("sessionId"), access.Web, access.Runner)
	if !ok {
		return
	}
	sessionID, owner := scope.SessionID, scope.UserID
	compactRaw := strings.TrimSpace(r.URL.Query().Get("compact"))
	compact := compactRaw != "0" && !strings.EqualFold(compactRaw, "false")
	history := commonstore.NewSessionHistory(m.ctx.Store)
	var page commonstore.SessionEventsPage
	var err error
	if compact {
		limit := 0
		if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
			if n, parseErr := strconv.Atoi(raw); parseErr == nil {
				limit = n
			}
		}
		fullRaw := strings.TrimSpace(r.URL.Query().Get("full"))
		wantFull := fullRaw == "1" || strings.EqualFold(fullRaw, "true")
		opts := commonstore.CompactedReplayPageOptions{
			Limit:  limit,
			Before: strings.TrimSpace(r.URL.Query().Get("before")),
			After:  strings.TrimSpace(r.URL.Query().Get("after")),
			From:   strings.TrimSpace(r.URL.Query().Get("from")),
			Full:   wantFull,
		}
		railRaw := strings.TrimSpace(r.URL.Query().Get("rail"))
		wantRail := railRaw == "1" || strings.EqualFold(railRaw, "true")
		if wantRail {
			rail, railErr := history.LoadBotRailPage(r.Context(), owner, sessionID, opts)
			if railErr != nil {
				httpx.Error(w, http.StatusInternalServerError, railErr)
				return
			}
			entries := rail.Entries
			if entries == nil {
				entries = []commonstore.BotRailEntry{}
			}
			resp := map[string]any{
				"entries":    entries,
				"hasMore":    rail.HasMore,
				"nextBefore": rail.NextBefore,
				"source":     "db",
				"rail":       true,
				"compact":    true,
			}
			if cu, cuErr := m.ctx.Store.GetSessionContextUsage(r.Context(), sessionID); cuErr == nil && cu != nil {
				resp["contextUsage"] = cu
			} else if rail.ContextUsage != nil {
				resp["contextUsage"] = rail.ContextUsage
			}
			httpx.Success(w, resp)
			return
		}
		// botIm：独立 bot_im_messages，SQL 末尾分页。
		botImRaw := strings.TrimSpace(r.URL.Query().Get("botIm"))
		wantBotIm := botImRaw == "1" || strings.EqualFold(botImRaw, "true")
		if wantBotIm {
			im, imErr := history.LoadBotImPage(r.Context(), owner, sessionID, opts.Limit, opts.Before)
			if imErr != nil {
				httpx.Error(w, http.StatusInternalServerError, imErr)
				return
			}
			messages := im.Messages
			if messages == nil {
				messages = []commonstore.BotImMessage{}
			}
			httpx.Success(w, map[string]any{
				"messages":   messages,
				"hasMore":    im.HasMore,
				"nextBefore": im.NextBefore,
				"source":     "bot_im",
				"botIm":      true,
				"compact":    true,
			})
			return
		}
		page, err = history.LoadCompactedReplayPage(r.Context(), owner, sessionID, opts)
	} else {
		page, err = history.LoadEvents(r.Context(), owner, sessionID)
	}
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	if page.Compact {
		messages := page.Messages
		if messages == nil {
			messages = []map[string]any{}
		}
		units := page.Units
		if units == nil {
			units = []map[string]any{}
		}
		resp := map[string]any{
			"messageCount":         page.MessageCount,
			"items":                messages,
			"messages":             messages,
			"units":                units,
			"messageSnapshotCount": len(messages),
			"hasMore":              page.HasMore,
			"nextBefore":           page.NextBefore,
			"nextAfter":            page.NextAfter,
			"source":               "db",
			"compact":              true,
			"rawEventCount":        page.RawEventCount,
		}
		if cu, cuErr := m.ctx.Store.GetSessionContextUsage(r.Context(), sessionID); cuErr == nil && cu != nil {
			resp["contextUsage"] = cu
		} else if page.ContextUsage != nil {
			resp["contextUsage"] = page.ContextUsage
		}
		httpx.Success(w, resp)
		return
	}
	httpx.Success(w, map[string]any{
		"messageCount":  len(page.Envelopes),
		"envelopes":     page.Envelopes,
		"hasMore":       page.HasMore,
		"nextBefore":    page.NextBefore,
		"nextAfter":     page.NextAfter,
		"source":        "db",
		"compact":       false,
		"rawEventCount": page.RawEventCount,
		"envelopeCount": len(page.Envelopes),
	})
}

func (m *Module) sessionListItemFromDB(summary commonstore.SessionSummaryRecord) map[string]any {
	createdAt := parseSessionTimeMillis(summary.CreatedAt)
	lastModified := int64(0)
	if parsed := parseSessionTimeMillis(summary.UpdatedAt); parsed != nil {
		lastModified = *parsed
	}
	// 标题字段语义对齐前端：customTitle 仅用户改名，aiTitle 为模型生成；无标题时前端用 firstPrompt 兜底。
	title := strings.TrimSpace(summary.Title)
	customTitle := ""
	aiTitle := ""
	if title != "" {
		if strings.EqualFold(strings.TrimSpace(summary.TitleSource), commonstore.TitleSourceUser) {
			customTitle = title
		} else {
			aiTitle = title
		}
	}
	return map[string]any{
		"id":           summary.SessionID,
		"userId":       summary.OwnerUserID,
		"botId":        commonstore.NormalizeSessionBotID(summary.BotID),
		"lastModified": lastModified,
		"eventCount":   summary.EventCount,
		"customTitle":  customTitle,
		"aiTitle":      aiTitle,
		"firstPrompt":  summary.FirstPrompt,
		"createdAt":    createdAt,
		"running":      m.isSessionTurnRunning(summary.SessionID),
		"status":       summary.Status,
		"lastError":    summary.LastError,
	}
}

// attachWorkspaceCapsule 把会话 env 里的工作空间写成列表胶囊字段。
func attachWorkspaceCapsule(item map[string]any, env map[string]string) {
	if item == nil {
		return
	}
	device := ""
	label := ""
	if env != nil {
		device = strings.TrimSpace(env["WS_WORKSPACE_DEVICE"])
		label = strings.TrimSpace(env["WS_WORKSPACE_DEVICE_LABEL"])
	}
	if label == "" {
		switch {
		case device == "" || strings.EqualFold(device, "docker"):
			label = "Linux" // 旧 docker id 展示为 Linux；装配层会迁移为平台设备 id
		default:
			label = device
		}
	}
	item["workspaceDevice"] = device
	item["workspaceLabel"] = label
}

// isSessionTurnRunning 以当前 turn 为准报告 running；Runtime 未就绪时视为未运行。
func (m *Module) isSessionTurnRunning(sessionID string) bool {
	if m.ctx == nil || m.ctx.Runtime == nil {
		return false
	}
	return m.ctx.Runtime.IsSessionTurnRunning(sessionID)
}

func parseSessionTimeMillis(raw string) *int64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		ms := t.UnixMilli()
		return &ms
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		ms := t.UnixMilli()
		return &ms
	}
	return nil
}
