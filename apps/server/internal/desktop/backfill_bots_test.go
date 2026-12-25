package desktop

import (
	"context"
	"testing"
)

func TestBackfillBotMachinesWithoutStoreIsNoop(t *testing.T) {
	assigned, err := BackfillBotMachines(context.Background(), nil, nil)
	if err != nil || assigned != 0 {
		t.Fatalf("assigned=%d err=%v", assigned, err)
	}
}
