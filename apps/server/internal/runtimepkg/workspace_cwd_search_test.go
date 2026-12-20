package runtimepkg

import "testing"

// P65-B：搜索文件名 glob 的转义/大小写兼容，从 workspace_cwd.go 拆出后单独固定。
func TestFilenameGlobPatternEscapesGlobAndNonASCII(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"a?b", "*[aA]\\?[bB]*"},
		{"[x]", "*\\[[xX]\\]*"},
		{"中文", "*中文*"},
		{"a b", "*[aA] [bB]*"},
	} {
		if got := filenameGlobPattern(tc.in); got != tc.want {
			t.Fatalf("filenameGlobPattern(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
