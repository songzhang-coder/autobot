package desktop

import (
	"strings"
	"testing"
)

func TestTerminalToMapIncludesOptionalFields(t *testing.T) {
	view := TerminalView{
		ID:              "rt-1",
		Kind:            "client",
		DisplayName:     "desk-1",
		Label:           "desk-label",
		Hostname:        "host-1",
		OS:              "linux",
		ProvisionedBy:   TerminalProvisionedByPlatform,
		PlatformFlavor:  PlatformFlavorUbuntu,
		LastSeen:        "2026-12-21T02:00:00+08:00",
		Online:          true,
		WorkspaceOk:     true,
		Capabilities:    []string{RCProtocol},
		Version:         "0.2.68",
		LatestVersion:   "0.2.68",
		UpdateAvailable: true,
	}
	out := terminalToMap(view)
	if out["id"] != "rt-1" || out["displayName"] != "desk-1" || out["provisionedBy"] != TerminalProvisionedByPlatform {
		t.Fatalf("base fields mismatch: %#v", out)
	}
	if out["online"] != true || out["workspaceOk"] != true {
		t.Fatalf("online flags mismatch: %#v", out)
	}
	caps, ok := out["capabilities"].([]string)
	if !ok || len(caps) != 1 || caps[0] != RCProtocol {
		t.Fatalf("capabilities = %#v", out["capabilities"])
	}
	if out["version"] != "0.2.68" || out["latestVersion"] != "0.2.68" || out["updateAvailable"] != true {
		t.Fatalf("version fields mismatch: %#v", out)
	}
}

func TestTerminalToMapOmitsEmptyOptionals(t *testing.T) {
	out := terminalToMap(TerminalView{ID: "rt-2", Kind: "client"})
	if len(out) != 11 {
		t.Fatalf("len(out) = %d, want 11: %#v", len(out), out)
	}
	for _, key := range []string{"capabilities", "version", "latestVersion", "updateAvailable"} {
		if _, exists := out[key]; exists {
			t.Fatalf("optional key %q must be omitted: %#v", key, out)
		}
	}
}

func TestListTerminalMapsRequiresManager(t *testing.T) {
	m := &Module{}
	_, err := m.listTerminalMaps("user-1")
	if err == nil || !strings.Contains(err.Error(), "runtime manager is required") {
		t.Fatalf("err = %v, want runtime manager is required", err)
	}
}

func TestOnUserReadyWithoutManagerIsSafe(t *testing.T) {
	m := &Module{}
	m.OnUserReady("user-1", true)
	if m.seedPlatformDesktop("user-1") {
		t.Fatalf("seedPlatformDesktop must be false without manager")
	}
}
