package tools

import (
	"context"
	"strings"
	"testing"
)

func TestPromptSessionWaitFlagForwards(t *testing.T) {
	t.Parallel()
	var got *SessionPromptParams
	tc := &Context{
		UserID: "alice",
		SessionOps: SessionOps{
			Prompt: func(_ context.Context, _ string, p SessionPromptParams) (map[string]any, error) {
				got = &p
				return map[string]any{"sessionId": p.SessionID, "runId": "run-w", "result": "done text"}, nil
			},
		},
	}
	tool := Find(SessionTools(), "PromptSession")
	schema := tool.InputSchema()
	props, _ := schema["properties"].(map[string]any)
	if _, ok := props["wait"]; !ok {
		t.Fatal("PromptSession schema must expose wait")
	}
	if !strings.Contains(tool.Description(), "wait=true") {
		t.Fatal("PromptSession description must mention wait=true")
	}
	res := tool.Call(context.Background(), map[string]any{"sessionId": "work-1", "text": "do it", "wait": true}, tc)
	if res.IsError || !strings.Contains(res.Content, "done text") {
		t.Fatalf("res=%+v", res)
	}
	if got == nil || !got.Wait {
		t.Fatalf("wait flag not forwarded: %+v", got)
	}
	got = nil
	res = tool.Call(context.Background(), map[string]any{"sessionId": "work-1", "text": "do it"}, tc)
	if res.IsError {
		t.Fatalf("res=%+v", res)
	}
	if got == nil || got.Wait {
		t.Fatalf("wait default must be false: %+v", got)
	}
}

func TestWakeSessionIgnoresWaitFlag(t *testing.T) {
	t.Parallel()
	tc := &Context{
		UserID: "alice",
		SessionOps: SessionOps{
			Wake: func(_ context.Context, _ string, p SessionPromptParams) (map[string]any, error) {
				if p.Wait {
					t.Fatal("wait must only apply to PromptSession")
				}
				return map[string]any{"sessionId": p.SessionID, "runId": "run-wake"}, nil
			},
		},
	}
	res := Find(SessionTools(), "WakeSession").Call(context.Background(), map[string]any{"sessionId": "work-1", "text": "decide", "wait": true}, tc)
	if res.IsError || !strings.Contains(res.Content, "run-wake") {
		t.Fatalf("res=%+v", res)
	}
}
