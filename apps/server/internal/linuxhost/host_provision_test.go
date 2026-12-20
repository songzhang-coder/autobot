package linuxhost

import (
	"context"
	"testing"

	"autoai/agent/internal/desktop"
)

// P68-B：host_provision.go 拆分后的本机/远端供给器选择与预览口空存储兜底。
func TestIsLocalNodeTreatsEmptyAndLocal(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want bool
	}{
		{"", true},
		{"  ", true},
		{LocalNodeID, true},
		{" " + LocalNodeID + " ", true},
		{"w-remote-1", false},
	} {
		if got := isLocalNode(tc.in); got != tc.want {
			t.Fatalf("isLocalNode(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestProvisionerForLocalAndUnknown(t *testing.T) {
	root := t.TempDir()
	desk := desktop.NewManager(root)
	host := New(desk, "http://127.0.0.1:8765")

	if p, err := host.ProvisionerFor(""); err != nil || p != host.local {
		t.Fatalf("ProvisionerFor(\"\") = %v, %v; want local", p, err)
	}
	if p, err := host.ProvisionerFor(LocalNodeID); err != nil || p != host.local {
		t.Fatalf("ProvisionerFor(local) = %v, %v; want local", p, err)
	}
	if _, err := host.ProvisionerFor("w-missing"); err == nil {
		t.Fatal("unknown node must return an error")
	}
}

func TestAllocateBotPublishPortWithoutStore(t *testing.T) {
	host := &Host{}
	port, err := host.AllocateBotPublishPort(context.Background(), "u1", "b1")
	if err != nil || port != 0 {
		t.Fatalf("nil store: port=%d err=%v; want 0, nil", port, err)
	}
	ports, err := host.listPublishPorts(context.Background(), "u1", "")
	if err != nil || ports != nil {
		t.Fatalf("nil store list: ports=%v err=%v; want nil, nil", ports, err)
	}
}

func TestResolveProvisionerDefaultsLocalSiteAndPublishHost(t *testing.T) {
	root := t.TempDir()
	desk := desktop.NewManager(root)
	host := New(desk, "http://127.0.0.1:8765")

	prov, st, err := host.resolveProvisioner(context.Background(), "u1", desktop.PlatformFlavorUbuntu, hostStateFile{NodeID: LocalNodeID})
	if err != nil {
		t.Fatal(err)
	}
	if prov.NodeID() != LocalNodeID {
		t.Fatalf("prov node = %q, want local", prov.NodeID())
	}
	// sitePublishHost 依赖环境变量（CI 里为空），断言默认值与本地供给器口径一致，而非写死非空。
	if st.Site != defaultSite() {
		t.Fatalf("local state site = %q, want %q", st.Site, defaultSite())
	}
	if st.PublishHost != host.local.PublishHost() {
		t.Fatalf("local state publishHost = %q, want %q", st.PublishHost, host.local.PublishHost())
	}
	// 已有 publishHost 必须保留，不被本地默认值覆盖。
	_, kept, err := host.resolveProvisioner(context.Background(), "u1", desktop.PlatformFlavorUbuntu, hostStateFile{NodeID: LocalNodeID, PublishHost: "10.0.0.9:8765"})
	if err != nil {
		t.Fatal(err)
	}
	if kept.PublishHost != "10.0.0.9:8765" {
		t.Fatalf("existing publishHost must be kept, got %q", kept.PublishHost)
	}
}
