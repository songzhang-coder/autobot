package desktop

import (
	"encoding/json"
	"os"
	"strings"
	"sync"
)

type terminalsFile struct {
	Terminals []TerminalRecord `json:"terminals"`
}

// terminalStore 按用户把已知终端落到 agents 根下 JSON。
type terminalStore struct {
	agentsRoot string
	mu         sync.Mutex
}

func newTerminalStore(agentsRoot string) *terminalStore {
	return &terminalStore{agentsRoot: strings.TrimSpace(agentsRoot)}
}

func (s *terminalStore) load(userID string) ([]TerminalRecord, error) {
	raw, err := ReadStateFile(s.agentsRoot, userID, "terminals.json")
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var file terminalsFile
	if err := json.Unmarshal(raw, &file); err != nil {
		return nil, err
	}
	out := make([]TerminalRecord, 0, len(file.Terminals))
	for _, row := range file.Terminals {
		id := strings.TrimSpace(row.ID)
		if id == "" {
			continue
		}
		kind := strings.TrimSpace(row.Kind)
		row.ID = id
		row.Kind = kind
		row.DisplayName = strings.TrimSpace(row.DisplayName)
		row.Hostname = strings.TrimSpace(row.Hostname)
		row.OS = strings.TrimSpace(row.OS)
		row.WorkspaceRoot = strings.TrimSpace(row.WorkspaceRoot)
		row.ProvisionedBy = strings.TrimSpace(row.ProvisionedBy)
		row.PlatformFlavor = strings.TrimSpace(row.PlatformFlavor)
		row.BotID = strings.TrimSpace(row.BotID)
		out = append(out, row)
	}
	return out, nil
}

func (s *terminalStore) save(userID string, rows []TerminalRecord) error {
	raw, err := json.MarshalIndent(terminalsFile{Terminals: rows}, "", "  ")
	if err != nil {
		return err
	}
	return WriteStateFile(s.agentsRoot, userID, "terminals.json", raw, 0o644)
}

// stripLegacyCloudLocked 去掉旧 cloud/docker 终端行与 enroll-* 占位行。
func stripLegacyCloudLocked(rows []TerminalRecord) []TerminalRecord {
	out := make([]TerminalRecord, 0, len(rows))
	for _, row := range rows {
		if row.Kind == "cloud" || row.ID == "docker" || IsEnrollDeviceID(row.ID) {
			continue
		}
		out = append(out, row)
	}
	return out
}

// findTerminalIndex 返回终端行的下标（按 id 精确匹配，忽略首尾空白）；找不到为 -1。
// Rename 与 Delete 共用，避免两处各写一份查找逻辑。
func findTerminalIndex(rows []TerminalRecord, terminalID string) int {
	target := strings.TrimSpace(terminalID)
	for i := range rows {
		if rows[i].ID == target {
			return i
		}
	}
	return -1
}

// removeTerminalAt 返回去掉指定下标后的新切片；越界时原样返回，不改动入参。
func removeTerminalAt(rows []TerminalRecord, idx int) []TerminalRecord {
	if idx < 0 || idx >= len(rows) {
		return rows
	}
	out := make([]TerminalRecord, 0, len(rows)-1)
	out = append(out, rows[:idx]...)
	out = append(out, rows[idx+1:]...)
	return out
}
