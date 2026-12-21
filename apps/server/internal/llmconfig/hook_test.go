package llmconfig

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"autoai/agent/internal/auth"
	"autoai/agent/internal/common/app"
	"autoai/agent/internal/common/config"
	"autoai/agent/internal/common/store"
	"autoai/agent/internal/testdb"
)

func TestChangeHookFiresOnCreateUpdateDefaultDelete(t *testing.T) {
	st := store.NewFromDB(testdb.OpenDB(t))
	auth.ConfigureWebSessionStore(st)
	token := auth.CreateWebSessionWithProvider("llmconfig-hook-user", "local")
	t.Cleanup(func() { _ = st.DeleteWebSession(context.Background(), token) })
	m := NewModule()
	if err := m.Init(&app.AppContext{Store: st, Config: config.Config{}}); err != nil {
		t.Fatalf("init module: %v", err)
	}
	mux := http.NewServeMux()
	if err := m.RegisterRoutes(mux); err != nil {
		t.Fatalf("register routes: %v", err)
	}
	type call struct{ user, id, event string }
	var calls []call
	m.SetChangeHook(func(user, id, event string) {
		calls = append(calls, call{user, id, event})
	})

	code, body := doRequest(t, mux, http.MethodPost, "/api/llm/providers", token, map[string]any{
		"name": "hook-a", "protocol": "openai", "baseUrl": "https://a.example.com/v1", "model": "m-a", "apiKey": "sk-a",
	})
	if code != http.StatusCreated {
		t.Fatalf("create = %d body=%s", code, body)
	}
	var created struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &created); err != nil || created.Data.ID == "" {
		t.Fatalf("parse created: %v body=%s", err, body)
	}
	idA := created.Data.ID
	t.Cleanup(func() {
		_, _ = st.DB().Exec(`DELETE FROM llm_providers WHERE id = $1`, idA)
	})

	code, body = doRequest(t, mux, http.MethodPost, "/api/llm/providers", token, map[string]any{
		"name": "hook-b", "protocol": "openai", "baseUrl": "https://b.example.com/v1", "model": "m-b", "apiKey": "sk-b",
	})
	if code != http.StatusCreated {
		t.Fatalf("create b = %d body=%s", code, body)
	}
	var createdB struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &createdB); err != nil || createdB.Data.ID == "" {
		t.Fatalf("parse created b: %v", err)
	}
	idB := createdB.Data.ID
	t.Cleanup(func() {
		_, _ = st.DB().Exec(`DELETE FROM llm_providers WHERE id = $1`, idB)
	})

	code, body = doRequest(t, mux, http.MethodPut, "/api/llm/providers/"+idA, token, map[string]any{"name": "hook-a2"})
	if code != http.StatusOK {
		t.Fatalf("update = %d body=%s", code, body)
	}
	code, body = doRequest(t, mux, http.MethodPost, "/api/llm/providers/"+idB+"/default", token, nil)
	if code != http.StatusOK {
		t.Fatalf("set default = %d body=%s", code, body)
	}
	code, body = doRequest(t, mux, http.MethodDelete, "/api/llm/providers/"+idA, token, nil)
	if code != http.StatusOK {
		t.Fatalf("delete = %d body=%s", code, body)
	}

	want := []call{
		{"llmconfig-hook-user", idA, "created"},
		{"llmconfig-hook-user", idB, "created"},
		{"llmconfig-hook-user", idA, "updated"},
		{"llmconfig-hook-user", idB, "default"},
		{"llmconfig-hook-user", idA, "deleted"},
	}
	if len(calls) != len(want) {
		t.Fatalf("hook calls = %+v, want %d calls", calls, len(want))
	}
	for i := range want {
		if calls[i] != want[i] {
			t.Fatalf("hook[%d] = %+v, want %+v", i, calls[i], want[i])
		}
	}
}
