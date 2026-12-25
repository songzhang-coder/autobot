package tools

import (
	"context"
	"strings"

	"autoai/agent/internal/desktop"
	"autoai/agent/internal/kernel"
)

// TerminalInfo 是 ListTerminals 返回给 Agent 的工作环境摘要。
type TerminalInfo struct {
	ID           string   `json:"id"`
	Kind         string   `json:"kind,omitempty"`
	DisplayName  string   `json:"displayName,omitempty"`
	Label        string   `json:"label,omitempty"`
	Hostname     string   `json:"hostname,omitempty"`
	OS           string   `json:"os,omitempty"`
	Online       bool     `json:"online"`
	WorkspaceOk  bool     `json:"workspaceOk"`
	Capabilities []string `json:"capabilities,omitempty"`
}

// DesktopOps 跨工作环境 Ensure / 列表，由宿主注入（channel.Manager）。
type DesktopOps struct {
	ListTerminals  func(userID, botID string) ([]TerminalInfo, error)
	EnsureDesktop  func(ctx context.Context, userID, deviceID string) (desktop.Desktop, error)
	ReleaseDesktop func(userID, deviceID string)
	// OwnsTerminal 非空时，跨机器远控只接受当前助手的机器。
	OwnsTerminal func(userID, botID, deviceID string) bool
}

const deviceIdSchemaDesc = "optional terminal deviceId from ListTerminals; omit to use the session-bound workspace"

// deviceIdSchemaProp 远控工具可选 deviceId 字段。
func deviceIdSchemaProp() map[string]any {
	return map[string]any{"type": "string", "description": deviceIdSchemaDesc}
}

// withDeviceIdProp 把可选 deviceId 并入已有 properties（不改 required）。
func withDeviceIdProp(schema map[string]any) map[string]any {
	if schema == nil {
		return objectSchema(map[string]any{"deviceId": deviceIdSchemaProp()}, nil)
	}
	out := map[string]any{}
	for k, v := range schema {
		out[k] = v
	}
	props, _ := out["properties"].(map[string]any)
	if props == nil {
		props = map[string]any{}
	} else {
		cloned := map[string]any{}
		for k, v := range props {
			cloned[k] = v
		}
		props = cloned
	}
	props["deviceId"] = deviceIdSchemaProp()
	out["properties"] = props
	return out
}

// requireDesktop 取出会话已注入的工作环境执行面。
func requireDesktop(tc *Context) (desktop.Desktop, Result) {
	if tc == nil || tc.Desktop == nil {
		return nil, Result{Content: "desktop is required", IsError: true}
	}
	return tc.Desktop, Result{}
}

// resolveDesktop 解析远控目标：缺省或等于会话绑定设备时用 tc.Desktop；
// 指定了其它 deviceId 时 Ensure 该设备（会话桌面未注入时也走 Ensure），调用方须 defer release()。
// needCap 非空时目标设备须具备该能力（如 rc2 / cdp）。
func resolveDesktop(ctx context.Context, tc *Context, input map[string]any, needCap string) (desk desktop.Desktop, release func(), fail Result) {
	noop := func() {}
	deviceID := strings.TrimSpace(stringInput(input, "deviceId"))
	var sessionDesk desktop.Desktop
	if tc != nil {
		sessionDesk = tc.Desktop
	}
	sessionID := ""
	if sessionDesk != nil {
		sessionID = strings.TrimSpace(sessionDesk.DeviceID())
	}
	if deviceID == "" && tc != nil {
		deviceID = strings.TrimSpace(tc.Env[desktop.EnvWorkspaceDevice])
	}
	if deviceID == "" || (sessionID != "" && deviceID == sessionID) {
		if sessionDesk == nil {
			return nil, noop, Result{Content: "desktop is required", IsError: true}
		}
		if err := requireDeskCap(sessionDesk, needCap); err != "" {
			return nil, noop, Result{Content: err, IsError: true}
		}
		return sessionDesk, noop, Result{}
	}
	if tc == nil || tc.DesktopOps.EnsureDesktop == nil {
		return nil, noop, Result{Content: "desktop ensure is not configured", IsError: true}
	}
	userID := strings.TrimSpace(tc.UserID)
	if userID == "" {
		return nil, noop, Result{Content: "userId is required", IsError: true}
	}
	if tc.DesktopOps.OwnsTerminal != nil {
		botID := kernel.BotIDFromMemoryPath(tc.Env[kernel.KeyMemory])
		if botID != "" && !tc.DesktopOps.OwnsTerminal(userID, botID, deviceID) {
			return nil, noop, Result{Content: "这台机器不属于当前助手", IsError: true}
		}
	}
	desk, err := tc.DesktopOps.EnsureDesktop(ctx, userID, deviceID)
	if err != nil {
		return nil, noop, Result{Content: err.Error(), IsError: true}
	}
	release = func() {
		if tc.DesktopOps.ReleaseDesktop != nil {
			tc.DesktopOps.ReleaseDesktop(userID, desk.DeviceID())
		}
	}
	if errMsg := requireDeskCap(desk, needCap); errMsg != "" {
		release()
		return nil, noop, Result{Content: errMsg, IsError: true}
	}
	return desk, release, Result{}
}

func requireDeskCap(desk desktop.Desktop, needCap string) string {
	needCap = strings.TrimSpace(needCap)
	if needCap == "" || desk == nil {
		return ""
	}
	if desktop.HasCapability(desk.Capabilities(), needCap) {
		return ""
	}
	return "device lacks capability " + needCap
}
