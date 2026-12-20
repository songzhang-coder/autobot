package desktop

import "testing"

// P56-B：终端存储与行操作抽到 terminal_store.go 后的回归。
// 找行/删行是 Rename 与 Delete 共用的路径，先测它们，避免两处各写一份偏移。
func TestFindTerminalIndex(t *testing.T) {
	rows := []TerminalRecord{{ID: "a"}, {ID: "b"}, {ID: "c"}}
	if got := findTerminalIndex(rows, "b"); got != 1 {
		t.Fatalf("find b = %d, want 1", got)
	}
	if got := findTerminalIndex(rows, "  c  "); got != 2 {
		t.Fatalf("trimmed find c = %d, want 2", got)
	}
	if got := findTerminalIndex(rows, "missing"); got != -1 {
		t.Fatalf("missing = %d, want -1", got)
	}
	if got := findTerminalIndex(nil, "a"); got != -1 {
		t.Fatalf("nil rows = %d, want -1", got)
	}
}

func TestRemoveTerminalAt(t *testing.T) {
	rows := []TerminalRecord{{ID: "a"}, {ID: "b"}, {ID: "c"}}
	out := removeTerminalAt(rows, 1)
	if len(out) != 2 || out[0].ID != "a" || out[1].ID != "c" {
		t.Fatalf("remove middle = %+v", out)
	}
	if len(rows) != 3 {
		t.Fatalf("source rows mutated: %d", len(rows))
	}
	if got := removeTerminalAt(rows, -1); len(got) != 3 || got[0].ID != "a" {
		t.Fatalf("negative index = %+v", got)
	}
	if got := removeTerminalAt(rows, 9); len(got) != 3 {
		t.Fatalf("out of range = %+v", got)
	}
}

func TestTerminalStoreRoundTrip(t *testing.T) {
	store := newTerminalStore(t.TempDir())
	if rows, err := store.load("user-a"); err != nil || len(rows) != 0 {
		t.Fatalf("missing file load = %v, %v", rows, err)
	}
	in := []TerminalRecord{
		{ID: " t1 ", Kind: " client ", DisplayName: " 本机 ", ProvisionedBy: TerminalProvisionedByUser},
		{ID: "", Kind: "client"},
	}
	if err := store.save("user-a", in); err != nil {
		t.Fatalf("save: %v", err)
	}
	out, err := store.load("user-a")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(out) != 1 {
		t.Fatalf("blank ids must be dropped, got %+v", out)
	}
	if out[0].ID != "t1" || out[0].DisplayName != "本机" || out[0].Kind != "client" {
		t.Fatalf("normalized row = %+v", out[0])
	}
	// 不同用户互不影响。
	if rows, err := store.load("user-b"); err != nil || len(rows) != 0 {
		t.Fatalf("user-b = %v, %v", rows, err)
	}
}
