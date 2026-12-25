package desktop

import (
	"crypto/subtle"
	"errors"
	"strings"
	"time"
)

func ticketFromLegacyEnroll(row UserDeviceRecord) installTicket {
	return installTicket{
		Token:             row.Token,
		Label:             row.Label,
		OSHint:            row.OSHint,
		CreatedAt:         row.CreatedAt,
		SSHHost:           row.SSHHost,
		SSHPort:           row.SSHPort,
		SSHUser:           row.SSHUser,
		ManagedByPlatform: row.ManagedByPlatform,
		PlatformFlavor:    row.PlatformFlavor,
		BotID:             row.BotID,
		DeskScope:         row.DeskScope,
	}
}

func recordFromTicket(t installTicket) UserDeviceRecord {
	return UserDeviceRecord{
		Token:             t.Token,
		Label:             t.Label,
		OSHint:            t.OSHint,
		CreatedAt:         t.CreatedAt,
		SSHHost:           t.SSHHost,
		SSHPort:           t.SSHPort,
		SSHUser:           t.SSHUser,
		ManagedByPlatform: t.ManagedByPlatform,
		PlatformFlavor:    t.PlatformFlavor,
		BotID:             t.BotID,
		DeskScope:         t.DeskScope,
	}
}

func platformDeviceMatchesFlavor(managed bool, osHint, flavor, want string) bool {
	if !managed || !strings.EqualFold(osHint, "linux") {
		return false
	}
	return NormalizePlatformFlavor(flavor) == NormalizePlatformFlavor(want)
}

func (m *Manager) CreateUserDevice(userID, label, osHint string) (UserDeviceRecord, error) {
	return m.CreateUserDeviceSSH(userID, label, osHint, "", 0, "")
}

// CreateUserDeviceForBot 给这个助手签发本机安装票。
func (m *Manager) CreateUserDeviceForBot(userID, botID, label, osHint string) (UserDeviceRecord, error) {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return UserDeviceRecord{}, errors.New("bot 必填")
	}
	return m.createUserDeviceSSH(userID, botID, label, osHint, "", 0, "")
}

// CreateUserDeviceSSH 签发安装票；可附带 SSH 主机元数据（不存密钥）。同用户非平台票只保留最新一张。
func (m *Manager) CreateUserDeviceSSH(userID, label, osHint, sshHost string, sshPort int, sshUser string) (UserDeviceRecord, error) {
	return m.createUserDeviceSSH(userID, "", label, osHint, sshHost, sshPort, sshUser)
}

// CreateUserDeviceSSHForBot 给这个助手签发 SSH 安装票。
func (m *Manager) CreateUserDeviceSSHForBot(userID, botID, label, osHint, sshHost string, sshPort int, sshUser string) (UserDeviceRecord, error) {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return UserDeviceRecord{}, errors.New("bot 必填")
	}
	return m.createUserDeviceSSH(userID, botID, label, osHint, sshHost, sshPort, sshUser)
}

func (m *Manager) createUserDeviceSSH(userID, botID, label, osHint, sshHost string, sshPort int, sshUser string) (UserDeviceRecord, error) {
	if m == nil || m.userDevices == nil {
		return UserDeviceRecord{}, errors.New("user device store unavailable")
	}
	userID = strings.TrimSpace(userID)
	if err := ValidateUser(userID); err != nil {
		return UserDeviceRecord{}, err
	}
	label = strings.TrimSpace(label)
	if label == "" {
		label = "本机"
	}
	osHint = strings.ToLower(strings.TrimSpace(osHint))
	sshHost = strings.TrimSpace(sshHost)
	sshUser = strings.TrimSpace(sshUser)
	if sshHost != "" {
		if sshPort <= 0 {
			sshPort = 22
		}
		if sshUser == "" {
			return UserDeviceRecord{}, errors.New("sshUser is required")
		}
		if label == "本机" {
			label = sshHost
		}
		if osHint == "" {
			osHint = "linux"
		}
	}

	tok, err := newDeviceToken()
	if err != nil {
		return UserDeviceRecord{}, err
	}
	botID = strings.TrimSpace(botID)
	ticket := installTicket{
		Token:     tok,
		Label:     label,
		OSHint:    osHint,
		CreatedAt: time.Now().UTC(),
		SSHHost:   sshHost,
		SSHPort:   sshPort,
		SSHUser:   sshUser,
		BotID:     botID,
	}

	m.userDevices.mu.Lock()
	devices, tickets, err := m.userDevices.loadAll(userID)
	if err != nil {
		m.userDevices.mu.Unlock()
		return UserDeviceRecord{}, err
	}
	// 每个助手只留最新一张非平台安装票，其它助手的票保留。
	kept := tickets[:0]
	for _, t := range tickets {
		if t.ManagedByPlatform || !sameBotOwner(t.BotID, botID) {
			kept = append(kept, t)
		}
	}
	tickets = append(kept, ticket)
	if err := m.userDevices.saveAll(userID, devices, tickets); err != nil {
		m.userDevices.mu.Unlock()
		return UserDeviceRecord{}, err
	}
	m.userDevices.mu.Unlock()
	return recordFromTicket(ticket), nil
}

// ClaimUserDevice 将安装票/旧 enroll 令牌绑定到 runtime 算出的 rt-*；同机再添加则换令牌、保留 id。
func (m *Manager) ClaimUserDevice(userID, token, claimedID string) (UserDeviceRecord, error) {
	if m == nil || m.userDevices == nil {
		return UserDeviceRecord{}, errors.New("user device store unavailable")
	}
	userID = strings.TrimSpace(userID)
	token = strings.TrimSpace(token)
	claimedID = strings.TrimSpace(claimedID)
	if err := ValidateUser(userID); err != nil {
		return UserDeviceRecord{}, err
	}
	if token == "" {
		return UserDeviceRecord{}, errors.New("token is required")
	}
	if !IsRuntimeComputedID(claimedID) {
		return UserDeviceRecord{}, errInvalidClaimedID
	}

	m.userDevices.mu.Lock()
	devices, tickets, err := m.userDevices.loadAll(userID)
	if err != nil {
		m.userDevices.mu.Unlock()
		return UserDeviceRecord{}, err
	}

	ticketIdx := -1
	for i, t := range tickets {
		if subtle.ConstantTimeCompare([]byte(t.Token), []byte(token)) == 1 {
			ticketIdx = i
			break
		}
	}
	deviceIdx := -1
	existIdx := -1
	for i, row := range devices {
		if subtle.ConstantTimeCompare([]byte(row.Token), []byte(token)) == 1 {
			deviceIdx = i
		}
		if row.DeviceID == claimedID {
			existIdx = i
		}
	}
	if ticketIdx < 0 && deviceIdx < 0 {
		m.userDevices.mu.Unlock()
		return UserDeviceRecord{}, errUserDeviceNotFound
	}

	var meta UserDeviceRecord
	enrollID := ""
	if ticketIdx >= 0 {
		meta = recordFromTicket(tickets[ticketIdx])
	} else {
		meta = devices[deviceIdx]
		enrollID = meta.DeviceID
	}

	var out UserDeviceRecord
	if existIdx >= 0 {
		// 同机已有 rt-*：用新 token 覆盖，丢掉安装票 / 旧 token 行。
		devices[existIdx].Token = token
		devices[existIdx].PendingUninstall = false
		if meta.ManagedByPlatform {
			devices[existIdx].ManagedByPlatform = true
		}
		if flavor := strings.TrimSpace(meta.PlatformFlavor); flavor != "" {
			devices[existIdx].PlatformFlavor = NormalizePlatformFlavor(flavor)
		}
		if label := strings.TrimSpace(meta.Label); label != "" {
			devices[existIdx].Label = label
		}
		if osHint := strings.TrimSpace(meta.OSHint); osHint != "" {
			devices[existIdx].OSHint = osHint
		}
		if meta.SSHHost != "" {
			devices[existIdx].SSHHost = meta.SSHHost
			devices[existIdx].SSHPort = meta.SSHPort
			devices[existIdx].SSHUser = meta.SSHUser
		}
		if bot := strings.TrimSpace(meta.BotID); bot != "" && strings.TrimSpace(devices[existIdx].BotID) == "" {
			devices[existIdx].BotID = bot
		}
		if scope := strings.TrimSpace(meta.DeskScope); scope != "" && strings.TrimSpace(devices[existIdx].DeskScope) == "" {
			devices[existIdx].DeskScope = scope
		}
		out = devices[existIdx]
		if deviceIdx >= 0 && deviceIdx != existIdx {
			next := make([]UserDeviceRecord, 0, len(devices)-1)
			for i, row := range devices {
				if i == deviceIdx {
					continue
				}
				next = append(next, row)
			}
			devices = next
		}
	} else if deviceIdx >= 0 {
		devices[deviceIdx].DeviceID = claimedID
		devices[deviceIdx].PendingUninstall = false
		out = devices[deviceIdx]
	} else {
		out = UserDeviceRecord{
			DeviceID:          claimedID,
			Token:             token,
			Label:             meta.Label,
			OSHint:            meta.OSHint,
			CreatedAt:         meta.CreatedAt,
			SSHHost:           meta.SSHHost,
			SSHPort:           meta.SSHPort,
			SSHUser:           meta.SSHUser,
			ManagedByPlatform: meta.ManagedByPlatform,
			PlatformFlavor:    meta.PlatformFlavor,
			BotID:             meta.BotID,
			DeskScope:         meta.DeskScope,
		}
		if out.CreatedAt.IsZero() {
			out.CreatedAt = time.Now().UTC()
		}
		devices = append(devices, out)
	}

	if ticketIdx >= 0 {
		nextTickets := make([]installTicket, 0, len(tickets)-1)
		for i, t := range tickets {
			if i == ticketIdx {
				continue
			}
			nextTickets = append(nextTickets, t)
		}
		tickets = nextTickets
	}

	if err := m.userDevices.saveAll(userID, devices, tickets); err != nil {
		m.userDevices.mu.Unlock()
		return UserDeviceRecord{}, err
	}
	m.userDevices.mu.Unlock()

	if enrollID != "" && enrollID != claimedID {
		if IsEnrollDeviceID(enrollID) {
			_ = m.migrateEnrollTerminal(userID, enrollID, claimedID, out.Label)
		} else if IsRuntimeComputedID(enrollID) {
			if reg := m.Devices(); reg != nil {
				reg.Kick(enrollID)
			}
			_ = m.DeleteTerminal(userID, enrollID)
		}
	}
	return out, nil
}

// ListUserDevices 列出已绑定设备（rt-*；不含安装票）。
