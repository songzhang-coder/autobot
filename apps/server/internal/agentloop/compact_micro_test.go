package agentloop

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTruncateToolResultText(t *testing.T) {
	if got, cut := truncateToolResultText("short", 10); cut || got != "short" {
		t.Fatalf("under budget: got %q cut=%v", got, cut)
	}
	if got, cut := truncateToolResultText("exact", 5); cut || got != "exact" {
		t.Fatalf("at budget: got %q cut=%v", got, cut)
	}
	got, cut := truncateToolResultText("你好世界", 2)
	if !cut || got != "你好"+truncatedToolResultSuffix {
		t.Fatalf("rune budget: got %q cut=%v", got, cut)
	}
	if !utf8.ValidString(got) {
		t.Fatalf("truncation broke utf-8: %q", got)
	}
	long := strings.Repeat("a", defaultBudgetChars+2)
	got, cut = truncateToolResultText(long, 0)
	if !cut || !strings.HasSuffix(got, truncatedToolResultSuffix) {
		t.Fatalf("zero budget should fall back to default: cut=%v len=%d", cut, len(got))
	}
	if runes := []rune(strings.TrimSuffix(got, truncatedToolResultSuffix)); len(runes) != defaultBudgetChars {
		t.Fatalf("default budget runes = %d, want %d", len(runes), defaultBudgetChars)
	}
}
