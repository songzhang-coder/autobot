package tools

import (
	"context"
	"strings"

	"autoai/agent/internal/kernel"
)

// listTerminalsTool 列出当前用户全部工作环境（终端），供远控工具按次选 deviceId。
type listTerminalsTool struct{}

func (listTerminalsTool) Name() string { return "ListTerminals" }
func (listTerminalsTool) Description() string {
	return "List this assistant's working environments (terminals): id, label, online, workspaceOk, capabilities. " +
		"Use id as optional deviceId on Computer* / OpenUrl / Browser* to remote-control that environment; " +
		"omit deviceId to use the session-bound workspace. Tools without deviceId always use the session binding."
}
func (listTerminalsTool) InputSchema() map[string]any {
	return objectSchema(map[string]any{}, nil)
}
func (listTerminalsTool) ConcurrencySafe() bool { return true }
func (listTerminalsTool) ReadOnly() bool        { return true }

func (listTerminalsTool) Call(_ context.Context, _ map[string]any, tc *Context) Result {
	if tc == nil || tc.DesktopOps.ListTerminals == nil {
		return Result{Content: "ListTerminals is not configured", IsError: true}
	}
	userID := strings.TrimSpace(tc.UserID)
	if userID == "" {
		return Result{Content: "userId is required", IsError: true}
	}
	botID := ""
	if tc.Env != nil {
		botID = kernel.BotIDFromMemoryPath(tc.Env[kernel.KeyMemory])
	}
	list, err := tc.DesktopOps.ListTerminals(userID, botID)
	if err != nil {
		return Result{Content: err.Error(), IsError: true}
	}
	if list == nil {
		list = []TerminalInfo{}
	}
	bound := ""
	if tc.Desktop != nil {
		bound = strings.TrimSpace(tc.Desktop.DeviceID())
	}
	return Result{Content: jsonResult(map[string]any{
		"terminals":          list,
		"sessionWorkspaceId": bound,
	})}
}
