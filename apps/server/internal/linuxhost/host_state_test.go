package linuxhost

import "testing"

// P61-B：主机状态文件的归一化从 host.go 抽到 host_state.go，
// 保证读盘后 DeviceID/NodeID/Site/PublishHost 的首尾空白不进入后续匹配。
func TestNormalizeHostStateFileTrimsFields(t *testing.T) {
	got := normalizeHostStateFile(hostStateFile{
		DeviceID:    "  rt-abc  ",
		NodeID:      "\tlocal\n",
		Site:        " default ",
		PublishHost: " 10.0.0.1:8765 ",
	})
	if got.DeviceID != "rt-abc" {
		t.Fatalf("DeviceID = %q", got.DeviceID)
	}
	if got.NodeID != "local" {
		t.Fatalf("NodeID = %q", got.NodeID)
	}
	if got.Site != "default" {
		t.Fatalf("Site = %q", got.Site)
	}
	if got.PublishHost != "10.0.0.1:8765" {
		t.Fatalf("PublishHost = %q", got.PublishHost)
	}
}

func TestNormalizeHostStateFileKeepsEmptyOptionalFields(t *testing.T) {
	got := normalizeHostStateFile(hostStateFile{DeviceID: " rt-1 ", NodeID: "  ", Site: "\n", PublishHost: ""})
	if got.DeviceID != "rt-1" || got.NodeID != "" || got.Site != "" || got.PublishHost != "" {
		t.Fatalf("unexpected normalize result: %+v", got)
	}
}
