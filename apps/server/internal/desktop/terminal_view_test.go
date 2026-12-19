package desktop

import (
	"testing"
	"time"
)

func TestClientDisplayLabel(t *testing.T) {
	for _, tc := range []struct{ host, id, want string }{
		{"My-Mac.local", "dev-1", "My-Mac"},
		{"  box  ", "dev-2", "box"},
		{"", "dev-3", "dev-3"},
		{"", "", ""},
	} {
		if got := clientDisplayLabel(tc.host, tc.id); got != tc.want {
			t.Fatalf("clientDisplayLabel(%q,%q) = %q, want %q", tc.host, tc.id, got, tc.want)
		}
	}
}

func TestIsAutoTerminalName(t *testing.T) {
	for _, tc := range []struct {
		name, host, id string
		want           bool
	}{
		{"", "box.local", "d1", true},
		{"工作环境", "box.local", "d1", true},
		{"本机", "box.local", "d1", true},
		{"linux", "box.local", "d1", true},
		{"box", "box.local", "d1", true},
		{"我的工作机", "box.local", "d1", false},
		{"laptop", "box.local", "d1", false},
	} {
		if got := isAutoTerminalName(tc.name, tc.host, tc.id); got != tc.want {
			t.Fatalf("isAutoTerminalName(%q,%q,%q) = %v, want %v", tc.name, tc.host, tc.id, got, tc.want)
		}
	}
}

func TestViewOfFallsBackToRecordAndMergesLiveDevice(t *testing.T) {
	var m *Manager
	row := TerminalRecord{
		ID:            "dev-1",
		Kind:          TerminalKindClient,
		DisplayName:   "工作环境",
		Hostname:      "old.local",
		OS:            "linux",
		ProvisionedBy: TerminalProvisionedByUser,
	}
	v := m.viewOf(row, nil)
	if v.DisplayName != "old" || v.Label != "old" || v.Hostname != "old.local" {
		t.Fatalf("record view = %+v", v)
	}
	if v.Online || v.WorkspaceOk || v.LastSeen != "" {
		t.Fatalf("offline record must not look online: %+v", v)
	}

	seen := time.Date(2026, 12, 19, 22, 30, 0, 123000000, time.UTC)
	live := &DeviceInfo{
		Hostname:     "new.local",
		OS:           "linux",
		Arch:         "x64",
		Version:      "0.2.35",
		Capabilities: []string{"exec", "fs", "pty"},
		LastSeen:     seen,
	}
	v = m.viewOf(row, live)
	if v.DisplayName != "new" || v.Hostname != "new.local" || !v.Online || !v.WorkspaceOk {
		t.Fatalf("live view = %+v", v)
	}
	if v.Version != "0.2.35" || v.LastSeen != seen.Format(time.RFC3339Nano) {
		t.Fatalf("live version/lastSeen = %q/%q", v.Version, v.LastSeen)
	}
	if len(v.Capabilities) != 3 {
		t.Fatalf("capabilities = %v", v.Capabilities)
	}

	custom := row
	custom.DisplayName = "我的工作机"
	if got := m.viewOf(custom, nil).DisplayName; got != "我的工作机" {
		t.Fatalf("custom display name lost: %q", got)
	}

	live.Capabilities = []string{"exec", "fs"}
	if m.viewOf(row, live).WorkspaceOk {
		t.Fatalf("missing pty must not be workspace-ready")
	}
}
