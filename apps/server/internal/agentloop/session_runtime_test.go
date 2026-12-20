package agentloop

import (
	"testing"

	"autoai/agent/internal/kernel"
)

// P62-B：session.go 拆分出 session_runtime.go 时抽出的纯助手（技能名投影 / 环境增量合并）。
func TestRuntimeSpecAndEnvPatchHelpers(t *testing.T) {
	names := runtimeSpecSkillNames([]kernel.RuntimeSkill{{Name: "alpha"}, {Name: "beta"}})
	if len(names) != 2 || names[0] != "alpha" || names[1] != "beta" {
		t.Fatalf("runtimeSpecSkillNames = %#v", names)
	}
	empty := runtimeSpecSkillNames(nil)
	if empty == nil || len(empty) != 0 {
		t.Fatalf("nil skills should return non-nil empty slice, got %#v", empty)
	}

	env := map[string]string{
		"A":                              "1",
		"B":                              "keep",
		kernel.KeyModelProviderID:        "provider-should-skip",
		kernel.KeySubtaskModelProviderRR: "3",
	}
	patch := map[string]string{
		"A":                       "2",
		"B":                       "   ",
		"C":                       "3",
		kernel.KeyModelProviderID: "provider-should-skip-2",
	}
	applyRuntimeEnvPatch(env, patch)
	if env["A"] != "2" || env["C"] != "3" {
		t.Fatalf("patch should set A=2 C=3, got %#v", env)
	}
	if _, ok := env["B"]; ok {
		t.Fatalf("blank value should delete B, got %#v", env)
	}
	if env[kernel.KeyModelProviderID] != "provider-should-skip" || env[kernel.KeySubtaskModelProviderRR] != "3" {
		t.Fatalf("model record keys must be skipped, got %#v", env)
	}
	applyRuntimeEnvPatch(env, nil)
	if env["A"] != "2" {
		t.Fatalf("nil patch must be a no-op, got %#v", env)
	}
}
