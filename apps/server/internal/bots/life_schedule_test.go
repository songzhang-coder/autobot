package bots

import (
	"strings"
	"testing"
	"time"

	"autoai/agent/internal/common/store"
)

func TestDueWakePlan(t *testing.T) {
	now := time.Date(2026, 12, 21, 8, 0, 30, 0, time.UTC)

	focus, kept, workDue := dueWakePlan(store.Bot{WakeText: `{"assistant":"6小时后核"}`}, now)
	if focus != "" || workDue || kept["assistant"] != "6小时后核" {
		t.Fatalf("future work: focus=%q kept=%v workDue=%v", focus, kept, workDue)
	}

	focus, kept, workDue = dueWakePlan(store.Bot{
		WakeText:   `{"assistant":"查活","task:w1":"长任务结束"}`,
		NextWakeAt: now.Add(-time.Minute).Format(time.RFC3339Nano),
	}, now)
	if !workDue || !strings.Contains(focus, "查活") || !strings.Contains(focus, "长任务结束") || len(kept) != 0 {
		t.Fatalf("work due: focus=%q kept=%v workDue=%v", focus, kept, workDue)
	}

	focus, kept, workDue = dueWakePlan(store.Bot{
		WakeText: `{"assistant":"查活","im-proxy":"示例丙：新稿"}`,
	}, now)
	if workDue || !strings.Contains(focus, "示例丙") || strings.Contains(focus, "查活") ||
		kept["im-proxy"] != "" || kept["assistant"] != "查活" {
		t.Fatalf("urgent block: focus=%q kept=%v workDue=%v", focus, kept, workDue)
	}

	cron := store.EncodeWakeCron([]store.WakeCronEntry{{ID: "hourly", Expr: "* * * * *", Text: "整点巡检", TZ: "UTC"}})
	focus, _, _ = dueWakePlan(store.Bot{WakeCron: cron}, time.Date(2026, 12, 21, 8, 1, 0, 0, time.UTC))
	if !strings.Contains(focus, "整点巡检") {
		t.Fatalf("cron focus=%q cron=%s", focus, cron)
	}
}
