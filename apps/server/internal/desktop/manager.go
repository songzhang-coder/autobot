package desktop

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

// errNoWorkspaceDevice 未选择工作空间设备。
var errNoWorkspaceDevice = errors.New("未选择工作空间设备")

// Desktop 工作空间能力面：绑定一台已上线的 runtime 设备，供 Bash/文件、画面与插件脚本共用。
//
// 路径契约（公开语义一律 guest / 设备侧路径）：
//   - Read/Write/Stat/ReadDir/Exec.Dir 只接收工作区相对路径或设备绝对路径；
//   - BindRoot / WorkspaceRoot 为设备上报的工作区根；
//   - Ensure 取得引用，用完必须 Release。
type Desktop interface {
	Executor
	UserID() string
	// Target 返回本次 Ensure 的工作空间目标。
	Target() Target
	// DeviceID 承接该工作空间的设备号（runtime 自算的 rt-*）。
	DeviceID() string
	// Capabilities 该工作空间具备的能力列表。
	Capabilities() []string
	// BindRoot 设备上报的 WorkspaceRoot（物理根在设备上）。
	BindRoot() string
	ComputerAction(ctx context.Context, action string, args map[string]any) (map[string]any, error)
	WorkspaceRoot() string
	Touch()
	ChromeCDPPort() int
	EnsureCDP(ctx context.Context) (int, error)
	OpenPty(ctx context.Context, req PtyReq) (PtyIO, error)
	Glob(ctx context.Context, req GlobReq) ([]string, error)
	Grep(ctx context.Context, req GrepReq) ([]string, error)
	KillTagged(key, value string) error
	StartProc(ctx context.Context, req ProcReq) (Proc, error)
	EnsureCursorAgent(ctx context.Context) (string, error)
	PrepareCursorAuth(ctx context.Context, authJSON []byte) (map[string]string, error)
	EnsureGit(ctx context.Context) (string, error)
	EnsureDesktop(ctx context.Context) (DesktopEnsureResult, error)
	EnsureDesktopForce(ctx context.Context) (DesktopEnsureResult, error)
	DesktopStatus(ctx context.Context) (DesktopEnsureResult, error)
}

// Manager 按 userId+deviceId 管理工作空间；Ensure 只连已在线设备，不起容器。
type Manager struct {
	agentsRoot  string
	mu          sync.Mutex
	clients     map[string]*clientDesktop // RuntimeKey → client
	devices     *DeviceRegistry
	terminals   *terminalStore
	userDevices *userDeviceStore
	// artifactsDir 无头 runtime 二进制目录。
	artifactsDir   string
	startGroup     singleflight.Group
	provisionGroup singleflight.Group
	pty            *PtyHub
	provisioner    func(ctx context.Context, userID string, d Desktop) error
	platformUnbind func(userID, deviceID string) // 解绑平台云桌面时拆容器等宿主资源
	seeding        map[string]bool               // 新用户云桌面后台创建中
	// unbindScope 解绑拆除容器前记下的家目录范围；Destroy 取走后删除。
	unbindScope sync.Map
}

// SetProvisioner 注册工作区供给实现（插件 GitLab）。
func (m *Manager) SetProvisioner(fn func(ctx context.Context, userID string, d Desktop) error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.provisioner = fn
}

// SetPlatformUnbind 注册平台云桌面解绑回调（由 linuxhost 拆除容器）。
func (m *Manager) SetPlatformUnbind(fn func(userID, deviceID string)) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.platformUnbind = fn
}

// ReadyWorkspace 工作区已在线：取得句柄并完成插件供给。调用方用完 Release。
func (m *Manager) ReadyWorkspace(ctx context.Context, userID, deviceID string) (Desktop, error) {
	d, err := m.Ensure(ctx, userID, deviceID)
	if err != nil {
		return nil, err
	}
	if !HasWorkspaceCaps(d.Capabilities()) {
		m.Release(userID, d.DeviceID())
		return nil, fmt.Errorf("该设备是远控调试机，不能作为工作环境")
	}
	if err := m.Provision(ctx, userID, d); err != nil {
		m.Release(userID, d.DeviceID())
		return nil, err
	}
	return d, nil
}

// Provision 在已 Ensure 的工作区上完成插件供给。
func (m *Manager) Provision(ctx context.Context, userID string, d Desktop) error {
	if m == nil {
		return fmt.Errorf("runtime manager is required")
	}
	if d == nil {
		return fmt.Errorf("desktop is required")
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return fmt.Errorf("userId is required")
	}
	key := userID + "|" + d.Target().Key()
	_, err, _ := m.provisionGroup.Do(key, func() (any, error) {
		m.mu.Lock()
		fn := m.provisioner
		m.mu.Unlock()
		if fn == nil {
			return nil, nil
		}
		ReportProgress(ctx, "供给工作区")
		if err := fn(ctx, userID, d); err != nil {
			return nil, err
		}
		return nil, nil
	})
	return err
}

// NewManager 构造工作空间管理器。
func NewManager(agentsRoot string) *Manager {
	root := strings.TrimSpace(agentsRoot)
	artifacts := strings.TrimSpace(os.Getenv("AUTOAI_RUNTIME_ARTIFACTS"))
	if artifacts == "" && root != "" {
		artifacts = filepath.Join(root, "runtime-artifacts")
	}
	m := &Manager{
		agentsRoot:   root,
		clients:      map[string]*clientDesktop{},
		devices:      NewDeviceRegistry(),
		terminals:    newTerminalStore(root),
		userDevices:  newUserDeviceStore(root),
		artifactsDir: artifacts,
		seeding:      map[string]bool{},
	}
	m.pty = NewPtyHub(m)
	return m
}

// Devices 返回在线设备登记表。
func (m *Manager) Devices() *DeviceRegistry {
	if m == nil {
		return nil
	}
	return m.devices
}

// Pty 返回交互 PTY 中心。
func (m *Manager) Pty() *PtyHub {
	if m == nil {
		return nil
	}
	return m.pty
}

// Ensure 保证该用户在指定设备上的工作空间句柄可用（设备须已在线）。不起宿主/容器。
func (m *Manager) Ensure(ctx context.Context, userID, deviceID string) (Desktop, error) {
	_ = ctx
	if m == nil {
		return nil, fmt.Errorf("runtime manager is required")
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return nil, fmt.Errorf("userId is required")
	}
	target, err := ParseDeviceID(deviceID)
	if err != nil {
		return nil, err
	}
	key := RuntimeKey(userID, target)
	v, err, _ := m.startGroup.Do(key, func() (any, error) {
		return m.ensureClient(userID, target)
	})
	if err != nil {
		return nil, err
	}
	d, ok := v.(*clientDesktop)
	if !ok {
		return nil, fmt.Errorf("unknown workspace type")
	}
	m.mu.Lock()
	d.refs++
	d.lastUsed = time.Now()
	out := d
	m.mu.Unlock()
	return out, nil
}

// ensureClient 绑定一台在线客户端（远控调试机只需在线；工作空间能力由 ReadyWorkspace 再验）。
func (m *Manager) ensureClient(userID string, target Target) (*clientDesktop, error) {
	ref := m.resolveDeviceRef(userID, target.Ref)
	info, err := m.devices.ResolveOnlineDevice(userID, Target{Ref: ref})
	if err != nil {
		return nil, err
	}
	key := RuntimeKey(userID, Target{Ref: info.DeviceID})
	m.mu.Lock()
	defer m.mu.Unlock()
	if d := m.clients[key]; d != nil {
		d.device = info
		d.target = Target{Ref: info.DeviceID}
		return d, nil
	}
	d := &clientDesktop{
		userID:             userID,
		device:             info,
		target:             Target{Ref: info.DeviceID},
		reg:                m.devices,
		skipDesktopInstall: m.isPlatformManagedTerminal(userID, info.DeviceID),
	}
	m.clients[key] = d
	return d, nil
}

// resolveDeviceRef 将会话里的设备引用解析为当前已绑定 id。
func (m *Manager) resolveDeviceRef(userID, ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ref
	}
	if m.devices != nil {
		if info, ok := m.devices.Get(ref); ok && info.UserID == userID {
			return ref
		}
	}
	if rec, err := m.GetUserDevice(userID, ref); err == nil {
		return rec.DeviceID
	}
	// 平台设备：会话仍写着旧 enroll 时，用当前已 claim 的平台记录。
	if rec, err := m.EnsurePlatformLinuxDevice(userID); err == nil {
		if IsRuntimeComputedID(rec.DeviceID) && (ref == rec.DeviceID || IsEnrollDeviceID(ref)) {
			return rec.DeviceID
		}
	}
	return ref
}

// Get 返回已缓存工作空间。
func (m *Manager) Get(userID, deviceID string) (Desktop, bool) {
	if m == nil {
		return nil, false
	}
	target, err := ParseDeviceID(deviceID)
	if err != nil {
		return nil, false
	}
	ref := m.resolveDeviceRef(userID, target.Ref)
	key := RuntimeKey(userID, Target{Ref: ref})
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.clients[key]
	if d == nil {
		return nil, false
	}
	return d, true
}

// Release 减少引用；归零后丢弃客户端面。
func (m *Manager) Release(userID, deviceID string) {
	if m == nil {
		return
	}
	target, err := ParseDeviceID(deviceID)
	if err != nil {
		return
	}
	ref := m.resolveDeviceRef(userID, target.Ref)
	key := RuntimeKey(userID, Target{Ref: ref})
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.clients[key]
	if d == nil {
		return
	}
	d.refs--
	if d.refs > 0 {
		return
	}
	delete(m.clients, key)
}

// Close 清空工作空间缓存（不起停容器）。
func (m *Manager) Close() {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.clients = map[string]*clientDesktop{}
	m.mu.Unlock()
}

// clientsPeek 读取已缓存客户端面（不 Ensure）；供 Touch。
func (m *Manager) clientsPeek(userID, deviceID string) *clientDesktop {
	if m == nil {
		return nil
	}
	ref := m.resolveDeviceRef(userID, deviceID)
	key := RuntimeKey(userID, Target{Ref: ref})
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.clients[key]
}
