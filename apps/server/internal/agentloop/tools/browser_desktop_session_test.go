package tools

import "testing"

func TestNormalizeBrowserSessionID(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"", "_anon"},
		{"   ", "_anon"},
		{" s1 ", "s1"},
		{"_anon", "_anon"},
	} {
		if got := normalizeBrowserSessionID(tc.in); got != tc.want {
			t.Fatalf("normalizeBrowserSessionID(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestBrowserSessionPrefix(t *testing.T) {
	if got := browserSessionPrefix(" s1 "); got != "s1\x00" {
		t.Fatalf("browserSessionPrefix(s1) = %q", got)
	}
	if got := browserSessionPrefix("  "); got != "_anon\x00" {
		t.Fatalf("browserSessionPrefix(blank) = %q", got)
	}
	if got := browserSessionKey(" s1 ", " rt-a "); got != "s1\x00rt-a" {
		t.Fatalf("browserSessionKey = %q", got)
	}
}
