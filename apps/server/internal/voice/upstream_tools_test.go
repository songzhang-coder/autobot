package voice

import "testing"

func TestRealtimeToolsPayloadFallsBackToAskBot(t *testing.T) {
	custom := []map[string]any{{"type": "function", "name": "custom_tool"}}
	got := realtimeToolsPayload(Config{Tools: custom})
	if len(got) != 1 || got[0]["name"] != "custom_tool" {
		t.Fatalf("custom tools not preserved: %#v", got)
	}
	fallback := realtimeToolsPayload(Config{})
	if len(fallback) != 1 || fallback[0]["name"] != AskBotToolName {
		t.Fatalf("fallback schema = %#v, want ask_bot", fallback)
	}
	ask := askBotToolSchema()
	params, _ := ask["parameters"].(map[string]any)
	required, _ := params["required"].([]string)
	if len(required) != 1 || required[0] != "request" {
		t.Fatalf("ask_bot required = %#v", required)
	}
}
