package kernel

import "testing"

// P59-B：路径助手拆到 env_paths.go 时新增两个纯函数。
// 先写测试（编译期红灯），再实现。
func TestNormalizeBotID(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"b1", "b1"},
		{"  b1  ", "b1"},
		{"bot-42", "bot-42"},
		{"", ""},
		{"   ", ""},
		{"a/b", ""},
		{`a\b`, ""},
		{"..", ""},
		{"../x", ""},
		{"x/..", ""},
		{".", ""},
		{"b1 ", "b1"},
	} {
		if got := normalizeBotID(tc.in); got != tc.want {
			t.Fatalf("normalizeBotID(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestBotWorkspaceRel(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"b1", ".autoai/bots/b1"},
		{"  b1  ", ".autoai/bots/b1"},
		{"", ""},
		{"../x", ""},
		{".", ""},
	} {
		if got := botWorkspaceRel(tc.in); got != tc.want {
			t.Fatalf("botWorkspaceRel(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestMemoryRelUsesNormalizedBotID(t *testing.T) {
	if got := MemoryRel(" b1 "); got != ".autoai/bots/b1/MEMORY.md" {
		t.Fatalf("MemoryRel with spaces = %q", got)
	}
	if got := MemoryRel("b1/../b2"); got != "" {
		t.Fatalf("MemoryRel with traversal must be empty, got %q", got)
	}
}

func TestBotIDFromMemoryPathWindowsSeparators(t *testing.T) {
	if got := BotIDFromMemoryPath(`C:\workspace\.autoai\bots\b9\MEMORY.md`); got != "b9" {
		t.Fatalf("windows path = %q", got)
	}
	if got := BotIDFromMemoryPath("/home/dev/.autoai/bots/"); got != "" {
		t.Fatalf("directory-only path must be empty, got %q", got)
	}
}
