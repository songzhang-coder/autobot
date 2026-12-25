package bots

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"autoai/agent/internal/common/httpx"
	"autoai/agent/internal/common/store"
)

func (m *Module) handleRoot(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		user, ok := m.requireUser(w, r)
		if !ok {
			return
		}
		items, err := m.listedBots(r.Context(), user)
		if err != nil {
			httpx.Error(w, http.StatusInternalServerError, err)
			return
		}
		total := len(items)
		httpx.List(w, items, httpx.ListMeta{Total: &total})
	case http.MethodPost:
		user, ok := m.requireWebUser(w, r)
		if !ok {
			return
		}
		var body struct {
			Title                   string   `json:"title"`
			Duty                    string   `json:"duty"`
			AvatarURL               string   `json:"avatarUrl"`
			LlmSlot                 string   `json:"llmSlot"`
			SubtaskLlmSlots         []string `json:"subtaskLlmSlots"`
			ModelProviderID         string   `json:"modelProviderId"`
			SubtaskModelProviderIDs []string `json:"subtaskModelProviderIds"`
			SubtaskModelProviderID  string   `json:"subtaskModelProviderId"`
			WorkspaceDevice         string   `json:"workspaceDevice"`
			WorkspaceDeviceLabel    string   `json:"workspaceDeviceLabel"`
			ProvisionWorkspace      string   `json:"provisionWorkspace"`
			ChannelSlots            []string `json:"channelSlots"`
			WakeSlots               []string `json:"wakeSlots"`
		}
		_ = httpx.DecodeJSON(r, &body)
		if err := validateBotAvatar(body.AvatarURL); err != nil {
			httpx.Error(w, http.StatusBadRequest, err)
			return
		}
		subtaskIDs := body.SubtaskModelProviderIDs
		if len(subtaskIDs) == 0 && strings.TrimSpace(body.SubtaskModelProviderID) != "" {
			subtaskIDs = []string{body.SubtaskModelProviderID}
		}
		b, err := m.createBotWithSlots(
			r.Context(),
			user,
			body.Title,
			body.Duty,
			body.AvatarURL,
			body.LlmSlot,
			body.SubtaskLlmSlots,
			body.ModelProviderID,
			subtaskIDs,
			body.WorkspaceDevice,
			body.WorkspaceDeviceLabel,
			body.ProvisionWorkspace,
		)
		if err != nil {
			httpx.Error(w, http.StatusBadRequest, err)
			return
		}
		if body.ChannelSlots != nil {
			b, err = m.ctx.Store.SetBotChannelSlots(r.Context(), user, b.ID, body.ChannelSlots)
			if err != nil {
				httpx.Error(w, http.StatusBadRequest, err)
				return
			}
		}
		if body.WakeSlots != nil {
			b, err = m.ctx.Store.SetBotWakeSlots(r.Context(), user, b.ID, body.WakeSlots)
			if err != nil {
				httpx.Error(w, http.StatusBadRequest, err)
				return
			}
		}
		httpx.Created(w, m.botJSON(r.Context(), b))
	default:
		httpx.Error(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
	}
}

func (m *Module) handleOne(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/bots/"), "/")
	parts := strings.Split(rest, "/")
	id := strings.TrimSpace(parts[0])
	if id == "" {
		http.NotFound(w, r)
		return
	}
	if len(parts) >= 3 && parts[1] == "workspace" && parts[2] == "migrate" {
		user, ok := m.requireWebUser(w, r)
		if !ok {
			return
		}
		m.handleWorkspaceMigrate(w, r, user, id)
		return
	}
	if len(parts) > 1 {
		http.NotFound(w, r)
		return
	}
	switch r.Method {
	case http.MethodGet:
		user, ok := m.requireUser(w, r)
		if !ok {
			return
		}
		b, err := m.ctx.Store.GetBot(r.Context(), user, id)
		if err != nil {
			statusOfBot(w, err)
			return
		}
		b, err = m.ensureBound(r.Context(), user, b)
		if err != nil {
			httpx.Error(w, http.StatusBadRequest, err)
			return
		}
		httpx.Success(w, m.botJSON(r.Context(), b))
	case http.MethodPatch:
		user, ok := m.requireWebUser(w, r)
		if !ok {
			return
		}
		var body struct {
			Title                   *string                `json:"title"`
			Duty                    *string                `json:"duty"`
			Status                  *string                `json:"status"`
			NextWakeAt              *string                `json:"nextWakeAt"`
			WakeText                *string                `json:"wakeText"`
			WakeCron                *[]store.WakeCronEntry `json:"wakeCron"`
			AvatarURL               *string                `json:"avatarUrl"`
			LlmSlot                 *string                `json:"llmSlot"`
			SubtaskLlmSlots         *[]string              `json:"subtaskLlmSlots"`
			ModelProviderID         *string                `json:"modelProviderId"`
			SubtaskModelProviderIDs *[]string              `json:"subtaskModelProviderIds"`
			SubtaskModelProviderID  *string                `json:"subtaskModelProviderId"`
			ChannelSlots            *[]string              `json:"channelSlots"`
			WakeSlots               *[]string              `json:"wakeSlots"`
			FastMode                *bool                  `json:"fastMode"`
		}
		if err := httpx.DecodeJSON(r, &body); err != nil {
			httpx.Error(w, http.StatusBadRequest, err)
			return
		}
		b, err := m.ctx.Store.GetBot(r.Context(), user, id)
		if err != nil {
			statusOfBot(w, err)
			return
		}
		if body.FastMode != nil {
			b, err = m.ctx.Store.UpdateBotFastMode(r.Context(), user, id, *body.FastMode)
			if err != nil {
				statusOfBot(w, err)
				return
			}
			if !*body.FastMode {
				_ = m.clearFastAppendHandles(r.Context(), user, b.SessionID)
			}
		}
		if body.Title != nil {
			b, err = m.ctx.Store.UpdateBotTitle(r.Context(), user, id, *body.Title)
			if err != nil {
				statusOfBot(w, err)
				return
			}
		}
		if body.AvatarURL != nil {
			if err := validateBotAvatar(*body.AvatarURL); err != nil {
				httpx.Error(w, http.StatusBadRequest, err)
				return
			}
			b, err = m.ctx.Store.UpdateBotAvatar(r.Context(), user, id, *body.AvatarURL)
			if err != nil {
				statusOfBot(w, err)
				return
			}
		}
		if body.Duty != nil || body.LlmSlot != nil || body.SubtaskLlmSlots != nil || body.ModelProviderID != nil || body.SubtaskModelProviderIDs != nil || body.SubtaskModelProviderID != nil {
			b, err = m.ensureBound(r.Context(), user, b)
			if err != nil {
				httpx.Error(w, http.StatusBadRequest, err)
				return
			}
		}
		if body.Duty != nil {
			if err := m.writeDuty(r.Context(), user, b.SessionID, *body.Duty); err != nil {
				httpx.Error(w, http.StatusInternalServerError, err)
				return
			}
		}
		if body.LlmSlot != nil {
			b, err = m.bindLlmSlot(r.Context(), user, b.ID, b.SessionID, *body.LlmSlot)
			if err != nil {
				httpx.Error(w, http.StatusBadRequest, err)
				return
			}
		}
		if body.SubtaskLlmSlots != nil {
			b, err = m.bindSubtaskLlmSlots(r.Context(), user, b.ID, *body.SubtaskLlmSlots)
			if err != nil {
				httpx.Error(w, http.StatusBadRequest, err)
				return
			}
		}
		if body.ModelProviderID != nil {
			if err := m.writeModelProvider(r.Context(), user, b.ID, b.SessionID, *body.ModelProviderID); err != nil {
				if errors.Is(err, errUnknownModelProvider) {
					httpx.Error(w, http.StatusBadRequest, err)
					return
				}
				httpx.Error(w, http.StatusInternalServerError, err)
				return
			}
		}
		if body.SubtaskModelProviderIDs != nil || body.SubtaskModelProviderID != nil {
			ids := []string(nil)
			if body.SubtaskModelProviderIDs != nil {
				ids = *body.SubtaskModelProviderIDs
			} else if body.SubtaskModelProviderID != nil {
				if pid := strings.TrimSpace(*body.SubtaskModelProviderID); pid != "" {
					ids = []string{pid}
				}
			}
			if err := m.writeSubtaskModelProviders(r.Context(), user, b.ID, b.SessionID, ids); err != nil {
				if errors.Is(err, errUnknownModelProvider) {
					httpx.Error(w, http.StatusBadRequest, err)
					return
				}
				httpx.Error(w, http.StatusInternalServerError, err)
				return
			}
		}
		if body.Status != nil {
			st := strings.TrimSpace(*body.Status)
			if st != store.BotStatusRunning && st != store.BotStatusPaused {
				httpx.Error(w, http.StatusBadRequest, errors.New("status must be running or paused"))
				return
			}
			b, err = m.ctx.Store.SetBotStatus(r.Context(), user, id, st)
			if err != nil {
				statusOfBot(w, err)
				return
			}
			if st == store.BotStatusPaused && m.ctx.Runtime != nil && strings.TrimSpace(b.SessionID) != "" {
				m.ctx.Runtime.StopBotServe(b.SessionID)
			}
		}
		if body.NextWakeAt != nil || body.WakeText != nil {
			until := b.NextWakeAt
			if body.NextWakeAt != nil {
				until, err = parseWakeAt(*body.NextWakeAt)
				if err != nil {
					httpx.Error(w, http.StatusBadRequest, err)
					return
				}
			}
			if body.NextWakeAt != nil && until == "" {
				// 用户取消下次醒来：清时间与全部一次块；cron 不动。
				b, err = m.ctx.Store.ClearBotWake(r.Context(), user, id)
				if err == nil {
					b, err = m.ctx.Store.ArmBotWakeFromCron(r.Context(), user, id)
				}
			} else if body.WakeText != nil {
				text := strings.TrimSpace(*body.WakeText)
				blocks := store.ParseWakeBlocks(b.WakeText)
				if text == "" {
					delete(blocks, store.WakeBlockAssistant)
				} else {
					blocks[store.WakeBlockAssistant] = text
				}
				until = store.FoldCronWakeAt(until, b.WakeCron, time.Now().UTC())
				b, err = m.ctx.Store.SetBotWake(r.Context(), user, id, until, store.EncodeWakeBlocks(blocks))
			} else {
				until = store.FoldCronWakeAt(until, b.WakeCron, time.Now().UTC())
				b, err = m.ctx.Store.SetBotWakeAt(r.Context(), user, id, until)
			}
			if err != nil {
				statusOfBot(w, err)
				return
			}
		}
		if body.WakeCron != nil {
			entries := *body.WakeCron
			for _, e := range entries {
				if strings.TrimSpace(e.Expr) == "" {
					continue
				}
				if err := store.ValidateWakeCronEntry(e); err != nil {
					httpx.Error(w, http.StatusBadRequest, err)
					return
				}
			}
			b, err = m.ctx.Store.SetBotWakeCron(r.Context(), user, id, store.EncodeWakeCron(entries))
			if err != nil {
				statusOfBot(w, err)
				return
			}
		}
		if body.ChannelSlots != nil {
			b, err = m.ctx.Store.SetBotChannelSlots(r.Context(), user, id, *body.ChannelSlots)
			if err != nil {
				statusOfBot(w, err)
				return
			}
		}
		if body.WakeSlots != nil {
			b, err = m.ctx.Store.SetBotWakeSlots(r.Context(), user, id, *body.WakeSlots)
			if err != nil {
				statusOfBot(w, err)
				return
			}
		}
		httpx.Success(w, m.botJSON(r.Context(), b))
	case http.MethodDelete:
		user, ok := m.requireWebUser(w, r)
		if !ok {
			return
		}
		if m.desktops != nil {
			if err := m.desktops.DestroyBotDesktop(user, id); err != nil {
				httpx.Error(w, http.StatusBadRequest, err)
				return
			}
		}
		sessionID, deleted, err := m.ctx.Store.DeleteBot(r.Context(), user, id)
		if err != nil {
			httpx.Error(w, http.StatusInternalServerError, err)
			return
		}
		if !deleted {
			httpx.Error(w, http.StatusNotFound, sql.ErrNoRows)
			return
		}
		if m.ctx.Runtime != nil && strings.TrimSpace(sessionID) != "" {
			m.ctx.Runtime.StopBotServe(sessionID)
		}
		httpx.Success(w, map[string]any{"id": id, "sessionId": sessionID})
	default:
		httpx.Error(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
	}
}
