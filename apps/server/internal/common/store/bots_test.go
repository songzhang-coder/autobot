package store

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"autoai/agent/internal/testdb"
)

func TestBotsCRUD(t *testing.T) {
	s := NewFromDB(testdb.OpenDB(t))
	ctx := context.Background()
	user := "bots-" + strconv.FormatInt(time.Now().UnixNano(), 36)

	first, err := s.InsertBot(ctx, user, "Alpha")
	if err != nil {
		t.Fatal(err)
	}
	if first.ID == "" || first.Title != "Alpha" || first.SessionID != "" {
		t.Fatalf("insert=%+v", first)
	}

	bound, err := s.BindBotSession(ctx, user, first.ID, "sess-main")
	if err != nil || bound.SessionID != "sess-main" {
		t.Fatalf("bind=%+v err=%v", bound, err)
	}

	renamed, err := s.UpdateBotTitle(ctx, user, first.ID, "Beta")
	if err != nil || renamed.Title != "Beta" {
		t.Fatalf("rename=%+v err=%v", renamed, err)
	}

	withAvatar, err := s.UpdateBotAvatar(ctx, user, first.ID, "data:image/png;base64,abc")
	if err != nil || withAvatar.AvatarURL != "data:image/png;base64,abc" {
		t.Fatalf("avatar=%+v err=%v", withAvatar, err)
	}

	second, err := s.InsertBot(ctx, user, "Gamma")
	if err != nil || second.ID == "" || second.ID == first.ID {
		t.Fatalf("second=%+v err=%v", second, err)
	}
	list, err := s.ListBots(ctx, user)
	if err != nil || len(list) != 2 {
		t.Fatalf("list=%+v err=%v", list, err)
	}

	got, err := s.GetBot(ctx, user, first.ID)
	if err != nil || got.Title != "Beta" || got.SessionID != "sess-main" {
		t.Fatalf("get=%+v err=%v", got, err)
	}

	sid, ok, err := s.DeleteBot(ctx, user, first.ID)
	if err != nil || !ok || sid != "sess-main" {
		t.Fatalf("delete sid=%s ok=%v err=%v", sid, ok, err)
	}
	list, err = s.ListBots(ctx, user)
	if err != nil || len(list) != 1 || list[0].ID != second.ID {
		t.Fatalf("after delete=%+v err=%v", list, err)
	}
}

func TestBotLifeClaimAndWakeBlocks(t *testing.T) {
	s := NewFromDB(testdb.OpenDB(t))
	ctx := context.Background()
	user := "bot-life-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	sessionID := "sess-" + user
	if err := s.EnsureSessionOverrideEnv(ctx, user, sessionID); err != nil {
		t.Fatal(err)
	}
	bot, err := s.InsertBot(ctx, user, "Duty")
	if err != nil {
		t.Fatal(err)
	}
	if bot.Status != BotStatusRunning {
		t.Fatalf("status=%q", bot.Status)
	}
	if _, err := s.BindBotSession(ctx, user, bot.ID, sessionID); err != nil {
		t.Fatal(err)
	}
	due := time.Now().UTC().Add(-time.Minute).Format(time.RFC3339Nano)
	if _, err := s.ReplaceBotWakeBlock(ctx, user, bot.ID, WakeBlockAssistant, "巡检", due); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetBotBySession(ctx, user, sessionID)
	if err != nil || got.NextWakeAt != due || BotWakeFocus(got.WakeText) != "巡检" {
		t.Fatalf("by session=%+v err=%v", got, err)
	}
	later := time.Now().UTC().Add(time.Hour).Format(time.RFC3339Nano)
	appended, err := s.AppendBotWakeBlock(ctx, user, bot.ID, "feishu", "ViewSession other", later)
	if err != nil || !strings.Contains(BotWakeFocus(appended.WakeText), "巡检") || !strings.Contains(BotWakeFocus(appended.WakeText), "ViewSession other") {
		t.Fatalf("append=%+v err=%v", appended, err)
	}
	if appended.NextWakeAt != due {
		t.Fatalf("until should keep earlier due=%q got=%q", due, appended.NextWakeAt)
	}
	laterReplace := time.Now().UTC().Add(2 * time.Hour).Format(time.RFC3339Nano)
	// 模型覆盖自己的块与闹钟；插件块独立，已更早的闹钟留下。
	overwritten, err := s.ReplaceBotWakeBlock(ctx, user, bot.ID, WakeBlockAssistant, "等人反馈", laterReplace)
	if err != nil {
		t.Fatal(err)
	}
	if overwritten.NextWakeAt != due {
		t.Fatalf("model sleep keeps earlier plugin alarm want=%q got=%q", due, overwritten.NextWakeAt)
	}
	if BotWakeFocus(overwritten.WakeText) != "等人反馈\nViewSession other" {
		t.Fatalf("model replace keeps plugin block: focus=%q", BotWakeFocus(overwritten.WakeText))
	}
	soloLater := time.Now().UTC().Add(90 * time.Minute).Format(time.RFC3339Nano)
	if _, err := s.SetBotWake(ctx, user, bot.ID, due, EncodeWakeBlocks(map[string]string{WakeBlockAssistant: "旧睡"})); err != nil {
		t.Fatal(err)
	}
	solo, err := s.ReplaceBotWakeBlock(ctx, user, bot.ID, WakeBlockAssistant, "再睡一会", soloLater)
	if err != nil {
		t.Fatal(err)
	}
	if solo.NextWakeAt != soloLater {
		t.Fatalf("model alone overwrites own alarm want=%q got=%q", soloLater, solo.NextWakeAt)
	}
	pluginDue := time.Now().UTC().Add(-time.Minute).Format(time.RFC3339Nano)
	if _, err := s.AppendBotWakeBlock(ctx, user, bot.ID, "feishu", "ViewSession other", pluginDue); err != nil {
		t.Fatal(err)
	}
	replaced, err := s.ReplaceBotWakeBlock(ctx, user, bot.ID, WakeBlockAssistant, "早报", "")
	if err != nil || BotWakeFocus(replaced.WakeText) != "早报\nViewSession other" {
		t.Fatalf("model replace keeps plugin block: %+v err=%v", replaced, err)
	}
	if replaced.NextWakeAt != pluginDue {
		t.Fatalf("empty until keeps plugin alarm want=%q got=%q", pluginDue, replaced.NextWakeAt)
	}
	// 拨回已到期，供下方 ListDueBots。
	if _, err := s.ReplaceBotWakeBlock(ctx, user, bot.ID, WakeBlockAssistant, "早报", due); err != nil {
		t.Fatal(err)
	}
	if MergeWakeFocus("a\nb", "b\nc") != "a\nb\nc" {
		t.Fatalf("merge=%q", MergeWakeFocus("a\nb", "b\nc"))
	}
	if ParseWakeBlocks("纯文本")[WakeBlockAssistant] != "纯文本" {
		t.Fatalf("legacy plain=%v", ParseWakeBlocks("纯文本"))
	}
	paused, err := s.SetBotStatus(ctx, user, bot.ID, BotStatusPaused)
	if err != nil || paused.Status != BotStatusPaused {
		t.Fatalf("pause=%+v err=%v", paused, err)
	}
	dueNow := time.Now().UTC().Format(time.RFC3339Nano)
	// ListDueBots 面向调度器，列出所有用户到期的助手；共享测试库里其它用例留下的助手也会出现，
	// 所以只看本用例的助手。
	mine := func(rows []Bot) []Bot {
		out := []Bot{}
		for _, b := range rows {
			if b.ID == bot.ID {
				out = append(out, b)
			}
		}
		return out
	}
	listed, err := s.ListDueBots(ctx, dueNow)
	if err != nil || len(mine(listed)) != 0 {
		t.Fatalf("paused list=%+v err=%v", listed, err)
	}
	if _, err := s.SetBotStatus(ctx, user, bot.ID, BotStatusRunning); err != nil {
		t.Fatal(err)
	}
	listed, err = s.ListDueBots(ctx, dueNow)
	listed = mine(listed)
	if err != nil || len(listed) != 1 || listed[0].ID != bot.ID || !strings.Contains(BotWakeFocus(listed[0].WakeText), "早报") {
		t.Fatalf("list=%+v err=%v", listed, err)
	}
	after, err := s.GetBot(ctx, user, bot.ID)
	if err != nil || after.NextWakeAt == "" {
		t.Fatalf("list must keep alarm=%+v err=%v", after, err)
	}
	if _, err := s.SetBotWake(ctx, user, bot.ID, due, "下一件"); err != nil {
		t.Fatal(err)
	}
}

func TestQuerySessionSummariesExcludesBotMain(t *testing.T) {
	s := NewFromDB(testdb.OpenDB(t))
	ctx := context.Background()
	user := "bot-sess-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	chat := "sess-chat-" + user
	botSess := "sess-bot-" + user
	for _, id := range []string{chat, botSess} {
		if err := s.EnsureSessionOverrideEnv(ctx, user, id); err != nil {
			t.Fatal(err)
		}
	}
	bot, err := s.InsertBot(ctx, user, "Solo")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.BindBotSession(ctx, user, bot.ID, botSess); err != nil {
		t.Fatal(err)
	}

	listed := func(q SessionListQuery) []string {
		rows, err := s.QuerySessionSummaries(ctx, user, q)
		if err != nil {
			t.Fatal(err)
		}
		ids := make([]string, 0, len(rows))
		for _, row := range rows {
			ids = append(ids, row.SessionID)
		}
		return ids
	}

	got := listed(SessionListQuery{})
	if containsID(got, botSess) || !containsID(got, chat) {
		t.Fatalf("default list=%v", got)
	}
	rows, err := s.QuerySessionSummaries(ctx, user, SessionListQuery{})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if NormalizeSessionBotID(row.BotID) != "" {
			t.Fatalf("ordinary list bot_id=%q session=%s", row.BotID, row.SessionID)
		}
	}
}

func TestDeleteBotDetachesTaggedSessions(t *testing.T) {
	s := NewFromDB(testdb.OpenDB(t))
	ctx := context.Background()
	user := "bot-arch-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	mainID := "main-" + user
	taggedID := "tagged-" + user
	for _, sid := range []string{mainID, taggedID} {
		if err := s.EnsureSessionOverrideEnv(ctx, user, sid); err != nil {
			t.Fatal(err)
		}
	}
	bot, err := s.InsertBot(ctx, user, "助手")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.BindBotSession(ctx, user, bot.ID, mainID); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSessionBotID(ctx, user, taggedID, bot.ID); err != nil {
		t.Fatal(err)
	}

	if id, err := s.SessionBotID(ctx, user, taggedID); err != nil || id != bot.ID {
		t.Fatalf("tagged bot_id=%q err=%v", id, err)
	}
	works, err := s.ListBotWorkSessions(ctx, user, bot.ID, mainID)
	if err != nil || len(works) != 1 || works[0].SessionID != taggedID {
		t.Fatalf("work=%+v err=%v", works, err)
	}
	live, err := s.ListLiveSessionIDSet(ctx, user, []string{mainID, taggedID, "missing-" + user})
	if err != nil || len(live) != 2 {
		t.Fatalf("live=%v err=%v", live, err)
	}
	if _, ok := live[mainID]; !ok {
		t.Fatalf("live missing main")
	}
	grouped, err := s.ListLiveBotWorkSessions(ctx, user)
	if err != nil || len(grouped[bot.ID]) != 2 {
		t.Fatalf("grouped=%v err=%v", grouped, err)
	}

	if _, ok, err := s.DeleteBot(ctx, user, bot.ID); err != nil || !ok {
		t.Fatalf("delete ok=%v err=%v", ok, err)
	}
	// 删除助手只解绑会话（清 sessions.bot_id），会话保留且可继续使用。
	for _, sid := range []string{mainID, taggedID} {
		got, err := s.LiveSessionID(ctx, user, sid)
		if err != nil || got != sid {
			t.Fatalf("live after delete session=%s id=%s err=%v", sid, got, err)
		}
		if bound, err := s.SessionBotID(ctx, user, sid); err != nil || bound != "" {
			t.Fatalf("session %s still bound to bot=%q err=%v", sid, bound, err)
		}
	}
}

func containsID(ids []string, want string) bool {
	for _, id := range ids {
		if id == want {
			return true
		}
	}
	return false
}

func TestListBotOwnerIDs(t *testing.T) {
	s := NewFromDB(testdb.OpenDB(t))
	ctx := context.Background()
	tag := strconv.FormatInt(time.Now().UnixNano(), 36)
	a, b := "owners-a-"+tag, "owners-b-"+tag
	if _, err := s.InsertBot(ctx, a, "A"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.InsertBot(ctx, b, "B"); err != nil {
		t.Fatal(err)
	}
	owners, err := s.ListBotOwnerIDs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, id := range owners {
		seen[id] = true
	}
	if !seen[a] || !seen[b] {
		t.Fatalf("owners=%v", owners)
	}
}
