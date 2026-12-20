package channel

import "testing"

// P66-B：bot 运行时常驻刷新拆到 bot_runtime_sync.go 后的边界用例。
func TestBotRuntimeNeedsFullSyncEmptyAndUnrelated(t *testing.T) {
	if botRuntimeNeedsFullSync(nil) {
		t.Fatal("nil change map must not trigger full sync")
	}
	if botRuntimeNeedsFullSync(map[string]string{}) {
		t.Fatal("empty change map must not trigger full sync")
	}
	if botRuntimeNeedsFullSync(map[string]string{"DECIDE_PENDING": "一项"}) {
		t.Fatal("unrelated env change must not trigger full sync")
	}
	if !botRuntimeNeedsFullSync(map[string]string{"LLM_PROVIDER_ID": "p"}) {
		t.Fatal("model provider change must trigger full sync")
	}
	if !botRuntimeNeedsFullSync(map[string]string{"LLM_PROVIDER": "openai"}) {
		t.Fatal("model protocol change must trigger full sync")
	}
}
