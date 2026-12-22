package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

// CDP 传输层与连接生命周期（从 browser_desktop.go 拆出，行为不变）：
// 负责 WebSocket 读写、请求/回包匹配、pending 清理与会话关闭。
type browserSess struct {
	mu        sync.Mutex // 一次 Browser* 工具调用
	framesMu  sync.Mutex // iframe 树（读循环事件 vs observe）
	writeMu   sync.Mutex // 只护 WriteMessage；Close 在锁外
	closed    atomic.Bool
	port      int
	ws        cdpConn
	nextID    atomic.Int64
	replyMu   sync.Mutex
	pending   map[int64]chan cdpReply
	targets   map[string]*browserTarget
	contexts  map[browserFrameKey]int
	refs      map[string]browserRef
	view      browserView
	shotScale float64
	lastURL   string
}

var errCDPClosed = errors.New("cdp closed")

// cdpConn CDP WebSocket 读写面（本机 gorilla 或客户端中继）。
type cdpConn interface {
	WriteMessage(messageType int, data []byte) error
	ReadMessage() (messageType int, p []byte, err error)
	Close() error
}

// cdpAccess 访问 Chromium debugging 口的 HTTP/WS。
type cdpAccess struct {
	httpDo func(ctx context.Context, method, path string) (status int, body []byte, err error)
	dialWS func(ctx context.Context, wsURL string) (cdpConn, error)
}

func (s *browserSess) alive() bool {
	return s != nil && !s.closed.Load()
}
func (s *browserSess) bringToFront(ctx context.Context) error {
	_, err := s.send(ctx, "Page.bringToFront", map[string]any{})
	return err
}

// waitReady 等到 document.readyState=complete，再留一拍给工作台这类 SPA 画出可点控件。
func (s *browserSess) waitReady(ctx context.Context) error {
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		raw, err := s.send(ctx, "Runtime.evaluate", map[string]any{
			"expression":    "document.readyState",
			"returnByValue": true,
		})
		if err == nil {
			if result, _ := raw["result"].(map[string]any); result != nil && stringFromAny(result["value"]) == "complete" {
				time.Sleep(400 * time.Millisecond)
				return nil
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	return fmt.Errorf("page did not become ready")
}
func (s *browserSess) close() {
	s.shutdown(errCDPClosed)
}
func (s *browserSess) shutdown(err error) {
	if s == nil || !s.closed.CompareAndSwap(false, true) {
		return
	}
	s.writeMu.Lock()
	ws := s.ws
	s.ws = nil
	s.writeMu.Unlock()
	if ws != nil {
		_ = ws.Close()
	}
	s.failPending(err)
}
func (s *browserSess) write(raw []byte) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.ws == nil {
		return errCDPClosed
	}
	return s.ws.WriteMessage(websocket.TextMessage, raw)
}
func (s *browserSess) failPending(err error) {
	s.replyMu.Lock()
	for id, ch := range s.pending {
		select {
		case ch <- cdpReply{err: err}:
		default:
		}
		delete(s.pending, id)
	}
	s.replyMu.Unlock()
}
func (s *browserSess) readLoop(conn cdpConn) {
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			s.shutdown(fmt.Errorf("cdp read: %w", err))
			return
		}
		var msg struct {
			ID        int64           `json:"id"`
			Error     map[string]any  `json:"error"`
			Result    map[string]any  `json:"result"`
			Method    string          `json:"method"`
			Params    json.RawMessage `json:"params"`
			SessionID string          `json:"sessionId"`
		}
		if json.Unmarshal(data, &msg) != nil {
			continue
		}
		if msg.ID == 0 {
			if msg.Method != "" {
				s.onEvent(msg.SessionID, msg.Method, msg.Params)
			}
			continue
		}
		s.replyMu.Lock()
		ch := s.pending[msg.ID]
		delete(s.pending, msg.ID)
		s.replyMu.Unlock()
		if ch == nil {
			continue
		}
		if msg.Error != nil {
			ch <- cdpReply{err: fmt.Errorf("%v", msg.Error["message"])}
			continue
		}
		ch <- cdpReply{result: msg.Result}
	}
}

// send 发往顶层页面会话。
func (s *browserSess) send(ctx context.Context, method string, params map[string]any) (map[string]any, error) {
	return s.call(ctx, "", method, params)
}

// call 发往指定 flatten 子会话（session 为空即顶层页面）。
func (s *browserSess) call(ctx context.Context, session, method string, params map[string]any) (map[string]any, error) {
	id := s.nextID.Add(1)
	payload := map[string]any{"id": id, "method": method}
	if params != nil {
		payload["params"] = params
	}
	if session != "" {
		payload["sessionId"] = session
	}
	ch := make(chan cdpReply, 1)
	s.replyMu.Lock()
	s.pending[id] = ch
	s.replyMu.Unlock()
	raw, _ := json.Marshal(payload)
	if err := s.write(raw); err != nil {
		s.replyMu.Lock()
		delete(s.pending, id)
		s.replyMu.Unlock()
		return nil, err
	}
	select {
	case <-ctx.Done():
		s.replyMu.Lock()
		delete(s.pending, id)
		s.replyMu.Unlock()
		return nil, ctx.Err()
	case <-time.After(30 * time.Second):
		s.replyMu.Lock()
		delete(s.pending, id)
		s.replyMu.Unlock()
		return nil, fmt.Errorf("cdp timeout %s", method)
	case rep := <-ch:
		return rep.result, rep.err
	}
}
