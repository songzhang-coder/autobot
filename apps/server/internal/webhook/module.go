// Package webhook 提供 O4a（R10）签名 webhook 入口：
// HMAC-SHA256 验签 + 时间戳窗口 + 幂等键 + 重放拒绝 + 每 bot 限流，
// 并把事件转成 `turn.prompt{trigger:"event", eventId}` 下发给该 bot 的 v2 节点。
//
// 安全边界：请求体只接受 UTF-8 JSON；正文上限 64 KiB；错误响应不回显密钥/签名正文；
// 日志不打印密钥、签名与正文。
package webhook

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"autoai/agent/internal/access"
	"autoai/agent/internal/common/app"
	"autoai/agent/internal/common/store"
	"autoai/agent/internal/secretbox"
)

// 默认值：时间戳窗口 300s、每 bot 每分钟 30 次、正文上限 64 KiB。
const (
	DefaultWindowSec   = 300
	DefaultRatePerMin  = 30
	DefaultMaxBody     = 64 * 1024
	HeaderTimestamp    = "X-Autobot-Timestamp"
	HeaderSignature    = "X-Autobot-Signature"
	HeaderIdempotency  = "X-Autobot-Idempotency-Key"
	HeaderEventName    = "X-Autobot-Event"
	defaultSecretBytes = 32
)

// Options 控制模块行为；WS_V2_WEBHOOK=0（默认）时不注册任何路由。
type Options struct {
	Enabled    bool
	WindowSec  int
	RatePerMin int
}

// NodeSender 是向 v2 节点发送一帧的能力（生产实现为 nodes.Hub，测试可注入假实现）。
type NodeSender interface {
	Send(nodeID string, frame []byte) error
}

// HookStore 是 webhook 模块依赖的持久层（生产实现为 *store.Store）。
type HookStore interface {
	GetBot(ctx context.Context, ownerUserID, botID string) (store.Bot, error)
	BotOwnerNodeID(ctx context.Context, botID string) (string, error)
	GetBotEventHook(ctx context.Context, botID string) (store.BotEventHook, error)
	UpsertBotEventHook(ctx context.Context, ownerUserID, botID, secretEnc string, windowSec, ratePerMin int) (store.BotEventHook, error)
	SetBotEventHookEnabled(ctx context.Context, ownerUserID, botID string, enabled bool) (store.BotEventHook, error)
	InsertBotEventDelivery(ctx context.Context, d store.BotEventDelivery) (store.BotEventDelivery, bool, error)
	UpdateBotEventDelivery(ctx context.Context, deliveryID, status, nodeID, lastError string, attempts int) error
	ListPendingBotEventDeliveries(ctx context.Context, botID string, limit int) ([]store.BotEventDelivery, error)
	RecordBotEventReplay(ctx context.Context, botID, fingerprint string, seenAt time.Time) (bool, error)
	PruneBotEventReplays(ctx context.Context, cutoff time.Time) (int64, error)
}

// Module 是 webhook 领域模块。
type Module struct {
	app.BaseModule
	ctx   *app.AppContext
	opts  Options
	store HookStore
	hub   NodeSender
	limit *rateLimiter
	now   func() time.Time
	// seal/open 默认走 secretbox；测试可注入确定性实现（不落真实密钥）。
	seal func(plaintext, aad string) (string, error)
	open func(value, aad string) (string, error)
	// randomSecret 生成明文密钥（测试可注入）。
	randomSecret func() (string, error)
}

// NewModule 构造 webhook 模块；零值选项用默认值。
func NewModule(opts Options) *Module {
	if opts.WindowSec <= 0 {
		opts.WindowSec = DefaultWindowSec
	}
	if opts.WindowSec < 30 {
		opts.WindowSec = 30
	}
	if opts.WindowSec > 3600 {
		opts.WindowSec = 3600
	}
	if opts.RatePerMin <= 0 {
		opts.RatePerMin = DefaultRatePerMin
	}
	return &Module{
		BaseModule:   app.BaseModule{ModuleName: "webhook"},
		opts:         opts,
		now:          func() time.Time { return time.Now().UTC() },
		seal:         secretbox.Seal,
		open:         secretbox.Open,
		randomSecret: newRandomSecret,
	}
}

// Name 实现 app.AppModule。
func (m *Module) Name() string { return "webhook" }

// SetHub 组装期注入节点发送能力（nodes.Hub）。
func (m *Module) SetHub(hub NodeSender) {
	if m == nil {
		return
	}
	m.hub = hub
}

// SetStore 供测试注入假存储。
func (m *Module) SetStore(s HookStore) {
	if m == nil {
		return
	}
	m.store = s
}

// Init 实现 app.AppModule：取 store 并初始化限流器。
func (m *Module) Init(ctx *app.AppContext) error {
	if m == nil {
		return nil
	}
	if ctx == nil || ctx.Store == nil || ctx.Store.DB() == nil {
		return errors.New("webhook module requires store")
	}
	m.ctx = ctx
	if m.store == nil {
		m.store = ctx.Store
	}
	m.limit = newRateLimiter(m.opts.RatePerMin)
	return nil
}

// RegisterRoutes 注册公共入口与 Web 鉴权接口。
func (m *Module) RegisterRoutes(mux *http.ServeMux) error {
	if m == nil || !m.opts.Enabled {
		return nil
	}
	// 公共入口：自带 HMAC 凭据，校验后接受事件（不依赖平台登录态）。
	access.HandlePublic(mux, "/api/v2/webhooks/", m.handleIngest)
	// Web 鉴权：创建/轮转凭据、查看元信息、手动补发、run 控制。
	access.Handle(m.ctx, mux, "/api/v2/webhook-hooks", access.Kinds(access.Web), m.handleHooks)
	access.Handle(m.ctx, mux, "/api/v2/webhook-hooks/", access.Kinds(access.Web), m.handleHookItem)
	access.Handle(m.ctx, mux, "/api/v2/webhook-deliveries/flush", access.Kinds(access.Web), m.handleFlush)
	access.Handle(m.ctx, mux, "/api/v2/wake-controls", access.Kinds(access.Web), m.handleWakeControls)
	return nil
}

// Health 实现 app.AppModule 的健康报告（缺 store/hub 只降级不致命）。
func (m *Module) Health(ctx context.Context) app.ModuleHealth {
	if m == nil {
		return app.ModuleHealth{Name: "webhook", OK: true}
	}
	detail := ""
	ok := true
	if m.store == nil {
		ok = false
		detail = "store missing"
	}
	return app.ModuleHealth{Name: "webhook", OK: ok, Detail: detail}
}

// secretAAD 绑定密文用途与 bot，避免跨 bot 复用。
func secretAAD(botID string) string { return "webhook:" + strings.TrimSpace(botID) }

func newRandomSecret() (string, error) {
	buf := make([]byte, defaultSecretBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return "whsec_" + base64.RawURLEncoding.EncodeToString(buf), nil
}

// signPayload 计算 HMAC-SHA256(timestamp + "." + body)，返回小写 hex。
func signPayload(secret, timestamp, body string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp))
	mac.Write([]byte("."))
	mac.Write([]byte(body))
	return hex.EncodeToString(mac.Sum(nil))
}

// verifySignature 常量时间比较 hex 签名（允许 `sha256=` 前缀）。
func verifySignature(secret, timestamp, body, header string) bool {
	got := strings.TrimSpace(header)
	got = strings.TrimPrefix(got, "sha256=")
	if got == "" {
		return false
	}
	want := signPayload(secret, timestamp, body)
	return hmac.Equal([]byte(strings.ToLower(got)), []byte(want))
}

// fingerprint 是「同一请求重放」的指纹：timestamp + 签名 + 正文。
func fingerprint(timestamp, signature, body string) string {
	sum := sha256.Sum256([]byte(timestamp + "." + signature + "." + body))
	return hex.EncodeToString(sum[:])
}

// rateLimiter 是每 bot 的固定窗口计数器（1 分钟窗口；进程内，重启清零）。
type rateLimiter struct {
	mu     sync.Mutex
	limit  int
	window time.Duration
	seen   map[string]*rateWindow
}

type rateWindow struct {
	start time.Time
	count int
}

func newRateLimiter(limit int) *rateLimiter {
	if limit <= 0 {
		limit = DefaultRatePerMin
	}
	return &rateLimiter{limit: limit, window: time.Minute, seen: map[string]*rateWindow{}}
}

// Allow 记录一次请求；返回是否放行与建议的重试等待。
// perBotLimit 非正数时用模块默认值。
func (l *rateLimiter) Allow(botID string, perBotLimit int, now time.Time) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	limit := l.limit
	if perBotLimit > 0 {
		limit = perBotLimit
	}
	w, ok := l.seen[botID]
	if !ok || now.Sub(w.start) >= l.window {
		l.seen[botID] = &rateWindow{start: now, count: 1}
		return true, 0
	}
	if w.count >= limit {
		retry := l.window - now.Sub(w.start)
		if retry < time.Second {
			retry = time.Second
		}
		return false, retry
	}
	w.count++
	return true, 0
}

// cleanup 清理过期窗口，避免 map 无界增长。
func (l *rateLimiter) cleanup(now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for k, w := range l.seen {
		if now.Sub(w.start) >= 2*l.window {
			delete(l.seen, k)
		}
	}
}
