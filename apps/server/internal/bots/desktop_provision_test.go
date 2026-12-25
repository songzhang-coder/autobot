package bots

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"autoai/agent/internal/common/app"
	"autoai/agent/internal/common/store"
	"autoai/agent/internal/kernel"
	"autoai/agent/internal/testdb"
)

type deskStub struct {
	deviceID  string
	label     string
	err       error
	calls     int
	lastBot   string
	destroyed []string
}

func (d *deskStub) ProvisionBotDesktop(_ context.Context, _, botID, _ string) (string, string, error) {
	d.calls++
	d.lastBot = botID
	if d.err != nil {
		return "", "", d.err
	}
	id := d.deviceID
	if id == "" {
		id = "rt-" + botID
	}
	label := d.label
	if label == "" {
		label = "Ubuntu 云桌面"
	}
	return id, label, nil
}

func (d *deskStub) DestroyBotDesktop(_ string, botID string) error {
	d.destroyed = append(d.destroyed, botID)
	return nil
}

func TestEnsureBoundProvisionsBotDesktopWhenDeviceEmpty(t *testing.T) {
	s := store.NewFromDB(testdb.OpenDB(t))
	rt := &attachStub{store: s}
	m := NewModule()
	m.ctx = &app.AppContext{Store: s, Runtime: rt}
	stub := &deskStub{}
	m.SetDesktopProvisioner(stub)
	ctx := context.Background()
	user := "provision-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	bot, err := s.InsertBot(ctx, user, "Lead")
	if err != nil {
		t.Fatal(err)
	}
	bot, err = m.ensureBound(ctx, user, bot)
	if err != nil {
		t.Fatal(err)
	}
	if stub.calls != 1 || stub.lastBot != bot.ID {
		t.Fatalf("provision calls=%d lastBot=%q want 1/%q", stub.calls, stub.lastBot, bot.ID)
	}
	env, err := s.GetSessionOverrideEnv(ctx, user, bot.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if env[kernel.KeyTerminal] != "rt-"+bot.ID || env[kernel.KeyTerminalLabel] != "Ubuntu 云桌面" {
		t.Fatalf("terminal env = %v", env)
	}
}

func TestCreateBotWithFlavorProvisionsWorkspace(t *testing.T) {
	s := store.NewFromDB(testdb.OpenDB(t))
	rt := &attachStub{store: s}
	m := NewModule()
	m.ctx = &app.AppContext{Store: s, Runtime: rt}
	stub := &deskStub{}
	m.SetDesktopProvisioner(stub)
	ctx := context.Background()
	user := "flavor-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	bot, err := m.createBotWithSlots(ctx, user, "值班", "看盘", "", "", nil, "", nil, "", "", "ubuntu")
	if err != nil {
		t.Fatal(err)
	}
	if stub.calls != 1 || stub.lastBot != bot.ID {
		t.Fatalf("provision calls=%d lastBot=%q want 1/%q", stub.calls, stub.lastBot, bot.ID)
	}
	env, err := s.GetSessionOverrideEnv(ctx, user, bot.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if env[kernel.KeyTerminal] != "rt-"+bot.ID {
		t.Fatalf("terminal env = %v", env)
	}
	if env[kernel.KeyTerminalLabel] != "Ubuntu 云桌面" {
		t.Fatalf("terminal label = %q", env[kernel.KeyTerminalLabel])
	}
}

func TestCreateBotWithFlavorRejectsNonUbuntu(t *testing.T) {
	s := store.NewFromDB(testdb.OpenDB(t))
	rt := &attachStub{store: s}
	m := NewModule()
	m.ctx = &app.AppContext{Store: s, Runtime: rt}
	stub := &deskStub{}
	m.SetDesktopProvisioner(stub)
	ctx := context.Background()
	user := "badflavor-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	if _, err := m.createBotWithSlots(ctx, user, "值班", "看盘", "", "", nil, "", nil, "", "", "kylin"); err == nil || err.Error() != "flavor must be ubuntu" {
		t.Fatalf("kylin err = %v", err)
	}
	if stub.calls != 0 {
		t.Fatalf("provision calls=%d want 0", stub.calls)
	}
	rows, err := s.ListBots(ctx, user)
	if err != nil || len(rows) != 0 {
		t.Fatalf("rows=%+v err=%v want none", rows, err)
	}
	if _, err := m.createBotWithSlots(ctx, user, "值班", "看盘", "", "", nil, "", nil, "", "", ""); !errors.Is(err, errWorkspaceRequired) {
		t.Fatalf("empty device+flavor err = %v", err)
	}
}

func TestCreateBotProvisionFailureDiscardsBotRow(t *testing.T) {
	s := store.NewFromDB(testdb.OpenDB(t))
	rt := &attachStub{store: s}
	m := NewModule()
	m.ctx = &app.AppContext{Store: s, Runtime: rt}
	stub := &deskStub{err: errors.New("云桌面暂不可用")}
	m.SetDesktopProvisioner(stub)
	ctx := context.Background()
	user := "discard-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	if _, err := m.createBotWithSlots(ctx, user, "值班", "看盘", "", "", nil, "", nil, "", "", "ubuntu"); err == nil {
		t.Fatal("expected provision failure")
	}
	rows, err := s.ListBots(ctx, user)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("failed create must discard bot row, got %+v", rows)
	}
}
