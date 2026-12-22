package bots

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"autoai/agent/internal/common/app"
)

func TestBuiltinBotTemplatePreviewDeterministic(t *testing.T) {
	items := builtinBotTemplates()
	for _, item := range items {
		first := builtinBotTemplatePreview(item)
		second := builtinBotTemplatePreview(item)
		if first.TemplateID != item.ID || first.Name != item.Name {
			t.Errorf("%s: preview id/name mismatch: %+v", item.ID, first)
		}
		if !first.Mock {
			t.Errorf("%s: preview must mark mock=true", item.ID)
		}
		if !strings.Contains(first.PreviewNote, "试运行预览，未调用模型") {
			t.Errorf("%s: previewNote must say 试运行预览，未调用模型: %q", item.ID, first.PreviewNote)
		}
		if strings.TrimSpace(first.FirstPrompt) == "" || !strings.Contains(first.FirstPrompt, item.Name) {
			t.Errorf("%s: firstPrompt must be non-empty and mention template name: %q", item.ID, first.FirstPrompt)
		}
		if first.AssistantOutput != item.PreviewSample {
			t.Errorf("%s: assistantOutput must equal previewSample", item.ID)
		}
		if len(first.WakeCron) != len(item.WakeCron) || len(first.Tools) != len(item.Tools) {
			t.Errorf("%s: preview must carry wakeCron and tools declarations", item.ID)
		}
		if first.WakeCron[0].Expr != item.WakeCron[0].Expr || first.Tools[0].Name != item.Tools[0].Name {
			t.Errorf("%s: preview wakeCron/tools mismatch", item.ID)
		}
		if !reflect.DeepEqual(first, second) {
			t.Errorf("%s: preview must be deterministic: %+v vs %+v", item.ID, first, second)
		}
	}

	// 预览副本修改不得污染内置数据。
	items = builtinBotTemplates()
	preview := builtinBotTemplatePreview(items[0])
	preview.WakeCron[0].Text = "mutated"
	preview.Tools[0].Note = "mutated"
	again := builtinBotTemplatePreview(items[0])
	if again.WakeCron[0].Text == "mutated" || again.Tools[0].Note == "mutated" {
		t.Fatalf("preview nested slices were shared with caller")
	}
}

func TestHandleBotTemplatePreview(t *testing.T) {
	m := &Module{}

	for _, id := range []string{"daily-briefing", "price-watch", "github-watch"} {
		rec := httptest.NewRecorder()
		m.handleBotTemplatePreview(rec, httptest.NewRequest(http.MethodGet, "/api/bot-templates/"+id+"/preview", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s GET code=%d body=%s", id, rec.Code, rec.Body.String())
		}
		var envelope struct {
			OK   bool            `json:"ok"`
			Data json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
			t.Fatalf("%s decode envelope: %v body=%s", id, err, rec.Body.String())
		}
		if !envelope.OK {
			t.Fatalf("%s envelope ok=false body=%s", id, rec.Body.String())
		}
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(envelope.Data, &raw); err != nil {
			t.Fatalf("%s decode data: %v", id, err)
		}
		requiredKeys := []string{
			"templateId", "name", "firstPrompt", "wakeCron", "tools",
			"assistantOutput", "mock", "previewNote",
		}
		for _, key := range requiredKeys {
			if _, ok := raw[key]; !ok {
				t.Errorf("%s preview JSON missing key %q", id, key)
			}
		}
		var preview BotTemplatePreview
		if err := json.Unmarshal(envelope.Data, &preview); err != nil {
			t.Fatalf("%s decode preview: %v", id, err)
		}
		if preview.TemplateID != id || !preview.Mock || !strings.Contains(preview.PreviewNote, "试运行预览，未调用模型") {
			t.Errorf("%s preview fields wrong: %+v", id, preview)
		}
	}

	rec := httptest.NewRecorder()
	m.handleBotTemplatePreview(rec, httptest.NewRequest(http.MethodGet, "/api/bot-templates/does-not-exist/preview", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown id code=%d body=%s", rec.Code, rec.Body.String())
	}
	var errBody map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &errBody); err != nil {
		t.Fatalf("decode unknown id body: %v", err)
	}
	if errBody["error"] != true || !strings.Contains(rec.Body.String(), "未找到模板") {
		t.Fatalf("unknown id error body=%s", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	m.handleBotTemplatePreview(rec, httptest.NewRequest(http.MethodGet, "/api/bot-templates/daily-briefing", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("wrong suffix code=%d body=%s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	m.handleBotTemplatePreview(rec, httptest.NewRequest(http.MethodPost, "/api/bot-templates/daily-briefing/preview", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST code=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "method not allowed") {
		t.Fatalf("POST error body=%s", rec.Body.String())
	}
}

func TestBotTemplatePreviewRouteRequiresWebLogin(t *testing.T) {
	m := NewModule()
	m.ctx = &app.AppContext{}
	mux := http.NewServeMux()
	if err := m.RegisterRoutes(mux); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/bot-templates/daily-briefing/preview", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated preview code=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"error":true`) || !strings.Contains(rec.Body.String(), "unauthenticated") {
		t.Fatalf("unauthenticated preview body=%s", rec.Body.String())
	}
}
