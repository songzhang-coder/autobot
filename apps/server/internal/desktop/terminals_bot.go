package desktop

import (
	"context"
	"errors"
	"strings"
)

// 助手与终端的归属：一台机器最多属于一个助手。
// 旧数据没有 BotID 时，由 AssignLegacyTerminals 按会话绑定一次性归位。

// ListBotTerminals 只返回这个助手的机器。
func (m *Manager) ListBotTerminals(userID, botID string) ([]TerminalView, error) {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return nil, errors.New("bot 必填")
	}
	views, err := m.ListTerminals(userID)
	if err != nil {
		return nil, err
	}
	out := make([]TerminalView, 0, len(views))
	for _, v := range views {
		if strings.TrimSpace(v.BotID) == botID {
			out = append(out, v)
		}
	}
	return out, nil
}

// BotOwnsTerminal 这台机器是否属于这个助手。
func (m *Manager) BotOwnsTerminal(userID, botID, deviceID string) bool {
	deviceID = strings.TrimSpace(deviceID)
	if m == nil || deviceID == "" {
		return false
	}
	views, err := m.ListBotTerminals(userID, botID)
	if err != nil {
		return false
	}
	for _, v := range views {
		if v.ID == deviceID {
			return true
		}
	}
	return false
}

// PeekDeskScope 解绑拆除容器时取这家桌面的路径范围。优先用解绑前记下的值。
func (m *Manager) PeekDeskScope(userID, deviceID string) string {
	deviceID = strings.TrimSpace(deviceID)
	if m == nil || deviceID == "" {
		return ""
	}
	if v, ok := m.unbindScope.LoadAndDelete(deviceID); ok {
		s, _ := v.(string)
		return s
	}
	if rec, err := m.GetUserDevice(userID, deviceID); err == nil {
		return strings.TrimSpace(rec.DeskScope)
	}
	return ""
}

// LegacyBind 迁移时一个助手当前绑定的机器。
type LegacyBind struct {
	BotID     string
	SessionID string
	UpdatedAt string
	DeviceID  string
}

// LegacyLoser 同一台机器被分给更新的助手后，需要清掉绑定的助手。
type LegacyLoser struct {
	BotID     string
	SessionID string
	DeviceID  string
}

// AssignLegacyTerminals 把还没有助手的机器按绑定切走。
// 会话 WS_WORKSPACE_DEVICE 指向的机器归该助手；多助手绑同一台时归 UpdatedAt 更新的那个。
// 没人绑定的机器归最近更新的助手。返回需要清空绑定的助手。
func (m *Manager) AssignLegacyTerminals(userID string, binds []LegacyBind) ([]LegacyLoser, error) {
	if m == nil || m.terminals == nil {
		return nil, errors.New("terminal store unavailable")
	}
	userID = strings.TrimSpace(userID)
	if err := ValidateUser(userID); err != nil {
		return nil, err
	}
	m.terminals.mu.Lock()
	rows, err := m.terminals.load(userID)
	if err != nil {
		m.terminals.mu.Unlock()
		return nil, err
	}
	pending := false
	for _, row := range rows {
		if strings.TrimSpace(row.BotID) == "" && strings.TrimSpace(row.ID) != "" {
			pending = true
			break
		}
	}
	if !pending {
		m.terminals.mu.Unlock()
		return nil, nil
	}
	fallback := ""
	fallbackAt := ""
	winner := map[string]string{}
	winnerAt := map[string]string{}
	for _, b := range binds {
		botID := strings.TrimSpace(b.BotID)
		if botID == "" {
			continue
		}
		at := strings.TrimSpace(b.UpdatedAt)
		if fallback == "" || at >= fallbackAt {
			fallback = botID
			fallbackAt = at
		}
		deviceID := strings.TrimSpace(b.DeviceID)
		if deviceID == "" || strings.EqualFold(deviceID, "docker") {
			continue
		}
		if cur, ok := winner[deviceID]; !ok || at >= winnerAt[deviceID] {
			_ = cur
			winner[deviceID] = botID
			winnerAt[deviceID] = at
		}
	}
	assigned := map[string]string{}
	for i := range rows {
		if strings.TrimSpace(rows[i].BotID) != "" {
			assigned[rows[i].ID] = strings.TrimSpace(rows[i].BotID)
			continue
		}
		owner := winner[rows[i].ID]
		if owner == "" {
			owner = fallback
		}
		if owner == "" {
			continue
		}
		rows[i].BotID = owner
		assigned[rows[i].ID] = owner
	}
	if err := m.terminals.save(userID, rows); err != nil {
		m.terminals.mu.Unlock()
		return nil, err
	}
	m.terminals.mu.Unlock()
	for id, botID := range assigned {
		m.stampDeviceBot(userID, id, botID)
	}
	var losers []LegacyLoser
	for _, b := range binds {
		deviceID := strings.TrimSpace(b.DeviceID)
		botID := strings.TrimSpace(b.BotID)
		if deviceID == "" || botID == "" || strings.EqualFold(deviceID, "docker") {
			continue
		}
		owner := assigned[deviceID]
		if owner != "" && owner != botID {
			losers = append(losers, LegacyLoser{BotID: botID, SessionID: strings.TrimSpace(b.SessionID), DeviceID: deviceID})
		}
	}
	return losers, nil
}

func (m *Manager) stampDeviceBot(userID, deviceID, botID string) {
	if m == nil || m.userDevices == nil {
		return
	}
	deviceID = strings.TrimSpace(deviceID)
	botID = strings.TrimSpace(botID)
	if deviceID == "" || botID == "" {
		return
	}
	m.userDevices.mu.Lock()
	defer m.userDevices.mu.Unlock()
	devices, tickets, err := m.userDevices.loadAll(userID)
	if err != nil {
		return
	}
	changed := false
	for i := range devices {
		if devices[i].DeviceID != deviceID {
			continue
		}
		if strings.TrimSpace(devices[i].BotID) == "" {
			devices[i].BotID = botID
			changed = true
		}
		if devices[i].ManagedByPlatform && strings.TrimSpace(devices[i].DeskScope) == "" && strings.TrimSpace(devices[i].BotID) != "" {
			devices[i].DeskScope = DeskScopeKey(devices[i].BotID)
			changed = true
		}
	}
	if !changed {
		return
	}
	_ = m.userDevices.saveAll(userID, devices, tickets)
}

// BindTerminalBot 把一台已出现的机器标成这个助手的。已有别的助手时不改。
func (m *Manager) BindTerminalBot(userID, deviceID, botID string) error {
	if m == nil || m.terminals == nil {
		return errors.New("terminal store unavailable")
	}
	userID = strings.TrimSpace(userID)
	deviceID = strings.TrimSpace(deviceID)
	botID = strings.TrimSpace(botID)
	if deviceID == "" || botID == "" {
		return errors.New("bot 必填")
	}
	m.terminals.mu.Lock()
	rows, err := m.terminals.load(userID)
	if err != nil {
		m.terminals.mu.Unlock()
		return err
	}
	found := false
	for i := range rows {
		if rows[i].ID != deviceID {
			continue
		}
		found = true
		if cur := strings.TrimSpace(rows[i].BotID); cur != "" && cur != botID {
			m.terminals.mu.Unlock()
			return errors.New("这台机器属于另一个助手")
		}
		rows[i].BotID = botID
	}
	if !found {
		m.terminals.mu.Unlock()
		return errTerminalNotFound
	}
	if err := m.terminals.save(userID, rows); err != nil {
		m.terminals.mu.Unlock()
		return err
	}
	m.terminals.mu.Unlock()
	m.stampDeviceBot(userID, deviceID, botID)
	return nil
}

// FindBotPlatformTerminal 返回这个助手指定品类的平台云桌面。
func (m *Manager) FindBotPlatformTerminal(userID, botID, flavor string) (TerminalView, bool, error) {
	views, err := m.ListBotTerminals(userID, botID)
	if err != nil {
		return TerminalView{}, false, err
	}
	want := NormalizePlatformFlavor(flavor)
	for _, v := range views {
		if v.ProvisionedBy != TerminalProvisionedByPlatform {
			continue
		}
		got := NormalizePlatformFlavor(v.PlatformFlavor)
		if got == want {
			return v, true, nil
		}
	}
	return TerminalView{}, false, nil
}

// CreateBotPlatformTerminal 为这个助手新建一台云桌面。同一助手同一品类已有一台时返回 ErrPlatformDesktopExists。
func (m *Manager) CreateBotPlatformTerminal(ctx context.Context, userID, botID, flavor string, start func(context.Context, string) (string, error)) (TerminalView, error) {
	if m == nil {
		return TerminalView{}, errors.New("desktop manager unavailable")
	}
	userID = strings.TrimSpace(userID)
	botID = strings.TrimSpace(botID)
	flavor = NormalizePlatformFlavor(flavor)
	if botID == "" {
		return TerminalView{}, errors.New("bot 必填")
	}
	if err := ValidateUser(userID); err != nil {
		return TerminalView{}, err
	}
	if existing, ok, err := m.FindBotPlatformTerminal(userID, botID, flavor); err != nil {
		return TerminalView{}, err
	} else if ok {
		return existing, ErrPlatformDesktopExists
	}
	if start == nil {
		return TerminalView{}, errors.New("platform desktop starter is required")
	}
	deviceID, err := start(ctx, userID)
	if err != nil {
		return TerminalView{}, err
	}
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		return TerminalView{}, errors.New("云桌面已启动，但尚未出现在终端列表")
	}
	if err := m.BindTerminalBot(userID, deviceID, botID); err != nil {
		return TerminalView{}, err
	}
	if view, ok, err := m.FindBotPlatformTerminal(userID, botID, flavor); err != nil {
		return TerminalView{}, err
	} else if ok {
		return view, nil
	}
	views, err := m.ListBotTerminals(userID, botID)
	if err != nil {
		return TerminalView{}, err
	}
	for _, v := range views {
		if v.ID == deviceID {
			return v, nil
		}
	}
	return TerminalView{}, errors.New("云桌面已启动，但尚未出现在终端列表")
}
