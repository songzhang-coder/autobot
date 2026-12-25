package bots

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"autoai/agent/internal/common/app"
	"autoai/agent/internal/common/store"
	"autoai/agent/internal/kernel"
)

// OpenWorker 把一条会话挂到本尊名下，返回工人 sessionId。
// taskID 为空时由附着分配新 id。已属于本助手则保持其环境；新建时写入长任务环境与工人基线。
func (m *Module) OpenWorker(ctx context.Context, user, assistantSessionID, taskID string) (string, error) {
	if m == nil || m.ctx == nil || m.ctx.Store == nil || m.ctx.Runtime == nil {
		return "", errors.New("store is required")
	}
	user = strings.TrimSpace(user)
	assistantSessionID = strings.TrimSpace(assistantSessionID)
	taskID = strings.TrimSpace(taskID)
	if user == "" || assistantSessionID == "" {
		return "", errors.New("assistant session is required")
	}
	b, err := m.ctx.Store.GetBotBySession(ctx, user, assistantSessionID)
	if err != nil {
		return "", err
	}
	if b.Status == store.BotStatusPaused {
		return "", errPaused
	}
	if m.isBotMigrating(b.ID) {
		return "", errWorkspaceMigrating
	}
	if taskID != "" && taskID == strings.TrimSpace(b.SessionID) {
		return "", errors.New("worker id is the assistant session")
	}
	created := taskID == ""
	if !created {
		owner, ownerErr := m.ctx.Store.ResolveSessionOwnerUser(ctx, taskID)
		switch {
		case ownerErr == nil:
			if strings.TrimSpace(owner) != user {
				return "", errors.New("session not found")
			}
		case errors.Is(ownerErr, sql.ErrNoRows):
			created = true
		default:
			return "", ownerErr
		}
	}
	var env map[string]string
	if created {
		parent, envErr := m.ctx.Store.GetSessionOverrideEnv(ctx, user, b.SessionID)
		if envErr != nil && !errors.Is(envErr, sql.ErrNoRows) {
			return "", envErr
		}
		var parentPatch map[string]string
		env, parentPatch = kernel.LongTaskEnvFromBot(parent, b.ID)
		env[kernel.KeyPromptBaseline] = WorkerBaseline
		if len(parentPatch) > 0 {
			if err := m.ctx.Store.UpsertSessionOverrideEnv(ctx, user, b.SessionID, parentPatch); err != nil {
				return "", err
			}
		}
	}
	result, err := m.ctx.Runtime.AttachSession(ctx, app.SessionAttachRequest{
		UserID:    user,
		SessionID: taskID,
		Mode:      app.SessionAttachRecord,
		Env:       env,
	})
	if err != nil {
		return "", err
	}
	sessionID := strings.TrimSpace(result.SessionID)
	if sessionID == "" {
		return "", errors.New("worker id is required")
	}
	if sessionID == strings.TrimSpace(b.SessionID) {
		return "", errors.New("worker id is the assistant session")
	}
	botID, botErr := m.ctx.Store.SessionBotID(ctx, user, sessionID)
	if botErr != nil {
		return "", botErr
	}
	if botID != "" && botID != b.ID {
		return "", errors.New("session not found")
	}
	if botID == "" {
		if err := m.ctx.Store.SetSessionBotID(ctx, user, sessionID, b.ID); err != nil {
			return "", err
		}
	}
	if created {
		fresh, freshErr := m.ctx.Store.GetBot(ctx, user, b.ID)
		if freshErr != nil {
			return "", freshErr
		}
		slotRef, slotErr := m.nextSubtaskLlmSlot(ctx, user, fresh)
		if slotErr != nil {
			return "", slotErr
		}
		if slotRef != "" {
			if err := m.applyLlmSlot(ctx, user, sessionID, slotRef, ""); err != nil {
				return "", err
			}
		}
	}
	return sessionID, nil
}
