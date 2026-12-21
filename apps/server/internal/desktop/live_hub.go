package desktop

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const liveDialTimeout = 10 * time.Second

// LiveFrame 设备推来的最新一帧 JPEG。TS 是设备单调时钟毫秒。
type LiveFrame struct {
	Seq  uint32
	TS   uint32
	W    uint32
	H    uint32
	JPEG []byte
}

// LiveLink 一条活会话的设备画面与注入。
type LiveLink struct {
	h    *liveHub
	pair *livePair
}

type liveHub struct {
	reg     *DeviceRegistry
	mu      sync.Mutex
	pending map[string]*livePair
	active  map[string]*livePair // sessionID
}

type livePair struct {
	sid        string
	userID     string
	deviceID   string
	sessionID  string
	ready      chan *websocket.Conn
	done       chan struct{}
	cancel     chan struct{}
	cancelOnce sync.Once
	doneOnce   sync.Once
	deviceMu   sync.Mutex
	device     *websocket.Conn

	mu        sync.Mutex
	frame     LiveFrame
	hasFrame  bool
	preemptAt uint64
	poke      chan struct{}
}

func newLiveHub(reg *DeviceRegistry) *liveHub {
	return &liveHub{
		reg:     reg,
		pending: map[string]*livePair{},
		active:  map[string]*livePair{},
	}
}

// OpenLive 让设备开始截图并拨入 /ws/device/live。fps / maxEdge 为 0 时用设备默认。
func (r *DeviceRegistry) OpenLive(ctx context.Context, userID, deviceID, sessionID string, fps, maxEdge int) (*LiveLink, error) {
	if r == nil || r.live == nil {
		return nil, fmt.Errorf("live hub unavailable")
	}
	return r.live.Open(ctx, userID, deviceID, sessionID, fps, maxEdge)
}

// AttachLive 承接设备拨入的活会话画面通道。
func (r *DeviceRegistry) AttachLive(conn *websocket.Conn, userID, runtimeDevice, sid string) error {
	if r == nil || r.live == nil {
		return fmt.Errorf("live hub unavailable")
	}
	return r.live.AttachDevice(conn, userID, runtimeDevice, sid)
}

func (h *liveHub) Open(ctx context.Context, userID, deviceID, sessionID string, fps, maxEdge int) (*LiveLink, error) {
	if h == nil {
		return nil, fmt.Errorf("live hub unavailable")
	}
	userID = strings.TrimSpace(userID)
	deviceID = strings.TrimSpace(deviceID)
	sessionID = strings.TrimSpace(sessionID)
	if userID == "" || deviceID == "" || sessionID == "" {
		return nil, fmt.Errorf("userId, deviceId and sessionId required")
	}
	info, ok := h.reg.Get(deviceID)
	if !ok || info.UserID != userID {
		return nil, fmt.Errorf("device offline or not owned")
	}
	push := h.reg.Push(deviceID)
	if push == nil {
		return nil, fmt.Errorf("device offline")
	}
	h.Close(sessionID)

	pair := &livePair{
		sid:       newSID(),
		userID:    userID,
		deviceID:  deviceID,
		sessionID: sessionID,
		ready:     make(chan *websocket.Conn, 1),
		done:      make(chan struct{}),
		cancel:    make(chan struct{}),
		poke:      make(chan struct{}, 1),
	}
	h.mu.Lock()
	h.pending[pair.sid] = pair
	h.active[sessionID] = pair
	h.mu.Unlock()

	msg := map[string]any{
		"type": "runtime.live.open",
		"sid":  pair.sid,
		"path": "/ws/device/live?sid=" + pair.sid,
	}
	if fps > 0 {
		msg["fps"] = fps
	}
	if maxEdge > 0 {
		msg["maxEdge"] = maxEdge
	}
	if err := push(msg); err != nil {
		h.forget(pair)
		return nil, err
	}

	var device *websocket.Conn
	select {
	case device = <-pair.ready:
	case <-pair.cancel:
		h.forget(pair)
		return nil, fmt.Errorf("live open cancelled")
	case <-ctx.Done():
		pair.abort()
		h.forget(pair)
		return nil, ctx.Err()
	case <-time.After(liveDialTimeout):
		pair.abort()
		h.forget(pair)
		return nil, fmt.Errorf("device did not open live channel")
	}
	pair.deviceMu.Lock()
	pair.device = device
	pair.deviceMu.Unlock()
	go pair.readLoop()
	return &LiveLink{h: h, pair: pair}, nil
}

func (h *liveHub) Close(sessionID string) {
	if h == nil {
		return
	}
	sessionID = strings.TrimSpace(sessionID)
	h.mu.Lock()
	pair := h.active[sessionID]
	delete(h.active, sessionID)
	if pair != nil {
		delete(h.pending, pair.sid)
	}
	h.mu.Unlock()
	if pair == nil {
		return
	}
	pair.abort()
	if push := h.reg.Push(pair.deviceID); push != nil {
		_ = push(map[string]any{"type": "runtime.live.close", "sid": pair.sid})
	}
	select {
	case <-pair.done:
	case <-time.After(2 * time.Second):
	}
}

func (h *liveHub) AttachDevice(conn *websocket.Conn, userID, runtimeDevice, sid string) error {
	sid = strings.TrimSpace(sid)
	h.mu.Lock()
	pair := h.pending[sid]
	if pair != nil {
		delete(h.pending, sid)
	}
	h.mu.Unlock()
	if pair == nil {
		return fmt.Errorf("unknown live session")
	}
	if pair.userID != userID || (runtimeDevice != "" && runtimeDevice != pair.deviceID) {
		return fmt.Errorf("live session does not belong to this device")
	}
	select {
	case pair.ready <- conn:
	default:
		return fmt.Errorf("live session no longer waiting")
	}
	select {
	case <-pair.done:
	case <-pair.cancel:
	}
	return nil
}

func (h *liveHub) DropDevice(deviceID string) {
	if h == nil {
		return
	}
	deviceID = strings.TrimSpace(deviceID)
	h.mu.Lock()
	var pairs []*livePair
	for sid, p := range h.pending {
		if p != nil && p.deviceID == deviceID {
			pairs = append(pairs, p)
			delete(h.pending, sid)
		}
	}
	for sid, p := range h.active {
		if p != nil && p.deviceID == deviceID {
			pairs = append(pairs, p)
			delete(h.active, sid)
		}
	}
	h.mu.Unlock()
	for _, p := range pairs {
		p.abort()
	}
}

func (h *liveHub) forget(pair *livePair) {
	if h == nil || pair == nil {
		return
	}
	h.mu.Lock()
	delete(h.pending, pair.sid)
	if h.active[pair.sessionID] == pair {
		delete(h.active, pair.sessionID)
	}
	h.mu.Unlock()
}

func (p *livePair) abort() {
	p.cancelOnce.Do(func() { close(p.cancel) })
	p.deviceMu.Lock()
	if p.device != nil {
		_ = p.device.Close()
	}
	p.deviceMu.Unlock()
	p.finish()
}

func (p *livePair) finish() {
	p.doneOnce.Do(func() { close(p.done) })
}

func (p *livePair) signal() {
	select {
	case p.poke <- struct{}{}:
	default:
	}
}

func (p *livePair) store(f LiveFrame) {
	p.mu.Lock()
	p.frame = f
	p.hasFrame = true
	p.mu.Unlock()
	p.signal()
}

func (p *livePair) latest() (LiveFrame, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.hasFrame {
		return LiveFrame{}, false
	}
	return p.frame, true
}

func (p *livePair) notePreempt(ms uint64) {
	if ms == 0 {
		return
	}
	p.mu.Lock()
	if ms > p.preemptAt {
		p.preemptAt = ms
	}
	p.mu.Unlock()
	p.signal()
}

func (p *livePair) preemptMs() uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.preemptAt
}

func (p *livePair) readLoop() {
	defer p.finish()
	p.deviceMu.Lock()
	conn := p.device
	p.deviceMu.Unlock()
	if conn == nil {
		return
	}
	for {
		kind, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		switch kind {
		case websocket.BinaryMessage:
			frame, ok := parseLiveJPEG(data)
			if ok {
				p.store(frame)
			}
		case websocket.TextMessage:
			var msg map[string]any
			if json.Unmarshal(data, &msg) != nil {
				continue
			}
			switch strings.TrimSpace(fmt.Sprint(msg["type"])) {
			case "runtime.live.preempt":
				p.notePreempt(asUint64(msg["monoMs"]))
			}
		}
	}
}
