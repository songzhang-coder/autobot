package channel

import (
	"strings"
	"testing"
	"time"
)

// IM 通道信任链的纯函数单测：哈希、配对码、限流窗口。
// 这些断言不依赖 PG，先于实现写就（红），实现后转绿。

func TestIMSenderHashIsStableAndScopedByChannel(t *testing.T) {
	a := imSenderHash("telegram", "user-42")
	b := imSenderHash("telegram", "user-42")
	if a != b {
		t.Fatalf("同 channel+sender 哈希必须稳定：%q != %q", a, b)
	}
	if len(a) != imHashHexLen {
		t.Fatalf("哈希长度 = %d，want %d", len(a), imHashHexLen)
	}
	if strings.Contains(a, "user-42") {
		t.Fatalf("哈希不得包含原 sender id：%q", a)
	}
	if c := imSenderHash("wecom", "user-42"); c == a {
		t.Fatalf("不同 channel 必须得到不同哈希：%q", c)
	}
	if imSenderHash("telegram", "") != "" {
		t.Fatal("空 sender 应返回空哈希，避免把空值当已配对")
	}
}

func TestIMMessageHashScopedByChannelAndBot(t *testing.T) {
	a := imMessageHash("telegram", "bot-1", "msg-1")
	if len(a) != imHashHexLen {
		t.Fatalf("message 哈希长度 = %d", len(a))
	}
	if b := imMessageHash("telegram", "bot-2", "msg-1"); a == b {
		t.Fatal("不同 bot 的同 messageId 应有不同哈希")
	}
	if c := imMessageHash("wecom", "bot-1", "msg-1"); a == c {
		t.Fatal("不同 channel 的同 messageId 应有不同哈希")
	}
	if imMessageHash("telegram", "bot-1", "") != "" {
		t.Fatal("空 messageId 应返回空哈希")
	}
}

func TestIMPairingCodeFormatAndNormalize(t *testing.T) {
	code, err := newIMPairingCode()
	if err != nil {
		t.Fatalf("生成配对码失败：%v", err)
	}
	if len(code) != imPairingCodeLen {
		t.Fatalf("配对码长度 = %d，want %d（%q）", len(code), imPairingCodeLen, code)
	}
	for _, r := range code {
		if !strings.ContainsRune(imPairingAlphabet, r) {
			t.Fatalf("配对码含歧义字符 %q：%q", r, code)
		}
	}
	other, err := newIMPairingCode()
	if err != nil || other == code {
		t.Fatalf("两次生成的配对码不应相同：%q vs %q err=%v", code, other, err)
	}
	// owner 从 IM 里收到小写/带空格的码也能批准。
	messy := "  " + strings.ToLower(code[:3]) + " " + strings.ToLower(code[3:]) + "\n"
	if got := imNormalizePairingCode(messy); got != code {
		t.Fatalf("归一化 = %q，want %q", got, code)
	}
	if imNormalizePairingCode("") != "" {
		t.Fatal("空配对码归一化后仍应为空")
	}
	if imPairingHash(code) == code || strings.Contains(imPairingHash(code), code) {
		t.Fatal("配对码入库必须存哈希，不得含明文")
	}
}

func TestIMRateLimiterSlidingWindow(t *testing.T) {
	lim := newIMRateLimiter(2, time.Minute)
	now := time.Unix(1700000000, 0)
	if ok, _ := lim.allow("bot|sender", now); !ok {
		t.Fatal("窗口内第 1 条应放行")
	}
	if ok, _ := lim.allow("bot|sender", now.Add(time.Second)); !ok {
		t.Fatal("窗口内第 2 条应放行")
	}
	ok, retry := lim.allow("bot|sender", now.Add(2*time.Second))
	if ok {
		t.Fatal("窗口内第 3 条应被限流")
	}
	if retry <= 0 || retry > time.Minute {
		t.Fatalf("retryAfter = %v，应在 (0, 窗口] 内", retry)
	}
	// 另一个 sender 不受影响。
	if ok, _ := lim.allow("bot|other", now.Add(2*time.Second)); !ok {
		t.Fatal("不同 sender 不应被连带限流")
	}
	// 老记录滑出窗口后放行。
	if ok, _ := lim.allow("bot|sender", now.Add(time.Minute+time.Second)); !ok {
		t.Fatal("滑出窗口后应放行")
	}
	// 非法配置回退默认值，不得 panic / 变成 0 条。
	if lim := newIMRateLimiter(0, 0); lim.limit != imDefaultRateLimit || lim.window != imDefaultRateWindow {
		t.Fatalf("非法配置未回退默认：%d/%v", lim.limit, lim.window)
	}
}

func TestIMConfigClampsAndParsesEnv(t *testing.T) {
	cfg := normalizeIMConfig(IMConfig{RateLimit: -1, RateWindow: -time.Second, PairingTTL: 0})
	if cfg.RateLimit != imDefaultRateLimit || cfg.RateWindow != imDefaultRateWindow || cfg.PairingTTL != imDefaultPairingTTL {
		t.Fatalf("非法配置未回退默认：%+v", cfg)
	}
	t.Setenv("WS_IM_RATE_LIMIT", "3/30")
	t.Setenv("WS_IM_PAIRING_TTL_SEC", "120")
	env := normalizeIMConfig(IMConfig{})
	if env.RateLimit != 3 || env.RateWindow != 30*time.Second || env.PairingTTL != 120*time.Second {
		t.Fatalf("环境变量解析 = %+v", env)
	}
	t.Setenv("WS_IM_RATE_LIMIT", "broken")
	if got := normalizeIMConfig(IMConfig{}); got.RateLimit != imDefaultRateLimit {
		t.Fatalf("非法 WS_IM_RATE_LIMIT 未回退默认：%+v", got)
	}
}
