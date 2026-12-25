package runtimepkg

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"autoai/agent/internal/common/app"
	"autoai/agent/internal/common/config"
	"autoai/agent/internal/common/store"
	"autoai/agent/internal/kernel"
	"autoai/agent/internal/testdb"
)

func modelCompleteTestMux(t *testing.T, m *Module) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	if err := m.RegisterRoutes(mux); err != nil {
		t.Fatal(err)
	}
	return mux
}

func TestModelCompleteRejectsNonRunnerAndBadInput(t *testing.T) {
	m := newTestModule(nil)
	m.ctx = &app.AppContext{Runtime: &runtimeStub{sessionID: "sess-mc", userID: "alice"}}
	mux := modelCompleteTestMux(t, m)

	// 无凭据：401。
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, ModelCompletePath, strings.NewReader(`{"text":"hi"}`)))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no cred status=%d body=%s", rec.Code, rec.Body.String())
	}

	post := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, ModelCompletePath, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-AutoAI-Session-Id", "sess-mc")
		r := httptest.NewRecorder()
		mux.ServeHTTP(r, req)
		return r
	}
	// 非 POST：405。
	req := httptest.NewRequest(http.MethodGet, ModelCompletePath, nil)
	req.Header.Set("X-AutoAI-Session-Id", "sess-mc")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET status=%d body=%s", rec.Code, rec.Body.String())
	}
	// 缺 text：400。
	if rec := post(`{"system":"s"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("missing text status=%d body=%s", rec.Code, rec.Body.String())
	}
	// 非 JSON：400。
	if rec := post(`not-json`); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad json status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestModelCompleteStreamsSessionModelText(t *testing.T) {
	var gotBody map[string]any
	var gotPath, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"记忆\"}}]}\n\n"))
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"回答\"},\"finish_reason\":\"stop\"}]}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()

	st := store.NewFromDB(testdb.OpenDB(t))
	ctx := context.Background()
	if err := st.UpsertSessionOverrideEnv(ctx, "alice", "sess-mc", map[string]string{
		kernel.KeyModelProtocol: "openai",
		kernel.KeyModelBaseURL:  srv.URL,
		kernel.KeyModel:         "m-test",
		kernel.KeyModelAPIKey:   "k-test",
	}); err != nil {
		t.Fatal(err)
	}
	m := newTestModule(nil)
	m.kernel = kernel.New(st, nil, nil, config.Model{})
	m.ctx = &app.AppContext{Store: st, Runtime: &runtimeStub{sessionID: "sess-mc", userID: "alice"}}
	mux := modelCompleteTestMux(t, m)

	req := httptest.NewRequest(http.MethodPost, ModelCompletePath, strings.NewReader(`{"system":"按要求回答","text":"问题正文"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-AutoAI-Session-Id", "sess-mc")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		OK   bool `json:"ok"`
		Data struct {
			Text string `json:"text"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !out.OK || out.Data.Text != "记忆回答" {
		t.Fatalf("out=%+v body=%s", out, rec.Body.String())
	}
	if !strings.HasSuffix(gotPath, "/chat/completions") {
		t.Fatalf("path=%q", gotPath)
	}
	if gotAuth != "Bearer k-test" {
		t.Fatalf("auth=%q", gotAuth)
	}
	msgs, _ := gotBody["messages"].([]any)
	if len(msgs) != 2 {
		t.Fatalf("messages=%v", gotBody["messages"])
	}
	first, _ := msgs[0].(map[string]any)
	if first["role"] != "system" || first["content"] != "按要求回答" {
		t.Fatalf("system msg=%v", first)
	}
	second, _ := msgs[1].(map[string]any)
	if second["role"] != "user" || second["content"] != "问题正文" {
		t.Fatalf("user msg=%v", second)
	}
}
