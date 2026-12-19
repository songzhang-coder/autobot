package channel

import (
	"testing"

	"autoai/agent/internal/agentloop/tools"
)

// P35-B：会话推送载荷的纯函数（从 pushPluginCall 抽出），保证拆分后行为不变。
func TestPluginCallPayload(t *testing.T) {
	typ, data := pluginCallPayload(tools.PluginCallEvent{
		CallID:    "call-1",
		Plugin:    "desktop",
		Action:    "computer.act",
		View:      "computer",
		Phase:     tools.PluginCallStart,
		ToolUseID: "tool-9",
		Input:     map[string]any{"x": 1},
		ToolType:  "  computer  ",
	})
	if typ != "plugin.call" {
		t.Fatalf("typ = %q", typ)
	}
	if data["callId"] != "call-1" || data["plugin"] != "desktop" || data["action"] != "computer.act" {
		t.Fatalf("identity fields wrong: %#v", data)
	}
	if data["view"] != "computer" || data["phase"] != tools.PluginCallStart {
		t.Fatalf("view/phase wrong: %#v", data)
	}
	if data["toolUseId"] != "tool-9" {
		t.Fatalf("toolUseId = %v", data["toolUseId"])
	}
	if _, ok := data["input"]; !ok {
		t.Fatal("input must be present when non-nil")
	}
	if data["toolType"] != "computer" {
		t.Fatalf("toolType must be trimmed, got %v", data["toolType"])
	}

	typ, data = pluginCallPayload(tools.PluginCallEvent{Phase: tools.PluginCallProgress, Chunk: "partial"})
	if typ != "plugin.call.progress" {
		t.Fatalf("progress typ = %q", typ)
	}
	if data["chunk"] != "partial" {
		t.Fatalf("chunk = %v", data["chunk"])
	}
	if _, ok := data["toolUseId"]; ok {
		t.Fatal("toolUseId must be omitted when empty")
	}
	if _, ok := data["output"]; ok {
		t.Fatal("output must be omitted when nil")
	}

	typ, data = pluginCallPayload(tools.PluginCallEvent{Phase: tools.PluginCallResult, Error: "boom"})
	if typ != "plugin.call" {
		t.Fatalf("result typ = %q", typ)
	}
	if data["error"] != "boom" {
		t.Fatalf("error = %v", data["error"])
	}
}
