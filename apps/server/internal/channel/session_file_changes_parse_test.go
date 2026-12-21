package channel

import "testing"

// P82-B：`session_file_changes.go` 拆出纯解析助手后补的行为锁。
// 这些函数只做文本/入参解析，不依赖 Manager 状态，拆到 _parse.go 后行为必须保持不变。
func TestCountTextLines(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   string
		want int
	}{
		{"empty", "", 0},
		{"single-no-newline", "a", 1},
		{"single-with-newline", "a\n", 1},
		{"two-lines", "a\nb", 2},
		{"two-lines-trailing", "a\nb\n", 2},
		{"blank-lines", "a\n\nb\n", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := countTextLines(tc.in); got != tc.want {
				t.Fatalf("countTextLines(%q) = %d, want %d", tc.in, got, tc.want)
			}
		})
	}
}

func TestToolMutateLineStats(t *testing.T) {
	t.Run("write", func(t *testing.T) {
		add, del := toolMutateLineStats("Write", map[string]any{"contents": "a\nb\n"})
		if add != 2 || del != 0 {
			t.Fatalf("Write = +%d/-%d, want +2/-0", add, del)
		}
	})
	t.Run("edit", func(t *testing.T) {
		add, del := toolMutateLineStats("Edit", map[string]any{"old_string": "a\n", "new_string": "a\nb"})
		if add != 2 || del != 1 {
			t.Fatalf("Edit = +%d/-%d, want +2/-1", add, del)
		}
	})
	t.Run("other", func(t *testing.T) {
		add, del := toolMutateLineStats("Read", map[string]any{"file_path": "x"})
		if add != 0 || del != 0 {
			t.Fatalf("Read = +%d/-%d, want +0/-0", add, del)
		}
	})
}
