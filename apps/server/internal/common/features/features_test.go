package features

import "testing"

// M5.6 / S8：WS_BOT_HOST 默认 gateway、非法值回退 gateway。
func TestBotHostSwitch(t *testing.T) {
	cases := []struct {
		name string
		env  string
		want string
	}{
		{"默认未设置", "", BotHostGateway},
		{"显式 gateway", "gateway", BotHostGateway},
		{"显式 runtime", "runtime", BotHostRuntime},
		{"大小写与空白", "  RUNTIME  ", BotHostRuntime},
		{"非法值回退", "runtim", BotHostGateway},
		{"空字符串按默认", "   ", BotHostGateway},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("WS_BOT_HOST", c.env)
			if got := BotHost(); got != c.want {
				t.Fatalf("BotHost() = %q, want %q", got, c.want)
			}
		})
	}
}
