package gateway

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"autoai/agent/internal/access"
	"autoai/agent/internal/common/wsx"
)

func TestStringFromWSValue(t *testing.T) {
	cases := []struct {
		name     string
		value    any
		fallback string
		want     string
	}{
		{"trimmed string", "  abc  ", "fb", "abc"},
		{"empty string uses fallback", "   ", "fb", "fb"},
		{"non string uses fallback", 42, "fb", "fb"},
		{"nil uses fallback", nil, "fb", "fb"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := stringFromWSValue(tc.value, tc.fallback); got != tc.want {
				t.Fatalf("stringFromWSValue(%v, %q) = %q, want %q", tc.value, tc.fallback, got, tc.want)
			}
		})
	}
}

func TestSessionIDFromWSPayload(t *testing.T) {
	sid, err := sessionIDFromWSPayload([]byte(`{"sessionId":"  s-1  "}`))
	if err != nil || sid != "s-1" {
		t.Fatalf("got (%q, %v), want (s-1, nil)", sid, err)
	}
	if _, err := sessionIDFromWSPayload([]byte(`{"sessionId":""}`)); err == nil || !strings.Contains(err.Error(), "sessionId is required") {
		t.Fatalf("missing sessionId err = %v", err)
	}
	if _, err := sessionIDFromWSPayload([]byte(`not-json`)); err == nil || !strings.Contains(err.Error(), "invalid json payload") {
		t.Fatalf("invalid json err = %v", err)
	}
}

func TestHandleSwitchSessionRejectsOtherUser(t *testing.T) {
	s := &Server{}
	var messages []string
	handled, sid := s.handleSwitchSession(
		httptest.NewRequest("GET", "/", nil).Context(),
		[]byte(`{"type":"switchSession","userId":"bob","sessionId":"s-1"}`),
		access.Principal{UserID: "alice"},
		"conn-1",
		func(v any) error {
			raw, _ := json.Marshal(v)
			messages = append(messages, string(raw))
			return nil
		},
	)
	if !handled || sid != "" {
		t.Fatalf("handled=%v sid=%q, want true and empty", handled, sid)
	}
	if len(messages) != 1 || !strings.Contains(messages[0], "不一致") {
		t.Fatalf("messages = %v, want one mismatch error", messages)
	}
}

func TestHandleSwitchSessionDraftDoesNotCreateSession(t *testing.T) {
	s := &Server{}
	var envelopes []wsx.Envelope
	handled, sid := s.handleSwitchSession(
		httptest.NewRequest("GET", "/", nil).Context(),
		[]byte(`{"type":"switchSession"}`),
		access.Principal{UserID: "alice"},
		"conn-1",
		func(v any) error {
			env, ok := v.(wsx.Envelope)
			if !ok {
				t.Fatalf("unexpected payload type %T", v)
			}
			envelopes = append(envelopes, env)
			return nil
		},
	)
	if !handled || sid != "" {
		t.Fatalf("handled=%v sid=%q, want true and empty draft", handled, sid)
	}
	if len(envelopes) != 2 {
		t.Fatalf("got %d envelopes, want 2", len(envelopes))
	}
	if envelopes[0].Type != "session.snapshot" || envelopes[1].Type != "session.ready" {
		t.Fatalf("types = %q, %q", envelopes[0].Type, envelopes[1].Type)
	}
	for _, env := range envelopes {
		data, ok := env.Data.(map[string]any)
		if !ok || data["draft"] != true || data["sessionId"] != "" || data["userId"] != "alice" {
			t.Fatalf("draft envelope data = %#v", env.Data)
		}
	}
}

func TestHandleListenAndUnlistenGuards(t *testing.T) {
	s := &Server{}
	var messages []string
	write := func(v any) error {
		raw, _ := json.Marshal(v)
		messages = append(messages, string(raw))
		return nil
	}
	// 非 listen 类型不处理
	if handled, _ := s.handleListenSession(httptest.NewRequest("GET", "/", nil).Context(), []byte(`{"type":"other"}`), access.Principal{UserID: "alice"}, "c1", write); handled {
		t.Fatal("non-listen message should be ignored")
	}
	// 空 sessionId 直接返回，不触碰 ctx
	if handled, sid := s.handleListenSession(httptest.NewRequest("GET", "/", nil).Context(), []byte(`{"type":"listen"}`), access.Principal{UserID: "alice"}, "c1", write); !handled || sid != "" {
		t.Fatalf("empty listen handled=%v sid=%q", handled, sid)
	}
	// 他人会话拒绝
	if handled, _ := s.handleListenSession(httptest.NewRequest("GET", "/", nil).Context(), []byte(`{"type":"listen","sessionId":"s-1","userId":"bob"}`), access.Principal{UserID: "alice"}, "c1", write); !handled {
		t.Fatal("mismatched listen should be handled")
	}
	if len(messages) != 1 || !strings.Contains(messages[0], "不一致") {
		t.Fatalf("messages = %v", messages)
	}
	// unlisten 只接受 type=unlisten
	if s.handleUnlistenSession([]byte(`{"type":"other","sessionId":"s-1"}`), "c1") {
		t.Fatal("non-unlisten should be ignored")
	}
	if !s.handleUnlistenSession([]byte(`{"type":"unlisten","sessionId":""}`), "c1") {
		t.Fatal("unlisten with empty sessionId should still be handled")
	}
}

func TestChannelReadyUserFallbackWithoutSession(t *testing.T) {
	s := &Server{}
	r := httptest.NewRequest("GET", "/ws", nil)
	got := s.channelReadyUser(r, "alice")
	if got["id"] != "alice" || got["user"] != "alice" || got["name"] != "alice" {
		t.Fatalf("fallback user = %#v", got)
	}
	var nilServer *Server
	got = nilServer.channelReadyUser(nil, "bob")
	if got["id"] != "bob" {
		t.Fatalf("nil server fallback = %#v", got)
	}
}
