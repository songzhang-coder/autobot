package desktop

import (
	"context"
	"fmt"

	"github.com/gorilla/websocket"
)

// ServeRCViewer 承接浏览器远控连接（/ws/rc），阻塞到会话结束。
func (r *DeviceRegistry) ServeRCViewer(conn *websocket.Conn, userID, deviceID string) {
	r.rc.ServeViewer(conn, userID, deviceID)
}

// AttachRC 承接设备拨入的远控数据通道（/ws/device/rc），阻塞到会话结束。
func (r *DeviceRegistry) AttachRC(conn *websocket.Conn, userID, runtimeDevice, sid string) error {
	return r.rc.AttachDevice(conn, userID, runtimeDevice, sid)
}

// SetVoiceAttacher 注入 /ws/voice Hub 挂接（本机 loopback）。
func (r *DeviceRegistry) SetVoiceAttacher(fn VoiceAttacher) {
	if r == nil || r.audio == nil {
		return
	}
	r.audio.SetAttacher(fn)
}

// OpenVoiceLoopback 下发 runtime.audio.open 并挂入语音 Hub。
func (r *DeviceRegistry) OpenVoiceLoopback(ctx context.Context, userID, deviceID, sessionID, captureDevice, playbackDevice string) (string, error) {
	if r == nil || r.audio == nil {
		return "", fmt.Errorf("audio hub unavailable")
	}
	return r.audio.Open(ctx, userID, deviceID, sessionID, captureDevice, playbackDevice)
}

// CloseVoiceLoopback 结束会话 loopback。
func (r *DeviceRegistry) CloseVoiceLoopback(sessionID string) {
	if r == nil || r.audio == nil {
		return
	}
	r.audio.CloseSession(sessionID)
}

// VoiceLoopbackActive 会话是否已接通本机声卡 loopback。
func (r *DeviceRegistry) VoiceLoopbackActive(sessionID string) (deviceID, sid string, ok bool) {
	if r == nil || r.audio == nil {
		return "", "", false
	}
	return r.audio.ActiveSession(sessionID)
}

// AttachAudio 承接设备拨入的音频数据通道（/ws/device/audio）。
func (r *DeviceRegistry) AttachAudio(conn *websocket.Conn, userID, runtimeDevice, sid string) error {
	if r == nil || r.audio == nil {
		return fmt.Errorf("audio hub unavailable")
	}
	return r.audio.AttachDevice(conn, userID, runtimeDevice, sid)
}
