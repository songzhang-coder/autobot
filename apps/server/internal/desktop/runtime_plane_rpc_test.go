package desktop

import (
	"errors"
	"io/fs"
	"testing"
	"time"
)

// P74-B：runtime 控制面 RPC 响应解析与参数归一（P74 从 runtime_plane.go 抽出）。
// 协议字段是 map[string]any：数值走 float64，modTime 是 Unix 毫秒；
// 这些收敛函数此前散在 548 行的 runtime_plane.go 里，与 fs/exec/pty 业务混在一起。
func TestAsMapIntHandlesNumericTypes(t *testing.T) {
	m := map[string]any{"f": float64(3), "i": 7, "i64": int64(9), "s": "12"}
	for key, want := range map[string]int{"f": 3, "i": 7, "i64": 9, "s": 0, "missing": 0} {
		if got := asMapInt(m, key); got != want {
			t.Fatalf("asMapInt(%q) = %d, want %d", key, got, want)
		}
	}
	if got := asMapInt(nil, "f"); got != 0 {
		t.Fatalf("asMapInt(nil) = %d, want 0", got)
	}
	if got := asMapString(m, "s"); got != "12" {
		t.Fatalf("asMapString(s) = %q", got)
	}
	if got := asMapString(nil, "s"); got != "" {
		t.Fatalf("asMapString(nil) = %q, want empty", got)
	}
}

func TestMsToUnixNanoConvertsMilliseconds(t *testing.T) {
	if got, want := msToUnixNano(1500), 1500*int64(time.Millisecond); got != want {
		t.Fatalf("msToUnixNano(1500) = %d, want %d", got, want)
	}
	if got := msToUnixNano(0); got != 0 {
		t.Fatalf("msToUnixNano(0) = %d, want 0", got)
	}
}

func TestRpcErrMapsNotFoundAndMessage(t *testing.T) {
	if err := rpcErr(map[string]any{"ok": true}); err != nil {
		t.Fatalf("ok=true must be nil, got %v", err)
	}
	if err := rpcErr(nil); err == nil || err.Error() != "empty rpc result" {
		t.Fatalf("nil result = %v, want empty rpc result", err)
	}
	err := rpcErr(map[string]any{"ok": false, "message": "no such file", "code": "notFound"})
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("notFound must wrap fs.ErrNotExist, got %v", err)
	}
	if err := rpcErr(map[string]any{"ok": false, "error": "boom"}); err == nil || err.Error() != "boom" {
		t.Fatalf("error field = %v, want boom", err)
	}
	if err := rpcErr(map[string]any{"ok": false}); err == nil || err.Error() != "device rpc failed" {
		t.Fatalf("fallback = %v, want device rpc failed", err)
	}
}

func TestParseFileInfoFromMap(t *testing.T) {
	info := parseFileInfo(map[string]any{
		"name":    "a.txt",
		"size":    float64(12),
		"mode":    float64(0o644),
		"modTime": float64(1500),
		"isDir":   true,
	})
	if info.Name != "a.txt" || info.Size != 12 || info.Mode != 0o644 || info.IsDir != true {
		t.Fatalf("parseFileInfo = %+v", info)
	}
	if info.ModTime != 1500*int64(time.Millisecond) {
		t.Fatalf("modTime = %d", info.ModTime)
	}
	if got := parseFileInfo("not-a-map"); got != (FileInfo{}) {
		t.Fatalf("non-map = %+v, want zero", got)
	}
}

func TestDirEntFromMapAndParseDirEntsSkipsMalformed(t *testing.T) {
	ent, ok := dirEntFromMap(map[string]any{
		"name":    "dir",
		"size":    float64(3),
		"modTime": float64(20),
		"isDir":   true,
	})
	if !ok || ent.Name != "dir" || ent.Size != 3 || !ent.IsDir {
		t.Fatalf("dirEntFromMap = %+v ok=%v", ent, ok)
	}
	if ent.ModTime != 20*int64(time.Millisecond) {
		t.Fatalf("modTime = %d", ent.ModTime)
	}
	if _, ok := dirEntFromMap(nil); ok {
		t.Fatal("nil map must not be ok")
	}
	ents := parseDirEnts([]any{map[string]any{"name": "a"}, nil, "b"})
	if len(ents) != 1 || ents[0].Name != "a" {
		t.Fatalf("parseDirEnts = %+v, want only entry a", ents)
	}
	if got := parseDirEnts("not-a-slice"); len(got) != 0 {
		t.Fatalf("non-slice = %+v, want empty", got)
	}
}

func TestSessionExecEnvDropsIdentityVariables(t *testing.T) {
	got := sessionExecEnv([]string{"PATH=/bin", "HOME=/root", "KEEP=1", "novalue", "TMPDIR=/tmp"})
	if len(got) != 1 || got[0] != "KEEP=1" {
		t.Fatalf("sessionExecEnv = %v, want [KEEP=1]", got)
	}
}

func TestFsWriteTimeoutScalesWithSize(t *testing.T) {
	if got := fsWriteTimeout(1024); got != 60*time.Second {
		t.Fatalf("small write = %v, want 60s", got)
	}
	if got := fsWriteTimeout(64 << 20); got <= 60*time.Second {
		t.Fatalf("64MB write = %v, want > 60s", got)
	}
	if got := fsWriteTimeout(1 << 40); got != 30*time.Minute {
		t.Fatalf("huge write = %v, want 30m cap", got)
	}
}
