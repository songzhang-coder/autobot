package bots

import "testing"

// P63-B：life.go 拆出 life_sleep.go 时抽出的暂存消费助手，保证「取出并删除」语义。
func TestTakePendingSleep(t *testing.T) {
	pending := map[string]pendingSleep{
		"s1": {user: "u1", payload: map[string]any{"seconds": float64(5)}},
	}
	got, ok := takePendingSleep(pending, "s1")
	if !ok || got.user != "u1" || got.payload["seconds"] != float64(5) {
		t.Fatalf("takePendingSleep hit = %#v ok=%v", got, ok)
	}
	if _, exists := pending["s1"]; exists {
		t.Fatalf("entry must be removed, got %#v", pending)
	}
	if _, ok := takePendingSleep(pending, "missing"); ok {
		t.Fatalf("missing session must return ok=false")
	}
	if _, ok := takePendingSleep(nil, "s1"); ok {
		t.Fatalf("nil map must return ok=false")
	}
}
