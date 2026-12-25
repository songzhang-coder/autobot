package bots

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"strings"

	"autoai/agent/internal/common/httpx"
	"autoai/agent/internal/desktop"
	"autoai/agent/internal/kernel"
)

var (
	errWorkspaceBusy      = errors.New("助手或长任务回合进行中，结束后再迁移")
	errWorkspaceMigrating = errors.New("助手工作环境迁移中")
	errWorkspaceRequired  = errors.New("workspaceDevice is required")
	errWorkspaceEnsure    = errors.New("workspace ensurer is required")
)

// WorkspaceEnsurer 就绪工作区并在用完后释放引用；新建 bot 时申请预览口。
type WorkspaceEnsurer interface {
	EnsureWorkspace(ctx context.Context, userID, deviceID string) (desktop.Desktop, error)
	ReleaseWorkspace(userID, deviceID string)
	AllocateBotPublishPort(ctx context.Context, userID, botID string) (int, error)
}

// SetWorkspaceEnsurer 注入工作区装配能力（channel.Manager）。
func (m *Module) SetWorkspaceEnsurer(e WorkspaceEnsurer) {
	m.workspace = e
}

// BotDesktopProvisioner 按助手准备/拆除它自己的云桌面。
type BotDesktopProvisioner interface {
	ProvisionBotDesktop(ctx context.Context, userID, botID, flavor string) (deviceID, label string, err error)
	DestroyBotDesktop(userID, botID string) error
}

// SetDesktopProvisioner 注入按助手创建云桌面的能力。
func (m *Module) SetDesktopProvisioner(p BotDesktopProvisioner) {
	m.desktops = p
}

func (m *Module) handleWorkspaceMigrate(w http.ResponseWriter, r *http.Request, user, botID string) {
	if r.Method != http.MethodPost {
		httpx.Error(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
		return
	}
	var body struct {
		WorkspaceDevice      string `json:"workspaceDevice"`
		WorkspaceDeviceLabel string `json:"workspaceDeviceLabel"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	result, err := m.migrateWorkspace(r.Context(), user, botID, body.WorkspaceDevice, body.WorkspaceDeviceLabel)
	if err != nil {
		statusOfMigrate(w, err)
		return
	}
	httpx.Success(w, result)
}

type migrateResult struct {
	WorkspaceDevice      string   `json:"workspaceDevice"`
	WorkspaceDeviceLabel string   `json:"workspaceDeviceLabel"`
	FilesCopied          int      `json:"filesCopied"`
	SessionIDs           []string `json:"sessionIds"`
}

func (m *Module) migrateWorkspace(ctx context.Context, user, botID, device, label string) (migrateResult, error) {
	device = strings.TrimSpace(device)
	label = strings.TrimSpace(label)
	botID = strings.TrimSpace(botID)
	if device == "" {
		return migrateResult{}, errWorkspaceRequired
	}
	b, err := m.ctx.Store.GetBot(ctx, user, botID)
	if err != nil {
		return migrateResult{}, err
	}
	b, err = m.ensureBound(ctx, user, b)
	if err != nil {
		return migrateResult{}, err
	}
	sessionIDs, err := m.botWorkspaceSessionIDs(ctx, user, b.ID, b.SessionID)
	if err != nil {
		return migrateResult{}, err
	}
	if err := m.rejectRunningBotSessions(sessionIDs); err != nil {
		return migrateResult{}, err
	}
	env := m.readSessionEnv(ctx, user, b.SessionID)
	srcDevice := strings.TrimSpace(env[kernel.KeyTerminal])
	if srcDevice == device {
		return migrateResult{
			WorkspaceDevice:      device,
			WorkspaceDeviceLabel: firstNonEmpty(label, strings.TrimSpace(env[kernel.KeyTerminalLabel]), device),
			FilesCopied:          0,
			SessionIDs:           sessionIDs,
		}, nil
	}
	if m.workspace == nil {
		return migrateResult{}, errWorkspaceEnsure
	}
	if !m.tryBeginBotMigrate(b.ID) {
		return migrateResult{}, errWorkspaceMigrating
	}
	defer m.endBotMigrate(b.ID)
	// 上锁后再扫一轮，挡住锁前刚开口的回合。
	if err := m.rejectRunningBotSessions(sessionIDs); err != nil {
		return migrateResult{}, err
	}

	filesCopied := 0
	srcUsable := srcDevice != "" && !strings.EqualFold(srcDevice, "docker")
	var srcDesk desktop.Desktop
	if srcUsable {
		srcDesk, err = m.workspace.EnsureWorkspace(ctx, user, srcDevice)
		if err != nil {
			return migrateResult{}, fmt.Errorf("源工作环境未就绪: %w", err)
		}
		defer m.workspace.ReleaseWorkspace(user, srcDesk.DeviceID())
	}
	dstDesk, err := m.workspace.EnsureWorkspace(ctx, user, device)
	if err != nil {
		return migrateResult{}, fmt.Errorf("目标工作环境未就绪: %w", err)
	}
	defer m.workspace.ReleaseWorkspace(user, dstDesk.DeviceID())

	if srcDesk != nil {
		cwdRoot := kernel.AssistantCWD(b.ID)
		memRel := kernel.MemoryRel(b.ID)
		memRoot := ""
		if memRel != "" {
			memRoot = path.Dir(memRel)
		}
		for _, root := range []string{cwdRoot, memRoot} {
			if root == "" {
				continue
			}
			n, copyErr := desktop.CopyWorkspaceTree(ctx, srcDesk, dstDesk, root)
			if copyErr != nil {
				return migrateResult{}, fmt.Errorf("拷贝 %s: %w", root, copyErr)
			}
			filesCopied += n
		}
		if memRel != "" {
			if err := verifyMemoryCopied(ctx, srcDesk, dstDesk, memRel); err != nil {
				return migrateResult{}, err
			}
		}
	}

	if label == "" {
		label = dstDesk.DeviceID()
	}
	patch := map[string]string{
		kernel.KeyTerminal:      device,
		kernel.KeyTerminalLabel: label,
	}
	for _, sessionID := range sessionIDs {
		if err := m.writeSessionEnv(ctx, user, sessionID, patch); err != nil {
			return migrateResult{}, err
		}
	}
	return migrateResult{
		WorkspaceDevice:      device,
		WorkspaceDeviceLabel: label,
		FilesCopied:          filesCopied,
		SessionIDs:           sessionIDs,
	}, nil
}

func (m *Module) tryBeginBotMigrate(botID string) bool {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return false
	}
	m.migrateMu.Lock()
	defer m.migrateMu.Unlock()
	if m.migrating == nil {
		m.migrating = map[string]struct{}{}
	}
	if _, ok := m.migrating[botID]; ok {
		return false
	}
	m.migrating[botID] = struct{}{}
	return true
}

func (m *Module) endBotMigrate(botID string) {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return
	}
	m.migrateMu.Lock()
	defer m.migrateMu.Unlock()
	delete(m.migrating, botID)
}

func (m *Module) isBotMigrating(botID string) bool {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return false
	}
	m.migrateMu.Lock()
	defer m.migrateMu.Unlock()
	_, ok := m.migrating[botID]
	return ok
}

func (m *Module) rejectRunningBotSessions(sessionIDs []string) error {
	if m.ctx == nil || m.ctx.Runtime == nil {
		return nil
	}
	for _, sid := range sessionIDs {
		if m.ctx.Runtime.IsSessionTurnRunning(sid) {
			return errWorkspaceBusy
		}
	}
	return nil
}

func (m *Module) botWorkspaceSessionIDs(ctx context.Context, user, botID, mainSessionID string) ([]string, error) {
	ids, err := m.ctx.Store.ListLiveSessionIDsByBot(ctx, user, botID)
	if err != nil {
		return nil, err
	}
	seen := map[string]struct{}{}
	out := make([]string, 0, len(ids)+1)
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		if _, ok := seen[id]; ok {
			return
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	add(mainSessionID)
	for _, id := range ids {
		add(id)
	}
	return out, nil
}

func verifyMemoryCopied(ctx context.Context, src, dst desktop.Executor, memRel string) error {
	srcData, _, srcErr := src.Read(ctx, memRel)
	if srcErr != nil {
		if errors.Is(srcErr, fs.ErrNotExist) {
			return nil
		}
		return srcErr
	}
	dstData, _, dstErr := dst.Read(ctx, memRel)
	if dstErr != nil {
		return fmt.Errorf("目标记忆未就绪: %w", dstErr)
	}
	if string(dstData) != string(srcData) {
		return errors.New("目标记忆内容与源不一致")
	}
	return nil
}

func statusOfMigrate(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errWorkspaceBusy), errors.Is(err, errWorkspaceMigrating):
		httpx.Error(w, http.StatusConflict, err)
	case errors.Is(err, errWorkspaceRequired), errors.Is(err, errWorkspaceEnsure):
		httpx.Error(w, http.StatusBadRequest, err)
	default:
		statusOfBot(w, err)
	}
}
