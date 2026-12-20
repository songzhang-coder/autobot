package linuxhost

import (
	"context"
	"fmt"
	"strings"
	"time"

	"autoai/agent/internal/desktop"
)

// AllocateBotPublishPort 新建 bot 时申请预览口（写库）；拉桌时再把该用户已申请的口绑进容器。
func (h *Host) AllocateBotPublishPort(ctx context.Context, userID, botID string) (int, error) {
	if h == nil || h.publishPorts == nil {
		return 0, nil
	}
	userID = strings.TrimSpace(userID)
	botID = strings.TrimSpace(botID)
	if userID == "" || botID == "" {
		return 0, fmt.Errorf("user_id and bot_id required")
	}
	st := h.readStateFile(userID, desktop.PlatformFlavorUbuntu)
	prov, _, err := h.resolveProvisioner(ctx, userID, desktop.PlatformFlavorUbuntu, st)
	if err != nil {
		return 0, err
	}
	nodeID := strings.TrimSpace(prov.NodeID())
	if nodeID == "" {
		nodeID = LocalNodeID
	}
	dbUsed, err := h.publishPorts.ListDeskPublishPortsOnNode(ctx, nodeID)
	if err != nil {
		return 0, err
	}
	return h.publishPorts.EnsureDeskPublishPort(ctx, userID, botID, nodeID, func() (int, error) {
		return allocateSitePublishPort(0, dbUsed)
	})
}

// listPublishPorts 读该用户在本机已申请的预览口（拉桌绑定用）。
func (h *Host) listPublishPorts(ctx context.Context, userID, nodeID string) ([]int, error) {
	if h == nil || h.publishPorts == nil {
		return nil, nil
	}
	userID = strings.TrimSpace(userID)
	nodeID = strings.TrimSpace(nodeID)
	if nodeID == "" {
		nodeID = LocalNodeID
	}
	return h.publishPorts.ListDeskPublishPortsForUserNode(ctx, userID, nodeID)
}

// resolveProvisioner 粘性选点：
//   - nodeId 空：有 desk-worker 机群则 PickReady 钉一台；无机群则钉本机 Docker（单机部署）。
//   - 已钉某 desk-worker：始终打该节点（心跳过期也保持钉点）；改钉只走 MigrateDesk。
//   - 已钉 local：本机 Docker。
func (h *Host) resolveProvisioner(ctx context.Context, userID, flavor string, st hostStateFile) (DeskProvisioner, hostStateFile, error) {
	_ = ctx
	_ = userID
	_ = flavor
	nodeID := strings.TrimSpace(st.NodeID)
	if nodeID == LocalNodeID {
		st.Site = firstNonEmpty(st.Site, defaultSite())
		st.PublishHost = firstNonEmpty(st.PublishHost, h.local.PublishHost())
		return h.local, st, nil
	}
	if nodeID == "" {
		return h.assignFirstProvisioner(st)
	}
	return h.stickyRemoteProvisioner(nodeID, st)
}

// assignFirstProvisioner 首次选点并写入 st.NodeID。
func (h *Host) assignFirstProvisioner(st hostStateFile) (DeskProvisioner, hostStateFile, error) {
	site := firstNonEmpty(st.Site, defaultSite())
	if h.nodes != nil && h.nodes.HasRemoteNodes() {
		n, ok := h.nodes.PickReady(site)
		if !ok {
			return nil, st, fmt.Errorf("desk-worker 尚未就绪，稍后重试")
		}
		st.NodeID = n.NodeID
		st.Site = n.Site
		st.PublishHost = n.PublishHost
		return NewRemoteProvisioner(*n), st, nil
	}
	st.NodeID = LocalNodeID
	st.Site = site
	st.PublishHost = firstNonEmpty(st.PublishHost, h.local.PublishHost())
	return h.local, st, nil
}

// stickyRemoteProvisioner 已钉 desk-worker：保持钉点，用登记记录拨 Worker。
func (h *Host) stickyRemoteProvisioner(nodeID string, st hostStateFile) (DeskProvisioner, hostStateFile, error) {
	if h.nodes == nil {
		return nil, st, fmt.Errorf("云桌面节点 %s 无节点表，请迁移到可用 desk-worker", nodeID)
	}
	n, ok := h.nodes.Get(nodeID)
	if !ok || n.Status == NodeRetired {
		return nil, st, fmt.Errorf("云桌面节点 %s 已不可用，请迁移到可用 desk-worker", nodeID)
	}
	st.NodeID = n.NodeID
	st.PublishHost = firstNonEmpty(st.PublishHost, n.PublishHost)
	st.Site = firstNonEmpty(st.Site, n.Site)
	return NewRemoteProvisioner(*n), st, nil
}

// isLocalNode 判断 nodeId 是否归属本机供给器（空值与 LocalNodeID 都算本机）。
func isLocalNode(nodeID string) bool {
	nodeID = strings.TrimSpace(nodeID)
	return nodeID == "" || nodeID == LocalNodeID
}

// waitStickyWorker 钉点 Worker 心跳回来后再起桌（网关刚重启时常见）。
func (h *Host) waitStickyWorker(ctx context.Context, nodeID string) error {
	nodeID = strings.TrimSpace(nodeID)
	if h == nil || h.nodes == nil || isLocalNode(nodeID) {
		return nil
	}
	deadline := time.Now().Add(runtimeOnlineWait)
	for {
		n, ok := h.nodes.Get(nodeID)
		if !ok || n.Status == NodeRetired {
			return fmt.Errorf("云桌面节点 %s 已不可用，请迁移到可用 desk-worker", nodeID)
		}
		if n.Status == NodeReady || n.Status == NodeDraining {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("等待 desk-worker %s 就绪超时", nodeID)
		}
		desktop.ReportProgress(ctx, "等待 desk-worker 就绪")
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// ProvisionerFor 按 nodeId 取供给器。
func (h *Host) ProvisionerFor(nodeID string) (DeskProvisioner, error) {
	nodeID = strings.TrimSpace(nodeID)
	if isLocalNode(nodeID) {
		return h.local, nil
	}
	n, ok := h.nodes.Get(nodeID)
	if !ok {
		return nil, fmt.Errorf("unknown node %s", nodeID)
	}
	return NewRemoteProvisioner(*n), nil
}
