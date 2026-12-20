package agentloop

import "testing"

func TestNormalizeStopReason(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{" Max_Tokens ", "max_tokens"},
		{"LENGTH", "length"},
		{"", ""},
	} {
		if got := normalizeStopReason(tc.in); got != tc.want {
			t.Fatalf("normalizeStopReason(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestIsMaxTokensStop(t *testing.T) {
	for _, in := range []string{"max_tokens", " MAX_OUTPUT_TOKENS ", "Length"} {
		if !isMaxTokensStop(in) {
			t.Fatalf("isMaxTokensStop(%q) = false, want true", in)
		}
	}
	for _, in := range []string{"end_turn", "stop_sequence", ""} {
		if isMaxTokensStop(in) {
			t.Fatalf("isMaxTokensStop(%q) = true, want false", in)
		}
	}
}

func TestFailedReasonTextPrefersResultAndMapsReason(t *testing.T) {
	if got := failedReasonText("model_error", "上游返回 429"); got != "上游返回 429" {
		t.Fatalf("result text must win, got %q", got)
	}
	if got := failedReasonText("model_error", "  "); got == "" || got == "model_error" {
		t.Fatalf("model_error must map to Chinese text, got %q", got)
	}
	if got := failedReasonText("", ""); got != "任务失败" {
		t.Fatalf("empty reason = %q, want 任务失败", got)
	}
	if got := failedReasonText("custom_code", ""); got != "custom_code" {
		t.Fatalf("unknown reason should pass through, got %q", got)
	}
}

func TestFirstNonEmpty(t *testing.T) {
	if got := firstNonEmpty("", "  ", "second", "third"); got != "second" {
		t.Fatalf("firstNonEmpty = %q, want second", got)
	}
	if got := firstNonEmpty("", " "); got != "" {
		t.Fatalf("firstNonEmpty all blank = %q, want empty", got)
	}
}

func TestIntFromUsage(t *testing.T) {
	for _, tc := range []struct {
		in   any
		want int
	}{
		{7, 7},
		{int64(9), 9},
		{float64(11), 11},
		{"12", 0},
		{nil, 0},
	} {
		if got := intFromUsage(tc.in); got != tc.want {
			t.Fatalf("intFromUsage(%v) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

func TestAssistantFinalText(t *testing.T) {
	messages := []Message{
		{Message: Payload{Role: "assistant", Content: []Block{{Type: "text", Text: "first"}}}},
		{Message: Payload{Role: "user", Content: []Block{{Type: "text", Text: "question"}}}},
		{Message: Payload{Role: "assistant", Content: []Block{{Type: "text", Text: "  "}}}},
		{Message: Payload{Role: "assistant", Content: []Block{{Type: "text", Text: " final answer "}}}},
	}
	if got := assistantFinalText(messages); got != "final answer" {
		t.Fatalf("assistantFinalText = %q, want final answer", got)
	}
	if got := assistantFinalText(nil); got != "" {
		t.Fatalf("assistantFinalText(nil) = %q, want empty", got)
	}
}
