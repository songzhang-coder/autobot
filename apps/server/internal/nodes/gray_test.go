package nodes

import (
	"strconv"
	"testing"
)

// M5.6 / S8：灰度路由判定（host 开关 + 白名单 + 稳定分桶）。
func TestGrayRouting(t *testing.T) {
	resetGray := func(t *testing.T) {
		t.Setenv("WS_BOT_HOST", "")
		t.Setenv(GrayPercentEnv, "")
		t.Setenv(GrayBotsEnv, "")
		t.Setenv(GrayUsersEnv, "")
	}

	t.Run("默认 gateway 时百分比与白名单都不生效", func(t *testing.T) {
		resetGray(t)
		t.Setenv(GrayPercentEnv, "100")
		t.Setenv(GrayBotsEnv, "bot-a")
		if ShouldRouteToRuntime("bot-a", "user-a") {
			t.Fatal("host=gateway 不应路由到 runtime")
		}
	})

	t.Run("runtime + 百分比 0 不命中", func(t *testing.T) {
		resetGray(t)
		t.Setenv("WS_BOT_HOST", "runtime")
		t.Setenv(GrayPercentEnv, "0")
		if ShouldRouteToRuntime("bot-a", "user-a") {
			t.Fatal("percent=0 不应命中")
		}
	})

	t.Run("runtime + 百分比 100 全量", func(t *testing.T) {
		resetGray(t)
		t.Setenv("WS_BOT_HOST", "runtime")
		t.Setenv(GrayPercentEnv, "100")
		for _, bot := range []string{"bot-a", "bot-b", "bot-c"} {
			if !ShouldRouteToRuntime(bot, "u") {
				t.Fatalf("percent=100 未命中 %s", bot)
			}
		}
	})

	t.Run("bot 白名单优先于百分比", func(t *testing.T) {
		resetGray(t)
		t.Setenv("WS_BOT_HOST", "runtime")
		t.Setenv(GrayPercentEnv, "0")
		t.Setenv(GrayBotsEnv, " bot-a , bot-b ")
		if !ShouldRouteToRuntime("bot-a", "") || !ShouldRouteToRuntime("bot-b", "u") {
			t.Fatal("WS_V2_GRAY_BOTS 白名单未生效")
		}
		if ShouldRouteToRuntime("bot-c", "u") {
			t.Fatal("非白名单 bot 不应命中")
		}
	})

	t.Run("用户白名单只按 userID", func(t *testing.T) {
		resetGray(t)
		t.Setenv("WS_BOT_HOST", "runtime")
		t.Setenv(GrayPercentEnv, "0")
		t.Setenv(GrayUsersEnv, "user-vip")
		if !ShouldRouteToRuntime("bot-z", "user-vip") {
			t.Fatal("WS_V2_GRAY_USERS 白名单未生效")
		}
		if ShouldRouteToRuntime("bot-z", "user-other") {
			t.Fatal("非白名单用户不应命中")
		}
		if ShouldRouteToRuntime("", "user-vip") {
			t.Fatal("无 botId 不应命中")
		}
	})

	t.Run("稳定分桶边界", func(t *testing.T) {
		resetGray(t)
		t.Setenv("WS_BOT_HOST", "runtime")
		const bot = "bot-bucket"
		bucket := BotBucket(bot)
		if bucket < 0 || bucket > 99 {
			t.Fatalf("bucket = %d", bucket)
		}
		t.Setenv(GrayPercentEnv, strconv.Itoa(bucket))
		if ShouldRouteToRuntime(bot, "") {
			t.Fatalf("bucket=%d 不应命中 percent=%d", bucket, bucket)
		}
		t.Setenv(GrayPercentEnv, strconv.Itoa(bucket+1))
		if !ShouldRouteToRuntime(bot, "") {
			t.Fatalf("bucket=%d 应命中 percent=%d", bucket, bucket+1)
		}
		// 同一 bot 多次调用结果稳定。
		for i := 0; i < 5; i++ {
			if !ShouldRouteToRuntime(bot, "") {
				t.Fatal("分桶结果不稳定")
			}
		}
	})

	t.Run("非法百分比回退", func(t *testing.T) {
		resetGray(t)
		t.Setenv("WS_BOT_HOST", "runtime")
		t.Setenv(GrayPercentEnv, "abc")
		if ShouldRouteToRuntime("bot-a", "") {
			t.Fatal("非法百分比应按 0 处理")
		}
		t.Setenv(GrayPercentEnv, "150")
		if !ShouldRouteToRuntime("bot-a", "") {
			t.Fatal(">100 应按 100 处理")
		}
		t.Setenv(GrayPercentEnv, "-5")
		if ShouldRouteToRuntime("bot-a", "") {
			t.Fatal("<0 应按 0 处理")
		}
	})
}
