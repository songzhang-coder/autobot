package channel

import (
	"testing"

	"autoai/agent/internal/agentloop/plugins"
	"autoai/agent/internal/common/store"
)

func TestFirstBindingSession(t *testing.T) {
	if got := firstBindingSession(nil); got != "" {
		t.Fatalf("empty=%q", got)
	}
	got := firstBindingSession([]ChannelBinding{
		{SlotID: "a", BotID: "b1", SessionID: ""},
		{SlotID: "b", BotID: "b2", SessionID: "s2"},
		{SlotID: "c", BotID: "b3", SessionID: "s3"},
	})
	if got != "s2" {
		t.Fatalf("got=%q want s2", got)
	}
}

func TestListenUnboundBots(t *testing.T) {
	bots := []store.Bot{{ID: "newest"}, {ID: "older"}}
	// 没有通道或唤醒插槽的插件：每个助手一份。
	if got := listenUnboundBots(plugins.Package{Name: "bot"}, bots); len(got) != 2 {
		t.Fatalf("no-slot plugin=%+v want all", got)
	}
	// 带插槽的插件：只在插槽绑定时拉起，无绑定不拉。
	withSlot := plugins.Package{Name: "slot-bot"}
	withSlot.UI.ChannelSlots.Action = "slots"
	if got := listenUnboundBots(withSlot, bots); got != nil {
		t.Fatalf("slot plugin unbound must not start: %+v", got)
	}
	if listenUnboundBots(plugins.Package{Name: "bot"}, nil) != nil {
		t.Fatal("empty bots")
	}
}
