package gateway

import (
	"context"
	"strings"
	"testing"

	"autoai/agent/internal/access"
	"autoai/agent/internal/common/app"
	"autoai/agent/internal/runtimepkg"
)

// collectPluginActionFrames 跑一次 handlePluginActionWS 并收集它回推的帧。
func collectPluginActionFrames(t *testing.T, s *Server, payload string) []map[string]any {
	t.Helper()
	var frames []map[string]any
	writeJSON := func(v any) error {
		if frame, ok := v.(map[string]any); ok {
			frames = append(frames, frame)
		}
		return nil
	}
	handled, err := s.handlePluginActionWS(
		context.Background(),
		[]byte(payload),
		access.Principal{Kind: access.Web, UserID: "u1"},
		make(chan struct{}, pluginActionSlotsPerConn),
		writeJSON,
	)
	if err != nil {
		t.Fatalf("handlePluginActionWS err = %v", err)
	}
	if !handled {
		t.Fatalf("plugin.action 帧未被处理：%s", payload)
	}
	if len(frames) == 0 {
		t.Fatalf("没有回推任何帧：%s", payload)
	}
	return frames
}

// P94-A：插件动作失败帧过去回英文（runtime unavailable / input must be an object /
// requestId required），前端只能把英文原文拼在中文前缀后面。这里断言回推的是中文可行动文案。
func TestHandlePluginActionWSChineseFailureMessages(t *testing.T) {
	t.Run("empty requestId", func(t *testing.T) {
		frames := collectPluginActionFrames(t, &Server{}, `{"type":"plugin.action"}`)
		msg, _ := frames[0]["error_message"].(string)
		if !strings.Contains(msg, "requestId") || !strings.Contains(msg, "刷新") {
			t.Fatalf("error_message = %q，期望中文文案且含下一步（刷新页面）", msg)
		}
	})

	t.Run("runtime unavailable", func(t *testing.T) {
		frames := collectPluginActionFrames(t, &Server{}, `{"type":"plugin.action","requestId":"r1"}`)
		msg, _ := frames[0]["error"].(string)
		if !strings.Contains(msg, "runtime") || !strings.Contains(msg, "重试") {
			t.Fatalf("error = %q，期望说明 runtime 未就绪并给出重试指引", msg)
		}
	})

	t.Run("input not object", func(t *testing.T) {
		s := &Server{modules: []app.AppModule{runtimepkgOnlyModule()}}
		frames := collectPluginActionFrames(t, s, `{"type":"plugin.action","requestId":"r2","input":"oops"}`)
		msg, _ := frames[0]["error"].(string)
		if !strings.Contains(msg, "input") || !strings.Contains(msg, "对象") {
			t.Fatalf("error = %q，期望说明 input 必须是对象", msg)
		}
	})
}

// runtimepkgOnlyModule 只用于让 runtimepkgModule() 认出插件动作模块；
// input 校验发生在执行之前，因此零值模块不会真的跑动作。
func runtimepkgOnlyModule() *runtimepkg.Module {
	return &runtimepkg.Module{BaseModule: app.BaseModule{ModuleName: "runtimepkg"}}
}
