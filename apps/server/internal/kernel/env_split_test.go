package kernel

import "testing"

// P76-B：env.go 拆分后的键规则查询单点入口。
// 过去保留键规则表与读取逻辑分散在同一文件的不同段落，拆分时把「键 → 规则」抽成
// envKeyRule，避免 CheckEnvWrite 与 stateReader.sessionEnv 各自直接查 map 漂移。
func TestEnvKeyRuleCoversAllFourReservedClasses(t *testing.T) {
	for _, tc := range []struct {
		key  string
		rule reservedRule
		ok   bool
	}{
		{KeyCWD, reservedShared, true},
		{KeySessionKeepalive, reservedShared, true},
		{KeyPermission, reservedUser, true},
		{KeyTerminal, reservedUser, true},
		{KeyModel, reservedModel, true},
		{KeyModelAPIKey, reservedModel, true},
		{KeyContextWindow, reservedModel, true},
		{KeyVoiceModel, reservedVoice, true},
		{KeyVoiceAPIKey, reservedVoice, true},
		{KeyModelProviderID, reservedShared, false},
		{"PLUGIN_ONLY_KEY", reservedShared, false},
	} {
		rule, ok := envKeyRule(tc.key)
		if ok != tc.ok || rule != tc.rule {
			t.Fatalf("envKeyRule(%q) = (%v,%v), want (%v,%v)", tc.key, rule, ok, tc.rule, tc.ok)
		}
	}
}

// 拆分后 CheckEnvWrite 仍按同一规则拒绝：用户不能写模型键，插件不能写会话设定。
func TestCheckEnvWriteStillRejectsByRuleAfterSplit(t *testing.T) {
	b := Bundle{}
	if err := b.CheckEnvWrite("", map[string]string{KeyModel: "x"}); err == nil {
		t.Fatal("user must not write model keys")
	}
	if err := b.CheckEnvWrite("plugin-a", map[string]string{KeyPermission: "plan"}); err == nil {
		t.Fatal("plugin must not write user-only keys")
	}
	if err := b.CheckEnvWrite("", map[string]string{KeyCWD: "/tmp"}); err != nil {
		t.Fatalf("user must be able to write CWD: %v", err)
	}
}

// 长任务环境：keepalive 与长任务模型池不继承，CWD 为空时落到助手目录。
func TestComposerSelectionPatchDropsLongTaskOnlyKeysAfterSplit(t *testing.T) {
	patch := ComposerSelectionPatch(map[string]string{
		KeyCWD:                    "/work",
		KeySessionKeepalive:       "1",
		KeySubtaskModelProviderID: "p1",
		KeySubtaskModelProviderRR: "3",
		KeyPermission:             "plan",
	})
	if _, ok := patch[KeySessionKeepalive]; ok {
		t.Fatal("keepalive must not be inherited")
	}
	if _, ok := patch[KeySubtaskModelProviderID]; ok {
		t.Fatal("subtask pool must not be inherited")
	}
	if patch[KeyCWD] != "/work" || patch[KeyPermission] != "plan" {
		t.Fatalf("selection keys lost: %#v", patch)
	}
}
