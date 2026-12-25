package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"autoai/agent/internal/auth"
	"autoai/agent/internal/common/app"
	"autoai/agent/internal/common/store"
	"autoai/agent/internal/testdb"
)

func newBotScopedModule(t *testing.T) (*Module, string, string, string) {
	t.Helper()
	s := store.NewFromDB(testdb.OpenDB(t))
	ctx := context.Background()
	user := "r2term" + strconv.FormatInt(time.Now().UnixNano(), 36)
	botA, err := s.InsertBot(ctx, user, "助手甲")
	if err != nil {
		t.Fatal(err)
	}
	botB, err := s.InsertBot(ctx, user, "助手乙")
	if err != nil {
		t.Fatal(err)
	}
	m := &Module{ctx: &app.AppContext{Store: s}, mgr: NewManager(t.TempDir())}
	return m, user, botA.ID, botB.ID
}

func botScopedReq(method, target, body, user string) *http.Request {
	var req *http.Request
	if body != "" {
		req = httptest.NewRequest(method, target, strings.NewReader(body))
	} else {
		req = httptest.NewRequest(method, target, nil)
	}
	req.AddCookie(&http.Cookie{Name: "ws_auth", Value: auth.CreateWebSessionWithProvider(user, "")})
	return req
}

type terminalListEnvelope struct {
	OK   bool `json:"ok"`
	Data struct {
		Terminals []map[string]any `json:"terminals"`
		Seeding   bool             `json:"seeding"`
	} `json:"data"`
}

func TestHandleTerminalsFiltersByOwnedBot(t *testing.T) {
	m, user, botA, botB := newBotScopedModule(t)
	a, err := m.mgr.CreateBotPlatformTerminal(context.Background(), user, botA, PlatformFlavorUbuntu,
		func(_ context.Context, uid string) (string, error) {
			return claimPlatform(t, m.mgr, uid, botA, PlatformFlavorUbuntu, "rt-aaaaaaaaaaaaaaaa"), nil
		})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.mgr.CreateBotPlatformTerminal(context.Background(), user, botB, PlatformFlavorUbuntu,
		func(_ context.Context, uid string) (string, error) {
			return claimPlatform(t, m.mgr, uid, botB, PlatformFlavorUbuntu, "rt-bbbbbbbbbbbbbbbb"), nil
		}); err != nil {
		t.Fatal(err)
	}

	rr := httptest.NewRecorder()
	m.handleTerminals(rr, botScopedReq(http.MethodGet, "/api/runtime/terminals?bot="+botA, "", user))
	if rr.Code != http.StatusOK {
		t.Fatalf("scoped list status = %d body=%s", rr.Code, rr.Body.String())
	}
	var env terminalListEnvelope
	if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if len(env.Data.Terminals) != 1 || env.Data.Terminals[0]["id"] != a.ID {
		t.Fatalf("bot-scoped list = %+v, want only %s", env.Data.Terminals, a.ID)
	}
	if env.Data.Seeding {
		t.Fatal("bot-scoped list must not report account-wide seeding")
	}

	rr = httptest.NewRecorder()
	m.handleTerminals(rr, botScopedReq(http.MethodGet, "/api/runtime/terminals?bot=no-such-bot", "", user))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("unknown bot status = %d body=%s", rr.Code, rr.Body.String())
	}

	rr = httptest.NewRecorder()
	m.handleTerminals(rr, botScopedReq(http.MethodGet, "/api/runtime/terminals", "", user))
	if rr.Code != http.StatusOK {
		t.Fatalf("legacy list status = %d", rr.Code)
	}
	env = terminalListEnvelope{}
	if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if len(env.Data.Terminals) != 2 {
		t.Fatalf("unscoped list = %d terminals, want 2", len(env.Data.Terminals))
	}
}

func TestHandleTerminalByIDChecksOwnedBot(t *testing.T) {
	m, user, botA, botB := newBotScopedModule(t)
	a, err := m.mgr.CreateBotPlatformTerminal(context.Background(), user, botA, PlatformFlavorUbuntu,
		func(_ context.Context, uid string) (string, error) {
			return claimPlatform(t, m.mgr, uid, botA, PlatformFlavorUbuntu, "rt-aaaaaaaaaaaaaaaa"), nil
		})
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/runtime/terminals/" + a.ID

	rr := httptest.NewRecorder()
	m.handleTerminalByID(rr, botScopedReq(http.MethodPatch, path+"?bot="+botB, `{"displayName":"被乙改名"}`, user))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("foreign bot rename status = %d body=%s", rr.Code, rr.Body.String())
	}
	if views, _ := m.mgr.ListBotTerminals(user, botA); len(views) != 1 || views[0].DisplayName == "被乙改名" {
		t.Fatalf("foreign rename must not touch terminal: %+v", views)
	}

	rr = httptest.NewRecorder()
	m.handleTerminalByID(rr, botScopedReq(http.MethodDelete, path+"?bot="+botB, "", user))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("foreign bot unbind status = %d body=%s", rr.Code, rr.Body.String())
	}

	rr = httptest.NewRecorder()
	m.handleTerminalByID(rr, botScopedReq(http.MethodPatch, path+"?bot=no-such-bot", `{"displayName":"x"}`, user))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("unknown bot rename status = %d", rr.Code)
	}

	rr = httptest.NewRecorder()
	m.handleTerminalByID(rr, botScopedReq(http.MethodPatch, path+"?bot="+botA, `{"displayName":"助手甲的机器"}`, user))
	if rr.Code != http.StatusOK {
		t.Fatalf("owner rename status = %d body=%s", rr.Code, rr.Body.String())
	}

	rr = httptest.NewRecorder()
	m.handleTerminalByID(rr, botScopedReq(http.MethodPatch, path, `{"displayName":"旧接口改名"}`, user))
	if rr.Code != http.StatusOK {
		t.Fatalf("legacy rename status = %d body=%s", rr.Code, rr.Body.String())
	}
}

func TestHandleUserDevicesBindsOwnedBotWhenGiven(t *testing.T) {
	m, user, botA, _ := newBotScopedModule(t)
	rr := httptest.NewRecorder()
	m.handleUserDevices(rr, botScopedReq(http.MethodPost, "/api/runtime/devices?bot="+botA, `{"osHint":""}`, user))
	if rr.Code != http.StatusOK {
		t.Fatalf("bot device status = %d body=%s", rr.Code, rr.Body.String())
	}
	var created struct {
		Data struct {
			Token string `json:"token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	rec, err := m.mgr.GetUserDeviceByToken(user, created.Data.Token)
	if err != nil {
		t.Fatalf("lookup ticket: %v", err)
	}
	if rec.BotID != botA {
		t.Fatalf("ticket BotID = %q, want %q", rec.BotID, botA)
	}

	rr = httptest.NewRecorder()
	m.handleUserDevices(rr, botScopedReq(http.MethodPost, "/api/runtime/devices?bot=no-such-bot", `{"osHint":""}`, user))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("unknown bot device status = %d body=%s", rr.Code, rr.Body.String())
	}

	rr = httptest.NewRecorder()
	m.handleUserDevices(rr, botScopedReq(http.MethodPost, "/api/runtime/devices", `{"osHint":""}`, user))
	if rr.Code != http.StatusOK {
		t.Fatalf("legacy device status = %d body=%s", rr.Code, rr.Body.String())
	}
	created = struct {
		Data struct {
			Token string `json:"token"`
		} `json:"data"`
	}{}
	if err := json.Unmarshal(rr.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	rec, err = m.mgr.GetUserDeviceByToken(user, created.Data.Token)
	if err != nil {
		t.Fatalf("lookup legacy ticket: %v", err)
	}
	if rec.BotID != "" {
		t.Fatalf("legacy ticket BotID = %q, want empty", rec.BotID)
	}
}

func TestHandleUserDeviceSSHBindsOwnedBotWhenGiven(t *testing.T) {
	m, user, _, botB := newBotScopedModule(t)
	rr := httptest.NewRecorder()
	m.handleUserDeviceSSH(rr, botScopedReq(http.MethodPost, "/api/runtime/devices/ssh?bot="+botB,
		`{"host":"10.0.0.5","port":22,"user":"dev"}`, user))
	if rr.Code != http.StatusOK {
		t.Fatalf("bot ssh status = %d body=%s", rr.Code, rr.Body.String())
	}
	var created struct {
		Data struct {
			Token string `json:"token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	rec, err := m.mgr.GetUserDeviceByToken(user, created.Data.Token)
	if err != nil {
		t.Fatalf("lookup ssh ticket: %v", err)
	}
	if rec.BotID != botB {
		t.Fatalf("ssh ticket BotID = %q, want %q", rec.BotID, botB)
	}

	rr = httptest.NewRecorder()
	m.handleUserDeviceSSH(rr, botScopedReq(http.MethodPost, "/api/runtime/devices/ssh?bot=no-such-bot",
		`{"host":"10.0.0.5","port":22,"user":"dev"}`, user))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("unknown bot ssh status = %d body=%s", rr.Code, rr.Body.String())
	}
}

type botScopedStarter struct {
	mgr       *Manager
	botID     string
	claimed   string
	requested string
}

func (s *botScopedStarter) Ensure(_ context.Context, _, _ string) (Desktop, error) {
	return nil, errors.New("skip")
}

func (s *botScopedStarter) Release(_, _ string) {}

func (s *botScopedStarter) claimFor(userID, botID, flavor string) (string, error) {
	rec, err := s.mgr.EnsureBotPlatformDevice(userID, botID, NormalizePlatformFlavor(flavor))
	if err != nil {
		return "", err
	}
	bound, err := s.mgr.ClaimUserDevice(userID, rec.Token, s.claimed)
	if err != nil {
		return "", err
	}
	if err := s.mgr.RememberClientTerminal(DeviceInfo{
		DeviceID: bound.DeviceID, UserID: userID, Hostname: "desk", OS: "linux", WorkspaceRoot: "/workspace",
	}); err != nil {
		return "", err
	}
	return bound.DeviceID, nil
}

func (s *botScopedStarter) EnsurePlatformDesktop(_ context.Context, userID, flavor string) (string, error) {
	return s.claimFor(userID, s.botID, flavor)
}

func (s *botScopedStarter) EnsureBotPlatformDesktop(_ context.Context, userID, botID, flavor string) (string, error) {
	s.requested = botID
	return s.claimFor(userID, botID, flavor)
}

func TestHandleCreateTerminalBindsOwnedBotWhenGiven(t *testing.T) {
	s := store.NewFromDB(testdb.OpenDB(t))
	ctx := context.Background()
	user := "r2termc" + strconv.FormatInt(time.Now().UnixNano(), 36)
	botA, err := s.InsertBot(ctx, user, "云桌甲")
	if err != nil {
		t.Fatal(err)
	}
	mgr := NewManager(t.TempDir())
	starter := &botScopedStarter{mgr: mgr, botID: botA.ID, claimed: "rt-cccccccccccccccc"}
	m := &Module{ctx: &app.AppContext{Store: s}, mgr: mgr, ensure: starter}

	rr := httptest.NewRecorder()
	m.handleTerminals(rr, botScopedReq(http.MethodPost, "/api/runtime/terminals?bot="+botA.ID,
		`{"provisionedBy":"platform","flavor":"ubuntu"}`, user))
	if rr.Code != http.StatusOK {
		t.Fatalf("bot cloud create status = %d body=%s", rr.Code, rr.Body.String())
	}
	if !mgr.BotOwnsTerminal(user, botA.ID, starter.claimed) {
		t.Fatalf("created cloud terminal not bound to bot: %s", rr.Body.String())
	}
	if starter.requested != botA.ID {
		t.Fatalf("starter asked for bot %q, want %q", starter.requested, botA.ID)
	}

	rr = httptest.NewRecorder()
	m.handleTerminals(rr, botScopedReq(http.MethodPost, "/api/runtime/terminals?bot=no-such-bot",
		`{"provisionedBy":"platform","flavor":"ubuntu"}`, user))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("unknown bot cloud create status = %d body=%s", rr.Code, rr.Body.String())
	}
}
