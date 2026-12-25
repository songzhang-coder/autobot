package agentloop

import (
	"context"
	"strings"
	"testing"

	"autoai/agent/internal/desktop"
)

type capsDesktop struct {
	desktop.Desktop
	caps []string
}

func (c capsDesktop) Capabilities() []string { return c.caps }

// TestSchedulerBotToolsFollowDesktopCapabilities 本尊会话在绑定桌面上挂远控工具：rc2 给 Computer*，cdp 给 OpenUrl/Browser*。
func TestSchedulerBotToolsFollowDesktopCapabilities(t *testing.T) {
	ws := t.TempDir()
	open := func(t *testing.T, caps []string) []string {
		t.Helper()
		s, err := Open(context.Background(), OpenOptions{
			SessionID:    "s-scheduler-tools",
			UserID:       "u-scheduler-tools",
			Streamer:     &fakeStreamer{},
			SchedulerBot: true,
			Desktop:      capsDesktop{Desktop: localDesk(ws), caps: caps},
			Snapshot:     envSnapshot(map[string]string{}),
		})
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		names := make([]string, 0, len(s.config().tools))
		for _, tool := range s.config().tools {
			names = append(names, tool.Name())
		}
		return names
	}
	has := func(names []string, want string) bool {
		for _, n := range names {
			if n == want {
				return true
			}
		}
		return false
	}
	rc2 := open(t, []string{"rc2"})
	if !has(rc2, "ListTerminals") || !has(rc2, "ComputerGetState") || has(rc2, "OpenUrl") {
		t.Fatalf("rc2 caps tools = %s", strings.Join(rc2, ","))
	}
	cdp := open(t, []string{"cdp"})
	if !has(cdp, "ListTerminals") || !has(cdp, "OpenUrl") || has(cdp, "ComputerGetState") {
		t.Fatalf("cdp caps tools = %s", strings.Join(cdp, ","))
	}
	none := open(t, nil)
	if !has(none, "ListTerminals") || has(none, "ComputerGetState") || has(none, "OpenUrl") {
		t.Fatalf("no caps tools = %s", strings.Join(none, ","))
	}
}
