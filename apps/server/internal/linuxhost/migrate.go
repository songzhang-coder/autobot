package linuxhost

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"autoai/agent/internal/desktop"
)

// MigrateDesk 将用户品类云桌迁到目标节点：停旧桌 → 同步家目录 → 改 state → 在新节点启动。
func (h *Host) MigrateDesk(ctx context.Context, userID, flavor, toNodeID string) (hostStateFile, error) {
	if h == nil || h.devices == nil {
		return hostStateFile{}, fmt.Errorf("linux host unavailable")
	}
	userID = strings.TrimSpace(userID)
	flavor = normalizeFlavor(flavor)
	toNodeID = strings.TrimSpace(toNodeID)
	if userID == "" || toNodeID == "" {
		return hostStateFile{}, fmt.Errorf("userId and toNodeId required")
	}
	rows, err := h.devices.ListUserDevices(userID)
	if err != nil {
		return hostStateFile{}, err
	}
	var last hostStateFile
	moved := 0
	for _, rec := range rows {
		if !rec.ManagedByPlatform || normalizeFlavor(rec.PlatformFlavor) != flavor {
			continue
		}
		scope := desktop.DeskScopeKey(rec.DeskScope)
		botID := strings.TrimSpace(rec.BotID)
		if scope == "" || botID == "" {
			continue
		}
		st, err := h.migrateScopedDesk(ctx, userID, flavor, scope, botID, toNodeID)
		if err != nil {
			return st, err
		}
		last = st
		moved++
	}
	if moved > 0 {
		return last, nil
	}
	st := h.readStateFile(userID, flavor)
	fromID := firstNonEmpty(st.NodeID, LocalNodeID)
	if fromID == toNodeID {
		return st, nil
	}
	fromProv, err := h.ProvisionerFor(fromID)
	if err != nil {
		return st, err
	}
	toProv, err := h.ProvisionerFor(toNodeID)
	if err != nil {
		return st, err
	}
	name := containerNameFor(userID, flavor)
	_ = fromProv.Stop(ctx, name)

	fromRemote := fromID != LocalNodeID
	toRemote := toNodeID != LocalNodeID
	fromDir, err := resolveWorkDir(h.devices.AgentsRoot(), userID, flavor, fromRemote)
	if err != nil {
		return st, err
	}
	toDir, err := resolveWorkDir(h.devices.AgentsRoot(), userID, flavor, toRemote)
	if err != nil {
		return st, err
	}

	if err := toProv.PrepareHome(ctx, toDir); err != nil {
		return st, err
	}
	// 同路径共享盘：跳过拷贝。
	if filepath.Clean(fromDir) != filepath.Clean(toDir) || fromRemote != toRemote {
		files, err := readHomeTree(fromDir)
		if err != nil {
			// 源在远程：请 Worker 打包不在本版；仅当源本机可读时拷贝。
			if fromRemote {
				return st, fmt.Errorf("migrate from remote node requires shared storage or readable home: %w", err)
			}
			return st, err
		}
		if err := toProv.SyncHome(ctx, toDir, files); err != nil {
			return st, err
		}
	}

	_ = fromProv.Remove(ctx, name)

	st.NodeID = toNodeID
	if n, ok := h.nodes.Get(toNodeID); ok {
		st.Site = n.Site
		st.PublishHost = n.PublishHost
	} else if toNodeID == LocalNodeID {
		st.PublishHost = h.local.PublishHost()
		st.Site = firstNonEmpty(st.Site, defaultSite())
	}
	_ = h.writeStateFile(userID, flavor, st)

	// 拉起新节点上的桌面。
	if _, err := h.EnsureDevice(ctx, userID, flavor); err != nil {
		return st, err
	}
	return h.readStateFile(userID, flavor), nil
}

// migrateScopedDesk 把这台归属助手的云桌迁到目标节点：停旧桌 → 同步家目录 → 改状态 → 在新节点拉起。
func (h *Host) migrateScopedDesk(ctx context.Context, userID, flavor, scope, botID, toNodeID string) (hostStateFile, error) {
	st := h.readStateFileScoped(userID, flavor, scope)
	fromID := firstNonEmpty(st.NodeID, LocalNodeID)
	if fromID == toNodeID {
		return st, nil
	}
	fromProv, err := h.ProvisionerFor(fromID)
	if err != nil {
		return st, err
	}
	toProv, err := h.ProvisionerFor(toNodeID)
	if err != nil {
		return st, err
	}
	name := containerNameScoped(userID, flavor, scope)
	_ = fromProv.Stop(ctx, name)

	fromRemote := fromID != LocalNodeID
	toRemote := toNodeID != LocalNodeID
	fromDir, err := resolveWorkDirScoped(h.devices.AgentsRoot(), userID, flavor, scope, fromRemote)
	if err != nil {
		return st, err
	}
	toDir, err := resolveWorkDirScoped(h.devices.AgentsRoot(), userID, flavor, scope, toRemote)
	if err != nil {
		return st, err
	}

	if err := toProv.PrepareHome(ctx, toDir); err != nil {
		return st, err
	}
	// 同路径共享盘：跳过拷贝。
	if filepath.Clean(fromDir) != filepath.Clean(toDir) || fromRemote != toRemote {
		files, err := readHomeTree(fromDir)
		if err != nil {
			// 源在远程：请 Worker 打包不在本版；仅当源本机可读时拷贝。
			if fromRemote {
				return st, fmt.Errorf("migrate from remote node requires shared storage or readable home: %w", err)
			}
			return st, err
		}
		if err := toProv.SyncHome(ctx, toDir, files); err != nil {
			return st, err
		}
	}

	_ = fromProv.Remove(ctx, name)

	st.NodeID = toNodeID
	if n, ok := h.nodes.Get(toNodeID); ok {
		st.Site = n.Site
		st.PublishHost = n.PublishHost
	} else if toNodeID == LocalNodeID {
		st.PublishHost = h.local.PublishHost()
		st.Site = firstNonEmpty(st.Site, defaultSite())
	}
	_ = h.writeStateFileScoped(userID, flavor, scope, st)

	if _, err := h.EnsureBotDevice(ctx, userID, botID, flavor); err != nil {
		return st, err
	}
	return h.readStateFileScoped(userID, flavor, scope), nil
}

func readHomeTree(root string) (map[string][]byte, error) {
	root = filepath.Clean(root)
	out := map[string][]byte{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		// 限制体积：跳过过大文件（>8MiB）
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.Size() > 8<<20 {
			return nil
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		out[filepath.ToSlash(rel)] = body
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		// 空目录也合法
		_ = time.Now()
	}
	return out, nil
}

// DrainNode 将节点标为 draining，并尽量把其上的桌迁到同 site 其它 ready 节点。
func (h *Host) DrainNode(ctx context.Context, nodeID string) error {
	if h == nil || h.nodes == nil {
		return fmt.Errorf("node store unavailable")
	}
	nodeID = strings.TrimSpace(nodeID)
	n, err := h.nodes.SetStatus(nodeID, NodeDraining)
	if err != nil {
		return err
	}
	target, ok := h.nodes.PickReady(n.Site)
	if !ok {
		return nil // 仅排水，无可迁目标
	}
	// 扫本机/网关侧 state：遍历 users/*/linuxhost-*.json 成本高；简化：ListRunning 从该节点取 user。
	prov, err := h.ProvisionerFor(nodeID)
	if err != nil {
		return err
	}
	desks, err := prov.ListRunning(ctx)
	if err != nil {
		return err
	}
	for _, d := range desks {
		if d.UserID == "" {
			continue
		}
		flavor := desktop.PlatformFlavorUbuntu
		if _, err := h.MigrateDesk(ctx, d.UserID, flavor, target.NodeID); err != nil {
			return fmt.Errorf("migrate %s: %w", d.UserID, err)
		}
	}
	return nil
}
