package desktop

import (
	"strings"
	"testing"
)

func TestPTYFailureTextChineseAndNextStep(t *testing.T) {
	cases := []struct {
		kind string
		want string
	}{
		{"method", "请求方法"},
		{"unauthorized", "登录"},
		{"no_runtime", "终端服务"},
		{"not_found", "终端会话"},
		{"ws_no_runtime", "终端服务"},
		{"ws_unauthorized", "登录"},
		{"ws_not_found", "终端会话"},
	}
	for _, tc := range cases {
		got := PTYFailureText(tc.kind)
		if got == "" {
			t.Fatalf("PTYFailureText(%q) returned empty string", tc.kind)
		}
		if !strings.Contains(got, tc.want) {
			t.Errorf("PTYFailureText(%q) = %q, want substring %q", tc.kind, got, tc.want)
		}
		if !strings.Contains(got, "请") {
			t.Errorf("PTYFailureText(%q) = %q, missing next-step guidance（请…）", tc.kind, got)
		}
	}
}
