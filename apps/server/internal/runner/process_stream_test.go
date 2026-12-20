package runner

import "testing"

// P57-B：拆分 process.go 时把 ACP 响应结果的判定收敛成小函数，便于单测。
func TestACPStopReasonIsError(t *testing.T) {
	for _, tc := range []struct {
		result map[string]any
		want   bool
	}{
		{map[string]any{"stopReason": "error"}, true},
		{map[string]any{"stopReason": " ERROR "}, true},
		{map[string]any{"stopReason": "end_turn"}, false},
		{map[string]any{"stopReason": ""}, false},
		{map[string]any{}, false},
		{map[string]any{"stopReason": 42}, false},
	} {
		if got := acpStopReasonIsError(tc.result); got != tc.want {
			t.Fatalf("acpStopReasonIsError(%v) = %v, want %v", tc.result, got, tc.want)
		}
	}
}

func TestACPErrorMessageFallsBackWhenBlank(t *testing.T) {
	if got := acpErrorMessage(map[string]any{"message": "boom"}); got != "boom" {
		t.Fatalf("message = %q", got)
	}
	if got := acpErrorMessage(map[string]any{"message": "   "}); got != "runner returned ACP error" {
		t.Fatalf("blank message = %q", got)
	}
	if got := acpErrorMessage(map[string]any{}); got != "runner returned ACP error" {
		t.Fatalf("empty message = %q", got)
	}
}
