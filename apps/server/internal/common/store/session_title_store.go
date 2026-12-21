package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"autoai/agent/internal/common/textutil"
	"autoai/agent/internal/common/wsx"
)

// 会话标题来源（sessions.title_source）。
const (
	// TitleSourceUser 表示用户显式改名：AI 标题永不覆盖。
	TitleSourceUser = "user"
	// TitleSourceAI 表示模型生成的标题（含历史数据里的空来源）。
	TitleSourceAI = "ai"
	// TitleSourceFallback 表示标题模型不可用时的首条提问清洗截断：允许后续 AI 标题覆盖。
	TitleSourceFallback = "fallback"
)

const sessionTitleMaxRunes = 24

// sessionAITitleInput 清洗模型/兜底标题输入：去首尾空白并修复非法 UTF-8；空串表示不写。
func sessionAITitleInput(title string) string {
	return textutil.SanitizeUTF8(strings.TrimSpace(title))
}

// sessionTitleOverwriteAllowed 判断已有标题时是否允许用 nextSource 写入：
// 空标题或待修复脏标题允许；用户改名永不覆盖；兜底标题可被正式 AI 标题覆盖，其余保持稳定。
func sessionTitleOverwriteAllowed(currentTitle, currentSource, nextSource string) bool {
	existing := strings.TrimSpace(currentTitle)
	if existing == "" || SessionTitleNeedsRepair(existing) {
		return true
	}
	return nextSource == TitleSourceAI && currentSource == TitleSourceFallback
}

func (s *Store) SessionTitleSettled(ctx context.Context, sessionID string) (bool, error) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return false, nil
	}
	var title, source string
	err := s.queryRow(ctx, `SELECT title, COALESCE(title_source, '') FROM sessions WHERE id = $1`, sessionID).
		Scan(&title, &source)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	switch NormalizeTitleSource(source) {
	case TitleSourceUser:
		return true, nil
	case TitleSourceFallback:
		return false, nil
	}
	return !SessionTitleNeedsRepair(title), nil
}

// SetSessionAiTitle 写入 LLM 生成的会话标题。
// - title_source = 'user'：用户改过，永不覆盖；
// - 已有合格标题：保持稳定，不随每轮重写（兜底标题允许被正式 AI 标题覆盖）；
// - title 为空或 SessionTitleNeedsRepair：允许写入，用来修复历史脏标题。
// 返回是否实际写入（false 表示保留原值或会话不存在）。
func (s *Store) SetSessionAiTitle(ctx context.Context, sessionID, title, source string) (bool, error) {
	sessionID = strings.TrimSpace(sessionID)
	title = sessionAITitleInput(title)
	if sessionID == "" {
		return false, errors.New("set session ai title requires session id")
	}
	if title == "" {
		return false, nil
	}
	source = NormalizeTitleSource(source)
	if source == TitleSourceUser {
		// 该入口只写模型/兜底标题，用户改名走独立入口。
		source = TitleSourceAI
	}
	var currentTitle string
	var currentSource string
	err := s.queryRow(ctx, `SELECT title, COALESCE(title_source, '') FROM sessions WHERE id = $1`, sessionID).
		Scan(&currentTitle, &currentSource)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	currentSource = NormalizeTitleSource(currentSource)
	if currentSource == TitleSourceUser {
		return false, nil
	}
	if !sessionTitleOverwriteAllowed(currentTitle, currentSource, source) {
		return false, nil
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	// title = $5 是乐观并发保护：读到的值与写入时不一致（用户刚改名/别的标题已写入）就不覆盖。
	res, err := s.exec(ctx, `UPDATE sessions SET title = $2, title_source = $3, updated_at = $4
		WHERE id = $1 AND COALESCE(title_source, '') <> $6 AND title = $5 AND title <> $2`,
		sessionID, title, source, now, currentTitle, TitleSourceUser)
	if err != nil {
		return false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected > 0, nil
}

// EnsureSessionTitle 空标题时写入；用户改过的名称不覆盖。
func (s *Store) EnsureSessionTitle(ctx context.Context, ownerUserID, sessionID, title string) error {
	ownerUserID, sessionID, title = strings.TrimSpace(ownerUserID), strings.TrimSpace(sessionID), strings.TrimSpace(title)
	if ownerUserID == "" || sessionID == "" || title == "" {
		return nil
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := s.exec(ctx, `UPDATE sessions SET title = $1, title_source = $2, updated_at = $3
		WHERE id = $4 AND owner_user_id = $5 AND BTRIM(title) = '' AND COALESCE(title_source, '') <> $2`,
		title, TitleSourceUser, now, sessionID, ownerUserID)
	return err
}

// EnsureSessionFirstPrompt 空 first_prompt 时写入首条提问（建会话时已知正文，列表立刻可作标题兜底）。
func (s *Store) EnsureSessionFirstPrompt(ctx context.Context, ownerUserID, sessionID, firstPrompt string) error {
	ownerUserID, sessionID = strings.TrimSpace(ownerUserID), strings.TrimSpace(sessionID)
	firstPrompt = trimSummaryText(normalizeSummaryText(firstPrompt), 200)
	if ownerUserID == "" || sessionID == "" || firstPrompt == "" {
		return nil
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := s.exec(ctx, `UPDATE sessions SET first_prompt = $1, updated_at = $2
		WHERE id = $3 AND owner_user_id = $4 AND first_prompt = ''`,
		firstPrompt, now, sessionID, ownerUserID)
	return err
}

// UpsertSessionSummaryFromEnvelope 将最新事件投影到 sessions 摘要（事件历史 API 用）。
// 产品任务标题权威在 tasks.title；此处 sessions.title 仅为派生缓存，不回写任务表。
// ownerUserID 从 envelope.OwnerUserID 取，由调用方在 channel 层填入。
func (s *Store) UpsertSessionSummaryFromEnvelope(ctx context.Context, envelope wsx.Envelope) error {
	return s.upsertSessionSummaryFromEnvelope(ctx, envelope, true)
}

func (s *Store) upsertSessionSummaryFromEnvelope(ctx context.Context, envelope wsx.Envelope, bumpEventCount bool) error {
	ownerUserID := strings.TrimSpace(envelope.OwnerUserID)
	sessionID := strings.TrimSpace(envelope.SessionID)
	if ownerUserID == "" {
		return errors.New("session summary requires owner user id")
	}
	if sessionID == "" {
		return errors.New("session summary requires session id")
	}
	createdAt := envelope.Timestamp.Format(time.RFC3339Nano)
	updatedAt := createdAt
	title, titleSource := titleFromEnvelope(envelope)
	title = textutil.SanitizeUTF8(title)
	firstPrompt := textutil.SanitizeUTF8(firstPromptFromEnvelope(envelope))
	lastError := textutil.SanitizeUTF8(errorFromEnvelope(envelope))
	status := statusFromEnvelope(envelope)
	eventCountExpr := "sessions.event_count + 1"
	if !bumpEventCount {
		eventCountExpr = "sessions.event_count"
	}
	_, err := s.exec(ctx, `INSERT INTO sessions (id, owner_user_id, status, title, title_source, first_prompt, event_count, last_error, created_at, updated_at)
		VALUES ($1, $2, CASE WHEN $3 <> '' THEN $3 ELSE 'idle' END, $4, $5, $6, 1, $7, $8, $9)
		ON CONFLICT(id) DO UPDATE SET
			owner_user_id = excluded.owner_user_id,
			status = CASE WHEN $3 <> '' THEN $3 ELSE sessions.status END,
			title = CASE WHEN excluded.title != '' AND COALESCE(sessions.title_source, '') <> 'user' THEN excluded.title ELSE sessions.title END,
			title_source = CASE WHEN excluded.title != '' AND COALESCE(sessions.title_source, '') <> 'user' THEN excluded.title_source ELSE sessions.title_source END,
			first_prompt = CASE WHEN sessions.first_prompt = '' AND excluded.first_prompt != '' THEN excluded.first_prompt ELSE sessions.first_prompt END,
			event_count = `+eventCountExpr+`,
			last_error = excluded.last_error,
			updated_at = excluded.updated_at`,
		sessionID, ownerUserID, status, title, titleSource, firstPrompt, lastError, createdAt, updatedAt)
	return err
}
