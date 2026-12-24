package store

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

// P97：守卫测试——「会话归档」与「模型设置」已彻底从代码移除。
// 旧库的 archived_at 列与 llm_providers 行作为只读遗留保留（不删迁移、不写 DROP），
// 但代码里不再有归档写入口、归档路由、模型服务商写 CRUD 与设置页 API。
func TestP97RemovedFeatures(t *testing.T) {
	storeType := reflect.TypeOf(&Store{})

	forbiddenMethods := []string{
		"ArchiveSession",
		"RestoreSession",
		"setSessionArchived",
		"CreateLLMProvider",
		"UpdateLLMProvider",
		"DeleteLLMProvider",
		"SetDefaultLLMProvider",
		"ListLLMProviders",
	}
	for _, name := range forbiddenMethods {
		if _, ok := storeType.MethodByName(name); ok {
			t.Errorf("Store 仍暴露已移除功能的方法 %s", name)
		}
	}
	// 运行路径所需的只读解析层必须保留（防止误删导致 chat 无模型可用）。
	for _, name := range []string{"GetLLMProvider", "DefaultLLMProvider"} {
		if _, ok := storeType.MethodByName(name); !ok {
			t.Errorf("Store 缺少运行路径所需的只读方法 %s", name)
		}
	}

	_, self, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	root := filepath.Join(filepath.Dir(self), "..", "..", "..", "..", "..")

	if _, err := os.Stat(filepath.Join(root, "apps/server/internal/llmconfig")); !os.IsNotExist(err) {
		t.Errorf("apps/server/internal/llmconfig 仍存在（err=%v）", err)
	}

	moduleSrc, err := os.ReadFile(filepath.Join(root, "apps/server/internal/session/module.go"))
	if err != nil {
		t.Fatalf("read session/module.go: %v", err)
	}
	for _, needle := range []string{"/api/sessions/archive", "handleSessionArchive"} {
		if strings.Contains(string(moduleSrc), needle) {
			t.Errorf("session/module.go 仍包含已移除的归档入口 %q", needle)
		}
	}

	mainSrc, err := os.ReadFile(filepath.Join(root, "apps/server/cmd/agent/main.go"))
	if err != nil {
		t.Fatalf("read cmd/agent/main.go: %v", err)
	}
	for _, needle := range []string{"llmconfig", "/api/llm/providers", "/api/llm/status"} {
		if strings.Contains(string(mainSrc), needle) {
			t.Errorf("cmd/agent/main.go 仍包含已移除的模型设置引用 %q", needle)
		}
	}
}
