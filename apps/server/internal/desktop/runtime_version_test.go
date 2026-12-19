package desktop

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// P35-A：runtime 制品版本与网关版本一致性告警。
// 升级网关后若 runtime 制品还是旧版本，用户会在新会话里遇到行为漂移却没有任何提示；
// /api/runtime/version 需要带上 gatewayVersion，前端据此提示「制品过期」。
func TestHandleRuntimeVersionIncludesGatewayVersion(t *testing.T) {
	m := &Module{}
	m.SetBuildVersion("0.2.33")
	req := httptest.NewRequest(http.MethodGet, "/api/runtime/version?os=linux&arch=x64", nil)
	rr := httptest.NewRecorder()
	m.handleRuntimeVersion(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d", rr.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got, _ := body["gatewayVersion"].(string); got != "0.2.33" {
		t.Fatalf("gatewayVersion = %q, want 0.2.33 (body=%s)", got, rr.Body.String())
	}
	if body["ok"] != true {
		t.Fatalf("ok = %v", body["ok"])
	}
}

func TestSetBuildVersionTrimsAndSkipsBlank(t *testing.T) {
	m := &Module{}
	m.SetBuildVersion("   ")
	if m.buildVersion != "" {
		t.Fatalf("blank version must stay empty, got %q", m.buildVersion)
	}
	m.SetBuildVersion(" 0.2.33 ")
	if m.buildVersion != "0.2.33" {
		t.Fatalf("version = %q", m.buildVersion)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/runtime/version", nil)
	rr := httptest.NewRecorder()
	m.handleRuntimeVersion(rr, req)
	if !strings.Contains(rr.Body.String(), `"gatewayVersion":"0.2.33"`) {
		t.Fatalf("body missing gatewayVersion: %s", rr.Body.String())
	}
}
