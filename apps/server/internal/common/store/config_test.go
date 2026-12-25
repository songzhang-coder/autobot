package store

import (
	"context"
	"strconv"
	"testing"
	"time"

	"autoai/agent/internal/testdb"
)

func TestUpsertSessionOverrideEnvMergesAndPreservesOmittedKeys(t *testing.T) {
	ctx := context.Background()
	s := NewFromDB(testdb.OpenDB(t))

	const agent = "demo-agent"
	const sessionID = "sess-merge-cwd"
	if err := s.EnsureSessionOverrideEnv(ctx, agent, sessionID); err != nil {
		t.Fatalf("ensure: %v", err)
	}
	if err := s.UpsertSessionOverrideEnv(ctx, agent, sessionID, map[string]string{
		"CWD":            "/tmp/cwd",
		"WS_GIT_BRANCH":  "dev8525",
		"WS_GIT_REPO_ID": "repo-1",
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	// 半残 patch：不带 CWD，不得抹掉。
	if err := s.UpsertSessionOverrideEnv(ctx, agent, sessionID, map[string]string{
		"WS_GIT_BRANCH": "dev8525",
		"LLM_MODEL":     "m1",
	}); err != nil {
		t.Fatalf("merge patch: %v", err)
	}
	got, err := s.GetSessionOverrideEnv(ctx, agent, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if got["CWD"] != "/tmp/cwd" {
		t.Fatalf("cwd=%q, want preserved", got["CWD"])
	}
	if got["LLM_MODEL"] != "m1" {
		t.Fatalf("LLM_MODEL=%q, want m1", got["LLM_MODEL"])
	}
	// 空串删除键。
	if err := s.UpsertSessionOverrideEnv(ctx, agent, sessionID, map[string]string{
		"CWD": "",
	}); err != nil {
		t.Fatalf("clear cwd: %v", err)
	}
	got, err = s.GetSessionOverrideEnv(ctx, agent, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got["CWD"]; ok {
		t.Fatalf("cwd still present: %q", got["CWD"])
	}
	if got["WS_GIT_BRANCH"] != "dev8525" {
		t.Fatalf("branch=%q, want kept", got["WS_GIT_BRANCH"])
	}
}

func TestEnsureSessionOverrideEnvAllowsAgentNameEvents(t *testing.T) {
	ctx := context.Background()
	s := NewFromDB(testdb.OpenDB(t))

	const agent = "demo-agent"
	sessionID := "5e33d6c6-bf0a-4147-a346-" + strconv.FormatInt(time.Now().UnixNano(), 16)
	now := time.Now().UTC().Format(time.RFC3339Nano)

	if err := s.EnsureSessionOverrideEnv(ctx, agent, sessionID); err != nil {
		t.Fatalf("initial ensure: %v", err)
	}

	payload := `{"agent_name":"demo","session_id":"` + sessionID + `","type":"conversation.delta"}`
	if err := s.Exec(ctx, `INSERT INTO session_events (id, session_id, event_type, payload_json, created_at)
		VALUES ($1, $2, $3, $4, $5)`, "evt-demo-"+strconv.FormatInt(time.Now().UnixNano(), 36), sessionID, "conversation.delta", payload, now); err != nil {
		t.Fatal(err)
	}

	if err := s.EnsureSessionOverrideEnv(ctx, agent, sessionID); err != nil {
		t.Fatalf("ensure after demo events: %v", err)
	}
}

func TestUpsertSessionOverrideEnvSkipsNoopWrite(t *testing.T) {
	ctx := context.Background()
	s := NewFromDB(testdb.OpenDB(t))
	user := "noop-env-user"
	sid := "sess-noop-env"
	if err := s.EnsureSessionOverrideEnv(ctx, user, sid); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertSessionOverrideEnv(ctx, user, sid, map[string]string{
		"WS_WORKSPACE_DEVICE":       "rt-aaaabbbbccccdddd",
		"WS_WORKSPACE_DEVICE_LABEL": "Linux",
	}); err != nil {
		t.Fatal(err)
	}
	var before string
	if err := s.queryRow(ctx, `SELECT updated_at FROM session_overrides WHERE session_id = $1 AND owner_user_id = $2`, sid, user).Scan(&before); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond)
	if err := s.UpsertSessionOverrideEnv(ctx, user, sid, map[string]string{
		"WS_WORKSPACE_DEVICE":       "rt-aaaabbbbccccdddd",
		"WS_WORKSPACE_DEVICE_LABEL": "Linux",
	}); err != nil {
		t.Fatal(err)
	}
	var after string
	if err := s.queryRow(ctx, `SELECT updated_at FROM session_overrides WHERE session_id = $1 AND owner_user_id = $2`, sid, user).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if before != after {
		t.Fatalf("noop upsert bumped updated_at: before=%q after=%q", before, after)
	}
}

func TestQuerySessionSummariesIgnoresOverrideUpdatedAt(t *testing.T) {
	ctx := context.Background()
	s := NewFromDB(testdb.OpenDB(t))
	user := "list-override-ts-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	active := "sess-active-" + user
	idle := "sess-idle-" + user
	for _, id := range []string{active, idle} {
		if err := s.EnsureSessionOverrideEnv(ctx, user, id); err != nil {
			t.Fatal(err)
		}
	}
	// 活跃会话：sessions.updated_at 更早；空会话稍后被批量改工作环境抬高 overrides.updated_at。
	older := time.Now().UTC().Add(-2 * time.Hour).Format(time.RFC3339Nano)
	newer := time.Now().UTC().Add(-time.Minute).Format(time.RFC3339Nano)
	if _, err := s.exec(ctx, `UPDATE sessions SET updated_at = $1 WHERE id = $2`, older, active); err != nil {
		t.Fatal(err)
	}
	if _, err := s.exec(ctx, `UPDATE sessions SET updated_at = $1 WHERE id = $2`, older, idle); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertSessionOverrideEnv(ctx, user, active, map[string]string{
		"WS_WORKSPACE_DEVICE": "rt-active0000000001",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.exec(ctx, `UPDATE session_overrides SET updated_at = $1 WHERE session_id = $2`, older, active); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertSessionOverrideEnv(ctx, user, idle, map[string]string{
		"WS_WORKSPACE_DEVICE": "rt-idle000000000001",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.exec(ctx, `UPDATE session_overrides SET updated_at = $1 WHERE session_id = $2`, newer, idle); err != nil {
		t.Fatal(err)
	}
	// 活跃会话有事件，列表活动时间应跟事件走，压过空会话被抬高的 override 时间。
	evtAt := time.Now().UTC().Add(-30 * time.Second).Format(time.RFC3339Nano)
	if err := s.Exec(ctx, `INSERT INTO session_events (id, session_id, event_type, payload_json, created_at)
		VALUES ($1, $2, $3, $4, $5)`, "evt-"+active, active, "conversation.delta", `{"type":"conversation.delta"}`, evtAt); err != nil {
		t.Fatal(err)
	}
	if _, err := s.exec(ctx, `UPDATE sessions SET updated_at = $1, event_count = 1 WHERE id = $2`, evtAt, active); err != nil {
		t.Fatal(err)
	}

	rows, err := s.QuerySessionSummaries(ctx, user, SessionListQuery{Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].SessionID != active {
		t.Fatalf("limit=1 got %#v, want active session first", rows)
	}
}

func TestLatestChatWorkspaceDeviceSkipsDocker(t *testing.T) {
	ctx := context.Background()
	s := NewFromDB(testdb.OpenDB(t))
	user := "inherit-skip-docker"
	sessionDocker := "sess-docker-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	sessionLive := "sess-live-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	if err := s.EnsureSessionOverrideEnv(ctx, user, sessionDocker); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertSessionOverrideEnv(ctx, user, sessionDocker, map[string]string{
		"WS_WORKSPACE_DEVICE": "docker",
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.EnsureSessionOverrideEnv(ctx, user, sessionLive); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertSessionOverrideEnv(ctx, user, sessionLive, map[string]string{
		"WS_WORKSPACE_DEVICE":       "rt-1111222233334444",
		"WS_WORKSPACE_DEVICE_LABEL": "Linux",
	}); err != nil {
		t.Fatal(err)
	}
	botDocker, err := s.InsertBot(ctx, user, "docker助手")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.BindBotSession(ctx, user, botDocker.ID, sessionDocker); err != nil {
		t.Fatal(err)
	}
	botLive, err := s.InsertBot(ctx, user, "live助手")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.BindBotSession(ctx, user, botLive.ID, sessionLive); err != nil {
		t.Fatal(err)
	}
	device, label, err := s.LatestChatWorkspaceDevice(ctx, user)
	if err != nil {
		t.Fatal(err)
	}
	if device != "rt-1111222233334444" || label != "Linux" {
		t.Fatalf("device=%q label=%q", device, label)
	}
}

func TestListUserChatSessionIDsExcludesBotSessions(t *testing.T) {
	ctx := context.Background()
	s := NewFromDB(testdb.OpenDB(t))
	user := "user-ws-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	chat := "chat-" + user
	botMain := "bot-main-" + user
	for _, id := range []string{chat, botMain} {
		if err := s.EnsureSessionOverrideEnv(ctx, user, id); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.UpsertSessionOverrideEnv(ctx, user, chat, map[string]string{
		"WS_WORKSPACE_DEVICE": "rt-user000000000001",
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertSessionOverrideEnv(ctx, user, botMain, map[string]string{
		"WS_WORKSPACE_DEVICE": "rt-bot0000000000001",
	}); err != nil {
		t.Fatal(err)
	}
	bot, err := s.InsertBot(ctx, user, "助手")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.BindBotSession(ctx, user, bot.ID, botMain); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSessionBotID(ctx, user, botMain, bot.ID); err != nil {
		t.Fatal(err)
	}
	userIDs, err := s.ListUserChatSessionIDs(ctx, user)
	if err != nil {
		t.Fatal(err)
	}
	if len(userIDs) != 1 || userIDs[0] != chat {
		t.Fatalf("user ids=%v", userIDs)
	}
	all, err := s.ListChatSessionIDs(ctx, user)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 {
		t.Fatalf("all ids=%v", all)
	}
	device, _, err := s.LatestChatWorkspaceDevice(ctx, user)
	if err != nil {
		t.Fatal(err)
	}
	if device != "rt-bot0000000000001" {
		t.Fatalf("device=%q", device)
	}
}

func TestListChatSessionIDsSkipsArchived(t *testing.T) {
	ctx := context.Background()
	s := NewFromDB(testdb.OpenDB(t))
	user := "user-arch-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	live := "chat-live-" + user
	archived := "chat-arch-" + user
	for _, id := range []string{live, archived} {
		if err := s.MarkSessionTurnRunning(ctx, id, user); err != nil {
			t.Fatalf("mark %s: %v", id, err)
		}
		if err := s.EnsureSessionOverrideEnv(ctx, user, id); err != nil {
			t.Fatalf("ensure %s: %v", id, err)
		}
	}
	if _, err := s.exec(ctx, `UPDATE sessions SET archived_at = $2 WHERE id = $1`, archived, time.Now().UTC().Format(time.RFC3339)); err != nil {
		t.Fatalf("archive: %v", err)
	}
	all, err := s.ListChatSessionIDs(ctx, user)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 || all[0] != live {
		t.Fatalf("all ids=%v, want only %s", all, live)
	}
	userIDs, err := s.ListUserChatSessionIDs(ctx, user)
	if err != nil {
		t.Fatal(err)
	}
	if len(userIDs) != 1 || userIDs[0] != live {
		t.Fatalf("user ids=%v, want only %s", userIDs, live)
	}
}
