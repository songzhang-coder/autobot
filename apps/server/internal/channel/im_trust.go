package channel

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 第一方 IM 通道信任链（v2 / R12）。
//
// 口径：
//   - sender / 外部 messageId 只落哈希（sha256 前 32 hex），审计表不存正文；
//   - 未知发送者首次入站返回一次性配对码（只存哈希，TTL 默认 15 分钟，重发即换新）；
//   - owner 用 `POST /api/channel/im/pairing/approve` 批准后进白名单（status=allowed）；
//   - 入站限流按 (bot, sender) 滑窗，超频返回 429 + retryAfterSec；
//   - 同一 (channel, bot, messageId) 幂等，不重复触发 turn。
const (
	// imHashHexLen 是落库哈希的十六进制长度（sha256 前 16 字节）。
	imHashHexLen = 32
	// imPairingCodeLen 是配对码长度（无歧义字母表，避免 0/O、1/I）。
	imPairingCodeLen = 8
	// imPairingAlphabet 是配对码字母表。
	imPairingAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"

	// imDefaultRateLimit 是每 (bot, sender) 每窗口允许的入站条数。
	imDefaultRateLimit = 10
	// imDefaultRateWindow 是限流窗口。
	imDefaultRateWindow = time.Minute
	// imDefaultPairingTTL 是配对码有效期。
	imDefaultPairingTTL = 15 * time.Minute

	// imSenderHashDomain / imMessageHashDomain / imPairingHashDomain 是哈希域分隔，
	// 避免同值在不同用途之间互相命中。
	imSenderHashDomain  = "autoai-im-sender"
	imMessageHashDomain = "autoai-im-message"
	imPairingHashDomain = "autoai-im-pairing"

	// imMaxTextRunes 是单条入站正文上限（字符），超出拒绝，避免超长消息打进 turn。
	imMaxTextRunes = 8000
	// imMaxIDRunes 是 senderId / messageId 等标识上限。
	imMaxIDRunes = 256
)

// IMConfig 是 IM 信任链的运行参数（可被环境变量覆盖，测试可显式注入）。
type IMConfig struct {
	RateLimit  int
	RateWindow time.Duration
	PairingTTL time.Duration
}

// normalizeIMConfig 回退非法值并按环境变量覆盖：
// `WS_IM_RATE_LIMIT=<条数>/<秒>`、`WS_IM_PAIRING_TTL_SEC=<秒>`。
func normalizeIMConfig(cfg IMConfig) IMConfig {
	if cfg.RateLimit <= 0 {
		cfg.RateLimit = imDefaultRateLimit
	}
	if cfg.RateWindow <= 0 {
		cfg.RateWindow = imDefaultRateWindow
	}
	if cfg.PairingTTL <= 0 {
		cfg.PairingTTL = imDefaultPairingTTL
	}
	if raw := strings.TrimSpace(os.Getenv("WS_IM_RATE_LIMIT")); raw != "" {
		parts := strings.SplitN(raw, "/", 2)
		if len(parts) == 2 {
			n, errN := strconv.Atoi(strings.TrimSpace(parts[0]))
			sec, errS := strconv.Atoi(strings.TrimSpace(parts[1]))
			if errN == nil && errS == nil && n > 0 && sec > 0 {
				cfg.RateLimit = n
				cfg.RateWindow = time.Duration(sec) * time.Second
			}
		}
	}
	if raw := strings.TrimSpace(os.Getenv("WS_IM_PAIRING_TTL_SEC")); raw != "" {
		if sec, err := strconv.Atoi(raw); err == nil && sec > 0 {
			cfg.PairingTTL = time.Duration(sec) * time.Second
		}
	}
	return cfg
}

// imSenderHash 返回 senter 的稳定哈希（channel 维度隔离；空 sender 返回空串）。
func imSenderHash(channel, senderID string) string {
	channel = strings.TrimSpace(channel)
	senderID = strings.TrimSpace(senderID)
	if channel == "" || senderID == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(imSenderHashDomain + "\x00" + channel + "\x00" + senderID))
	return hex.EncodeToString(sum[:16])
}

// imMessageHash 返回外部 messageId 的哈希（channel+bot 维度隔离）。
func imMessageHash(channel, botID, messageID string) string {
	channel = strings.TrimSpace(channel)
	botID = strings.TrimSpace(botID)
	messageID = strings.TrimSpace(messageID)
	if channel == "" || botID == "" || messageID == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(imMessageHashDomain + "\x00" + channel + "\x00" + botID + "\x00" + messageID))
	return hex.EncodeToString(sum[:16])
}

// imPairingHash 返回配对码的入库哈希。
func imPairingHash(code string) string {
	code = imNormalizePairingCode(code)
	if code == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(imPairingHashDomain + "\x00" + code))
	return hex.EncodeToString(sum[:16])
}

// imNormalizePairingCode 归一化用户输入的配对码：去空白、转大写。
func imNormalizePairingCode(raw string) string {
	return strings.ToUpper(strings.Join(strings.Fields(raw), ""))
}

// newIMPairingCode 生成一个随机配对码（crypto/rand，无歧义字母表）。
func newIMPairingCode() (string, error) {
	buf := make([]byte, imPairingCodeLen)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	out := make([]byte, imPairingCodeLen)
	for i, b := range buf {
		out[i] = imPairingAlphabet[int(b)%len(imPairingAlphabet)]
	}
	return string(out), nil
}

// imRateLimiter 是 (bot, sender) 维度的滑动窗口限流器（进程内）。
type imRateLimiter struct {
	limit  int
	window time.Duration

	mu   sync.Mutex
	hits map[string][]time.Time
}

func newIMRateLimiter(limit int, window time.Duration) *imRateLimiter {
	if limit <= 0 {
		limit = imDefaultRateLimit
	}
	if window <= 0 {
		window = imDefaultRateWindow
	}
	return &imRateLimiter{limit: limit, window: window, hits: map[string][]time.Time{}}
}

// allow 判定 key 在 now 这一瞬间是否放行；被拒时返回建议的 retryAfter。
func (l *imRateLimiter) allow(key string, now time.Time) (bool, time.Duration) {
	if l == nil {
		return true, 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	cutoff := now.Add(-l.window)
	kept := l.hits[key][:0]
	for _, t := range l.hits[key] {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= l.limit {
		l.hits[key] = kept
		// 最早一条滑出窗口时才能再放行。
		retry := kept[0].Add(l.window).Sub(now)
		if retry < time.Second {
			retry = time.Second
		}
		return false, retry
	}
	kept = append(kept, now)
	l.hits[key] = kept
	return true, 0
}

// imConfig 取当前模块的 IM 配置（首次调用时按环境变量归一化并缓存）。
func (m *IngressModule) imConfig() IMConfig {
	m.imMu.Lock()
	defer m.imMu.Unlock()
	if m.imCfg == nil {
		cfg := normalizeIMConfig(IMConfig{})
		m.imCfg = &cfg
	}
	return *m.imCfg
}

// SetIMConfig 注入 IM 配置（测试与嵌入场景用；非法值回退默认）。
func (m *IngressModule) SetIMConfig(cfg IMConfig) {
	if m == nil {
		return
	}
	cfg = normalizeIMConfig(cfg)
	m.imMu.Lock()
	m.imCfg = &cfg
	m.imLimiter = newIMRateLimiter(cfg.RateLimit, cfg.RateWindow)
	m.imMu.Unlock()
}

// imLimiterFor 取（惰性创建的）限流器。
func (m *IngressModule) imLimiterFor(cfg IMConfig) *imRateLimiter {
	m.imMu.Lock()
	defer m.imMu.Unlock()
	if m.imLimiter == nil || m.imLimiter.limit != cfg.RateLimit || m.imLimiter.window != cfg.RateWindow {
		m.imLimiter = newIMRateLimiter(cfg.RateLimit, cfg.RateWindow)
	}
	return m.imLimiter
}

// imRateKey 是限流键：bot 与 sender 哈希（不含原 sender id）。
func imRateKey(botID, senderHash string) string { return botID + "|" + senderHash }
