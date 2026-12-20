package channel

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"autoai/agent/internal/desktop/desktoptest"
	"autoai/agent/internal/kernel"
)

func TestSyncCursorMemoryRulesWritesAlwaysApply(t *testing.T) {
	root := t.TempDir()
	desk := desktoptest.NewLocalDesktop("u1", root)
	ctx := context.Background()
	cwd := root
	docs := kernel.SplitMemory(`# Index
- 入口

## 用户偏好
- 回复要短

## 项目 进行中 / 待办
- 台账条目-勿注入-九十九

## 每日早报
- 旧闻
`)
	fp, err := SyncCursorMemoryRules(ctx, CursorMemoryRulesSync{
		Desk:        desk,
		Cwd:         cwd,
		BotID:       "b1",
		MemoryPath:  kernel.MemoryPath(root, "b1"),
		AlwaysBody:  kernel.RenderMemoryAlways(docs),
		Fingerprint: kernel.MemoryAlwaysFingerprint(docs),
	})
	if err != nil {
		t.Fatal(err)
	}
	if fp == "" {
		t.Fatal("empty fingerprint")
	}
	name := CursorMemoryRulesFileName("b1")
	if name != "autoai-memory-b1.mdc" {
		t.Fatalf("name=%q", name)
	}
	raw, err := os.ReadFile(filepath.Join(root, ".cursor", "rules", name))
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	memPath := kernel.MemoryPath(root, "b1")
	for _, keep := range []string{"alwaysApply: true", "# AutoAI Memory (L1)", "Path: " + memPath, "## 用户偏好", "回复要短"} {
		if !strings.Contains(text, keep) {
			t.Fatalf("missing %q:\n%s", keep, text)
		}
	}
	// 待办/归档标记用中文串：t.TempDir() 的随机后缀曾出现 "1001"，与数字标记撞车导致偶发失败（2026-12-20 P56 CI）。
	for _, drop := range []string{"台账条目-勿注入-九十九", "每日早报", "旧闻"} {
		if strings.Contains(text, drop) {
			t.Fatalf("working/archive leaked into rules: %q\n%s", drop, text)
		}
	}

	if _, err := SyncCursorMemoryRules(ctx, CursorMemoryRulesSync{
		Desk:        desk,
		Cwd:         cwd,
		BotID:       "b1",
		Fingerprint: fp,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, ".cursor", "rules", name)); !os.IsNotExist(err) {
		t.Fatalf("empty always body should remove rules file, err=%v", err)
	}
}

func TestCursorMemoryRulesFileNameIsolatesBots(t *testing.T) {
	t.Parallel()
	if CursorMemoryRulesFileName("") != CursorMemoryRulesFile {
		t.Fatal("empty bot uses default name")
	}
	a := CursorMemoryRulesFileName("a")
	b := CursorMemoryRulesFileName("b")
	if a == b || a == CursorMemoryRulesFile {
		t.Fatalf("a=%q b=%q", a, b)
	}
}
