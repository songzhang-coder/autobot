package tools

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"autoai/agent/internal/desktop"

	"github.com/gorilla/websocket"
)

// normalizeBrowserSessionID 归一化聊天会话标识：空白归为匿名会话，其余去首尾空白。
func normalizeBrowserSessionID(raw string) string {
	id := strings.TrimSpace(raw)
	if id == "" {
		return "_anon"
	}
	return id
}

// browserSessionPrefix 返回会话下所有设备附着的注册表前缀。
func browserSessionPrefix(raw string) string {
	return normalizeBrowserSessionID(raw) + "\x00"
}

type clientCDP interface {
	CDPHTTP(ctx context.Context, method, path string) (int, []byte, error)
	CDPWDDial(ctx context.Context, wsURL string) (*desktop.CDPBridgeConn, error)
}

type cdpReply struct {
	result map[string]any
	err    error
}

var browserSessions sync.Map // sessionID\0deviceID -> *browserSess

// browserSessionKey 按聊天会话 + 目标设备隔离 CDP 附着。
func browserSessionKey(agentSession, deviceID string) string {
	return browserSessionPrefix(agentSession) + strings.TrimSpace(deviceID)
}

func browserDropSessionKey(key string) {
	key = strings.TrimSpace(key)
	if key == "" {
		return
	}
	if v, ok := browserSessions.LoadAndDelete(key); ok {
		if s, _ := v.(*browserSess); s != nil {
			s.close()
		}
	}
}

// browserDropAllForSession 断开该聊天会话下全部设备的 CDP 附着。
func browserDropAllForSession(agentSession string) {
	agentSession = strings.TrimSpace(agentSession)
	if agentSession == "" {
		return
	}
	prefix := browserSessionPrefix(agentSession)
	browserSessions.Range(func(k, v any) bool {
		key, _ := k.(string)
		if key == agentSession || strings.HasPrefix(key, prefix) {
			browserSessions.Delete(k)
			if s, _ := v.(*browserSess); s != nil {
				s.close()
			}
		}
		return true
	})
}

// BrowserOnSessionDetach 会话 detach 时断开全部 CDP 附着。
func BrowserOnSessionDetach(sessionID string) {
	browserDropAllForSession(sessionID)
}

func browserCall(ctx context.Context, tc *Context, op string, input map[string]any) Result {
	desk, release, fail := resolveDesktop(ctx, tc, input, "cdp")
	if fail.IsError {
		return fail
	}
	defer release()
	port, err := desk.EnsureCDP(ctx)
	if err != nil {
		return Result{Content: err.Error(), IsError: true}
	}
	access, err := cdpAccessFor(desk, port)
	if err != nil {
		return Result{Content: err.Error(), IsError: true}
	}
	sid := ""
	if tc != nil {
		sid = strings.TrimSpace(tc.SessionID)
	}
	if sid == "" {
		sid = "_anon"
	}
	key := browserSessionKey(sid, desk.DeviceID())
	s, err := browserEnsure(ctx, key, port, access)
	if err != nil {
		return Result{Content: err.Error(), IsError: true}
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	switch op {
	case "navigate":
		url := strings.TrimSpace(stringFromAny(input["url"]))
		if url == "" {
			return Result{Content: "url is required", IsError: true}
		}
		if _, err := s.send(ctx, "Page.navigate", map[string]any{"url": url}); err != nil {
			return Result{Content: err.Error(), IsError: true}
		}
		_ = s.bringToFront(ctx)
		if err := s.waitReady(ctx); err != nil {
			return Result{Content: err.Error(), IsError: true}
		}
	case "observe":
		// fall through to observe+shot
	case "act":
		if strings.EqualFold(strings.TrimSpace(stringFromAny(input["action"])), "eval") {
			return s.eval(ctx, stringFromAny(input["script"]), strings.TrimSpace(stringFromAny(input["ref"])))
		}
		if err := s.doAct(ctx, input); err != nil {
			return Result{Content: err.Error(), IsError: true}
		}
		time.Sleep(300 * time.Millisecond)
	default:
		return Result{Content: "unknown browser op", IsError: true}
	}

	obs, err := s.observe(ctx)
	if err != nil {
		return Result{Content: err.Error(), IsError: true}
	}
	shot, shotErr := s.screenshot(ctx)
	out := map[string]any{
		"acted": true,
		"url":   obs.url,
		"text":  obs.text,
		"refs":  obs.refsOut,
	}
	if shotErr != nil {
		out["shotError"] = shotErr.Error()
	} else {
		out["screenshot"] = map[string]any{"width": shot.width, "height": shot.height}
	}
	res := Result{Content: jsonResult(out)}
	if shotErr == nil && shot.base64 != "" {
		res.Images = []ImageBlob{{MIME: shot.mime, Base64: shot.base64}}
	}
	return res
}

// cdpAccessFor 按桌面种类构造 CDP HTTP/WS 访问面（本机直连或设备中继）。
func cdpAccessFor(desk desktop.Desktop, port int) (cdpAccess, error) {
	if port <= 0 {
		return cdpAccess{}, fmt.Errorf("chromium CDP port missing")
	}
	if relay, ok := desk.(clientCDP); ok {
		return cdpAccess{
			httpDo: func(ctx context.Context, method, path string) (int, []byte, error) {
				return relay.CDPHTTP(ctx, method, path)
			},
			dialWS: func(ctx context.Context, wsURL string) (cdpConn, error) {
				conn, err := relay.CDPWDDial(ctx, wsURL)
				if err != nil {
					return nil, err
				}
				return conn, nil
			},
		}, nil
	}
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	return cdpAccess{
		httpDo: func(ctx context.Context, method, path string) (int, []byte, error) {
			if !strings.HasPrefix(path, "/") {
				path = "/" + path
			}
			req, err := http.NewRequestWithContext(ctx, method, base+path, nil)
			if err != nil {
				return 0, nil, err
			}
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				return 0, nil, err
			}
			defer res.Body.Close()
			body, err := io.ReadAll(res.Body)
			if err != nil {
				return res.StatusCode, nil, err
			}
			return res.StatusCode, body, nil
		},
		dialWS: func(ctx context.Context, wsURL string) (cdpConn, error) {
			dialer := websocket.Dialer{HandshakeTimeout: 10 * time.Second}
			hdr := http.Header{}
			hdr.Set("Origin", base)
			conn, _, err := dialer.DialContext(ctx, wsURL, hdr)
			if err != nil {
				return nil, fmt.Errorf("cdp dial: %w", err)
			}
			return conn, nil
		},
	}, nil
}
