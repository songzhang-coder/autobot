package voice

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
)

// Upstream 上游语音推理适配器。
type Upstream interface {
	WriteAudio(pcm []byte)
	Commit()
	BargeIn()
	SpeakText(text string)
	UpdateInstructions(instructions string)
	SubmitToolOutput(callID, output string)
	// CompleteAskBot 把慢机结论当 ask_bot 工具结果回灌；callID 空则补一条 function_call。
	CompleteAskBot(callID, request, output string)
	Close()
}

// UpstreamCallbacks 上游事件回调。
type UpstreamCallbacks struct {
	OnAudio      func(chunk []byte)
	OnTranscript func(role, text string, final bool)
	OnToolCall   func(callID, name, arguments string)
	OnError      func(err error)
	// OnResponseDone 一轮 response 结束。status 为 completed / cancelled 等。
	OnResponseDone func(status string)
	// OnResponseStarted 上游已经有一轮 response 在进行。
	OnResponseStarted func()
	// OnImageItem 服务端确认收到一张 input_image 后的 item id。
	OnImageItem func(id string)
	// OnAudioCommitted 上游已经提交一段语音。活会话据此把最新画面放进下一轮。
	OnAudioCommitted func()
}

// ImageSession 在语音上游上追加静图与桌面工具结果。语音通话不使用这些方法。
type ImageSession interface {
	Upstream
	WriteImage(jpeg []byte) error
	WriteText(text string) error
	CreateResponse() error
	CommitAudio() error
	SubmitToolResult(callID, output string) error
	DeleteItem(id string) error
}

// ErrDuplexBusy 是上游拒绝第二路通话。旧连接关掉后，名额要等它退出才空出来。
var ErrDuplexBusy = errors.New("语音通道已被占用（上游仅允许 1 路通话），请先挂断其它通话后重试")

const (
	// 与快模式 realtimeDriver.dial 同一预算：挂断后按间隔重拨，直到名额放开。
	duplexBusyBudget = 40 * time.Second
	duplexBusyGap    = 500 * time.Millisecond
)

// OpenUpstream 按协议打开上游。realtime-sts / openai-realtime / xai-realtime 走 Realtime WS；
// stt-tts 当前复用同一 Realtime 形态（端点自行解释），无 baseUrl 时失败。
// 名额仍被上一路占用时，在 duplexBusyBudget 内按间隔重拨。
func OpenUpstream(ctx context.Context, cfg Config, cb UpstreamCallbacks) (Upstream, error) {
	protocol := strings.ToLower(strings.TrimSpace(cfg.Protocol))
	switch protocol {
	case "realtime-sts", "openai-realtime", "xai-realtime", "stt-tts", "":
		return retryWhileDuplexBusy(ctx, duplexBusyBudget, duplexBusyGap, func() (Upstream, error) {
			return openRealtimeUpstream(ctx, cfg, cb)
		})
	default:
		return nil, fmt.Errorf("unsupported realtime protocol %q", cfg.Protocol)
	}
}

// retryWhileDuplexBusy 在唯一 duplex 名额还被上一路占用时重拨。其它错误原样返回。
func retryWhileDuplexBusy[T any](ctx context.Context, budget, gap time.Duration, dial func() (T, error)) (T, error) {
	var zero T
	deadline := time.Now().Add(budget)
	announced := false
	for {
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		got, err := dial()
		if err == nil || !errors.Is(err, ErrDuplexBusy) {
			return got, err
		}
		if !announced {
			announced = true
			slog.Info("realtime duplex busy, waiting for the previous call to release")
		}
		if !time.Now().Before(deadline) {
			return zero, err
		}
		timer := time.NewTimer(gap)
		select {
		case <-ctx.Done():
			timer.Stop()
			return zero, ctx.Err()
		case <-timer.C:
		}
	}
}

type realtimeUpstream struct {
	conn *websocket.Conn
	cb   UpstreamCallbacks
	mu   sync.Mutex
	done chan struct{}
	// pendingArgs 聚合 response.function_call_arguments.delta。
	pendingArgs map[string]*toolCallDraft
	// emittedCalls 避免 arguments.done 与 output_item.done 双发。
	emittedCalls map[string]struct{}
	// openCalls 已交给 Host、尚未 CompleteAskBot 的 call（含 name/args，取消后可重建）。
	openCalls map[string]toolCallDraftSnapshot
	// cancelledCalls barge-in / response.cancel 后失效的 call_id。
	cancelledCalls map[string]struct{}
}

type toolCallDraft struct {
	name string
	args strings.Builder
}

type toolCallDraftSnapshot struct {
	name string
	args string
}

func openRealtimeUpstream(ctx context.Context, cfg Config, cb UpstreamCallbacks) (*realtimeUpstream, error) {
	dialURL, err := realtimeDialURL(cfg.BaseURL, cfg.Model)
	if err != nil {
		return nil, err
	}
	header := http.Header{}
	header.Set("OpenAI-Beta", "realtime=v1")
	if cfg.APIKey != "" {
		header.Set("Authorization", "Bearer "+cfg.APIKey)
	}
	dialer := websocket.Dialer{
		HandshakeTimeout: 15 * time.Second,
		TLSClientConfig:  &tls.Config{InsecureSkipVerify: true}, //nolint:gosec
	}
	conn, _, err := dialer.DialContext(ctx, dialURL, header)
	if err != nil {
		return nil, fmt.Errorf("dial voice upstream: %w", err)
	}

	// 握手同步完成：先吃 session.created / capacity 错误，再 session.update，失败不占死连接。
	if err := awaitRealtimeEvent(conn, 8*time.Second, "session.created"); err != nil {
		closeRealtimeSocket(conn)
		return nil, err
	}

	inRate := codecSampleRate(cfg.InputCodec, 16000)
	outRate := codecSampleRate(cfg.OutputCodec, 24000)
	sess := map[string]any{
		"modalities":          []string{"text", "audio"},
		"input_audio_format":  codecFormat(cfg.InputCodec),
		"output_audio_format": codecFormat(cfg.OutputCodec),
		"turn_detection":      turnDetection(cfg),
		"tools":               realtimeToolsPayload(cfg),
		"tool_choice":         "auto",
		"audio": map[string]any{
			"input": map[string]any{
				"format": map[string]any{
					"type": "audio/pcm",
					"rate": inRate,
				},
				"sample_rate_hz": inRate,
			},
			"output": map[string]any{
				"format": map[string]any{
					"type": "audio/pcm",
					"rate": outRate,
				},
			},
		},
	}
	if voice := strings.TrimSpace(cfg.Voice); voice != "" {
		sess["voice"] = voice
	}
	if model := strings.TrimSpace(cfg.Model); model != "" {
		sess["model"] = model
	}
	if instructions := strings.TrimSpace(cfg.Instructions); instructions != "" {
		sess["instructions"] = instructions
	}
	_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if err := conn.WriteJSON(map[string]any{"type": "session.update", "session": sess}); err != nil {
		closeRealtimeSocket(conn)
		return nil, fmt.Errorf("session.update: %w", err)
	}
	if err := awaitRealtimeEvent(conn, 8*time.Second, "session.updated"); err != nil {
		closeRealtimeSocket(conn)
		return nil, err
	}
	_ = conn.SetReadDeadline(time.Time{})
	_ = conn.SetWriteDeadline(time.Time{})

	up := &realtimeUpstream{
		conn:           conn,
		cb:             cb,
		done:           make(chan struct{}),
		pendingArgs:    map[string]*toolCallDraft{},
		emittedCalls:   map[string]struct{}{},
		openCalls:      map[string]toolCallDraftSnapshot{},
		cancelledCalls: map[string]struct{}{},
	}
	go up.readLoop()
	return up, nil
}

// awaitRealtimeEvent 同步读上游事件，直到拿到 want 或 error。
func awaitRealtimeEvent(conn *websocket.Conn, timeout time.Duration, want string) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		_ = conn.SetReadDeadline(deadline)
		_, payload, err := conn.ReadMessage()
		if err != nil {
			return fmt.Errorf("等待 %s: %w", want, err)
		}
		var msg map[string]any
		if err := json.Unmarshal(payload, &msg); err != nil {
			continue
		}
		typ, _ := msg["type"].(string)
		switch typ {
		case "error":
			return formatUpstreamError(msg["error"])
		case want:
			return nil
		default:
			// session.created 前偶发其它事件：继续等。
		}
	}
	return fmt.Errorf("等待 %s 超时", want)
}

func (u *realtimeUpstream) WriteAudio(pcm []byte) {
	if len(pcm) == 0 {
		return
	}
	msg := map[string]any{
		"type":  "input_audio_buffer.append",
		"audio": base64.StdEncoding.EncodeToString(pcm),
	}
	_ = u.writeJSON(msg)
}

func (u *realtimeUpstream) CommitAudio() error {
	return u.writeJSON(map[string]any{"type": "input_audio_buffer.commit"})
}

func (u *realtimeUpstream) Commit() {
	_ = u.CommitAudio()
	_ = u.CreateResponse()
}

func (u *realtimeUpstream) CreateResponse() error {
	return u.writeJSON(map[string]any{"type": "response.create"})
}

func (u *realtimeUpstream) WriteText(text string) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	return u.writeJSON(map[string]any{
		"type": "conversation.item.create",
		"item": map[string]any{
			"type": "message",
			"role": "user",
			"content": []map[string]any{{
				"type": "input_text",
				"text": text,
			}},
		},
	})
}

func (u *realtimeUpstream) WriteImage(jpeg []byte) error {
	if len(jpeg) == 0 {
		return errors.New("empty image")
	}
	return u.writeJSON(map[string]any{
		"type": "conversation.item.create",
		"item": map[string]any{
			"type": "message",
			"role": "user",
			"content": []map[string]any{{
				"type":      "input_image",
				"image_url": "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(jpeg),
			}},
		},
	})
}

func (u *realtimeUpstream) DeleteItem(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil
	}
	return u.writeJSON(map[string]any{"type": "conversation.item.delete", "item_id": id})
}

func (u *realtimeUpstream) BargeIn() {
	u.mu.Lock()
	if u.cancelledCalls == nil {
		u.cancelledCalls = map[string]struct{}{}
	}
	for id := range u.openCalls {
		u.cancelledCalls[id] = struct{}{}
	}
	u.mu.Unlock()
	_ = u.writeJSON(map[string]any{"type": "response.cancel"})
	_ = u.writeJSON(map[string]any{"type": "input_audio_buffer.clear"})
}

// SpeakText 让上游用口语播报一段文字（Bot 交接结果）。
func (u *realtimeUpstream) SpeakText(text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	prompt := "请用口语简短播报以下内容，不要额外发挥：\n" + text
	_ = u.writeJSON(map[string]any{
		"type": "conversation.item.create",
		"item": map[string]any{
			"type": "message",
			"role": "user",
			"content": []map[string]any{{
				"type": "input_text",
				"text": prompt,
			}},
		},
	})
	_ = u.writeJSON(map[string]any{"type": "response.create"})
}

// UpdateInstructions 通话中更新人设/交接摘要。
func (u *realtimeUpstream) UpdateInstructions(instructions string) {
	instructions = strings.TrimSpace(instructions)
	if instructions == "" {
		return
	}
	_ = u.writeJSON(map[string]any{
		"type": "session.update",
		"session": map[string]any{
			"instructions": instructions,
		},
	})
}

// SubmitToolResult 回写 function_call_output，不另开 response。
func (u *realtimeUpstream) SubmitToolResult(callID, output string) error {
	callID = strings.TrimSpace(callID)
	output = strings.TrimSpace(output)
	if callID == "" {
		return errors.New("empty call id")
	}
	if output == "" {
		output = "(empty)"
	}
	u.mu.Lock()
	cancelled := false
	if u.cancelledCalls != nil {
		_, cancelled = u.cancelledCalls[callID]
	}
	draft, hasDraft := u.openCalls[callID]
	u.mu.Unlock()
	if cancelled {
		u.writeFunctionCall(callID, draftOrAskBot(draft, hasDraft, ""))
	}
	err := u.writeJSON(map[string]any{
		"type": "conversation.item.create",
		"item": map[string]any{
			"type":    "function_call_output",
			"call_id": callID,
			"output":  output,
		},
	})
	u.mu.Lock()
	delete(u.openCalls, callID)
	delete(u.cancelledCalls, callID)
	u.mu.Unlock()
	return err
}

// SubmitToolOutput 回写 function_call_output 并触发下一轮口语。
func (u *realtimeUpstream) SubmitToolOutput(callID, output string) {
	_ = u.SubmitToolResult(callID, output)
	_ = u.CreateResponse()
}

func draftOrAskBot(draft toolCallDraftSnapshot, ok bool, request string) toolCallDraftSnapshot {
	if ok && strings.TrimSpace(draft.name) != "" {
		if strings.TrimSpace(draft.args) == "" {
			draft.args = "{}"
		}
		return draft
	}
	args, _ := json.Marshal(map[string]string{"request": request})
	if len(args) == 0 {
		args = []byte(`{"request":""}`)
	}
	return toolCallDraftSnapshot{name: AskBotToolName, args: string(args)}
}

func (u *realtimeUpstream) writeFunctionCall(callID string, draft toolCallDraftSnapshot) {
	callID = strings.TrimSpace(callID)
	if callID == "" {
		return
	}
	if strings.TrimSpace(draft.name) == "" {
		draft.name = AskBotToolName
	}
	if strings.TrimSpace(draft.args) == "" {
		draft.args = "{}"
	}
	_ = u.writeJSON(map[string]any{
		"type": "conversation.item.create",
		"item": map[string]any{
			"type":      "function_call",
			"call_id":   callID,
			"name":      draft.name,
			"arguments": draft.args,
		},
	})
}

// CompleteAskBot 快慢机回灌：结论走 ask_bot 工具结果，由快机自己组织说法。
func (u *realtimeUpstream) CompleteAskBot(callID, request, output string) {
	callID = strings.TrimSpace(callID)
	request = strings.TrimSpace(request)
	output = strings.TrimSpace(output)
	if output == "" {
		output = "(empty)"
	}
	u.mu.Lock()
	cancelled := false
	if callID != "" && u.cancelledCalls != nil {
		_, cancelled = u.cancelledCalls[callID]
	}
	draft, hasDraft := toolCallDraftSnapshot{}, false
	if callID != "" {
		draft, hasDraft = u.openCalls[callID]
	}
	u.mu.Unlock()
	if callID == "" || cancelled {
		if callID == "" {
			callID = "ask_" + strings.ReplaceAll(uuid.NewString(), "-", "")
		}
		snap := draftOrAskBot(draft, hasDraft, request)
		u.writeFunctionCall(callID, snap)
		u.mu.Lock()
		delete(u.cancelledCalls, callID)
		u.mu.Unlock()
	}
	u.SubmitToolOutput(callID, output)
}

func (u *realtimeUpstream) Close() {
	u.mu.Lock()
	select {
	case <-u.done:
	default:
		close(u.done)
	}
	conn := u.conn
	u.conn = nil
	u.mu.Unlock()
	if conn != nil {
		closeRealtimeSocket(conn)
	}
}
