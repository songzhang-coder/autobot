package plugingit

import (
	"os/exec"
	"strings"
	"testing"
)

func TestLocalStatusScriptSyntaxAndEmptyRoot(t *testing.T) {
	script := localStatusScript("b1", "auto")
	// 各插件目录并行采集用子 shell + wait，先确认生成的脚本语法正确。
	check := exec.Command("bash", "-n")
	check.Stdin = strings.NewReader(script)
	if out, err := check.CombinedOutput(); err != nil {
		t.Fatalf("bash -n: %v %s", err, out)
	}
	run := exec.Command("bash", "-c", script)
	run.Dir = t.TempDir()
	out, err := run.CombinedOutput()
	if err != nil {
		t.Fatalf("empty root run: %v %s", err, out)
	}
	if strings.TrimSpace(string(out)) != "" {
		t.Fatalf("empty root output=%q", out)
	}
}
