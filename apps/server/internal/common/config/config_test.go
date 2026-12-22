package config

import "testing"

func TestAddr(t *testing.T) {
	if got := (Config{Port: 8765}).Addr(); got != ":8765" {
		t.Fatalf("all interfaces: %s", got)
	}
	if got := (Config{Port: 8765, ListenHost: "127.0.0.1"}).Addr(); got != "127.0.0.1:8765" {
		t.Fatalf("loopback: %s", got)
	}
}

func TestGuestHTTPOrigin(t *testing.T) {
	cfg := Config{Port: 8765, HTTPOrigin: "http://10.0.0.5:8765/"}
	if got := cfg.GuestHTTPOrigin(); got != "http://10.0.0.5:8765" {
		t.Fatalf("GuestHTTPOrigin=%q", got)
	}
	if got := cfg.GuestHTTPOriginHost(); got != "10.0.0.5" {
		t.Fatalf("GuestHTTPOriginHost=%q", got)
	}
	empty := Config{Port: 9000}
	if got := empty.GuestHTTPOrigin(); got != "http://127.0.0.1:9000" {
		t.Fatalf("fallback=%q", got)
	}
}

func TestV2NodeLeaseSecEnv(t *testing.T) {
	t.Setenv("WS_NODE_LEASE_SEC", "")
	if got := Load().V2NodeLeaseSec; got != 90 {
		t.Fatalf("default lease=%d", got)
	}
	t.Setenv("WS_NODE_LEASE_SEC", "5")
	if got := Load().V2NodeLeaseSec; got != 5 {
		t.Fatalf("env lease=%d", got)
	}
	t.Setenv("WS_NODE_LEASE_SEC", "-3")
	if got := Load().V2NodeLeaseSec; got != 90 {
		t.Fatalf("negative lease=%d", got)
	}
}

func TestV2NodeConnLimitEnv(t *testing.T) {
	t.Setenv("WS_V2_NODE_MAX_CONNS_PER_NODE", "")
	t.Setenv("WS_V2_NODE_MAX_CONNS_TOTAL", "")
	cfg := Load()
	if cfg.V2NodeMaxConnsPerNode != 4 || cfg.V2NodeMaxConnsTotal != 1000 {
		t.Fatalf("default conn limits = %d/%d, want 4/1000", cfg.V2NodeMaxConnsPerNode, cfg.V2NodeMaxConnsTotal)
	}
	t.Setenv("WS_V2_NODE_MAX_CONNS_PER_NODE", "2")
	t.Setenv("WS_V2_NODE_MAX_CONNS_TOTAL", "7")
	cfg = Load()
	if cfg.V2NodeMaxConnsPerNode != 2 || cfg.V2NodeMaxConnsTotal != 7 {
		t.Fatalf("env conn limits = %d/%d, want 2/7", cfg.V2NodeMaxConnsPerNode, cfg.V2NodeMaxConnsTotal)
	}
	t.Setenv("WS_V2_NODE_MAX_CONNS_PER_NODE", "abc")
	t.Setenv("WS_V2_NODE_MAX_CONNS_TOTAL", "-1")
	cfg = Load()
	if cfg.V2NodeMaxConnsPerNode != 4 || cfg.V2NodeMaxConnsTotal != 1000 {
		t.Fatalf("invalid conn limits = %d/%d, want defaults", cfg.V2NodeMaxConnsPerNode, cfg.V2NodeMaxConnsTotal)
	}
}
