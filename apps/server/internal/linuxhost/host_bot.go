package linuxhost

import (
	"context"
	"fmt"
	"strings"

	"autoai/agent/internal/desktop"
)

// EnsureBotDevice 拉起这个助手这一品类的云桌面，返回 live deviceId。
func (h *Host) EnsureBotDevice(ctx context.Context, userID, botID, flavor string) (string, error) {
	if h == nil || h.devices == nil {
		return "", fmt.Errorf("linux host unavailable")
	}
	userID = strings.TrimSpace(userID)
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return "", fmt.Errorf("bot 必填")
	}
	want := normalizeFlavor(flavor)
	if want != desktop.PlatformFlavorUbuntu {
		return "", fmt.Errorf("当前仅提供 Ubuntu 云桌面")
	}
	key := userID + "\x00" + want + "\x00" + botID
	v, err, _ := h.startGroup.Do(key, func() (any, error) {
		return h.ensureBotLocked(ctx, userID, botID, want)
	})
	if err != nil {
		return "", err
	}
	id, _ := v.(string)
	return id, nil
}

func (h *Host) ensureBotLocked(ctx context.Context, userID, botID, flavor string) (string, error) {
	rec, err := h.devices.EnsureBotPlatformDevice(userID, botID, flavor)
	if err != nil {
		return "", err
	}
	// 启动失败把错误交回这次调用。设备记录和正在跑的容器保持原样，下次再拉这台机器。
	return h.startAndWaitBot(ctx, userID, flavor, rec)
}

func (h *Host) startAndWaitBot(ctx context.Context, userID, flavor string, rec desktop.UserDeviceRecord) (string, error) {
	scope := desktop.DeskScopeKey(rec.DeskScope)
	if rec.ManagedByPlatform && scope == "" {
		return "", fmt.Errorf("云桌面缺少助手范围")
	}
	st := h.readStateFileScoped(userID, flavor, scope)
	if id := strings.TrimSpace(rec.DeviceID); desktop.IsRuntimeComputedID(id) {
		st.DeviceID = id
	}
	token := strings.TrimSpace(rec.Token)
	if token == "" {
		return "", fmt.Errorf("platform linux device token missing")
	}
	prov, st, err := h.resolveProvisioner(ctx, userID, flavor, st)
	if err != nil {
		return "", err
	}
	if id := strings.TrimSpace(prov.NodeID()); id != "" && id != LocalNodeID {
		if err := h.waitStickyWorker(ctx, id); err != nil {
			return "", err
		}
	}
	name := containerNameScoped(userID, flavor, scope)
	remote := prov.NodeID() != LocalNodeID
	workDir, err := resolveWorkDirScoped(h.devices.AgentsRoot(), userID, flavor, scope, remote)
	if err != nil {
		return "", err
	}
	if err := prov.PrepareHome(ctx, workDir); err != nil {
		return "", err
	}
	desktop.ReportProgress(ctx, "启动 "+desktop.PlatformFlavorLabel(flavor))
	runtimeURL := resolveDeskRuntimeURL(userID, h.loopbackPort, "")
	if prov.NodeID() == LocalNodeID {
		if gw, err := EnsureDeskNetwork(ctx); err == nil {
			runtimeURL = resolveDeskRuntimeURL(userID, h.loopbackPort, gw)
		}
	}
	publishHost := firstNonEmpty(st.PublishHost, prov.PublishHost())
	port, err := h.assignBotPublishPort(ctx, userID, rec.BotID, prov.NodeID())
	if err != nil {
		return "", err
	}
	spec := DeskSpec{
		Name:            name,
		UserID:          userID,
		Flavor:          flavor,
		DeskScope:       scope,
		WorkDir:         workDir,
		CursorAgent:     hostCursorAgentRoot(h.devices.AgentsRoot()),
		Image:           imageForFlavor(flavor),
		RuntimeURL:      runtimeURL,
		RuntimeToken:    token,
		PublishHost:     publishHost,
		SitePublishPort: port,
	}
	rc, err := prov.StartOrReuse(ctx, spec)
	if err != nil {
		return "", err
	}
	// 正在跑的容器里的令牌就是这台云桌面的令牌，写回设备记录后再等它连上来。
	if rc != nil {
		if running := strings.TrimSpace(rc.RuntimeToken); running != "" && running != token {
			if err := h.devices.KeepDesktopToken(userID, rec.BotID, flavor, running); err != nil {
				return "", err
			}
		}
	}
	st.NodeID = prov.NodeID()
	st.PublishHost = rc.PublishHost
	st.Site = firstNonEmpty(st.Site, defaultSite())
	_ = h.writeStateFileScoped(userID, flavor, scope, st)

	waitToken := strings.TrimSpace(token)
	if rc != nil && strings.TrimSpace(rc.RuntimeToken) != "" {
		waitToken = strings.TrimSpace(rc.RuntimeToken)
	}
	desktop.ReportProgress(ctx, "等待工作环境连回网关")
	id, err := h.waitOnline(ctx, userID, waitToken, runtimeOnlineWait)
	if err == nil {
		st.DeviceID = id
		_ = h.writeStateFileScoped(userID, flavor, scope, st)
		return id, nil
	}
	desktop.ReportProgress(ctx, "等待工作环境重连")
	id, err = h.waitOnline(ctx, userID, waitToken, runtimeOnlineWait*2)
	if err == nil {
		st.DeviceID = id
		_ = h.writeStateFileScoped(userID, flavor, scope, st)
		return id, nil
	}
	return "", fmt.Errorf("%w：Linux 工作环境未连回网关（已保留容器）: %s", desktop.ErrDeviceOffline, userID)
}

// assignBotPublishPort 这个助手在该节点上的看板预览口。绑定表已有则沿用，没有就从端口池取一口写上。
func (h *Host) assignBotPublishPort(ctx context.Context, userID, botID, nodeID string) (int, error) {
	if h == nil || h.publishPorts == nil {
		return 0, nil
	}
	userID = strings.TrimSpace(userID)
	botID = strings.TrimSpace(botID)
	nodeID = strings.TrimSpace(nodeID)
	if userID == "" || botID == "" || nodeID == "" {
		return 0, fmt.Errorf("user_id, bot_id, node_id required")
	}
	dbUsed, err := h.publishPorts.ListDeskPublishPortsOnNode(ctx, nodeID)
	if err != nil {
		return 0, err
	}
	return h.publishPorts.EnsureDeskPublishPort(ctx, userID, botID, nodeID, func() (int, error) {
		return allocateSitePublishPort(0, dbUsed)
	})
}
