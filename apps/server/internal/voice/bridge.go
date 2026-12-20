package voice

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
)

// Bridge 单会话媒体桥：若干客户端 ↔ 一个上游适配器。
type Bridge struct {
	hub       *Hub
	sessionID string
	userID    string
	hooks     SessionHooks

	mu             sync.Mutex
	cfg            Config
	closed         bool
	clients        map[*websocket.Conn]struct{}
	up             Upstream
	callID         string
	lastUserFinal  string
	activeHandoff  *HandoffJob
	pendingHandoff *pendingHandoff
	baseInstruct   string
	live           *LiveAudio
	upGen          uint64
}

func newBridge(hub *Hub, sessionID, userID string, cfg Config, hooks SessionHooks) *Bridge {
	return &Bridge{
		hub:       hub,
		sessionID: sessionID,
		userID:    userID,
		hooks:     hooks,
		cfg:       cfg,
		clients:   map[*websocket.Conn]struct{}{},
		callID:    uuid.NewString(),
	}
}

func (b *Bridge) isClosed() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.closed
}

func (b *Bridge) updateConfig(cfg Config) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.cfg = cfg
}

func (b *Bridge) serveClient(ctx context.Context, conn *websocket.Conn) error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return errors.New("voice bridge closed")
	}
	first := len(b.clients) == 0
	b.clients[conn] = struct{}{}
	cfg := b.cfg
	b.mu.Unlock()

	defer func() {
		b.mu.Lock()
		delete(b.clients, conn)
		empty := len(b.clients) == 0
		b.mu.Unlock()
		_ = conn.Close()
		if empty {
			b.finish("clients_gone")
		}
	}()

	if first {
		if tap := b.hub.liveTap(b.sessionID); tap != nil {
			b.setLiveAudio(tap)
		}
		if b.liveAudio() == nil {
			if err := b.ensureUpstream(ctx, cfg); err != nil {
				return err
			}
		}
		b.hooks.PushVoiceEvent(b.sessionID, b.userID, TypeSessionStarted, map[string]any{
			"callId":      b.callID,
			"protocol":    cfg.Protocol,
			"model":       cfg.Model,
			"providerId":  cfg.ProviderID,
			"inputCodec":  cfg.InputCodec,
			"outputCodec": cfg.OutputCodec,
		})
	}

	_ = conn.WriteJSON(map[string]any{
		"type": "voice.ready",
		"data": map[string]any{
			"callId":           b.callID,
			"protocol":         cfg.Protocol,
			"inputCodec":       cfg.InputCodec,
			"outputCodec":      cfg.OutputCodec,
			"inputSampleRate":  codecSampleRate(cfg.InputCodec, 16000),
			"outputSampleRate": codecSampleRate(cfg.OutputCodec, 24000),
		},
	})

	for {
		msgType, payload, err := conn.ReadMessage()
		if err != nil {
			return nil
		}
		switch msgType {
		case websocket.BinaryMessage:
			b.forwardInbound(payload)
		case websocket.TextMessage:
			b.handleClientControl(ctx, payload)
		}
	}
}

// normalizeVoiceControlType 把客户端控制帧类型归一化为三种动作，未知返回空串。
func normalizeVoiceControlType(typ string) string {
	switch strings.TrimSpace(typ) {
	case "voice.barge_in", "barge_in":
		return "barge_in"
	case "voice.commit", "commit":
		return "commit"
	case "voice.close", "close":
		return "close"
	}
	return ""
}

func (b *Bridge) handleClientControl(ctx context.Context, payload []byte) {
	var msg map[string]any
	if err := json.Unmarshal(payload, &msg); err != nil {
		return
	}
	typ, _ := msg["type"].(string)
	switch normalizeVoiceControlType(typ) {
	case "barge_in":
		if tap := b.liveAudio(); tap != nil && tap.Barge != nil {
			tap.Barge()
			return
		}
		b.mu.Lock()
		up := b.up
		b.mu.Unlock()
		if up != nil {
			up.BargeIn()
		}
	case "commit":
		if tap := b.liveAudio(); tap != nil && tap.Commit != nil {
			tap.Commit()
			return
		}
		b.mu.Lock()
		up := b.up
		b.mu.Unlock()
		if up != nil {
			up.Commit()
		}
	case "close":
		b.finish("client_close")
	default:
		slog.Debug("voice client control", "type", typ, "sessionId", b.sessionID)
	}
}

func (b *Bridge) forwardInbound(pcm []byte) {
	if tap := b.liveAudio(); tap != nil && tap.Write != nil {
		tap.Write(pcm)
		return
	}
	b.mu.Lock()
	up := b.up
	closed := b.closed
	b.mu.Unlock()
	if closed || up == nil {
		return
	}
	up.WriteAudio(pcm)
}

func (b *Bridge) liveAudio() *LiveAudio {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.live
}

func (b *Bridge) setLiveAudio(tap *LiveAudio) {
	b.mu.Lock()
	b.live = tap
	b.mu.Unlock()
}

func (b *Bridge) hasClients() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.clients) > 0
}

func (b *Bridge) cfgCopy() Config {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cfg
}

func (b *Bridge) suspendUpstream() {
	b.mu.Lock()
	b.upGen++
	up := b.up
	b.up = nil
	b.mu.Unlock()
	if up != nil {
		up.Close()
	}
}

func (h *Hub) liveTap(sessionID string) *LiveAudio {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.liveAudio[sessionID]
}

func (b *Bridge) ensureUpstream(ctx context.Context, cfg Config) error {
	if b.liveAudio() != nil {
		return nil
	}
	b.mu.Lock()
	if b.up != nil {
		b.mu.Unlock()
		return nil
	}
	b.mu.Unlock()

	if b.hooks != nil {
		cfg.Instructions = strings.TrimSpace(b.hooks.VoiceInstructions(ctx, b.userID, b.sessionID))
	}
	b.mu.Lock()
	openGen := b.upGen
	b.mu.Unlock()

	up, err := OpenUpstream(ctx, cfg, UpstreamCallbacks{
		OnAudio: func(chunk []byte) {
			b.broadcastBinary(chunk)
		},
		OnTranscript: func(role, text string, final bool) {
			text = strings.TrimSpace(text)
			if text == "" {
				return
			}
			if final && role == "user" {
				b.mu.Lock()
				b.lastUserFinal = text
				b.mu.Unlock()
			}
			b.hooks.PushVoiceEvent(b.sessionID, b.userID, TypeUtterance, map[string]any{
				"callId": b.callID,
				"role":   role,
				"text":   text,
				"final":  final,
			})
			// 快聊不自动 Ingest；交接由 Omni ask_bot 发起。
		},
		OnToolCall: func(callID, name, arguments string) {
			b.handleUpstreamToolCall(callID, name, arguments)
		},
		OnError: func(err error) {
			b.mu.Lock()
			stale := b.upGen != openGen
			b.mu.Unlock()
			if stale {
				return
			}
			slog.Warn("voice upstream", "sessionId", b.sessionID, "error", err)
			msg := err.Error()
			b.broadcastJSON(map[string]any{
				"type":    "voice.error",
				"message": msg,
			})
			b.finish("upstream_error:" + msg)
		},
	})
	if err != nil {
		return err
	}
	b.mu.Lock()
	closed := b.closed
	taken := b.upGen != openGen || b.live != nil
	if closed || taken {
		b.mu.Unlock()
		up.Close()
		if closed {
			return errors.New("voice bridge closed")
		}
		return nil
	}
	if b.up != nil {
		b.mu.Unlock()
		up.Close()
		return nil
	}
	b.up = up
	b.cfg = cfg
	b.baseInstruct = cfg.Instructions
	b.mu.Unlock()
	return nil
}

func (b *Bridge) handleUpstreamToolCall(callID, name, arguments string) {
	name = strings.TrimSpace(name)
	callID = strings.TrimSpace(callID)
	if !strings.EqualFold(name, AskBotToolName) {
		b.mu.Lock()
		up := b.up
		b.mu.Unlock()
		if up != nil && callID != "" {
			up.SubmitToolOutput(callID, "未知工具: "+name)
		}
		return
	}
	req := parseAskBotRequest(arguments)
	if err := b.requestHandoff(context.Background(), req, HandoffSourceOmniTool, callID); err != nil {
		slog.Warn("voice ask_bot", "sessionId", b.sessionID, "error", err)
	}
}

func parseAskBotRequest(arguments string) string {
	arguments = strings.TrimSpace(arguments)
	if arguments == "" {
		return ""
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(arguments), &obj); err == nil {
		for _, key := range []string{"request", "query", "text", "question"} {
			if s, ok := obj[key].(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	return arguments
}

func (b *Bridge) broadcastBinary(chunk []byte) {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	clients := make([]*websocket.Conn, 0, len(b.clients))
	for c := range b.clients {
		clients = append(clients, c)
	}
	b.mu.Unlock()
	for _, c := range clients {
		_ = c.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if err := c.WriteMessage(websocket.BinaryMessage, chunk); err != nil {
			slog.Debug("voice client write", "error", err)
		}
	}
}

func (b *Bridge) broadcastJSON(payload map[string]any) {
	b.mu.Lock()
	clients := make([]*websocket.Conn, 0, len(b.clients))
	for c := range b.clients {
		clients = append(clients, c)
	}
	b.mu.Unlock()
	for _, c := range clients {
		_ = c.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if err := c.WriteJSON(payload); err != nil {
			slog.Debug("voice client json", "error", err)
		}
	}
}

func (b *Bridge) closeUpstream() {
	b.mu.Lock()
	up := b.up
	b.up = nil
	b.mu.Unlock()
	if up != nil {
		up.Close()
	}
}

// finish 收口通话：关上游与客户端，并从 Hub 摘掉，允许同一 session 再次拨打。
func (b *Bridge) finish(reason string) {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	clients := make([]*websocket.Conn, 0, len(b.clients))
	for c := range b.clients {
		clients = append(clients, c)
	}
	b.clients = map[*websocket.Conn]struct{}{}
	up := b.up
	b.up = nil
	callID := b.callID
	b.mu.Unlock()

	if b.hub != nil {
		b.hub.dropBridge(b.sessionID, b)
	}
	for _, c := range clients {
		_ = c.Close()
	}
	if up != nil {
		up.Close()
	}
	if b.hooks != nil {
		data := map[string]any{"callId": callID, "reason": reason}
		if strings.HasPrefix(reason, "upstream_error:") {
			data["reason"] = "upstream_error"
			data["error"] = strings.TrimPrefix(reason, "upstream_error:")
		}
		b.hooks.PushVoiceEvent(b.sessionID, b.userID, TypeSessionEnded, data)
	}
}

func (b *Bridge) close() {
	b.finish("close")
}
