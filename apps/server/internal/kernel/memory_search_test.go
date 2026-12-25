package kernel

import (
	"strings"
	"testing"
)

func TestSearchMemoryDocsRanksTitleAndLimit(t *testing.T) {
	body := "# 助手记忆\n\n## 部署约定\n网关端口默认 19089，部署脚本放在 scripts。\n\n## 排障\n遇到端口冲突先查旧的网关进程。\n\n## 其他\n无关内容。\n"
	got := SearchMemoryDocs(body, "端口", 3)
	if !strings.Contains(got, "部署约定") || !strings.Contains(got, "排障") {
		t.Fatalf("expected both hits, got=%q", got)
	}
	if strings.Contains(got, "其他") {
		t.Fatalf("unrelated section must not be returned: %q", got)
	}
	if strings.Index(got, "部署约定") > strings.Index(got, "排障") {
		t.Fatalf("title hit should rank before body hit: %q", got)
	}
	one := SearchMemoryDocs(body, "端口", 1)
	if !strings.Contains(one, "部署约定") || strings.Contains(one, "排障") {
		t.Fatalf("limit=1 got=%q", one)
	}
	if SearchMemoryDocs(body, "不存在的词xyz", 3) != "" {
		t.Fatal("no hit should be empty")
	}
	if SearchMemoryDocs(body, "  ", 3) != "" {
		t.Fatal("blank query should be empty")
	}
}
