package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
)

// BackfillSessionCodeChangeLineStats 回扫历史事件，把长任务状态一次写进 session_code_changes。
// 含：old_string/new_string 增删行、tool_use 次数、turn.terminal sessionUsage。
func (s *Store) BackfillSessionCodeChangeLineStats(ctx context.Context) (updated int, scanned int, err error) {
	if s == nil {
		return 0, 0, nil
	}
	targets, err := s.listWorkStatBackfillTargets(ctx)
	if err != nil {
		return 0, 0, err
	}
	for _, t := range targets {
		scanned++
		next, err := s.recomputeSessionWorkStats(ctx, t.sessionID, t.current)
		if err != nil {
			return updated, scanned, err
		}
		if workStatsEqual(next, t.current) {
			continue
		}
		if err := s.UpsertSessionWorkStats(ctx, t.ownerID, t.sessionID, next); err != nil {
			return updated, scanned, err
		}
		updated++
	}
	return updated, scanned, nil
}

type workStatTarget struct {
	sessionID string
	ownerID   string
	current   SessionWorkStats
}

func (s *Store) listWorkStatBackfillTargets(ctx context.Context) ([]workStatTarget, error) {
	// 已有快照行 + 助手名下非本尊工作会话，保证没改过文件的长任务也能补上 token/工具。
	rows, err := s.query(ctx, `
		SELECT s.id, s.owner_user_id, c.payload_json
		FROM sessions s
		LEFT JOIN session_code_changes c
		  ON c.session_id = s.id AND c.owner_user_id = s.owner_user_id
		WHERE s.archived_at = ''
		  AND BTRIM(COALESCE(s.bot_id, '')) <> ''
		  AND s.id <> COALESCE((
		        SELECT b.session_id FROM bots b
		        WHERE b.id = s.bot_id AND b.owner_user_id = s.owner_user_id
		        LIMIT 1
		      ), '')`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]workStatTarget, 0, 128)
	seen := map[string]struct{}{}
	for rows.Next() {
		var sessionID, ownerID string
		var raw []byte
		if err := rows.Scan(&sessionID, &ownerID, &raw); err != nil {
			return nil, err
		}
		sessionID = strings.TrimSpace(sessionID)
		ownerID = strings.TrimSpace(ownerID)
		if sessionID == "" || ownerID == "" {
			continue
		}
		if _, ok := seen[sessionID]; ok {
			continue
		}
		seen[sessionID] = struct{}{}
		out = append(out, workStatTarget{
			sessionID: sessionID,
			ownerID:   ownerID,
			current:   decodeSessionWorkStats(raw),
		})
	}
	return out, rows.Err()
}

func workStatsEqual(a, b SessionWorkStats) bool {
	a = normalizeSessionWorkStats(a)
	b = normalizeSessionWorkStats(b)
	return a.Additions == b.Additions &&
		a.Deletions == b.Deletions &&
		a.ToolCount == b.ToolCount &&
		a.TotalTokens == b.TotalTokens &&
		a.InputTokens == b.InputTokens &&
		a.OutputTokens == b.OutputTokens &&
		a.ActiveDurationMs == b.ActiveDurationMs &&
		sameStringSlice(a.Paths, b.Paths)
}

func sameStringSlice(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (s *Store) recomputeSessionWorkStats(ctx context.Context, sessionID string, base SessionWorkStats) (SessionWorkStats, error) {
	out := normalizeSessionWorkStats(base)
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return out, nil
	}

	// 文件变更 + 工具次数：扫 item.completed。
	eventRows, err := s.query(ctx, `SELECT payload_json FROM session_events
		WHERE session_id = $1 AND event_type = 'item.completed'
		ORDER BY created_at ASC, id ASC`, sessionID)
	if err != nil {
		return out, err
	}
	paths := append([]string{}, out.Paths...)
	perEdit := map[string]fileLineStat{}
	toolSeen := map[string]struct{}{}
	toolCount := 0
	additions, deletions := 0, 0
	for eventRows.Next() {
		var raw []byte
		if err := eventRows.Scan(&raw); err != nil {
			eventRows.Close()
			return out, err
		}
		for _, hit := range extractEditStatsFromPayload(raw) {
			if hit.Path != "" {
				paths = append(paths, hit.Path)
			}
			if hit.ToolID != "" {
				if _, ok := toolSeen[hit.ToolID]; !ok {
					toolSeen[hit.ToolID] = struct{}{}
					toolCount++
				}
			} else if hit.IsTool {
				toolCount++
			}
			if hit.Additions == 0 && hit.Deletions == 0 {
				continue
			}
			key := hit.ToolID
			if key == "" {
				key = hit.Path + "|" + strconv.Itoa(hit.Additions) + "|" + strconv.Itoa(hit.Deletions)
			}
			prev := perEdit[key]
			if hit.Additions != prev.Additions || hit.Deletions != prev.Deletions {
				additions += hit.Additions - prev.Additions
				deletions += hit.Deletions - prev.Deletions
				if additions < 0 {
					additions = 0
				}
				if deletions < 0 {
					deletions = 0
				}
				perEdit[key] = fileLineStat{Additions: hit.Additions, Deletions: hit.Deletions}
			}
		}
	}
	if err := eventRows.Err(); err != nil {
		eventRows.Close()
		return out, err
	}
	eventRows.Close()

	out.Paths = uniquePaths(paths)
	out.Additions = additions
	out.Deletions = deletions
	if toolCount > out.ToolCount {
		out.ToolCount = toolCount
	}

	// 用量：最近带 sessionUsage 的回合边界。
	if usage, ok, err := s.latestPersistedSessionUsage(ctx, sessionID); err != nil {
		return out, err
	} else if ok {
		out.TotalTokens = usage.TotalTokens
		out.InputTokens = usage.InputTokens
		out.OutputTokens = usage.OutputTokens
		out.ActiveDurationMs = usage.ActiveDurationMs
	}
	// 无 sessionUsage 耗时时，用会话墙钟写入落盘，列表读到默认值。
	if out.ActiveDurationMs <= 0 {
		if wall, err := s.sessionWallDurationMs(ctx, sessionID); err != nil {
			return out, err
		} else if wall > 0 {
			out.ActiveDurationMs = wall
		}
	}
	return out, nil
}

// sessionWallDurationMs 用 sessions.created_at → updated_at 估耗时毫秒。
func (s *Store) sessionWallDurationMs(ctx context.Context, sessionID string) (int, error) {
	var createdAt, updatedAt string
	err := s.queryRow(ctx, `SELECT created_at, updated_at FROM sessions WHERE id = $1`, sessionID).
		Scan(&createdAt, &updatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, nil
		}
		return 0, err
	}
	start, ok := parseFlexibleTime(createdAt)
	if !ok {
		return 0, nil
	}
	end, ok := parseFlexibleTime(updatedAt)
	if !ok || end.Before(start) {
		return 0, nil
	}
	ms := int(end.Sub(start).Milliseconds())
	if ms < 0 {
		return 0, nil
	}
	return ms, nil
}

func parseFlexibleTime(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t, true
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t, true
	}
	return time.Time{}, false
}

func (s *Store) latestPersistedSessionUsage(ctx context.Context, sessionID string) (SessionWorkStats, bool, error) {
	var payload string
	err := s.queryRow(ctx, `SELECT payload_json FROM session_events
		WHERE session_id = $1
		  AND event_type IN ('turn.terminal', 'session.meta')
		  AND payload_json #> '{data,sessionUsage}' IS NOT NULL
		ORDER BY created_at DESC, id DESC
		LIMIT 1`, sessionID).Scan(&payload)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return SessionWorkStats{}, false, nil
		}
		return SessionWorkStats{}, false, err
	}
	stats, ok := workUsageFromEnvelopePayload(payload)
	return stats, ok, nil
}

func workUsageFromEnvelopePayload(payload string) (SessionWorkStats, bool) {
	var envelope struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal([]byte(payload), &envelope); err != nil || envelope.Data == nil {
		return SessionWorkStats{}, false
	}
	raw, _ := envelope.Data["sessionUsage"].(map[string]any)
	if raw == nil {
		return SessionWorkStats{}, false
	}
	stats := SessionWorkStats{
		TotalTokens:      workStatsInt(raw["totalTokens"]),
		InputTokens:      workStatsInt(raw["inputTokens"]),
		OutputTokens:     workStatsInt(raw["outputTokens"]),
		ActiveDurationMs: workStatsInt(raw["activeDurationMs"]),
	}
	if stats.TotalTokens <= 0 {
		stats.TotalTokens = stats.InputTokens + stats.OutputTokens +
			workStatsInt(raw["cacheReadTokens"]) + workStatsInt(raw["cacheCreationTokens"])
	}
	if stats.TotalTokens <= 0 && stats.ActiveDurationMs <= 0 {
		return SessionWorkStats{}, false
	}
	return stats, true
}

func workStatsInt(v any) int {
	n, ok := intFromAnyOK(v)
	if !ok || n < 0 {
		return 0
	}
	return n
}

type fileLineStat struct {
	Additions int
	Deletions int
}

type extractedEdit struct {
	ToolID    string
	Path      string
	Additions int
	Deletions int
	IsTool    bool
}

func extractEditStatsFromPayload(raw []byte) []extractedEdit {
	var envelope struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil || envelope.Data == nil {
		return nil
	}
	msg, _ := envelope.Data["message"].(map[string]any)
	if msg == nil {
		return nil
	}
	inner, _ := msg["message"].(map[string]any)
	contentRaw := any(nil)
	if inner != nil {
		contentRaw = inner["content"]
	}
	if contentRaw == nil {
		contentRaw = msg["content"]
	}
	blocks, ok := contentRaw.([]any)
	if !ok {
		return nil
	}
	out := make([]extractedEdit, 0, 1)
	for _, item := range blocks {
		block, ok := item.(map[string]any)
		if !ok || block == nil {
			continue
		}
		switch strings.TrimSpace(stringFromAny(block["type"])) {
		case "tool_use":
			name := strings.TrimSpace(stringFromAny(block["name"]))
			input, _ := block["input"].(map[string]any)
			path := mutatePathFromInput(name, input)
			add, del := mutateLinesFromInput(name, input)
			out = append(out, extractedEdit{
				ToolID:    strings.TrimSpace(stringFromAny(block["id"])),
				Path:      path,
				Additions: add,
				Deletions: del,
				IsTool:    true,
			})
		case "diff":
			path := strings.TrimSpace(stringFromAny(block["path"]))
			oldText, _ := block["oldText"].(string)
			newText, _ := block["newText"].(string)
			add, del := countTextLines(newText), countTextLines(oldText)
			if path == "" && add == 0 && del == 0 {
				continue
			}
			out = append(out, extractedEdit{
				Path:      path,
				Additions: add,
				Deletions: del,
			})
		}
	}
	return out
}

func mutatePathFromInput(name string, input map[string]any) string {
	if input == nil {
		return ""
	}
	switch strings.TrimSpace(name) {
	case "Write", "Edit", "Delete", "StrReplace":
		if path := strings.TrimSpace(stringFromAny(input["file_path"])); path != "" {
			return path
		}
		return strings.TrimSpace(stringFromAny(input["path"]))
	default:
		return ""
	}
}

func mutateLinesFromInput(name string, input map[string]any) (additions, deletions int) {
	if input == nil {
		return 0, 0
	}
	switch strings.TrimSpace(name) {
	case "Edit", "StrReplace":
		oldText := stringFromAny(input["old_string"])
		if oldText == "" {
			oldText = stringFromAny(input["oldText"])
		}
		newText := stringFromAny(input["new_string"])
		if newText == "" {
			newText = stringFromAny(input["newText"])
		}
		return countTextLines(newText), countTextLines(oldText)
	case "Write":
		contents := stringFromAny(input["contents"])
		if contents == "" {
			contents = stringFromAny(input["content"])
		}
		return countTextLines(contents), 0
	default:
		return 0, 0
	}
}

func countTextLines(text string) int {
	if text == "" {
		return 0
	}
	n := strings.Count(text, "\n")
	if !strings.HasSuffix(text, "\n") {
		n++
	}
	return n
}
