package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"autoai/agent/internal/common/wsx"
)

// SessionEventRecord 是 Go DB 中保存的标准会话事件。
type SessionEventRecord struct {
	ID          string
	SessionID   string
	EventType   string
	PayloadJSON string
	CreatedAt   string
}

// NormalizeSessionBotID 空字符串为普通会话。
func NormalizeSessionBotID(raw string) string {
	return strings.TrimSpace(raw)
}

// SessionSummaryRecord 是 DB 事件源中的会话列表摘要。
type SessionSummaryRecord struct {
	SessionID   string
	OwnerUserID string
	BotID       string
	CreatedAt   string
	UpdatedAt   string
	EventCount  int
	Title       string
	// TitleSource：user=用户改名，ai/空=模型生成。
	TitleSource string
	FirstPrompt string
	Status      string
	LastError   string
}

// ListSessionSummariesByIDs 按 id 读取会话摘要，含 bot_id 会话。
func (s *Store) ListSessionSummariesByIDs(ctx context.Context, ownerUserID string, sessionIDs []string) (map[string]SessionSummaryRecord, error) {
	out := map[string]SessionSummaryRecord{}
	ownerUserID = strings.TrimSpace(ownerUserID)
	ids := make([]string, 0, len(sessionIDs))
	seen := map[string]struct{}{}
	for _, id := range sessionIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	if ownerUserID == "" || len(ids) == 0 {
		return out, nil
	}
	placeholders := make([]string, 0, len(ids))
	args := make([]any, 0, len(ids)+1)
	args = append(args, ownerUserID)
	for _, id := range ids {
		placeholders = append(placeholders, fmt.Sprintf("$%d", len(args)+1))
		args = append(args, id)
	}
	rows, err := s.query(ctx, `SELECT id, owner_user_id, COALESCE(bot_id, ''), created_at, updated_at, event_count, title, COALESCE(title_source, ''), first_prompt, status, last_error
		FROM sessions WHERE owner_user_id = $1 AND id IN (`+strings.Join(placeholders, ",")+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var item SessionSummaryRecord
		if err := rows.Scan(&item.SessionID, &item.OwnerUserID, &item.BotID, &item.CreatedAt, &item.UpdatedAt, &item.EventCount, &item.Title, &item.TitleSource, &item.FirstPrompt, &item.Status, &item.LastError); err != nil {
			return nil, err
		}
		item.BotID = NormalizeSessionBotID(item.BotID)
		out[item.SessionID] = item
	}
	return out, rows.Err()
}

// ListBotWorkSessions 名下非本尊的活会话，按创建时间新到旧。
// 时间线把长任务按创建顺序插进轮次之间；用更新时间排序会让早先建的任务因后续触碰而聚到一起。
func (s *Store) ListBotWorkSessions(ctx context.Context, ownerUserID, botID, mainSessionID string) ([]SessionSummaryRecord, error) {
	byBot, err := s.ListLiveBotWorkSessions(ctx, ownerUserID)
	if err != nil {
		return nil, err
	}
	botID = strings.TrimSpace(botID)
	mainSessionID = strings.TrimSpace(mainSessionID)
	rows := byBot[botID]
	if mainSessionID == "" {
		return rows, nil
	}
	out := make([]SessionSummaryRecord, 0, len(rows))
	for _, row := range rows {
		if row.SessionID == mainSessionID {
			continue
		}
		out = append(out, row)
	}
	return out, nil
}

// ListLiveBotWorkSessions 一次取出该用户所有助手名下的活会话，按 bot_id 分组、创建时间新到旧。
func (s *Store) ListLiveBotWorkSessions(ctx context.Context, ownerUserID string) (map[string][]SessionSummaryRecord, error) {
	out := map[string][]SessionSummaryRecord{}
	ownerUserID = strings.TrimSpace(ownerUserID)
	if ownerUserID == "" {
		return out, nil
	}
	rows, err := s.query(ctx, `SELECT id, owner_user_id, COALESCE(bot_id, ''), created_at, updated_at, event_count, title, COALESCE(title_source, ''), first_prompt, status, last_error
		FROM sessions WHERE owner_user_id = $1 AND archived_at = '' AND BTRIM(COALESCE(bot_id, '')) <> ''
		ORDER BY created_at DESC, id DESC`, ownerUserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var item SessionSummaryRecord
		if err := rows.Scan(&item.SessionID, &item.OwnerUserID, &item.BotID, &item.CreatedAt, &item.UpdatedAt, &item.EventCount, &item.Title, &item.TitleSource, &item.FirstPrompt, &item.Status, &item.LastError); err != nil {
			return nil, err
		}
		item.BotID = NormalizeSessionBotID(item.BotID)
		if item.BotID == "" {
			continue
		}
		out[item.BotID] = append(out[item.BotID], item)
	}
	return out, rows.Err()
}

// PersistSessionEvent 写入会话事件；同一 (run,index) 的 item.completed 原地合并。
func (s *Store) PersistSessionEvent(ctx context.Context, envelope wsx.Envelope, payloadJSON string) error {
	if s == nil {
		return errors.New("store is not initialized")
	}
	sessionID := strings.TrimSpace(envelope.SessionID)
	eventID := strings.TrimSpace(envelope.EventID)
	eventType := strings.TrimSpace(envelope.Type)
	if sessionID == "" || eventID == "" || eventType == "" {
		return errors.New("session event requires id, session id and type")
	}
	forgetReplayPlan(sessionID)
	createdAt := envelope.Timestamp.Format(time.RFC3339Nano)
	if index, ok := itemCompletedIndex(envelope); ok {
		runID := strings.TrimSpace(envelope.RunID)
		if runID == "" {
			runID = "main"
		}
		var existingID string
		err := s.queryRow(ctx, `
			SELECT id FROM session_events
			WHERE session_id = $1
			  AND event_type = 'item.completed'
			  AND `+deltaIndexNumericFilter+`
			  AND `+deltaIndexExpr+` = $2
			  AND `+deltaRunExpr+` = $3
			ORDER BY created_at DESC
			LIMIT 1`, sessionID, index, runID).Scan(&existingID)
		if err == nil && strings.TrimSpace(existingID) != "" {
			if err := s.Exec(ctx, `UPDATE session_events SET payload_json = $1 WHERE id = $2`,
				payloadJSON, existingID); err != nil {
				return err
			}
			return s.upsertSessionSummaryFromEnvelope(ctx, envelope, false)
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	if err := s.Exec(ctx, `INSERT INTO session_events (id, session_id, event_type, payload_json, created_at) VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (id) DO UPDATE SET session_id = excluded.session_id, event_type = excluded.event_type, payload_json = excluded.payload_json, created_at = excluded.created_at`,
		eventID, sessionID, eventType, payloadJSON, createdAt); err != nil {
		return err
	}
	return s.upsertSessionSummaryFromEnvelope(ctx, envelope, true)
}

func itemCompletedIndex(envelope wsx.Envelope) (index int, ok bool) {
	if envelope.Type != "item.completed" {
		return 0, false
	}
	data, dataOK := envelope.Data.(map[string]any)
	if !dataOK {
		return 0, false
	}
	index, indexOK := intFromJSONNumber(data["index"])
	if !indexOK || index < 0 {
		return 0, false
	}
	return index, true
}

func conversationDeltaActionIndex(envelope wsx.Envelope) (action string, index int, ok bool) {
	if envelope.Type != "conversation.delta" {
		return "", 0, false
	}
	data, dataOK := envelope.Data.(map[string]any)
	if !dataOK {
		return "", 0, false
	}
	action = strings.TrimSpace(stringFromAny(data["action"]))
	index, indexOK := intFromJSONNumber(data["index"])
	if action == "" || !indexOK || index < 0 {
		return "", 0, false
	}
	return action, index, true
}

// ListSessionEvents 按写入顺序读取指定 session 的标准事件。
// 同刻事件以 id 作稳定次序，避免仅 ORDER BY created_at 时 message_added 乱序触发 index OOR。
func (s *Store) ListSessionEvents(ctx context.Context, sessionID string) ([]SessionEventRecord, error) {
	rows, err := s.query(ctx, `SELECT id, session_id, event_type, payload_json, created_at FROM session_events WHERE session_id = $1 ORDER BY created_at ASC, id ASC`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanSessionEventRecords(rows)
}

// ListSessionEventsForRuntimeContext 冷启动模型上下文：最后一次 context.checkpoint 及其后的事件。
// 无检查点时退回全量；有检查点时避免把压缩前的 toast/工具结果整表拉进内存。
func (s *Store) ListSessionEventsForRuntimeContext(ctx context.Context, sessionID string) ([]SessionEventRecord, error) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil, errors.New("session history requires session id")
	}
	var cpID, cpCreated string
	err := s.queryRow(ctx, `SELECT id, created_at FROM session_events
		WHERE session_id = $1 AND event_type = $2
		ORDER BY created_at DESC, id DESC
		LIMIT 1`, sessionID, ContextCheckpointEvent).Scan(&cpID, &cpCreated)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return s.ListSessionEvents(ctx, sessionID)
	case err != nil:
		return nil, err
	}
	rows, err := s.query(ctx, `SELECT id, session_id, event_type, payload_json, created_at FROM session_events
		WHERE session_id = $1
		  AND (created_at > $2 OR (created_at = $2 AND id >= $3))
		ORDER BY created_at ASC, id ASC`, sessionID, cpCreated, cpID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanSessionEventRecords(rows)
}

func scanSessionEventRecords(rows *sql.Rows) ([]SessionEventRecord, error) {
	out := []SessionEventRecord{}
	for rows.Next() {
		var item SessionEventRecord
		if err := rows.Scan(&item.ID, &item.SessionID, &item.EventType, &item.PayloadJSON, &item.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// SessionListQuery 会话列表分页。bot_id 为空的是普通会话。
type SessionListQuery struct {
	Limit  int
	Offset int
}

// QuerySessionSummaries 从 DB 会话事件和显式创建记录中汇总历史会话。
// session_events 是已发生对话的真相源，session_overrides 覆盖已创建但尚未发消息的空会话。
// 归属按 owner_user_id 单租户过滤；bot_id 有值的助手会话不出现。
func (s *Store) QuerySessionSummaries(ctx context.Context, ownerUserID string, q SessionListQuery) ([]SessionSummaryRecord, error) {
	ownerUserID = strings.TrimSpace(ownerUserID)
	if ownerUserID == "" {
		return nil, errors.New("session summaries require owner user id")
	}
	limit, offset := q.Limit, q.Offset
	merged := map[string]SessionSummaryRecord{}
	// 归档会话（archived_at <> ''）不出现在列表里：左栏「归档」= 隐藏，不删数据。
	// bot_id 为空是普通会话，有值是助手名下会话（本尊或长任务），不出现在会话列表。
	sessionRows, err := s.query(ctx, `SELECT id, owner_user_id, COALESCE(bot_id, ''), created_at, updated_at, event_count, title, COALESCE(title_source, ''), first_prompt, status, last_error FROM sessions WHERE owner_user_id = $1 AND archived_at = '' AND BTRIM(COALESCE(bot_id, '')) = ''`, ownerUserID)
	if err != nil {
		return nil, err
	}
	for sessionRows.Next() {
		var item SessionSummaryRecord
		if err := sessionRows.Scan(&item.SessionID, &item.OwnerUserID, &item.BotID, &item.CreatedAt, &item.UpdatedAt, &item.EventCount, &item.Title, &item.TitleSource, &item.FirstPrompt, &item.Status, &item.LastError); err != nil {
			_ = sessionRows.Close()
			return nil, err
		}
		item.BotID = NormalizeSessionBotID(item.BotID)
		merged[item.SessionID] = item
	}
	if err := sessionRows.Close(); err != nil {
		return nil, err
	}
	// overrides 里的会话可能没有 sessions 行（只写过覆盖配置）；已归档的会话同样不出现。
	overrideRows, err := s.query(ctx, `SELECT o.session_id, o.owner_user_id, o.created_at, o.updated_at FROM session_overrides o
		LEFT JOIN sessions s ON s.id = o.session_id
		WHERE o.owner_user_id = $1 AND COALESCE(s.archived_at, '') = ''
			AND BTRIM(COALESCE(s.bot_id, '')) = ''`, ownerUserID)
	if err != nil {
		return nil, err
	}
	for overrideRows.Next() {
		var item SessionSummaryRecord
		if err := overrideRows.Scan(&item.SessionID, &item.OwnerUserID, &item.CreatedAt, &item.UpdatedAt); err != nil {
			_ = overrideRows.Close()
			return nil, err
		}
		existing := merged[item.SessionID]
		if existing.SessionID == "" {
			// 只有 overrides、尚无 sessions 行：用覆盖记录的时间占位。
			item.Status = "idle"
			item.BotID = ""
			merged[item.SessionID] = item
			continue
		}
		// 已有 sessions 行时，列表「最近活动」只认 sessions / 事件时间。
		// 切工作环境会批量改 session_overrides.updated_at，不能拿来顶列表顺序。
		if existing.CreatedAt == "" || (item.CreatedAt != "" && item.CreatedAt < existing.CreatedAt) {
			existing.CreatedAt = item.CreatedAt
		}
		merged[item.SessionID] = existing
	}
	if err := overrideRows.Close(); err != nil {
		return nil, err
	}
	// session_events 按 session_id 反查归属：只取属于该用户的 sessions。
	// 走 sessions.owner_user_id 索引，避免百万级 session_events 全表 JSONB 扫描。
	eventRows, err := s.query(ctx, `SELECT se.session_id, MIN(se.created_at), MAX(se.created_at), COUNT(*) FROM session_events se
		JOIN sessions s ON s.id = se.session_id
		WHERE s.owner_user_id = $1 AND s.archived_at = '' AND BTRIM(COALESCE(s.bot_id, '')) = '' GROUP BY se.session_id`, ownerUserID)
	if err != nil {
		return nil, err
	}
	for eventRows.Next() {
		var sessionID, createdAt, updatedAt string
		var eventCount int
		if err := eventRows.Scan(&sessionID, &createdAt, &updatedAt, &eventCount); err != nil {
			_ = eventRows.Close()
			return nil, err
		}
		item := merged[sessionID]
		item.SessionID = sessionID
		item.OwnerUserID = ownerUserID
		item.EventCount = eventCount
		if item.Status == "" {
			item.Status = "idle"
		}
		if item.CreatedAt == "" || (createdAt != "" && createdAt < item.CreatedAt) {
			item.CreatedAt = createdAt
		}
		if item.UpdatedAt == "" || updatedAt > item.UpdatedAt {
			item.UpdatedAt = updatedAt
		}
		merged[sessionID] = item
	}
	if err := eventRows.Close(); err != nil {
		return nil, err
	}
	out := make([]SessionSummaryRecord, 0, len(merged))
	for _, item := range merged {
		if strings.TrimSpace(item.SessionID) == "" {
			continue
		}
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].UpdatedAt != out[j].UpdatedAt {
			return out[i].UpdatedAt > out[j].UpdatedAt
		}
		return out[i].SessionID > out[j].SessionID
	})
	if offset > len(out) {
		return []SessionSummaryRecord{}, nil
	}
	out = out[offset:]
	if limit > 0 && limit < len(out) {
		out = out[:limit]
	}
	return out, nil
}
