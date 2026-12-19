package channel

import "testing"

// P41-B：ACP 展示项载荷从 stdout_dispatch.go 抽出时，字段集合必须保持不变。
// 前端按 itemId/index/itemKind/message 渲染时间线；少一个字段就是空白气泡。
func TestACPTranscriptItemDataKeepsTimelineFields(t *testing.T) {
	msg := map[string]any{"type": "message", "role": "assistant", "content": "hi"}
	data := acpTranscriptItemData("assistant", "item-1", 7, msg)
	if data["itemId"] != "item-1" {
		t.Fatalf("itemId = %v", data["itemId"])
	}
	if data["index"] != 7 {
		t.Fatalf("index = %v", data["index"])
	}
	if data["itemKind"] != "assistant" {
		t.Fatalf("itemKind = %v", data["itemKind"])
	}
	if got, ok := data["message"].(map[string]any); !ok || got["content"] != "hi" {
		t.Fatalf("message = %#v", data["message"])
	}
	if len(data) != 4 {
		t.Fatalf("unexpected extra fields: %#v", data)
	}
}

func TestACPTranscriptItemDataDefaultsUserKind(t *testing.T) {
	data := acpTranscriptItemData("user", "item-2", 0, map[string]any{"content": "hello"})
	if data["index"] != 0 || data["itemKind"] != "user" {
		t.Fatalf("data = %#v", data)
	}
}
