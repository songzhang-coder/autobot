package store

import (
	"encoding/json"
	"testing"
)

func TestBotImEventType(t *testing.T) {
	for _, tc := range []struct {
		name    string
		rowType string
		payload string
		want    string
	}{
		{"row type wins", " channel.reply ", `{"type":"item.completed"}`, "channel.reply"},
		{"payload type fallback", "", `{"type":" item.completed "}`, "item.completed"},
		{"both empty", "", `{}`, ""},
	} {
		row := SessionEventRecord{EventType: tc.rowType, PayloadJSON: tc.payload}
		var payload map[string]any
		if err := json.Unmarshal([]byte(tc.payload), &payload); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got := botImEventType(row, payload); got != tc.want {
			t.Fatalf("%s: botImEventType = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestProjectBotImKeepsRepliesAndDropsAssistantItems(t *testing.T) {
	rows := []SessionEventRecord{
		{EventType: "item.completed", PayloadJSON: `{"ts":"2026-12-20T01:59:59Z","data":{"itemKind":"assistant","message":{"role":"assistant","content":"迁移前正文"}}}`},
		{EventType: "channel.reply", PayloadJSON: `{"ts":"2026-12-20T02:00:00Z","data":{"kind":"text","text":"第一句"}}`},
		{EventType: "item.completed", PayloadJSON: `{"ts":"2026-12-20T02:00:01Z","data":{"itemKind":"tool_use","message":{"role":"assistant","content":"工具输出"}}}`},
	}
	msgs := ProjectBotIm("s1", rows)
	if len(msgs) != 1 {
		t.Fatalf("len = %d, want 1: %+v", len(msgs), msgs)
	}
	if msgs[0].Role != "assistant" || msgs[0].Type != "text" || msgs[0].Text != "第一句" {
		t.Fatalf("unexpected message: %+v", msgs[0])
	}
}

func TestProjectBotImForSyncKeepsLegacyAssistantBeforeFirstReply(t *testing.T) {
	rows := []SessionEventRecord{
		{EventType: "item.completed", PayloadJSON: `{"ts":"2026-12-20T01:59:59Z","data":{"itemKind":"assistant","message":{"role":"assistant","content":"迁移前正文"}}}`},
		{EventType: "channel.reply", PayloadJSON: `{"ts":"2026-12-20T02:00:00Z","data":{"kind":"text","text":"第一句"}}`},
	}
	msgs := ProjectBotImForSync("s2", rows)
	if len(msgs) != 2 {
		t.Fatalf("len = %d, want 2: %+v", len(msgs), msgs)
	}
	if msgs[0].Text != "迁移前正文" || msgs[1].Text != "第一句" {
		t.Fatalf("unexpected order: %+v", msgs)
	}
}
