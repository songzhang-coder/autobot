package features

import (
	"log/slog"
	"os"
	"strings"
	"sync"
)

// 平台级特性开关集中在这里：只读环境变量，不改既有默认行为时需要显式打开。

// CloudDesktopEnabled 平台云桌面开关：WS_CLOUD_DESKTOP=0 关闭；
// 未设置或其它值保持开启，兼容既有部署。
func CloudDesktopEnabled() bool {
	return strings.TrimSpace(os.Getenv("WS_CLOUD_DESKTOP")) != "0"
}

// 执行后端（M5.6 / S8）。
const (
	// BotHostGateway 是默认执行后端：走既有网关 agentloop（v0.2.x 行为）。
	BotHostGateway = "gateway"
	// BotHostRuntime 把命中灰度的助手交给 runtime（v2 /ws/v2/node 的 turn.prompt）。
	BotHostRuntime = "runtime"
)

// warnedBotHost 记录已告警过的非法取值，避免每次 prompt 都刷日志。
var warnedBotHost sync.Map

// BotHost 返回默认执行后端：WS_BOT_HOST=gateway|runtime。
// 未设置按 gateway（默认值翻转：v2 路径必须显式 opt-in）；非法值回退 gateway 并 warn。
func BotHost() string {
	raw := strings.TrimSpace(os.Getenv("WS_BOT_HOST"))
	value := strings.ToLower(raw)
	switch value {
	case "":
		return BotHostGateway
	case BotHostGateway, BotHostRuntime:
		return value
	default:
		if _, seen := warnedBotHost.LoadOrStore(raw, struct{}{}); !seen {
			slog.Warn("WS_BOT_HOST 取值非法，回退 gateway", "value", raw, "allowed", "gateway|runtime")
		}
		return BotHostGateway
	}
}
