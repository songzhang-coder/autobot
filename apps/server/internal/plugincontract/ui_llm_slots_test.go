package plugincontract

import "testing"

func TestValidateUIJSONAcceptsLlmAndWorkspaceSlots(t *testing.T) {
	raw := []byte(`{"apiVersion":"3","llmSlots":{"action":"listLlmSlots","view":"settings"},"workspaceSlots":{"action":"listWorkspaceSlots"}}`)
	if err := ValidateUIJSON(raw); err != nil {
		t.Fatalf("llmSlots ui rejected: %v", err)
	}
	raw = []byte(`{"apiVersion":"3","llmSlots":{}}`)
	if err := ValidateUIJSON(raw); err == nil {
		t.Fatal("llmSlots without action should be rejected")
	}
	var doc UI
	if doc.LlmSlots.Action != "" {
		t.Fatal("unexpected llm slot")
	}
}
