package channel

import (
	"context"
	"testing"
)

func TestBackfillBotMachinesNilManagerIsNoop(t *testing.T) {
	var m *Manager
	assigned, err := m.BackfillBotMachines(context.Background())
	if err != nil || assigned != 0 {
		t.Fatalf("assigned=%d err=%v", assigned, err)
	}
}
