package desktop

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"
)

const (
	installSHFixtureOrigin = "http://127.0.0.1:18080"
	installSHFixtureWS     = "ws://127.0.0.1:18080/ws"
	installSHFixtureToken  = "token-abc"
	// 拆分前（v0.2.75 基线）renderInstallSH 对上面固定输入的换行数与 sha256；
	// 拆分必须只改代码组织、不改脚本字节，故这里钉死。
	installSHBaselineLines  = 611
	installSHBaselineDigest = "b228a63d3433a97d4d4c112ccbe5acede10cbc7ed83e0d15e2c38297c470d71a"
)

// P79-B：脚本模板按用途拆成四段后，拼接结果必须与原单函数输出逐字节一致。
func TestRenderInstallSHIsSectionedAssembly(t *testing.T) {
	parts := installSHSections(installSHFixtureOrigin, installSHFixtureWS, installSHFixtureToken)
	if len(parts) != 4 {
		t.Fatalf("sections = %d, want 4", len(parts))
	}
	for i, p := range parts {
		if p == "" {
			t.Fatalf("section %d is empty", i)
		}
	}
	joined := strings.Join(parts, "")
	if got, want := joined, renderInstallSH(installSHFixtureOrigin, installSHFixtureWS, installSHFixtureToken); got != want {
		t.Fatalf("assembly mismatch: joined %d bytes, render %d bytes", len(got), len(want))
	}
	if !strings.HasPrefix(joined, "#!/usr/bin/env bash\n") {
		t.Fatalf("script must start with shebang, got %q", joined[:32])
	}
	if !strings.HasSuffix(joined, "\n") {
		t.Fatal("script must end with newline")
	}
	if strings.Contains(joined, "%q") || strings.Contains(joined, "%!q") {
		t.Fatal("format verbs leaked into rendered script")
	}
}

// 拆分前后输出必须完全一致（字节级），防止模板搬运时丢行或多空格。
func TestRenderInstallSHOutputDigestStable(t *testing.T) {
	script := renderInstallSH(installSHFixtureOrigin, installSHFixtureWS, installSHFixtureToken)
	lines := strings.Count(script, "\n")
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte(script)))
	if lines != installSHBaselineLines {
		t.Fatalf("script lines = %d, want %d", lines, installSHBaselineLines)
	}
	if sum != installSHBaselineDigest {
		t.Fatalf("script sha256 = %s, want %s", sum, installSHBaselineDigest)
	}
}
