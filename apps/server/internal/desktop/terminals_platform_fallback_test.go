package desktop

import "testing"

// TestTerminalPlaceFallsBackToPlatformDeviceRecord 平台云桌面已绑定但终端行还没落盘时，按设备记录补出工作区位置。
func TestTerminalPlaceFallsBackToPlatformDeviceRecord(t *testing.T) {
	m := NewManager(t.TempDir())
	user := "u-place-fallback"
	rec, err := m.EnsureBotPlatformDevice(user, "bot-place", PlatformFlavorUbuntu)
	if err != nil {
		t.Fatal(err)
	}
	id := "rt-1111222233334444"
	bound, err := m.ClaimUserDevice(user, rec.Token, id)
	if err != nil {
		t.Fatal(err)
	}
	if bound.DeviceID != id {
		t.Fatalf("claimed id = %q want %q", bound.DeviceID, id)
	}
	place, err := m.TerminalPlace(user, bound.DeviceID)
	if err != nil {
		t.Fatalf("TerminalPlace fallback err = %v", err)
	}
	if place.OS != "linux" || place.WorkspaceRoot != GuestWorkspaceRoot {
		t.Fatalf("place = %+v want linux/%s", place, GuestWorkspaceRoot)
	}
	if !m.HasTerminalRecord(user, bound.DeviceID) {
		t.Fatal("fallback should remember the terminal record")
	}
}
