package store

import (
	"os"
	"strings"
	"testing"
)

// P108-3：bots.go（528 行）拆成 bots.go（CRUD/状态）+ bots_slots.go（插槽读写/编解码）
// + bots_sessions.go（live session 查询 / 解绑删除）。这里守住拆分后的文件分工与行数，
// 避免再次把插槽与会话逻辑塞回主文件。
func TestBotsFilesSplit(t *testing.T) {
	read := func(name string) string {
		t.Helper()
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		return string(data)
	}
	main := read("bots.go")
	slots := read("bots_slots.go")
	sessions := read("bots_sessions.go")

	count := func(s string) int { return strings.Count(s, "\n") }
	if n := count(main); n > 260 {
		t.Fatalf("bots.go has %d lines, want <= 260", n)
	}
	if n := count(slots); n < 100 || n > 260 {
		t.Fatalf("bots_slots.go has %d lines, want 100..260", n)
	}
	if n := count(sessions); n < 120 || n > 240 {
		t.Fatalf("bots_sessions.go has %d lines, want 120..240", n)
	}

	for _, fn := range []string{
		"func (s *Store) SetBotChannelSlots(",
		"func (s *Store) FindBotByChannelSlot(",
		"func ParseSubtaskLlmSlots(",
		"func EncodeSubtaskLlmSlots(",
		"func (s *Store) SetBotLlmSlot(",
		"func (s *Store) SetBotSubtaskLlmSlots(",
		"func (s *Store) SetBotSubtaskLlmRR(",
		"func (s *Store) SetBotWakeSlots(",
	} {
		if !strings.Contains(slots, fn) {
			t.Errorf("bots_slots.go should define %s", fn)
		}
		if strings.Contains(main, fn) {
			t.Errorf("bots.go should not define %s anymore", fn)
		}
	}
	for _, fn := range []string{
		"func (s *Store) BindBotSession(",
		"func (s *Store) SessionBotID(",
		"func (s *Store) SetSessionBotID(",
		"func (s *Store) ListLiveSessionIDsByBot(",
		"func (s *Store) LiveSessionID(",
		"func (s *Store) ListLiveSessionIDSet(",
		"func (s *Store) DeleteBot(",
	} {
		if !strings.Contains(sessions, fn) {
			t.Errorf("bots_sessions.go should define %s", fn)
		}
		if strings.Contains(main, fn) {
			t.Errorf("bots.go should not define %s anymore", fn)
		}
	}
	for _, fn := range []string{
		"func (s *Store) ListBots(",
		"func (s *Store) GetBot(",
		"func (s *Store) InsertBotID(",
		"func (s *Store) UpdateBotTitle(",
		"func (s *Store) UpdateBotFastMode(",
		"func (s *Store) SetBotStatus(",
	} {
		if !strings.Contains(main, fn) {
			t.Errorf("bots.go should keep %s", fn)
		}
	}
}
