package plugingit

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// P64-B：从 installed.go 拆出的同步/初始化状态机（syncSet、seedSet 与同步指纹落盘）。

// syncSet 每个「用户|终端」上次对齐到的已装集合指纹与对齐失败的插件；每个用户上次检查自动更新的时间。
type syncSet struct {
	mu      sync.Mutex
	done    map[string]string
	failed  map[string]map[string]string
	retry   map[string]time.Time
	checked map[string]time.Time
	locks   sync.Map // key → *sync.Mutex
}

func (m *syncSet) lock(key string) func() {
	l, _ := m.locks.LoadOrStore(key, &sync.Mutex{})
	mu := l.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

func (m *syncSet) due(key, fingerprint string, now time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.done == nil {
		m.done, m.failed, m.retry = map[string]string{}, map[string]map[string]string{}, map[string]time.Time{}
	}
	if m.done[key] == "" {
		if disk := readSyncFingerprint(key); disk != "" {
			m.done[key] = disk
		}
	}
	if m.done[key] != fingerprint {
		return true
	}
	return len(m.failed[key]) > 0 && now.After(m.retry[key])
}

func (m *syncSet) record(key, fingerprint string, failed map[string]string, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.done == nil {
		m.done, m.failed, m.retry = map[string]string{}, map[string]map[string]string{}, map[string]time.Time{}
	}
	m.done[key] = fingerprint
	m.failed[key] = failed
	m.retry[key] = now.Add(syncRetryInterval)
	if len(failed) == 0 {
		writeSyncFingerprint(key, fingerprint)
	}
}

func syncFingerprintPath(key string) string {
	root := strings.TrimSpace(os.Getenv("WS_AGENTS_ROOT"))
	if root == "" || strings.TrimSpace(key) == "" {
		return ""
	}
	safe := strings.NewReplacer("/", "_", "|", "_", "\\", "_").Replace(key)
	return filepath.Join(root, ".plugin-sync", safe)
}

func readSyncFingerprint(key string) string {
	p := syncFingerprintPath(key)
	if p == "" {
		return ""
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

func writeSyncFingerprint(key, fingerprint string) {
	p := syncFingerprintPath(key)
	if p == "" || fingerprint == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	_ = os.WriteFile(p, []byte(fingerprint+"\n"), 0o644)
}

func (m *syncSet) failures(key string) map[string]string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]string, len(m.failed[key]))
	for k, v := range m.failed[key] {
		out[k] = v
	}
	return out
}

func (m *syncSet) clearFailure(key, name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failed[key] == nil {
		return
	}
	delete(m.failed[key], name)
}

func (m *syncSet) autoUpdateDue(user string, now time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if now.Sub(m.checked[user]) < autoUpdateInterval {
		return false
	}
	if m.checked == nil {
		m.checked = map[string]time.Time{}
	}
	m.checked[user] = now
	return true
}

// seedSet 已做过初始安装的用户与初始安装失败后的下次尝试时间。
type seedSet struct {
	mu     sync.Mutex
	seeded map[string]bool
	retry  map[string]time.Time
	locks  sync.Map // user → *sync.Mutex
}

func (m *seedSet) lock(user string) func() {
	l, _ := m.locks.LoadOrStore(user, &sync.Mutex{})
	mu := l.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

func (m *seedSet) done(user string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.seeded[user]
}

func (m *seedSet) due(user string, now time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return !now.Before(m.retry[user])
}

func (m *seedSet) fail(user string, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.retry == nil {
		m.retry = map[string]time.Time{}
	}
	m.retry[user] = now.Add(seedRetryInterval)
}

func (m *seedSet) finish(user string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.seeded == nil {
		m.seeded = map[string]bool{}
	}
	m.seeded[user] = true
	delete(m.retry, user)
}
