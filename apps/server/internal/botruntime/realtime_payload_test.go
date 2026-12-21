package botruntime

import (
	"errors"
	"strings"
	"testing"

	"autoai/agent/internal/agentloop/llm"
)

func TestClipRealtimeTextBoundary(t *testing.T) {
	exact := strings.Repeat("a", 8000)
	if got := clipRealtimeText(exact); got != exact {
		t.Fatalf("8000 字节应原样返回，长度 %d", len(got))
	}
	over := strings.Repeat("b", 2500) + strings.Repeat("c", 5501)
	got := clipRealtimeText(over)
	if !strings.Contains(got, "\n…\n") {
		t.Fatalf("超长文本应带省略标记: %q", got[:20])
	}
	if want := 2500 + len("\n…\n") + 5500; len(got) != want {
		t.Fatalf("裁剪后长度 = %d, 期望 %d", len(got), want)
	}
	if !strings.HasPrefix(got, strings.Repeat("b", 2500)) {
		t.Fatal("应保留前缀 2500 字节")
	}
	if !strings.HasSuffix(got, strings.Repeat("c", 5500)) {
		t.Fatal("应保留后缀 5500 字节")
	}
}

func TestRealtimeDialURLAddsModelOnce(t *testing.T) {
	got, err := realtimeDialURL("https://omni.example.com/v1/realtime", "qwen-omni")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.HasPrefix(got, "wss://omni.example.com/v1/realtime?") {
		t.Fatalf("https 应转换为 wss 并带 query: %s", got)
	}
	if !strings.Contains(got, "model=qwen-omni") {
		t.Fatalf("应补上 model 参数: %s", got)
	}
	// 已显式带 model 时不再覆盖调用方的选择。
	keep, err := realtimeDialURL("ws://omni.example.com/v1/realtime?model=explicit", "ignored")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(keep, "model=explicit") || strings.Contains(keep, "ignored") {
		t.Fatalf("不应覆盖已存在的 model: %s", keep)
	}
	if _, err := realtimeDialURL("  ", "m"); err == nil {
		t.Fatal("空 baseURL 应报错")
	}
	if _, err := realtimeDialURL("ftp://omni.example.com/realtime", "m"); err == nil {
		t.Fatal("非 ws/wss 协议应报错")
	}
}

func TestIsDuplexCapacityCaseInsensitive(t *testing.T) {
	if isDuplexCapacity(nil) {
		t.Fatal("nil 不应视为容量不足")
	}
	if !isDuplexCapacity(errors.New("Duplex_Session_Capacity_Exhausted")) {
		t.Fatal("应大小写不敏感命中")
	}
	if isDuplexCapacity(errors.New("duplex_session_timeout")) {
		t.Fatal("其他错误不应命中")
	}
}

func TestRealtimeToolsDefaultsAndPassThrough(t *testing.T) {
	out := realtimeTools([]llm.ToolSpec{
		{Name: "no_schema", Description: "无 schema"},
		{Name: "with_schema", Description: "有 schema", InputSchema: map[string]any{"type": "object"}},
	})
	if len(out) != 2 {
		t.Fatalf("工具数 = %d, 期望 2", len(out))
	}
	if out[0]["type"] != "function" || out[0]["name"] != "no_schema" {
		t.Fatalf("字段映射异常: %v", out[0])
	}
	schema, _ := out[0]["parameters"].(map[string]any)
	if schema == nil || schema["type"] != "object" {
		t.Fatalf("缺失 schema 应补空对象: %v", out[0]["parameters"])
	}
	if got := realtimeTools(nil); len(got) != 0 {
		t.Fatalf("空输入应返回空切片，得到 %v", got)
	}
}

func TestDeltaTextPrefersNestedDelta(t *testing.T) {
	if got := deltaText(map[string]any{"delta": "plain"}); got != "plain" {
		t.Fatalf("字符串 delta = %q", got)
	}
	nested := map[string]any{"delta": map[string]any{"transcript": "转写"}}
	if got := deltaText(nested); got != "转写" {
		t.Fatalf("嵌套 delta = %q", got)
	}
	if got := deltaText(map[string]any{"transcript": "  "}); got != "" {
		t.Fatalf("空白应归空，得到 %q", got)
	}
}
