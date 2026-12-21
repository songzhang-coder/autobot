package nodes

import (
	"context"
	"strings"

	"autoai/agent/internal/common/v2proto"
)

// syncPushOutcome 汇总一次 sync.push 的处理结果（供响应构造与测试断言）。
type syncPushOutcome struct {
	BotID     string
	Cursor    int
	AckedIDs  []int64
	Accepted  int
	Duplicate int
	Rejected  int
}

// ProcessSyncPush 处理 runtime 的 sync.push：逐条校验 turn.event、按 eventId 去重、
// 同一 bot 的 seq 单调递进，记录审计（不落 PG 会话副本），构造 sync.ack。
func (m *Module) ProcessSyncPush(ctx context.Context, nodeID string, env *v2proto.Envelope) (*v2proto.Envelope, syncPushOutcome) {
	out := syncPushOutcome{
		AckedIDs: make([]int64, 0),
		BotID:    strings.TrimSpace(env.BotID),
	}
	if b, ok := env.Data["botId"].(string); ok && strings.TrimSpace(b) != "" {
		out.BotID = strings.TrimSpace(b)
	}
	if c, ok := numberToInt(env.Data["cursor"]); ok && c > 0 {
		out.Cursor = c
	}
	events, _ := env.Data["events"].([]any)
	owner := m.nodeOwner(ctx, nodeID)
	for _, item := range events {
		ev, ok := item.(map[string]any)
		if !ok {
			out.Rejected++
			m.recordAudit(ctx, nodeID, owner, "sync.event.rejected", map[string]any{"reason": "invalid_event"})
			continue
		}
		eventID, _ := ev["eventId"].(string)
		eventID = strings.TrimSpace(eventID)
		typ, _ := ev["type"].(string)
		typ = strings.TrimSpace(typ)
		seq, seqOK := numberToInt(ev["seq"])
		if eventID == "" || typ == "" || !seqOK || seq < 1 {
			out.Rejected++
			m.recordAudit(ctx, nodeID, owner, "sync.event.rejected", map[string]any{
				"eventId": eventID, "type": typ, "reason": "invalid_event",
			})
			continue
		}
		if typ != "turn.event" {
			out.Rejected++
			m.recordAudit(ctx, nodeID, owner, "sync.event.rejected", map[string]any{
				"eventId": eventID, "type": typ, "reason": "unsupported_type",
			})
			continue
		}
		payload, _ := ev["payload"].(map[string]any)
		if payload == nil {
			out.Rejected++
			m.recordAudit(ctx, nodeID, owner, "sync.event.rejected", map[string]any{
				"eventId": eventID, "type": typ, "reason": "missing_payload",
			})
			continue
		}
		if _, exists := payload["eventId"]; !exists {
			payload["eventId"] = eventID
		}
		evBotID := out.BotID
		if b, ok := payload["botId"].(string); ok && strings.TrimSpace(b) != "" {
			evBotID = strings.TrimSpace(b)
		}
		evSessionID, _ := payload["sessionId"].(string)
		if evSessionID == "" {
			evSessionID = strings.TrimSpace(env.SessionID)
		}
		f, err := parseTurnEventData(payload, evBotID, evSessionID, "")
		if err != nil {
			out.Rejected++
			m.recordAudit(ctx, nodeID, owner, "sync.event.rejected", map[string]any{
				"eventId": eventID, "type": typ, "reason": "invalid_turn_event",
			})
			continue
		}
		ingest, ingestErr := m.ingestTurnEvent(ctx, nodeID, f, f.Data)
		if ingestErr != nil {
			out.Rejected++
			m.recordAudit(ctx, nodeID, owner, "sync.event.rejected", map[string]any{
				"eventId": f.EventID, "type": typ, "reason": "invalid_turn_event",
			})
			continue
		}
		switch {
		case ingest.Duplicate:
			out.Duplicate++
			m.recordAudit(ctx, nodeID, owner, "turn.event.duplicate", map[string]any{
				"eventId": f.EventID, "runId": f.RunID, "seq": f.Seq, "via": "sync.push",
			})
			// 重复事件仍回 ack（幂等），游标保持单调，便于 runtime mark_sent。
			if ingest.BotSeq > int64(out.Cursor) {
				out.Cursor = int(ingest.BotSeq)
			}
		case ingest.OutOfOrder:
			out.Rejected++
			m.recordAudit(ctx, nodeID, owner, "turn.event.rejected", map[string]any{
				"eventId": f.EventID, "runId": f.RunID, "seq": f.Seq, "reason": "seq_out_of_order",
			})
			continue
		default:
			out.Accepted++
			detail := map[string]any{
				"eventId": f.EventID, "runId": f.RunID, "seq": f.Seq,
				"kind": f.Kind, "type": f.Type, "via": "sync.push",
			}
			if f.BotID != "" {
				detail["botId"] = f.BotID
			}
			if ingest.SessionID != "" && ingest.SessionID != "-" {
				detail["sessionId"] = ingest.SessionID
			}
			m.recordAudit(ctx, nodeID, owner, "turn.event", detail)
			if ingest.BotSeq > int64(out.Cursor) {
				out.Cursor = int(ingest.BotSeq)
			}
			if f.Kind == turnEventKindTerm && f.PromptKey != "" {
				if n := m.ackNodeOutboxByKey(ctx, nodeID, f.PromptKey); n > 0 {
					m.recordAudit(ctx, nodeID, owner, "turn.prompt.ack", map[string]any{
						"idempotencyKey": f.PromptKey, "acked": n,
					})
				}
			}
		}
		if id, ok := numberToInt(ev["outboxId"]); ok && id > 0 {
			out.AckedIDs = append(out.AckedIDs, int64(id))
		}
	}
	ackData := map[string]any{
		"botId":     out.BotID,
		"cursor":    out.Cursor,
		"ackedIds":  out.AckedIDs,
		"accepted":  out.Accepted,
		"duplicate": out.Duplicate,
		"rejected":  out.Rejected,
	}
	ack := newEnvelope(v2proto.MsgSyncAck, nodeID, out.BotID, ackData)
	ack.BotID = out.BotID
	return ack, out
}

// ProcessSyncPull 是 sync.pull 的最小占位实现（M4 扩展为按游标补发缺失区间）。
func (m *Module) ProcessSyncPull(ctx context.Context, nodeID string, env *v2proto.Envelope) *v2proto.Envelope {
	botID, _ := env.Data["botId"].(string)
	botID = strings.TrimSpace(botID)
	afterSeq, _ := numberToInt(env.Data["afterSeq"])
	if afterSeq < 0 {
		afterSeq = 0
	}
	m.recordAudit(ctx, nodeID, m.nodeOwner(ctx, nodeID), "sync.pull", map[string]any{
		"botId": botID, "afterSeq": afterSeq,
	})
	ack := newEnvelope(v2proto.MsgSyncAck, nodeID, botID, map[string]any{
		"botId":     botID,
		"cursor":    0,
		"ackedIds":  []int64{},
		"supported": false,
		"reason":    "sync.pull not implemented in M3",
	})
	ack.BotID = botID
	return ack
}
