package store

import "testing"

// P80-B：会话标题存储拆分后的纯规则单测（不依赖数据库）。
func TestSessionAITitleInput(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{name: "trim", in: "  我的会话  ", want: "我的会话"},
		{name: "empty", in: "", want: ""},
		{name: "blank", in: "   ", want: ""},
		{name: "invalid utf8 dropped", in: "标题\xff", want: "标题"},
		{name: "keep inner spaces", in: " 第一 第二 ", want: "第一 第二"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := sessionAITitleInput(tc.in); got != tc.want {
				t.Fatalf("sessionAITitleInput(%q)=%q want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestSessionTitleOverwriteAllowed(t *testing.T) {
	cases := []struct {
		name          string
		currentTitle  string
		currentSource string
		nextSource    string
		want          bool
	}{
		{name: "empty title allowed", currentTitle: "", currentSource: TitleSourceAI, nextSource: TitleSourceAI, want: true},
		{name: "blank title allowed", currentTitle: "   ", currentSource: TitleSourceAI, nextSource: TitleSourceAI, want: true},
		{name: "dirty draft repairable", currentTitle: "1. **分析请求：** 输", currentSource: TitleSourceAI, nextSource: TitleSourceFallback, want: true},
		{name: "user title never overwritten", currentTitle: "用户标题", currentSource: TitleSourceUser, nextSource: TitleSourceAI, want: false},
		{name: "fallback upgraded by ai", currentTitle: "第一条提问", currentSource: TitleSourceFallback, nextSource: TitleSourceAI, want: true},
		{name: "fallback kept when next is fallback", currentTitle: "第一条提问", currentSource: TitleSourceFallback, nextSource: TitleSourceFallback, want: false},
		{name: "good ai title stays stable", currentTitle: "正式标题", currentSource: TitleSourceAI, nextSource: TitleSourceAI, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := sessionTitleOverwriteAllowed(tc.currentTitle, tc.currentSource, tc.nextSource); got != tc.want {
				t.Fatalf("sessionTitleOverwriteAllowed(%q,%q,%q)=%v want %v", tc.currentTitle, tc.currentSource, tc.nextSource, got, tc.want)
			}
		})
	}
}
