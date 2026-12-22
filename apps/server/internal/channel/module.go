package channel

import (
	"context"
	"net/http"
	"sync"

	"autoai/agent/internal/access"
	"autoai/agent/internal/common/app"
	"autoai/agent/internal/kernel"
)

// IngressModule 通用 channel 入站与 listen 守护。
type IngressModule struct {
	app.BaseModule
	ctx           *app.AppContext
	kernel        *kernel.Kernel
	listenStarter ListenStarter

	// 第一方 IM 通道信任链（v2 / R12）：配置与进程内限流器，惰性初始化。
	imMu      sync.Mutex
	imCfg     *IMConfig
	imLimiter *imRateLimiter
}

// NewIngressModule 构造入站模块。
func NewIngressModule(k *kernel.Kernel) *IngressModule {
	return &IngressModule{BaseModule: app.BaseModule{ModuleName: "channel"}, kernel: k}
}

// SetListenStarter 组装期注入长驻 listen 动作启动器。
func (m *IngressModule) SetListenStarter(fn ListenStarter) {
	if m == nil {
		return
	}
	m.listenStarter = fn
}

func (m *IngressModule) Init(ctx *app.AppContext) error {
	m.ctx = ctx
	return nil
}

func (m *IngressModule) RegisterRoutes(mux *http.ServeMux) error {
	access.Handle(m.ctx, mux, "/api/channel/ingress", access.Kinds(access.Web, access.Runner), m.handleIngress)
	// 第一方 IM（Telegram/mock）带信任链的入站与 owner 侧配对/白名单/审计（v2 / R12）。
	access.Handle(m.ctx, mux, "/api/channel/im/inbound", access.Kinds(access.Web, access.Runner), m.handleIMInbound)
	access.Handle(m.ctx, mux, "/api/channel/im/senders", access.Kinds(access.Web), m.handleIMSenders)
	access.Handle(m.ctx, mux, "/api/channel/im/pairing/approve", access.Kinds(access.Web), m.handleIMPairingApprove)
	access.Handle(m.ctx, mux, "/api/channel/im/pairing/revoke", access.Kinds(access.Web), m.handleIMPairingRevoke)
	access.Handle(m.ctx, mux, "/api/channel/im/audit", access.Kinds(access.Web), m.handleIMAudit)
	access.Handle(m.ctx, mux, "/api/sessions/voice/transcribe", access.Kinds(access.Web, access.Runner), m.handleVoiceTranscribe)
	access.Handle(m.ctx, mux, "/api/sessions/voice/turn", access.Kinds(access.Web, access.Runner), m.handleVoiceTurn)
	return nil
}

func (m *IngressModule) Start(ctx context.Context) error {
	go m.runListen(ctx)
	return nil
}
