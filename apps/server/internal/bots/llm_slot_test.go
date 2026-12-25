package bots

import (
	"context"
	"testing"
)

type llmSlotCall struct {
	user, sessionID, plugin, action string
	input                           map[string]any
}

func TestApplyLlmSlotRunsSyncModel(t *testing.T) {
	var calls []llmSlotCall
	m := NewModule()
	m.pluginAction = func(_ context.Context, user, sessionID, plugin, action string, input map[string]any) (map[string]any, error) {
		calls = append(calls, llmSlotCall{user: user, sessionID: sessionID, plugin: plugin, action: action, input: input})
		return map[string]any{}, nil
	}
	ctx := context.Background()
	if err := m.applyLlmSlot(ctx, "u1", "s1", "llm/deepseek", ""); err != nil {
		t.Fatal(err)
	}
	if err := m.applyLlmSlot(ctx, "u1", "s1", "", "llm/deepseek"); err != nil {
		t.Fatal(err)
	}
	if err := m.applyLlmSlot(ctx, "u1", "s1", "", ""); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 {
		t.Fatalf("calls=%v", calls)
	}
	if calls[0].plugin != "llm" || calls[0].action != "syncModel" || calls[0].input["value"] != "deepseek" {
		t.Fatalf("bind call=%+v", calls[0])
	}
	if calls[1].plugin != "llm" || calls[1].action != "syncModel" || calls[1].input["value"] != "" {
		t.Fatalf("clear call=%+v", calls[1])
	}
	if err := m.applyLlmSlot(ctx, "u1", "s1", "bad-format", ""); err == nil {
		t.Fatal("expected invalid slot error")
	}
}

func TestApplyLlmSlotWithoutRunner(t *testing.T) {
	m := NewModule()
	if err := m.applyLlmSlot(context.Background(), "u1", "s1", "llm/x", ""); err == nil {
		t.Fatal("expected unavailable runner error")
	}
}
