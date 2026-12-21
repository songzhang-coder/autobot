package desktop

import "autoai/agent/internal/common/features"

// cloudDesktopEnabled 平台云桌面开关（WS_CLOUD_DESKTOP=0 关闭）。
func cloudDesktopEnabled() bool {
	return features.CloudDesktopEnabled()
}
