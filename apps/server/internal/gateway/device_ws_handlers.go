package gateway

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"autoai/agent/internal/common/httpx"
	"autoai/agent/internal/common/wsx"
	"autoai/agent/internal/desktop"

	"github.com/gorilla/websocket"
)

// handleDeviceWS 执行目标控制面：登记、心跳、runtime.* 中继。
// 对端为 autoai-runtime：用户设备令牌（Authorization: Bearer；平台内置或自建）。
func (s *Server) handleDeviceWS(w http.ResponseWriter, r *http.Request) {
	user, runtimeDevice, kindHint, token, status, err := s.resolveDevicePeer(r)
	if err != nil {
		httpx.Error(w, status, err)
		return
	}
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	connID := fmt.Sprintf("device-%p", conn)
	defer s.unbindDeviceConn(connID)

	var writeMu sync.Mutex
	var closeOnce sync.Once
	writeJSON := func(value any) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(wsPingWriteWait))
		err := wsx.WriteJSON(conn, value)
		_ = conn.SetWriteDeadline(time.Time{})
		if err != nil {
			closeOnce.Do(func() { _ = conn.Close() })
		}
		return err
	}
	kick := func() {
		closeOnce.Do(func() { _ = conn.Close() })
	}
	stopPing := wsKeepalive(conn, &writeMu)
	defer stopPing()
	_ = writeJSON(map[string]any{"type": "device.ready", "userId": user})

	boundDevice := runtimeDevice
	for {
		_, payload, err := conn.ReadMessage()
		if err != nil {
			return
		}
		if !s.handleDeviceRuntimeWS(payload, user, &boundDevice, kindHint, token, connID, writeJSON, kick) {
			_ = writeJSON(map[string]any{"type": "device.error", "message": "unsupported message"})
		}
	}
}

// handleDeviceRCWS 设备按 runtime.rc.open 下发的 sid 拨入远控数据通道；鉴权与 /ws/device 相同。
func (s *Server) handleDeviceRCWS(w http.ResponseWriter, r *http.Request) {
	user, runtimeDevice, _, _, status, err := s.resolveDevicePeer(r)
	if err != nil {
		httpx.Error(w, status, err)
		return
	}
	mgr := s.desktopManager()
	if mgr == nil || mgr.Devices() == nil {
		httpx.Error(w, http.StatusInternalServerError, fmt.Errorf("device registry unavailable"))
		return
	}
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	if err := mgr.Devices().AttachRC(conn, user, runtimeDevice, r.URL.Query().Get("sid")); err != nil {
		_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.ClosePolicyViolation, err.Error()), time.Now().Add(time.Second))
	}
}

// handleDeviceLiveWS 设备按 runtime.live.open 拨入模型画面通道。
func (s *Server) handleDeviceLiveWS(w http.ResponseWriter, r *http.Request) {
	user, runtimeDevice, _, _, status, err := s.resolveDevicePeer(r)
	if err != nil {
		httpx.Error(w, status, err)
		return
	}
	mgr := s.desktopManager()
	if mgr == nil || mgr.Devices() == nil {
		httpx.Error(w, http.StatusInternalServerError, fmt.Errorf("device registry unavailable"))
		return
	}
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	if err := mgr.Devices().AttachLive(conn, user, runtimeDevice, r.URL.Query().Get("sid")); err != nil {
		_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.ClosePolicyViolation, err.Error()), time.Now().Add(time.Second))
	}
}

// handleDeviceAudioWS 设备按 runtime.audio.open 拨入本机声卡通道，再挂入 /ws/voice Hub。
func (s *Server) handleDeviceAudioWS(w http.ResponseWriter, r *http.Request) {
	user, runtimeDevice, _, _, status, err := s.resolveDevicePeer(r)
	if err != nil {
		httpx.Error(w, status, err)
		return
	}
	mgr := s.desktopManager()
	if mgr == nil || mgr.Devices() == nil {
		httpx.Error(w, http.StatusInternalServerError, fmt.Errorf("device registry unavailable"))
		return
	}
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	if err := mgr.Devices().AttachAudio(conn, user, runtimeDevice, r.URL.Query().Get("sid")); err != nil {
		_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.ClosePolicyViolation, err.Error()), time.Now().Add(time.Second))
	}
}

// resolveDevicePeer 鉴别 /ws/device 对端：仅接受 Bearer 用户设备令牌。
func (s *Server) resolveDevicePeer(r *http.Request) (user, runtimeDevice, kindHint, token string, status int, err error) {
	tok, ok := strings.CutPrefix(strings.TrimSpace(r.Header.Get("Authorization")), "Bearer ")
	if !ok {
		return "", "", "", "", http.StatusUnauthorized, fmt.Errorf("runtime token required")
	}
	token = strings.TrimSpace(tok)
	user = strings.TrimSpace(r.URL.Query().Get("userId"))
	deviceID, kind, ok := desktop.ResolveRuntimeBearer(s.desktopManager(), user, token)
	if !ok {
		return "", "", "", "", http.StatusUnauthorized, fmt.Errorf("invalid runtime token")
	}
	return user, deviceID, kind, token, 0, nil
}
