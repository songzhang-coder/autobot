package desktop

import (
	"context"
	"strings"

	"autoai/agent/internal/common/store"
)

// BackfillBotMachines 把还没有助手的机器按当前绑定归到助手，并写上云桌面路径范围。
// 会话绑定优先；多助手绑同一台时归最近更新的助手，其余助手的绑定清空。再跑一次不再改已归属的机器。
func BackfillBotMachines(ctx context.Context, st *store.Store, mgr *Manager) (int, error) {
	if st == nil || mgr == nil {
		return 0, nil
	}
	owners, err := st.ListBotOwnerIDs(ctx)
	if err != nil {
		return 0, err
	}
	assigned := 0
	for _, userID := range owners {
		n, err := backfillUserMachines(ctx, st, mgr, userID)
		if err != nil {
			return assigned, err
		}
		assigned += n
	}
	return assigned, nil
}

func backfillUserMachines(ctx context.Context, st *store.Store, mgr *Manager, userID string) (int, error) {
	bots, err := st.ListBots(ctx, userID)
	if err != nil {
		return 0, err
	}
	before := unownedTerminals(mgr, userID)
	binds := make([]LegacyBind, 0, len(bots))
	for _, b := range bots {
		device := ""
		if env, envErr := st.GetSessionOverrideEnv(ctx, userID, b.SessionID); envErr == nil && env != nil {
			device = strings.TrimSpace(env[EnvWorkspaceDevice])
		}
		binds = append(binds, LegacyBind{
			BotID:     b.ID,
			SessionID: b.SessionID,
			UpdatedAt: b.UpdatedAt,
			DeviceID:  device,
		})
	}
	losers, err := mgr.AssignLegacyTerminals(userID, binds)
	if err != nil {
		return 0, err
	}
	for _, loser := range losers {
		if strings.TrimSpace(loser.SessionID) == "" {
			continue
		}
		_ = st.UpsertSessionOverrideEnv(ctx, userID, loser.SessionID, map[string]string{
			EnvWorkspaceDevice:          "",
			"WS_WORKSPACE_DEVICE_LABEL": "",
		})
	}
	sealOwnedDeskScopes(mgr, userID)
	if before == 0 {
		return 0, nil
	}
	return before - unownedTerminals(mgr, userID), nil
}

func unownedTerminals(mgr *Manager, userID string) int {
	views, err := mgr.ListTerminals(userID)
	if err != nil {
		return 0
	}
	n := 0
	for _, view := range views {
		if strings.TrimSpace(view.BotID) == "" {
			n++
		}
	}
	return n
}

func sealOwnedDeskScopes(mgr *Manager, userID string) {
	views, err := mgr.ListTerminals(userID)
	if err != nil {
		return
	}
	for _, view := range views {
		botID := strings.TrimSpace(view.BotID)
		if botID == "" {
			continue
		}
		mgr.stampDeviceBot(userID, view.ID, botID)
	}
}
