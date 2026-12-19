package voice

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

// closeRealtimeSocket 先发关闭帧再断开 TCP，让上游把这一路 duplex 名额放出来。
func closeRealtimeSocket(conn *websocket.Conn) {
	if conn == nil {
		return
	}
	_ = conn.WriteControl(
		websocket.CloseMessage,
		websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""),
		time.Now().Add(time.Second),
	)
	_ = conn.Close()
}

func (u *realtimeUpstream) writeJSON(v any) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.conn == nil {
		return errors.New("upstream closed")
	}
	_ = u.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	return u.conn.WriteJSON(v)
}

func (u *realtimeUpstream) readLoop() {
	defer u.Close()
	u.mu.Lock()
	conn := u.conn
	u.mu.Unlock()
	if conn == nil {
		return
	}
	for {
		_, payload, err := conn.ReadMessage()
		if err != nil {
			select {
			case <-u.done:
			default:
				if u.cb.OnError != nil {
					u.cb.OnError(err)
				}
			}
			return
		}
		u.handleEvent(payload)
	}
}

func (u *realtimeUpstream) handleEvent(payload []byte) {
	var msg map[string]any
	if err := json.Unmarshal(payload, &msg); err != nil {
		return
	}
	typ, _ := msg["type"].(string)
	switch typ {
	case "response.audio.delta", "response.output_audio.delta":
		raw, _ := msg["delta"].(string)
		if raw == "" {
			return
		}
		chunk, err := base64.StdEncoding.DecodeString(raw)
		if err != nil || len(chunk) == 0 {
			return
		}
		if u.cb.OnAudio != nil {
			u.cb.OnAudio(chunk)
		}
	case "conversation.item.input_audio_transcription.completed":
		text, _ := msg["transcript"].(string)
		if u.cb.OnTranscript != nil {
			u.cb.OnTranscript("user", text, true)
		}
	case "response.audio_transcript.done", "response.output_audio_transcript.done":
		text, _ := msg["transcript"].(string)
		if u.cb.OnTranscript != nil {
			u.cb.OnTranscript("assistant", text, true)
		}
	case "response.audio_transcript.delta", "response.output_audio_transcript.delta":
		// 流式字只给播报面，不进会话气泡。
	case "response.function_call_arguments.delta":
		u.onFunctionArgsDelta(msg)
	case "response.function_call_arguments.done":
		u.onFunctionArgsDone(msg)
	case "response.output_item.done":
		u.onOutputItemDone(msg)
	case "response.created":
		if u.cb.OnResponseStarted != nil {
			u.cb.OnResponseStarted()
		}
	case "response.done", "response.completed":
		u.onResponseDone(msg)
		if u.cb.OnResponseDone != nil {
			u.cb.OnResponseDone(responseStatus(msg))
		}
	case "input_audio_buffer.committed":
		if u.cb.OnAudioCommitted != nil {
			u.cb.OnAudioCommitted()
		}
	case "conversation.item.added", "conversation.item.created":
		if id, ok := imageItemID(msg); ok && u.cb.OnImageItem != nil {
			u.cb.OnImageItem(id)
		}
	case "error":
		err := formatUpstreamError(msg["error"])
		if isSoftUpstreamError(err) {
			return
		}
		if u.cb.OnError != nil {
			u.cb.OnError(err)
		}
	}
}

func (u *realtimeUpstream) onResponseDone(msg map[string]any) {
	resp, _ := msg["response"].(map[string]any)
	if resp == nil {
		return
	}
	status := strings.ToLower(strings.TrimSpace(fmt.Sprint(resp["status"])))
	if status != "cancelled" && status != "canceled" {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.cancelledCalls == nil {
		u.cancelledCalls = map[string]struct{}{}
	}
	for id := range u.openCalls {
		u.cancelledCalls[id] = struct{}{}
	}
	if outs, ok := resp["output"].([]any); ok {
		for _, raw := range outs {
			item, _ := raw.(map[string]any)
			if item == nil || fmt.Sprint(item["type"]) != "function_call" {
				continue
			}
			callID, _ := item["call_id"].(string)
			if callID == "" {
				callID, _ = item["id"].(string)
			}
			callID = strings.TrimSpace(callID)
			if callID != "" {
				u.cancelledCalls[callID] = struct{}{}
			}
		}
	}
}

func (u *realtimeUpstream) onFunctionArgsDelta(msg map[string]any) {
	callID, _ := msg["call_id"].(string)
	if callID == "" {
		callID, _ = msg["item_id"].(string)
	}
	delta, _ := msg["delta"].(string)
	if callID == "" || delta == "" {
		return
	}
	u.mu.Lock()
	d := u.pendingArgs[callID]
	if d == nil {
		d = &toolCallDraft{}
		u.pendingArgs[callID] = d
	}
	if name, _ := msg["name"].(string); name != "" {
		d.name = name
	}
	d.args.WriteString(delta)
	u.mu.Unlock()
}

func (u *realtimeUpstream) onFunctionArgsDone(msg map[string]any) {
	callID, _ := msg["call_id"].(string)
	if callID == "" {
		callID, _ = msg["item_id"].(string)
	}
	name, _ := msg["name"].(string)
	args, _ := msg["arguments"].(string)
	u.mu.Lock()
	if d := u.pendingArgs[callID]; d != nil {
		if name == "" {
			name = d.name
		}
		if args == "" {
			args = d.args.String()
		}
		delete(u.pendingArgs, callID)
	}
	u.mu.Unlock()
	if name == "" {
		name = AskBotToolName
	}
	u.emitToolCall(callID, name, args)
}

func (u *realtimeUpstream) onOutputItemDone(msg map[string]any) {
	item, _ := msg["item"].(map[string]any)
	if item == nil {
		return
	}
	typ, _ := item["type"].(string)
	if typ != "function_call" {
		return
	}
	callID, _ := item["call_id"].(string)
	if callID == "" {
		callID, _ = item["id"].(string)
	}
	name, _ := item["name"].(string)
	args, _ := item["arguments"].(string)
	if name == "" {
		name = AskBotToolName
	}
	u.emitToolCall(callID, name, args)
}

func (u *realtimeUpstream) emitToolCall(callID, name, args string) {
	callID = strings.TrimSpace(callID)
	if callID == "" || u.cb.OnToolCall == nil {
		return
	}
	u.mu.Lock()
	if u.emittedCalls == nil {
		u.emittedCalls = map[string]struct{}{}
	}
	if _, ok := u.emittedCalls[callID]; ok {
		u.mu.Unlock()
		return
	}
	u.emittedCalls[callID] = struct{}{}
	delete(u.pendingArgs, callID)
	if u.openCalls == nil {
		u.openCalls = map[string]toolCallDraftSnapshot{}
	}
	u.openCalls[callID] = toolCallDraftSnapshot{name: strings.TrimSpace(name), args: args}
	delete(u.cancelledCalls, callID)
	u.mu.Unlock()
	u.cb.OnToolCall(callID, name, args)
}
