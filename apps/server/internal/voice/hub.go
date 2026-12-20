// Package voice 提供会话级全双工语音媒体面：客户端 /ws/voice ↔ 上游 STS/级联。
package voice

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"autoai/agent/internal/kernel"

	"github.com/gorilla/websocket"
)

// SessionHooks 平台回调：读会话 LLM_*（Realtime）、拼人设、推 v4 控制事件、交接进 Bot 回合。
type SessionHooks interface {
	SessionOwner(sessionID string) (userID string, ok bool)
	VoiceEnv(ctx context.Context, userID, sessionID string) (map[string]string, error)
	VoiceInstructions(ctx context.Context, userID, sessionID string) string
	PushVoiceEvent(sessionID, userID, typ string, data map[string]any)
	// IngestHandoff 以 voice_handoff Beat 开独立回合（忙则等闲，不 Steer）；返回 runID。
	IngestHandoff(ctx context.Context, sessionID, text string) (runID string, err error)
}

// LiveAudio 活会话占用这条会话的麦克风，不再另开 ask_bot 上游。
type LiveAudio struct {
	Write  func(pcm []byte)
	Commit func()
	Barge  func()
}

// Hub 按 sessionId 维护 VoiceBridge。
type Hub struct {
	hooks     SessionHooks
	mu        sync.Mutex
	byID      map[string]*Bridge
	liveAudio map[string]*LiveAudio
}

// NewHub 创建语音中枢。
func NewHub(hooks SessionHooks) *Hub {
	return &Hub{hooks: hooks, byID: map[string]*Bridge{}}
}

// AttachClient 把已鉴权的客户端 WS 挂到会话 VoiceBridge。
func (h *Hub) AttachClient(ctx context.Context, sessionID, userID string, conn *websocket.Conn) error {
	sessionID = strings.TrimSpace(sessionID)
	userID = strings.TrimSpace(userID)
	if sessionID == "" || userID == "" || conn == nil {
		return errors.New("sessionId, userId and conn required")
	}
	if owner, ok := h.hooks.SessionOwner(sessionID); ok && owner != "" && owner != userID {
		return errors.New("session not owned by user")
	}
	env, err := h.hooks.VoiceEnv(ctx, userID, sessionID)
	if err != nil {
		return err
	}
	cfg, err := ConfigFromEnv(env)
	if err != nil {
		return err
	}

	h.mu.Lock()
	br := h.byID[sessionID]
	if br != nil && br.isClosed() {
		delete(h.byID, sessionID)
		br = nil
	}
	if br == nil {
		br = newBridge(h, sessionID, userID, cfg, h.hooks)
		h.byID[sessionID] = br
	} else {
		br.updateConfig(cfg)
	}
	h.mu.Unlock()

	return br.serveClient(ctx, conn)
}

// CloseSession 结束会话上的语音桥。
func (h *Hub) CloseSession(sessionID string) {
	h.mu.Lock()
	br := h.byID[sessionID]
	delete(h.byID, sessionID)
	h.mu.Unlock()
	if br != nil {
		br.close()
	}
}

// SetLiveAudio 把该会话的麦克风转到活会话。已有语音上游先关掉，避免占住唯一的 duplex 名额。
func (h *Hub) SetLiveAudio(sessionID string, tap *LiveAudio) {
	if h == nil {
		return
	}
	sessionID = strings.TrimSpace(sessionID)
	h.mu.Lock()
	if h.liveAudio == nil {
		h.liveAudio = map[string]*LiveAudio{}
	}
	if tap == nil {
		delete(h.liveAudio, sessionID)
	} else {
		h.liveAudio[sessionID] = tap
	}
	br := h.byID[sessionID]
	h.mu.Unlock()
	if br == nil {
		return
	}
	br.setLiveAudio(tap)
	if tap != nil {
		br.suspendUpstream()
	}
}

// ClearLiveAudio 交还麦克风。仍有客户端时重新打开原来的语音上游。
func (h *Hub) ClearLiveAudio(ctx context.Context, sessionID string) {
	if h == nil {
		return
	}
	sessionID = strings.TrimSpace(sessionID)
	h.mu.Lock()
	delete(h.liveAudio, sessionID)
	br := h.byID[sessionID]
	h.mu.Unlock()
	if br == nil {
		return
	}
	br.setLiveAudio(nil)
	if br.hasClients() {
		_ = br.ensureUpstream(ctx, br.cfgCopy())
	}
}

// BroadcastBinary 把上游音频推给该会话的语音客户端。
func (h *Hub) BroadcastBinary(sessionID string, chunk []byte) {
	if h == nil || len(chunk) == 0 {
		return
	}
	h.mu.Lock()
	br := h.byID[strings.TrimSpace(sessionID)]
	h.mu.Unlock()
	if br != nil {
		br.broadcastBinary(chunk)
	}
}

func (h *Hub) dropBridge(sessionID string, br *Bridge) {
	if h == nil || br == nil {
		return
	}
	h.mu.Lock()
	if h.byID[sessionID] == br {
		delete(h.byID, sessionID)
	}
	h.mu.Unlock()
}

// Config 上游语音推理配置（来自主 bot 会话 LLM_*；Realtime 协议）。
type Config struct {
	ProviderID   string
	Protocol     string
	BaseURL      string
	Model        string
	APIKey       string
	InputCodec   string
	OutputCodec  string
	Voice        string
	Instructions string
	// Tools 为空时上游仍声明 ask_bot。活会话传入桌面动作工具。
	Tools []map[string]any
	// HoldResponse 让 server_vad 只切段，不自动 response.create。活会话先送最新画面再开回合。
	HoldResponse bool
}

// IsRealtimeProtocol 主 bot 协议是否可开通话 / 快速模式 Realtime。
func IsRealtimeProtocol(protocol string) bool {
	return kernel.IsRealtimeModelProtocol(protocol)
}

// ConfigFromEnv 从会话 LLM_* 解析通话上游（与 LLM Switch 主模型同一套）。
func ConfigFromEnv(env map[string]string) (Config, error) {
	if env == nil {
		env = map[string]string{}
	}
	protocol := strings.TrimSpace(env[kernel.KeyModelProtocol])
	cfg := Config{
		ProviderID:  strings.TrimSpace(env[kernel.KeyModelProviderID]),
		Protocol:    protocol,
		BaseURL:     strings.TrimSpace(env[kernel.KeyModelBaseURL]),
		Model:       strings.TrimSpace(env[kernel.KeyModel]),
		APIKey:      strings.TrimSpace(env[kernel.KeyModelAPIKey]),
		InputCodec:  "pcm16@16k",
		OutputCodec: "pcm16@24k",
	}
	if !IsRealtimeProtocol(cfg.Protocol) {
		return cfg, errors.New("主 bot 需为 Realtime 协议：当前主 bot 模型（助手设置的「主 bot 模型」，未选择时为网关默认模型 LLM_*）不是 Realtime 协议")
	}
	if cfg.BaseURL == "" {
		return cfg, errors.New("LLM_BASE_URL 为空：当前主 bot 模型（助手设置的「主 bot 模型」，未选择时为网关默认模型 LLM_*）没有填 Realtime 的 wss 地址")
	}
	return cfg, nil
}

// ServeHTTPUpgrade 供网关把 HTTP 升级为语音 WS 后交给 Hub（测试辅助）。
func ServeHTTPUpgrade(w http.ResponseWriter, r *http.Request, upgrader websocket.Upgrader, hub *Hub, sessionID, userID string) error {
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return err
	}
	if err := hub.AttachClient(r.Context(), sessionID, userID, conn); err != nil {
		_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.ClosePolicyViolation, err.Error()), time.Now().Add(time.Second))
		_ = conn.Close()
		return fmt.Errorf("attach: %w", err)
	}
	return nil
}
