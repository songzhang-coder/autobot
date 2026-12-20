package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

// 工作空间有头 Chromium 的 CDP 操作（docker 本机口或桌面客户端中继）。

type browserObserveTool struct{}
type browserActTool struct{}
type browserCloseTool struct{}

func (browserObserveTool) Name() string { return "BrowserObserve" }
func (browserObserveTool) Description() string {
	return "Read interactive accessibility refs (e1..) across the page and its visible iframes (iframe refs carry `frame`), plus a viewport screenshot (`screenshot` gives its pixel size) from Chromium via CDP (optional deviceId from ListTerminals; default session-bound)."
}
func (browserObserveTool) InputSchema() map[string]any {
	return withDeviceIdProp(objectSchema(map[string]any{}, nil))
}
func (browserObserveTool) ConcurrencySafe() bool { return false }
func (browserObserveTool) ReadOnly() bool        { return true }
func (t browserObserveTool) Call(ctx context.Context, input map[string]any, tc *Context) Result {
	return browserCall(ctx, tc, "observe", input)
}

func (browserActTool) Name() string { return "BrowserAct" }
func (browserActTool) Description() string {
	return "One page action via CDP (optional deviceId from ListTerminals; default session-bound): click(ref | x,y in latest screenshot pixels) / type(text,+ref) / press(key) / scroll(dy,+ref) / upload(ref, files) / eval(script: JS expression, promises awaited, JSON value returned as `value`; runs in the frame of `ref` when given, else the top page). Then re-observe."
}
func (browserActTool) InputSchema() map[string]any {
	return withDeviceIdProp(objectSchema(map[string]any{
		"action": map[string]any{"type": "string", "enum": []any{"click", "type", "press", "scroll", "upload", "eval"}},
		"script": map[string]any{"type": "string", "description": "eval: JS expression; evaluated in the frame of ref when given, else the top page"},
		"ref":    map[string]any{"type": "string", "description": "ref from the latest observe"},
		"x":      map[string]any{"type": "number", "description": "pixel x in the latest screenshot"},
		"y":      map[string]any{"type": "number", "description": "pixel y in the latest screenshot"},
		"text":   map[string]any{"type": "string"},
		"key":    map[string]any{"type": "string"},
		"dy":     map[string]any{"type": "number"},
		"files":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "upload: absolute file paths on the target workspace to set on the file input"},
	}, []string{"action"}))
}
func (browserActTool) ConcurrencySafe() bool { return false }
func (browserActTool) ReadOnly() bool        { return false }
func (t browserActTool) Call(ctx context.Context, input map[string]any, tc *Context) Result {
	return browserCall(ctx, tc, "act", input)
}

func (browserCloseTool) Name() string { return "BrowserClose" }
func (browserCloseTool) Description() string {
	return "Drop this session's CDP attachment for the target device (optional deviceId; omit drops all attachments for the chat session). Does not kill the browser window."
}
func (browserCloseTool) InputSchema() map[string]any {
	return withDeviceIdProp(objectSchema(map[string]any{}, nil))
}
func (browserCloseTool) ConcurrencySafe() bool { return false }
func (browserCloseTool) ReadOnly() bool        { return false }
func (t browserCloseTool) Call(ctx context.Context, input map[string]any, tc *Context) Result {
	_ = ctx
	sid := ""
	if tc != nil {
		sid = strings.TrimSpace(tc.SessionID)
	}
	if id := stringInput(input, "deviceId"); id != "" {
		browserDropSessionKey(browserSessionKey(sid, id))
	} else {
		browserDropAllForSession(sid)
	}
	return Result{Content: jsonResult(map[string]any{"ok": true, "acted": true})}
}

var browserInteractive = map[string]struct{}{
	"button": {}, "link": {}, "textbox": {}, "searchbox": {}, "combobox": {},
	"listbox": {}, "option": {}, "checkbox": {}, "radio": {}, "switch": {},
	"tab": {}, "menuitem": {}, "slider": {}, "spinbutton": {}, "treeitem": {},
}

// browserRef 一个可交互节点；坐标为顶层视口 CSS 像素。
type browserRef struct {
	X, Y, W, H float64
	HasBox     bool
	Session    string
	FrameID    string
	Subframe   bool
	// BackendNodeID 是该节点在 DOM 树里的 backend id，供 DOM.setFileInputFiles 等按节点操作。
	BackendNodeID int
}

const (
	browserMaxRefs     = 120
	browserShotMaxEdge = 1024.0
)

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

// browserEnsure 取得本会话+设备的 CDP 附着：已有存活附着则复用，否则 /json/new 开新页再附着。
// 不附着 Chromium 里已有的其它标签，避免粘到无关或异常页面。
func browserEnsure(ctx context.Context, sessionKey string, port int, access cdpAccess) (*browserSess, error) {
	if v, ok := browserSessions.Load(sessionKey); ok {
		s := v.(*browserSess)
		if s.port == port && s.alive() {
			return s, nil
		}
		browserDropSessionKey(sessionKey)
	}
	if err := browserPing(ctx, access, port); err != nil {
		return nil, err
	}
	pageWS, err := browserNewPageWS(ctx, access)
	if err != nil {
		return nil, err
	}
	conn, err := access.dialWS(ctx, pageWS)
	if err != nil {
		return nil, err
	}
	s, err := browserAttach(ctx, conn, port)
	if err != nil {
		return nil, err
	}
	browserSessions.Store(sessionKey, s)
	return s, nil
}

// browserAttach 在页面 WebSocket 上打开所需 CDP 域，并让 iframe 子会话自动接入。
func browserAttach(ctx context.Context, conn cdpConn, port int) (*browserSess, error) {
	s := &browserSess{
		port:     port,
		ws:       conn,
		pending:  map[int64]chan cdpReply{},
		targets:  map[string]*browserTarget{},
		contexts: map[browserFrameKey]int{},
		refs:     map[string]browserRef{},
	}
	go s.readLoop(conn)
	for _, m := range []string{"Page.enable", "Runtime.enable", "Accessibility.enable", "DOM.enable"} {
		if _, err := s.send(ctx, m, map[string]any{}); err != nil {
			s.close()
			return nil, err
		}
	}
	if _, err := s.send(ctx, "Target.setAutoAttach", browserAutoAttach); err != nil {
		s.close()
		return nil, err
	}
	return s, nil
}

// browserPing 确认 Chromium debugging 口可达。
func browserPing(ctx context.Context, access cdpAccess, port int) error {
	status, _, err := access.httpDo(ctx, http.MethodGet, "/json/version")
	if err != nil {
		return fmt.Errorf("chromium CDP not reachable on :%d: %w", port, err)
	}
	if status >= 300 || status <= 0 {
		return fmt.Errorf("chromium CDP :%d status %d", port, status)
	}
	return nil
}

type cdpPage struct {
	ID                   string `json:"id"`
	Type                 string `json:"type"`
	URL                  string `json:"url"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
}

// browserNewPageWS PUT /json/new 开 about:blank，返回其 WebSocket。
func browserNewPageWS(ctx context.Context, access cdpAccess) (string, error) {
	status, body, err := access.httpDo(ctx, http.MethodPut, "/json/new?about:blank")
	if err != nil {
		return "", fmt.Errorf("open page via CDP: %w", err)
	}
	if status >= 300 || status <= 0 {
		return "", fmt.Errorf("open page via CDP: status %d", status)
	}
	var created cdpPage
	if json.Unmarshal(body, &created) != nil || strings.TrimSpace(created.WebSocketDebuggerURL) == "" {
		return "", fmt.Errorf("chromium has no page target")
	}
	return created.WebSocketDebuggerURL, nil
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

func (s *browserSess) eval(ctx context.Context, script, ref string) Result {
	if strings.TrimSpace(script) == "" {
		return Result{Content: "script is required", IsError: true}
	}
	params := map[string]any{"expression": script, "returnByValue": true, "awaitPromise": true}
	session := ""
	if ref != "" {
		hit, ok := s.refs[ref]
		if !ok {
			return Result{Content: "unknown ref: " + ref, IsError: true}
		}
		session = hit.Session
		if hit.Subframe {
			id, ok := s.frameContext(hit.Session, hit.FrameID)
			if !ok {
				return Result{Content: "frame of " + ref + " is reloading; observe again", IsError: true}
			}
			params["contextId"] = id
		}
	}
	raw, err := s.call(ctx, session, "Runtime.evaluate", params)
	if err != nil {
		return Result{Content: err.Error(), IsError: true}
	}
	if exc, ok := raw["exceptionDetails"].(map[string]any); ok {
		return Result{Content: jsonResult(map[string]any{"error": exc["text"], "exception": exc["exception"]}), IsError: true}
	}
	value := any(nil)
	if r, ok := raw["result"].(map[string]any); ok {
		value = r["value"]
	}
	return Result{Content: jsonResult(map[string]any{"value": value})}
}

func (s *browserSess) doAct(ctx context.Context, input map[string]any) error {
	action := strings.ToLower(strings.TrimSpace(stringFromAny(input["action"])))
	ref := strings.TrimSpace(stringFromAny(input["ref"]))
	switch action {
	case "click":
		if ref != "" {
			return s.clickRef(ctx, ref)
		}
		if s.shotScale <= 0 {
			return fmt.Errorf("x,y are pixels of the latest screenshot; call BrowserObserve first")
		}
		x, y := floatFromAny(input["x"]), floatFromAny(input["y"])
		return s.clickXY(ctx, x/s.shotScale, y/s.shotScale)
	case "type":
		text := stringFromAny(input["text"])
		if ref != "" {
			if err := s.clickRef(ctx, ref); err != nil {
				return err
			}
		}
		_, err := s.send(ctx, "Input.insertText", map[string]any{"text": text})
		return err
	case "press":
		return s.pressKey(ctx, stringFromAny(input["key"]))
	case "upload":
		return s.uploadFile(ctx, ref, input)
	case "scroll":
		dy := floatFromAny(input["dy"])
		if ref != "" {
			if hit, ok := s.refs[ref]; ok && hit.HasBox {
				_, err := s.send(ctx, "Input.dispatchMouseEvent", map[string]any{
					"type": "mouseWheel", "x": hit.X + hit.W/2, "y": hit.Y + hit.H/2,
					"deltaX": 0, "deltaY": dy,
				})
				return err
			}
		}
		_, err := s.send(ctx, "Runtime.evaluate", map[string]any{
			"expression": fmt.Sprintf("window.scrollBy(0, %v)", dy),
		})
		return err
	default:
		return fmt.Errorf("unsupported action %q", action)
	}
}

// uploadFile 把工作区上的文件路径注入 ref 指向的 <input type=file>。
// files 须为目标工作环境上的绝对路径（用例脚本在其 cwd 下用 resolve 得到）。
func (s *browserSess) uploadFile(ctx context.Context, ref string, input map[string]any) error {
	hit, ok := s.refs[ref]
	if !ok || hit.BackendNodeID == 0 {
		return fmt.Errorf("unknown ref: %s", ref)
	}
	var files []string
	if raw, ok := input["files"].([]any); ok {
		for _, f := range raw {
			if name := strings.TrimSpace(stringFromAny(f)); name != "" {
				files = append(files, name)
			}
		}
	}
	if len(files) == 0 {
		return fmt.Errorf("upload: files is required")
	}
	_, err := s.call(ctx, hit.Session, "DOM.setFileInputFiles", map[string]any{
		"files":         files,
		"backendNodeId": hit.BackendNodeID,
	})
	return err
}

func (s *browserSess) clickRef(ctx context.Context, ref string) error {
	hit, ok := s.refs[ref]
	if !ok || !hit.HasBox {
		return fmt.Errorf("unknown ref: %s", ref)
	}
	return s.clickXY(ctx, hit.X+hit.W/2, hit.Y+hit.H/2)
}

func (s *browserSess) clickXY(ctx context.Context, x, y float64) error {
	if _, err := s.send(ctx, "Input.dispatchMouseEvent", map[string]any{
		"type": "mousePressed", "x": x, "y": y, "button": "left", "clickCount": 1,
	}); err != nil {
		return err
	}
	_, err := s.send(ctx, "Input.dispatchMouseEvent", map[string]any{
		"type": "mouseReleased", "x": x, "y": y, "button": "left", "clickCount": 1,
	})
	return err
}

func (s *browserSess) pressKey(ctx context.Context, key string) error {
	k := strings.TrimSpace(key)
	spec := map[string]string{"key": k, "code": k}
	switch strings.ToLower(k) {
	case "enter", "return":
		spec = map[string]string{"key": "Enter", "code": "Enter", "text": "\r"}
	case "tab":
		spec = map[string]string{"key": "Tab", "code": "Tab"}
	case "escape", "esc":
		spec = map[string]string{"key": "Escape", "code": "Escape"}
	case "backspace":
		spec = map[string]string{"key": "Backspace", "code": "Backspace"}
	default:
		if len([]rune(k)) == 1 {
			spec["text"] = k
			spec["code"] = "Key" + strings.ToUpper(k)
		}
	}
	down := map[string]any{"type": "keyDown", "key": spec["key"], "code": spec["code"]}
	up := map[string]any{"type": "keyUp", "key": spec["key"], "code": spec["code"]}
	if t := spec["text"]; t != "" {
		down["text"] = t
	}
	if _, err := s.send(ctx, "Input.dispatchKeyEvent", down); err != nil {
		return err
	}
	_, err := s.send(ctx, "Input.dispatchKeyEvent", up)
	return err
}
