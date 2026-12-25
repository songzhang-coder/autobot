package store

import "testing"

func TestSubtaskLlmSlotsRoundTrip(t *testing.T) {
	if got := EncodeSubtaskLlmSlots([]string{" llm/a ", "", "llm/b", "llm/a"}); got != `["llm/a","llm/b"]` {
		t.Fatalf("encode=%q", got)
	}
	if got := EncodeSubtaskLlmSlots(nil); got != "" {
		t.Fatalf("empty encode=%q", got)
	}
	got := ParseSubtaskLlmSlots(`["llm/a","llm/b","llm/a",""]`)
	if len(got) != 2 || got[0] != "llm/a" || got[1] != "llm/b" {
		t.Fatalf("parse=%v", got)
	}
	if got := ParseSubtaskLlmSlots("bad"); got != nil {
		t.Fatalf("bad parse=%v", got)
	}
}
