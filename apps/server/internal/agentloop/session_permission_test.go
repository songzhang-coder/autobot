package agentloop

import (
	"testing"
)

// P53-B：agentloop/session.go 从 770 行继续拆；权限挂起载荷的拷贝/排序/ID 枚举
// 过去内联在 ReplayPendingPermissions、AbortHard、rememberPendingPermission 里，
// 这里先用单测固定语义（排序稳定、深拷贝一层、空载荷跳过），再抽到 session_permission.go。
func TestPendingPermissionSnapshotOrdersAndCopies(t *testing.T) {
	pending := map[string]map[string]any{
		"b": {"requestId": "b", "tool": "Bash"},
		"a": {"requestId": "a"},
		"":  {},
	}
	out := pendingPermissionSnapshot(pending)
	if len(out) != 2 {
		t.Fatalf("len = %d, want 2 (empty payload skipped)", len(out))
	}
	if out[0]["requestId"] != "a" || out[1]["requestId"] != "b" {
		t.Fatalf("order = %v/%v, want a/b (stable replay)", out[0]["requestId"], out[1]["requestId"])
	}
	out[0]["mutated"] = true
	if _, ok := pending["a"]["mutated"]; ok {
		t.Fatalf("snapshot must deep-copy one level, original map was mutated")
	}
	ids := pendingPermissionIDs(pending)
	if len(ids) != 2 || ids[0] != "a" || ids[1] != "b" {
		t.Fatalf("ids = %v, want [a b]", ids)
	}
}

func TestClonePermissionDataKeepsValues(t *testing.T) {
	in := map[string]any{"requestId": "r1", "input": map[string]any{"cmd": "ls"}}
	cp := clonePermissionData(in)
	if cp["requestId"] != "r1" {
		t.Fatalf("requestId = %v", cp["requestId"])
	}
	cp["extra"] = 1
	if _, ok := in["extra"]; ok {
		t.Fatalf("clone must not alias the original map")
	}
	if clonePermissionData(nil) != nil {
		t.Fatalf("nil payload should stay nil")
	}
}
