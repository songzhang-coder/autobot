package voice

import "testing"

// P67-B：把 Bridge 的客户端控制帧类型归一化抽成纯函数，避免 handleClientControl 里
// 的 switch 同时携带两套别名与 TrimSpace 逻辑，后续新增控制帧时漏改一处。
func TestNormalizeVoiceControlType(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"voice.barge_in", "barge_in"},
		{"  barge_in  ", "barge_in"},
		{"voice.commit", "commit"},
		{"commit", "commit"},
		{"voice.close", "close"},
		{"close", "close"},
		{"voice.unknown", ""},
		{"", ""},
	}
	for _, tc := range cases {
		if got := normalizeVoiceControlType(tc.in); got != tc.want {
			t.Fatalf("normalizeVoiceControlType(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
