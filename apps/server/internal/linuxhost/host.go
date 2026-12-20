package linuxhost

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"autoai/agent/internal/desktop"

	"golang.org/x/sync/singleflight"
)

// PublishPortStore 看板预览口：新建 bot 申请一口；拉桌时读该用户在本机已申请的口。
type PublishPortStore interface {
	GetDeskPublishPort(ctx context.Context, userID, botID, nodeID string) (int, bool, error)
	EnsureDeskPublishPort(ctx context.Context, userID, botID, nodeID string, allocate func() (int, error)) (int, error)
	ListDeskPublishPortsOnNode(ctx context.Context, nodeID string) (map[int]struct{}, error)
	ListDeskPublishPortsForUserNode(ctx context.Context, userID, nodeID string) ([]int, error)
}

const (
	// LegacyDockerTerminalID 旧会话/终端 id；读时迁移到平台 Linux 设备。
	LegacyDockerTerminalID = "docker"
	runtimeOnlineWait      = 45 * time.Second
	legacyHostStateFile    = "linuxhost-device.json"
)

// DeviceSource 工作环境侧设备能力（由 desktop.Manager 实现）。
type DeviceSource interface {
	EnsurePlatformLinuxDevice(userID string, flavor ...string) (desktop.UserDeviceRecord, error)
	ReissuePlatformLinuxDevice(userID string, flavor ...string) (desktop.UserDeviceRecord, error)
	GetUserDevice(userID, deviceID string) (desktop.UserDeviceRecord, error)
	GetUserDeviceByToken(userID, token string) (desktop.UserDeviceRecord, error)
	Devices() *desktop.DeviceRegistry
	AgentsRoot() string
}

// Host 内置 Linux 图形 runtime 宿主：每用户每种品类一台常驻容器；不实现工作环境 Desktop。
// 容器只在用户解绑（Destroy）时拆除；网关重启与引用释放保持容器运行。
type Host struct {
	devices      DeviceSource
	loopbackPort int
	startGroup   singleflight.Group
	nodes        *NodeStore
	local        *LocalProvisioner
	publishPorts PublishPortStore
}

// SetPublishPorts 注入看板口绑定表（库）。
func (h *Host) SetPublishPorts(s PublishPortStore) {
	if h != nil {
		h.publishPorts = s
	}
}

type hostStateFile struct {
	DeviceID    string `json:"deviceId"`
	NodeID      string `json:"nodeId,omitempty"`
	Site        string `json:"site,omitempty"`
	PublishHost string `json:"publishHost,omitempty"`
}

// New 构造宿主；loopbackOrigin 如 http://127.0.0.1:8765。
func New(devices DeviceSource, loopbackOrigin string) *Host {
	port := originPort(loopbackOrigin)
	agentsRoot := ""
	if devices != nil {
		agentsRoot = devices.AgentsRoot()
	}
	var nodes *NodeStore
	if agentsRoot != "" {
		nodes, _ = NewNodeStore(agentsRoot)
	}
	return &Host{
		devices:      devices,
		loopbackPort: port,
		nodes:        nodes,
		local:        NewLocalProvisioner(LocalNodeID, sitePublishHost(), agentsRoot, port),
	}
}

// Nodes 返回节点表（可为 nil）。
func (h *Host) Nodes() *NodeStore {
	if h == nil {
		return nil
	}
	return h.nodes
}

// Local 返回本机供给器。
func (h *Host) Local() *LocalProvisioner {
	if h == nil {
		return nil
	}
	return h.local
}

func originPort(origin string) int {
	u, err := url.Parse(strings.TrimSpace(origin))
	if err != nil {
		return 0
	}
	p, _ := strconv.Atoi(u.Port())
	return p
}

// EnsureEnrollment 保证用户有平台 Linux 安装票或已绑定设备；已 claim 时返回 rt-*，否则空串。
func (h *Host) EnsureEnrollment(userID string, flavor ...string) (string, error) {
	if h == nil || h.devices == nil {
		return "", fmt.Errorf("linux host unavailable")
	}
	userID = strings.TrimSpace(userID)
	rec, err := h.devices.EnsurePlatformLinuxDevice(userID, flavor...)
	if err != nil {
		return "", err
	}
	id := strings.TrimSpace(rec.DeviceID)
	if desktop.IsRuntimeComputedID(id) {
		st := h.readStateFile(userID, normalizeFlavor(rec.PlatformFlavor))
		st.DeviceID = id
		_ = h.writeStateFile(userID, normalizeFlavor(rec.PlatformFlavor), st)
		return id, nil
	}
	return "", nil
}

// DefaultDeviceID 返回已记录的平台设备 id；没有则空串。
// 只补 deviceId，不改 nodeId（首次选点留给 EnsureDevice）。
func (h *Host) DefaultDeviceID(userID string) string {
	if h == nil {
		return ""
	}
	userID = strings.TrimSpace(userID)
	for _, flavor := range []string{desktop.PlatformFlavorUbuntu, desktop.PlatformFlavorKylin} {
		if st := h.readStateFile(userID, flavor); st.DeviceID != "" {
			if rec, err := h.devices.GetUserDevice(userID, st.DeviceID); err == nil {
				return rec.DeviceID
			}
		}
	}
	rec, err := h.devices.EnsurePlatformLinuxDevice(userID, desktop.PlatformFlavorUbuntu)
	if err != nil {
		return ""
	}
	id := strings.TrimSpace(rec.DeviceID)
	if !desktop.IsRuntimeComputedID(id) {
		return ""
	}
	st := h.readStateFile(userID, desktop.PlatformFlavorUbuntu)
	st.DeviceID = id
	_ = h.writeStateFile(userID, desktop.PlatformFlavorUbuntu, st)
	return id
}

// Owns 设备是否由本宿主管理（含旧 id docker）。
func (h *Host) Owns(userID, deviceID string) bool {
	if h == nil || h.devices == nil {
		return false
	}
	userID = strings.TrimSpace(userID)
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		return false
	}
	if strings.EqualFold(deviceID, LegacyDockerTerminalID) {
		return true
	}
	for _, flavor := range []string{desktop.PlatformFlavorUbuntu, desktop.PlatformFlavorKylin} {
		if st := h.readStateFile(userID, flavor); st.DeviceID != "" && deviceID == st.DeviceID {
			return true
		}
	}
	if rec, err := h.devices.GetUserDevice(userID, deviceID); err == nil && rec.ManagedByPlatform {
		return true
	}
	return false
}

func (h *Host) flavorOfDevice(userID, deviceID string) string {
	if h == nil || h.devices == nil {
		return desktop.PlatformFlavorUbuntu
	}
	if rec, err := h.devices.GetUserDevice(userID, deviceID); err == nil && rec.ManagedByPlatform {
		return normalizeFlavor(rec.PlatformFlavor)
	}
	for _, flavor := range []string{desktop.PlatformFlavorUbuntu, desktop.PlatformFlavorKylin} {
		if h.readStateFile(userID, flavor).DeviceID == deviceID {
			return flavor
		}
	}
	return desktop.PlatformFlavorUbuntu
}

// EnsureIfOwned 仅当 deviceID 属本宿主时拉起对应品类容器并等到 runtime 上线。
// 已下架品类（如麒麟）改拉当前上架的 Ubuntu 云桌面。
func (h *Host) EnsureIfOwned(ctx context.Context, userID, deviceID string) (liveID string, handled bool, err error) {
	if h == nil {
		return strings.TrimSpace(deviceID), false, nil
	}
	userID = strings.TrimSpace(userID)
	deviceID = strings.TrimSpace(deviceID)
	if !h.Owns(userID, deviceID) {
		return deviceID, false, nil
	}
	flavor := h.flavorOfDevice(userID, deviceID)
	if flavor != desktop.PlatformFlavorUbuntu {
		flavor = desktop.PlatformFlavorUbuntu
	}
	id, err := h.EnsureDevice(ctx, userID, flavor)
	if err != nil {
		return "", true, err
	}
	return id, true, nil
}

// EnsureDevice 保证指定品类内置容器在跑且 runtime 已用用户设备令牌连回；返回 live deviceId。
func (h *Host) EnsureDevice(ctx context.Context, userID string, flavor ...string) (string, error) {
	if h == nil || h.devices == nil {
		return "", fmt.Errorf("linux host unavailable")
	}
	userID = strings.TrimSpace(userID)
	want := desktop.PlatformFlavorUbuntu
	if len(flavor) > 0 {
		want = normalizeFlavor(flavor[0])
	}
	if want != desktop.PlatformFlavorUbuntu {
		return "", fmt.Errorf("当前仅提供 Ubuntu 云桌面")
	}
	key := userID + "\x00" + want
	v, err, _ := h.startGroup.Do(key, func() (any, error) {
		return h.ensureDeviceLocked(ctx, userID, want)
	})
	if err != nil {
		return "", err
	}
	id, _ := v.(string)
	return id, nil
}

func (h *Host) ensureDeviceLocked(ctx context.Context, userID, flavor string) (string, error) {
	flavor = normalizeFlavor(flavor)
	rec, err := h.devices.EnsurePlatformLinuxDevice(userID, flavor)
	if err != nil {
		return "", err
	}
	claimed := strings.TrimSpace(rec.DeviceID)
	recreate := false
	if desktop.IsRuntimeComputedID(claimed) {
		if live := workspaceMachineDeviceID(userID, flavor, h.devices.AgentsRoot()); live != "" && live != claimed {
			desktop.ReportProgress(ctx, "重建云桌面凭证")
			fresh, reissueErr := h.devices.ReissuePlatformLinuxDevice(userID, flavor)
			if reissueErr != nil {
				return "", reissueErr
			}
			rec = fresh
			recreate = true
		}
	}
	id, err := h.startAndWait(ctx, userID, flavor, rec, recreate)
	if err == nil {
		return id, nil
	}
	if recreate {
		return "", err
	}
	desktop.ReportProgress(ctx, "重建云桌面凭证")
	fresh, reissueErr := h.devices.ReissuePlatformLinuxDevice(userID, flavor)
	if reissueErr != nil {
		return "", err
	}
	return h.startAndWait(ctx, userID, flavor, fresh, true)
}

func workspaceMachineDeviceID(userID, flavor, agentsRoot string) string {
	userDir, err := desktop.UserDir(agentsRoot, userID)
	if err != nil {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(workspaceDir(userDir, flavor), ".config", "autoai", "machine-id"))
	if err != nil {
		return ""
	}
	key := strings.TrimSpace(string(raw))
	if key == "" {
		return ""
	}
	return desktop.RuntimeDeviceIDFromMachineKey(key)
}

func (h *Host) startAndWait(ctx context.Context, userID, flavor string, rec desktop.UserDeviceRecord, recreate bool) (string, error) {
	st := h.readStateFile(userID, flavor)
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
	name := containerNameFor(userID, flavor)
	if recreate {
		_ = prov.Remove(ctx, name)
		if flavor == desktop.PlatformFlavorUbuntu && prov.NodeID() == LocalNodeID {
			_ = prov.Remove(ctx, legacyContainerName(userID))
		}
	}
	remote := prov.NodeID() != LocalNodeID
	workDir, err := resolveWorkDir(h.devices.AgentsRoot(), userID, flavor, remote)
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
	ports, err := h.listPublishPorts(ctx, userID, prov.NodeID())
	if err != nil {
		return "", err
	}
	spec := DeskSpec{
		Name:             name,
		UserID:           userID,
		Flavor:           flavor,
		WorkDir:          workDir,
		CursorAgent:      hostCursorAgentRoot(h.devices.AgentsRoot()),
		Image:            imageForFlavor(flavor),
		RuntimeURL:       runtimeURL,
		RuntimeToken:     token,
		PublishHost:      publishHost,
		SitePublishPorts: ports,
	}
	rc, err := prov.StartOrReuse(ctx, spec)
	if err != nil {
		return "", err
	}
	st.NodeID = prov.NodeID()
	st.PublishHost = rc.PublishHost
	st.Site = firstNonEmpty(st.Site, defaultSite())
	_ = h.writeStateFile(userID, flavor, st)

	waitToken := strings.TrimSpace(token)
	if rc != nil && strings.TrimSpace(rc.RuntimeToken) != "" {
		waitToken = strings.TrimSpace(rc.RuntimeToken)
	}
	desktop.ReportProgress(ctx, "等待工作环境连回网关")
	id, err := h.waitOnline(ctx, userID, waitToken, runtimeOnlineWait)
	if err == nil {
		st.DeviceID = id
		_ = h.writeStateFile(userID, flavor, st)
		return id, nil
	}
	desktop.ReportProgress(ctx, "等待工作环境重连")
	id, err = h.waitOnline(ctx, userID, waitToken, runtimeOnlineWait*2)
	if err == nil {
		st.DeviceID = id
		_ = h.writeStateFile(userID, flavor, st)
		return id, nil
	}
	return "", fmt.Errorf("%w：Linux 工作环境未连回网关（已保留容器）: %s", desktop.ErrDeviceOffline, userID)
}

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

// waitStickyWorker 钉点 Worker 心跳回来后再起桌（网关刚重启时常见）。
func (h *Host) waitStickyWorker(ctx context.Context, nodeID string) error {
	nodeID = strings.TrimSpace(nodeID)
	if h == nil || h.nodes == nil || nodeID == "" || nodeID == LocalNodeID {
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
	if nodeID == "" || nodeID == LocalNodeID {
		return h.local, nil
	}
	n, ok := h.nodes.Get(nodeID)
	if !ok {
		return nil, fmt.Errorf("unknown node %s", nodeID)
	}
	return NewRemoteProvisioner(*n), nil
}

func (h *Host) waitOnline(ctx context.Context, userID, token string, timeout time.Duration) (string, error) {
	reg := h.devices.Devices()
	if reg == nil {
		return "", fmt.Errorf("device registry is required")
	}
	deadline := time.Now().Add(timeout)
	for {
		rec, err := h.devices.GetUserDeviceByToken(userID, token)
		if err == nil {
			id := strings.TrimSpace(rec.DeviceID)
			if desktop.IsRuntimeComputedID(id) && reg.Push(id) != nil {
				return id, nil
			}
			if id != "" && reg.Push(id) != nil {
				return id, nil
			}
		}
		if time.Now().After(deadline) {
			return "", fmt.Errorf("%w：Linux 工作环境未连回网关: %s", desktop.ErrDeviceOffline, userID)
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// Release 工作环境引用归还；云桌面容器保持运行。
func (h *Host) Release(userID string) {
	_ = userID
}

// Destroy 用户解绑平台云桌面：拆容器、清状态文件，并删除该品类工作区目录。
func (h *Host) Destroy(userID, deviceID string) {
	if h == nil {
		return
	}
	userID = strings.TrimSpace(userID)
	deviceID = strings.TrimSpace(deviceID)
	if userID == "" {
		return
	}
	flavor := h.flavorOfDevice(userID, deviceID)
	st := h.readStateFile(userID, flavor)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	prov, _, err := h.resolveProvisioner(ctx, userID, flavor, st)
	if err == nil && prov != nil {
		_ = prov.Remove(ctx, containerNameFor(userID, flavor))
		if flavor == desktop.PlatformFlavorUbuntu && prov.NodeID() == LocalNodeID {
			_ = prov.Remove(ctx, legacyContainerName(userID))
		}
	}
	_ = h.clearState(userID, flavor)
	if flavor == desktop.PlatformFlavorUbuntu {
		_ = desktop.RemoveStateFile(h.devices.AgentsRoot(), userID, legacyHostStateFile)
	}
	_ = h.removeWorkspace(userID, flavor, st)
}

func (h *Host) clearState(userID, flavor string) error {
	return desktop.RemoveStateFile(h.devices.AgentsRoot(), userID, hostStateFileName(flavor))
}

func (h *Host) removeWorkspace(userID, flavor string, st hostStateFile) error {
	if h == nil || h.devices == nil {
		return nil
	}
	remote := strings.TrimSpace(st.NodeID) != "" && st.NodeID != LocalNodeID
	workDir, err := resolveWorkDir(h.devices.AgentsRoot(), userID, flavor, remote)
	if err != nil {
		return err
	}
	if remote {
		prov, err := h.ProvisionerFor(st.NodeID)
		if err != nil {
			return err
		}
		// Worker 侧：PrepareHome 之上用 sync 空删除不便；调 remove 后由运维清盘。本地路径仍尝试。
		_ = prov
		return nil
	}
	return os.RemoveAll(workDir)
}

// Close 网关停机钩子：云桌面容器保持运行，下次 Ensure 直接复用。
func (h *Host) Close() {}

// MigrateDeviceID 将旧 docker 终端 id 换成平台设备 id。
func (h *Host) MigrateDeviceID(userID, deviceID string) string {
	if h == nil {
		return strings.TrimSpace(deviceID)
	}
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" || strings.EqualFold(deviceID, LegacyDockerTerminalID) {
		if id, err := h.EnsureEnrollment(userID, desktop.PlatformFlavorUbuntu); err == nil {
			return id
		}
	}
	return deviceID
}
