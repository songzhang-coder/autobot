package channel

import (
	"context"

	"autoai/agent/internal/desktop"
)

// BackfillBotMachines 把还没有助手的机器归到对应助手。
func (m *Manager) BackfillBotMachines(ctx context.Context) (int, error) {
	if m == nil {
		return 0, nil
	}
	return desktop.BackfillBotMachines(ctx, m.store, m.desktop)
}
