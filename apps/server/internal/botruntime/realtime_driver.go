package botruntime

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"autoai/agent/internal/agentloop/llm"

	"github.com/gorilla/websocket"
)

// realtimeDriver 文本 Realtime：本轮增量 item.create → response.create → 等到 duplex 收口。
type realtimeDriver struct {
	mu           sync.Mutex
	conn         *websocket.Conn
	model        string
	closed       bool
	cfg          llm.Config
	sessionReady bool
	instructions string
}

func newRealtimeDriver(cfg llm.Config) (AppendDriver, error) {
	d := &realtimeDriver{model: strings.TrimSpace(cfg.Model), cfg: cfg}
	if err := d.dial(); err != nil {
		return nil, err
	}
	return d, nil
}

func (d *realtimeDriver) dial() error {
	deadline := time.Now().Add(40 * time.Second)
	var err error
	for {
		err = d.dialOnce()
		if err == nil {
			return nil
		}
		if !isDuplexCapacity(err) || time.Now().After(deadline) {
			return err
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func (d *realtimeDriver) dialOnce() error {
	dialURL, err := realtimeDialURL(d.cfg.BaseURL, d.model)
	if err != nil {
		return err
	}
	hdr := http.Header{}
	if key := strings.TrimSpace(d.cfg.APIKey); key != "" {
		hdr.Set("Authorization", "Bearer "+key)
	}
	if tok := strings.TrimSpace(d.cfg.AuthToken); tok != "" {
		hdr.Set("Authorization", "Bearer "+tok)
	}
	dialer := websocket.Dialer{
		HandshakeTimeout: 15 * time.Second,
		TLSClientConfig:  &tls.Config{InsecureSkipVerify: true}, //nolint:gosec
	}
	conn, _, err := dialer.Dial(dialURL, hdr)
	if err != nil {
		return fmt.Errorf("realtime dial: %w", err)
	}
	d.conn = conn
	d.closed = false
	d.sessionReady = false
	d.instructions = ""
	if err := d.awaitType(8*time.Second, "session.created"); err != nil {
		closeRealtimeSocket(conn)
		d.conn = nil
		return fmt.Errorf("上游 Realtime 未就绪: %w", err)
	}
	sess := map[string]any{
		"modalities": []string{"text"},
		"model":      d.model,
	}
	if err := d.writeJSON(map[string]any{"type": "session.update", "session": sess}); err != nil {
		closeRealtimeSocket(conn)
		d.conn = nil
		return err
	}
	if err := d.awaitType(8*time.Second, "session.updated"); err != nil {
		closeRealtimeSocket(conn)
		d.conn = nil
		return err
	}
	return nil
}

func (d *realtimeDriver) Kind() string { return AppendRealtime }

func (d *realtimeDriver) Close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.closed = true
	d.dropConn()
}

func (d *realtimeDriver) dropConn() {
	d.sessionReady = false
	d.instructions = ""
	if d.conn != nil {
		closeRealtimeSocket(d.conn)
		d.conn = nil
	}
}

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

// Reopen 丢掉已超时/断开的 WS，重新拨号，供同一轮再 Append。
func (d *realtimeDriver) Reopen() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.dropConn()
	d.closed = false
	return d.dial()
}

// ensureSession 本连接只写入一次 instructions；beat 换口径时重拨，避开 duplex 初始化后禁改 instructions。
func (d *realtimeDriver) ensureSession(turn AppendTurn) error {
	inst := strings.TrimSpace(turn.Instructions)
	if inst == "" {
		return nil
	}
	if d.sessionReady && inst != d.instructions {
		if d.conn != nil {
			closeRealtimeSocket(d.conn)
			d.conn = nil
		}
		d.sessionReady = false
		if err := d.dial(); err != nil {
			return err
		}
	}
	if d.sessionReady {
		return nil
	}
	if err := d.writeJSON(map[string]any{
		"type": "session.update",
		"session": map[string]any{
			"instructions": inst,
			"modalities":   []string{"text"},
			"tools":        realtimeTools(turn.Tools),
		},
	}); err != nil {
		return err
	}
	d.sessionReady = true
	d.instructions = inst
	return nil
}

// Append 正路径：写本轮 input → response.create → 等本轮 response.done。
func (d *realtimeDriver) Append(ctx context.Context, _ string, turn AppendTurn) AppendResult {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d == nil || d.closed || d.conn == nil {
		return AppendResult{Err: errDriverClosed}
	}
	if err := d.ensureSession(turn); err != nil {
		d.dropConn()
		return AppendResult{Err: err}
	}
	for _, m := range turn.Input {
		for _, b := range m.Content {
			switch b.Type {
			case "text":
				if strings.TrimSpace(b.Text) == "" {
					continue
				}
				if err := d.writeJSON(map[string]any{
					"type": "conversation.item.create",
					"item": map[string]any{
						"type": "message",
						"role": "user",
						"content": []map[string]any{{
							"type": "input_text",
							"text": b.Text,
						}},
					},
				}); err != nil {
					d.dropConn()
					return AppendResult{Err: err}
				}
			case "tool_result":
				callID := strings.TrimSpace(b.ToolUseID)
				if callID == "" {
					continue
				}
				out := strings.TrimSpace(b.Content)
				if out == "" {
					out = "(empty)"
				}
				if err := d.writeJSON(map[string]any{
					"type": "conversation.item.create",
					"item": map[string]any{
						"type":    "function_call_output",
						"call_id": callID,
						"output":  clipRealtimeText(out),
					},
				}); err != nil {
					d.dropConn()
					return AppendResult{Err: err}
				}
			}
		}
	}
	if turn.SettleOnly {
		return AppendResult{}
	}
	if err := d.writeJSON(map[string]any{"type": "response.create"}); err != nil {
		d.dropConn()
		return AppendResult{Err: err}
	}
	res := d.collectResponse(ctx)
	if res.Err != nil && IsRealtimeSessionDead(res.Err) {
		d.dropConn()
	}
	return res
}

func (d *realtimeDriver) collectResponse(ctx context.Context) AppendResult {
	var (
		text      strings.Builder
		tools     []llm.Block
		curID     string
		curName   string
		curArgs   strings.Builder
		seenTypes []string
		streamed  bool // 已从 delta 采到正文，不再从 item 复读
		seenCalls = map[string]struct{}{}
		sawDuplex bool
	)
	flushTool := func() {
		if curID == "" {
			return
		}
		id, name := curID, curName
		args := curArgs.String()
		curID, curName = "", ""
		curArgs.Reset()
		if _, ok := seenCalls[id]; ok {
			return
		}
		seenCalls[id] = struct{}{}
		input := map[string]any{}
		if raw := strings.TrimSpace(args); raw != "" {
			_ = json.Unmarshal([]byte(raw), &input)
		}
		tools = append(tools, llm.Block{Type: "tool_use", ID: id, Name: name, Input: input})
	}
	ingestTool := func(item map[string]any) {
		if item == nil || fmt.Sprint(item["type"]) != "function_call" {
			return
		}
		if curID == "" {
			curID = firstStr(item["call_id"], item["id"])
			curName = fmt.Sprint(item["name"])
		}
		if a, _ := item["arguments"].(string); a != "" && curArgs.Len() == 0 {
			curArgs.WriteString(a)
		}
		flushTool()
	}
	ingestTextIfEmpty := func(item map[string]any) {
		if streamed || text.Len() > 0 || item == nil {
			return
		}
		if fmt.Sprint(item["type"]) != "message" {
			return
		}
		if t := textFromContent(item["content"]); t != "" {
			text.WriteString(t)
		}
	}
	deadline := time.Now().Add(120 * time.Second)
	for time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return AppendResult{Text: text.String(), ToolUses: tools, Err: err}
		}
		_ = d.conn.SetReadDeadline(time.Now().Add(30 * time.Second))
		_, data, err := d.conn.ReadMessage()
		if err != nil {
			return AppendResult{Text: text.String(), ToolUses: tools, Err: err}
		}
		var payload map[string]any
		if json.Unmarshal(data, &payload) != nil {
			continue
		}
		typ := strings.TrimSpace(fmt.Sprint(payload["type"]))
		if typ != "" && len(seenTypes) < 40 {
			seenTypes = append(seenTypes, typ)
		}
		switch typ {
		case "response.output_text.delta", "response.text.delta",
			"response.audio_transcript.delta", "response.output_audio_transcript.delta",
			"response.content_part.delta":
			if t := deltaText(payload); t != "" {
				text.WriteString(t)
				streamed = true
			}
		case "response.output_text.done", "response.audio_transcript.done", "response.output_audio_transcript.done":
			if !streamed {
				if t := firstStr(payload["text"], payload["transcript"]); t != "" {
					text.WriteString(t)
				}
			}
		case "response.function_call_arguments.delta":
			curArgs.WriteString(fmt.Sprint(payload["delta"]))
			if id, _ := payload["call_id"].(string); id != "" {
				curID = id
			}
			if name, _ := payload["name"].(string); name != "" {
				curName = name
			}
		case "response.function_call_arguments.done":
			if curID == "" {
				curID = firstStr(payload["call_id"], payload["item_id"])
			}
			if name, _ := payload["name"].(string); name != "" {
				curName = name
			}
			if a, _ := payload["arguments"].(string); a != "" && curArgs.Len() == 0 {
				curArgs.WriteString(a)
			}
			flushTool()
		case "response.output_item.added", "response.output_item.done":
			item, _ := payload["item"].(map[string]any)
			ingestTool(item)
			ingestTextIfEmpty(item)
		case "response.created":
			if resp, _ := payload["response"].(map[string]any); isDuplexWrapperResponse(resp) {
				sawDuplex = true
			}
		case "response.done", "response.completed":
			flushTool()
			status := ""
			resp, _ := payload["response"].(map[string]any)
			if resp != nil {
				status = strings.TrimSpace(fmt.Sprint(resp["status"]))
				if outs, ok := resp["output"].([]any); ok {
					for _, raw := range outs {
						item, _ := raw.(map[string]any)
						ingestTool(item)
						ingestTextIfEmpty(item)
					}
				}
			}
			if isCancelledResponseStatus(status) {
				// 本轮被上游取消：清空半截结果，继续等下一次 create 的 done（极少见）。
				text.Reset()
				tools = nil
				curID, curName = "", ""
				curArgs.Reset()
				streamed = false
				continue
			}
			// 工具轮会先结束内层 resp_*，外层 resp-duplex-* 仍占着 active response。
			if sawDuplex && !isDuplexWrapperResponse(resp) {
				continue
			}
			outText := strings.TrimSpace(text.String())
			if outText == "" && len(tools) == 0 {
				slog.Warn("botruntime realtime empty response", "events", strings.Join(seenTypes, ","))
			}
			return AppendResult{Text: outText, ToolUses: tools}
		case "error":
			return AppendResult{Text: text.String(), ToolUses: tools, Err: realtimePayloadError(payload)}
		}
	}
	flushTool()
	return AppendResult{Text: text.String(), ToolUses: tools, Err: context.DeadlineExceeded}
}

func (d *realtimeDriver) writeJSON(v any) error {
	if d.conn == nil {
		return errDriverClosed
	}
	_ = d.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	return d.conn.WriteJSON(v)
}

func (d *realtimeDriver) awaitType(timeout time.Duration, want string) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		_ = d.conn.SetReadDeadline(deadline)
		_, data, err := d.conn.ReadMessage()
		if err != nil {
			return err
		}
		var payload map[string]any
		if json.Unmarshal(data, &payload) != nil {
			continue
		}
		typ := strings.TrimSpace(fmt.Sprint(payload["type"]))
		if typ == want {
			return nil
		}
		if typ == "error" {
			return realtimePayloadError(payload)
		}
	}
	return fmt.Errorf("realtime: timeout waiting %s", want)
}
