package bots

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"autoai/agent/internal/auth"
	"autoai/agent/internal/common/app"
	"autoai/agent/internal/common/store"
	"autoai/agent/internal/testdb"
)

// TestDeleteBotDestroysBotDesktop 删助手时一并拆掉这个助手自己的云桌面。
func TestDeleteBotDestroysBotDesktop(t *testing.T) {
	s := store.NewFromDB(testdb.OpenDB(t))
	auth.ConfigureWebSessionStore(s)
	ctx := context.Background()
	user := "deldesk-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	bot, err := s.InsertBot(ctx, user, "Lead")
	if err != nil {
		t.Fatal(err)
	}
	rt := &attachStub{store: s}
	m := NewModule()
	m.ctx = &app.AppContext{Store: s, Runtime: rt}
	stub := &deskStub{}
	m.SetDesktopProvisioner(stub)
	mux := http.NewServeMux()
	if err := m.RegisterRoutes(mux); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodDelete, "/api/bots/"+bot.ID, nil)
	req.AddCookie(&http.Cookie{Name: "ws_auth", Value: auth.CreateWebSessionWithProvider(user, "local")})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete status=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(stub.destroyed) != 1 || stub.destroyed[0] != bot.ID {
		t.Fatalf("destroyed=%v want [%s]", stub.destroyed, bot.ID)
	}
	if _, err := s.GetBot(ctx, user, bot.ID); err == nil {
		t.Fatal("bot row should be deleted")
	}
}
