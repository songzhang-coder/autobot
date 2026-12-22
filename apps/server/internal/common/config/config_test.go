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
