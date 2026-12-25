package desktop

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

// 用户自建 runtime 设备（本机/SSH 服务器）：令牌落盘在 agents/host/{user}，Bearer 连 /ws/device。
// 点「添加」只签发安装票（ticket），不写终端、不占 deviceId；runtime 首次登记后再落 rt-* 设备。
const (
	userDevicesFileName = "runtime-devices.json"
	deviceTokenBytes    = 24
	enrollIDPrefix      = "enroll-"
)

var (
	errUserDeviceNotFound = errors.New("runtime device not found")
	errInvalidClaimedID   = errors.New("claimed deviceId must be rt- + 16 hex")
	runtimeComputedIDRe   = regexp.MustCompile(`^rt-[0-9a-f]{16}$`)
)

// UserDeviceRecord 已绑定的无头 runtime 设备凭据（DeviceID 为 rt-*）。
// 安装票（未 claim）也用本结构返回 API：DeviceID 为空，仅 Token + 元数据。
type UserDeviceRecord struct {
	DeviceID  string    `json:"deviceId"`
	Token     string    `json:"token"`
	Label     string    `json:"label"`
	OSHint    string    `json:"osHint,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	// SSH 元数据仅展示用；安装命令用户在目标机自行执行，不代存密钥。
	SSHHost string `json:"sshHost,omitempty"`
	SSHPort int    `json:"sshPort,omitempty"`
	SSHUser string `json:"sshUser,omitempty"`
	// PendingUninstall 离线解绑：列表已删，令牌暂留；再次上线推自卸载后吊销。不上线则一直挂着不算。
	PendingUninstall bool `json:"pendingUninstall,omitempty"`
	// ManagedByPlatform 平台宿主（如内置 Linux 容器）管理的设备；解绑时一并拆除容器。
	ManagedByPlatform bool `json:"managedByPlatform,omitempty"`
	// PlatformFlavor 平台云桌面品类（ubuntu / kylin）；同一助手每种一台。
	PlatformFlavor string `json:"platformFlavor,omitempty"`
	// BotID 这台机器属于哪个助手。
	BotID string `json:"botId,omitempty"`
	// DeskScope 云桌面容器、家目录和状态文件的助手后缀。
	DeskScope string `json:"deskScope,omitempty"`
}

// installTicket 未 claim 的安装令牌：点 + 只换这一张票，不进终端列表。
type installTicket struct {
	Token             string    `json:"token"`
	Label             string    `json:"label"`
	OSHint            string    `json:"osHint,omitempty"`
	CreatedAt         time.Time `json:"createdAt"`
	SSHHost           string    `json:"sshHost,omitempty"`
	SSHPort           int       `json:"sshPort,omitempty"`
	SSHUser           string    `json:"sshUser,omitempty"`
	ManagedByPlatform bool      `json:"managedByPlatform,omitempty"`
	PlatformFlavor    string    `json:"platformFlavor,omitempty"`
	BotID             string    `json:"botId,omitempty"`
	DeskScope         string    `json:"deskScope,omitempty"`
}

type userDevicesFile struct {
	Devices []UserDeviceRecord `json:"devices"`
	Tickets []installTicket    `json:"tickets,omitempty"`
}

// userDeviceStore 按用户持久化 runtime 设备令牌与安装票。
type userDeviceStore struct {
	agentsRoot string
	mu         sync.Mutex
}

func newUserDeviceStore(agentsRoot string) *userDeviceStore {
	return &userDeviceStore{agentsRoot: strings.TrimSpace(agentsRoot)}
}

func (s *userDeviceStore) loadAll(userID string) ([]UserDeviceRecord, []installTicket, error) {
	raw, err := ReadStateFile(s.agentsRoot, userID, userDevicesFileName)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, nil
		}
		return nil, nil, err
	}
	var file userDevicesFile
	if err := json.Unmarshal(raw, &file); err != nil {
		return nil, nil, err
	}
	devices := make([]UserDeviceRecord, 0, len(file.Devices))
	tickets := make([]installTicket, 0, len(file.Tickets)+len(file.Devices))
	for _, row := range file.Devices {
		id := strings.TrimSpace(row.DeviceID)
		tok := strings.TrimSpace(row.Token)
		if tok == "" {
			continue
		}
		row.DeviceID = id
		row.Token = tok
		row.Label = strings.TrimSpace(row.Label)
		row.OSHint = strings.TrimSpace(row.OSHint)
		row.SSHHost = strings.TrimSpace(row.SSHHost)
		row.SSHUser = strings.TrimSpace(row.SSHUser)
		// 旧版 enroll-* 行升为安装票，不再占设备位。
		if IsEnrollDeviceID(id) || id == "" {
			tickets = append(tickets, ticketFromLegacyEnroll(row))
			continue
		}
		devices = append(devices, row)
	}
	for _, t := range file.Tickets {
		tok := strings.TrimSpace(t.Token)
		if tok == "" {
			continue
		}
		t.Token = tok
		t.Label = strings.TrimSpace(t.Label)
		t.OSHint = strings.TrimSpace(t.OSHint)
		t.SSHHost = strings.TrimSpace(t.SSHHost)
		t.SSHUser = strings.TrimSpace(t.SSHUser)
		tickets = append(tickets, t)
	}
	return devices, tickets, nil
}

func (s *userDeviceStore) saveAll(userID string, devices []UserDeviceRecord, tickets []installTicket) error {
	raw, err := json.MarshalIndent(userDevicesFile{Devices: devices, Tickets: tickets}, "", "  ")
	if err != nil {
		return err
	}
	return WriteStateFile(s.agentsRoot, userID, userDevicesFileName, raw, 0o600)
}

func sameBotOwner(got, want string) bool {
	return strings.TrimSpace(got) == strings.TrimSpace(want)
}

// DeskScopeKey 把助手 id 收成容器名、家目录、状态文件可用的短后缀。
func DeskScopeKey(botID string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(botID) {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
		}
	}
	s := b.String()
	if len(s) > 12 {
		s = s[:12]
	}
	return s
}

func newDeviceToken() (string, error) {
	var b [deviceTokenBytes]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// IsEnrollDeviceID 是否为旧版待安装临时键（列表与落盘均已弃用，仅兼容清理）。
func IsEnrollDeviceID(id string) bool {
	return strings.HasPrefix(strings.TrimSpace(id), enrollIDPrefix)
}

// RuntimeDeviceIDFromMachineKey 与 runtime 一致：rt- + sha256(trim(raw)) 前 16 hex。
func RuntimeDeviceIDFromMachineKey(raw string) string {
	key := strings.TrimSpace(raw)
	sum := sha256.Sum256([]byte(key))
	return fmt.Sprintf("rt-%x", sum[:8])
}

// IsRuntimeComputedID 是否为 runtime 自行计算的稳定 id。
func IsRuntimeComputedID(id string) bool {
	return runtimeComputedIDRe.MatchString(strings.TrimSpace(id))
}

// CreateUserDevice 签发安装票并返回安装命令所需字段（不写终端、不占 deviceId）。

func (m *Manager) ListUserDevices(userID string) ([]UserDeviceRecord, error) {
	if m == nil || m.userDevices == nil {
		return nil, errors.New("user device store unavailable")
	}
	userID = strings.TrimSpace(userID)
	if err := ValidateUser(userID); err != nil {
		return nil, err
	}
	m.userDevices.mu.Lock()
	defer m.userDevices.mu.Unlock()
	devices, _, err := m.userDevices.loadAll(userID)
	return devices, err
}

// GetUserDevice 取单台已绑定设备记录。
func (m *Manager) GetUserDevice(userID, deviceID string) (UserDeviceRecord, error) {
	rows, err := m.ListUserDevices(userID)
	if err != nil {
		return UserDeviceRecord{}, err
	}
	deviceID = strings.TrimSpace(deviceID)
	for _, row := range rows {
		if row.DeviceID == deviceID {
			return row, nil
		}
	}
	return UserDeviceRecord{}, errUserDeviceNotFound
}

// GetUserDeviceByToken 按令牌取记录（已绑定或安装票；票的 DeviceID 为空）。
func (m *Manager) GetUserDeviceByToken(userID, token string) (UserDeviceRecord, error) {
	if m == nil || m.userDevices == nil {
		return UserDeviceRecord{}, errors.New("user device store unavailable")
	}
	userID = strings.TrimSpace(userID)
	token = strings.TrimSpace(token)
	if err := ValidateUser(userID); err != nil {
		return UserDeviceRecord{}, err
	}
	m.userDevices.mu.Lock()
	defer m.userDevices.mu.Unlock()
	devices, tickets, err := m.userDevices.loadAll(userID)
	if err != nil {
		return UserDeviceRecord{}, err
	}
	for _, row := range devices {
		if subtle.ConstantTimeCompare([]byte(row.Token), []byte(token)) == 1 {
			return row, nil
		}
	}
	for _, t := range tickets {
		if subtle.ConstantTimeCompare([]byte(t.Token), []byte(token)) == 1 {
			return recordFromTicket(t), nil
		}
	}
	return UserDeviceRecord{}, errUserDeviceNotFound
}

// DeleteUserDevice 吊销令牌并解绑终端记录。
func (m *Manager) DeleteUserDevice(userID, deviceID string) error {
	if m == nil || m.userDevices == nil {
		return errors.New("user device store unavailable")
	}
	userID = strings.TrimSpace(userID)
	deviceID = strings.TrimSpace(deviceID)
	if err := ValidateUser(userID); err != nil {
		return err
	}
	if deviceID == "" {
		return errors.New("deviceId is required")
	}
	m.userDevices.mu.Lock()
	devices, tickets, err := m.userDevices.loadAll(userID)
	if err != nil {
		m.userDevices.mu.Unlock()
		return err
	}
	next := devices[:0]
	found := false
	for _, row := range devices {
		if row.DeviceID == deviceID {
			found = true
			continue
		}
		next = append(next, row)
	}
	if !found {
		m.userDevices.mu.Unlock()
		return errUserDeviceNotFound
	}
	err = m.userDevices.saveAll(userID, next, tickets)
	m.userDevices.mu.Unlock()
	if err != nil {
		return err
	}
	_ = m.DeleteTerminal(userID, deviceID)
	return nil
}

// VerifyUserDeviceToken 校验令牌；已绑定返回 rt-*，安装票返回空 deviceId（待 claim）。
func (m *Manager) VerifyUserDeviceToken(userID, token string) (deviceID string, ok bool) {
	rec, err := m.GetUserDeviceByToken(userID, token)
	if err != nil {
		return "", false
	}
	return rec.DeviceID, true
}

// ReissuePlatformLinuxDevice 吊销该品类已绑定设备与旧票，签发新安装票（DeviceID 空，待 runtime claim）。
// 用于 machine-id 漂移导致「token 只认旧 rt-*」时重建云桌面连回。

func ResolveRuntimeBearer(mgr *Manager, userID, token string) (deviceID, kindHint string, ok bool) {
	userID = strings.TrimSpace(userID)
	token = strings.TrimSpace(token)
	if userID == "" || token == "" || mgr == nil {
		return "", "", false
	}
	if id, ok := mgr.VerifyUserDeviceToken(userID, token); ok {
		return id, DeviceKindClient, true
	}
	return "", "", false
}

// AgentsRoot 返回 agents 根目录。
func (m *Manager) AgentsRoot() string {
	if m == nil {
		return ""
	}
	return m.agentsRoot
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// InstallCommand 按 OS 提示生成复制用的安装命令（含 userId，供公开 install 脚本鉴权）。
