package features

import (
	"os"
	"strings"
)

// CloudDesktopEnabled 平台云桌面开关：WS_CLOUD_DESKTOP=0 关闭；
// 未设置或其它值保持开启，兼容既有部署。
func CloudDesktopEnabled() bool {
	return strings.TrimSpace(os.Getenv("WS_CLOUD_DESKTOP")) != "0"
}
