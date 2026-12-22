package nodes

import (
	"crypto/sha256"
	"encoding/binary"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync"

	"autoai/agent/internal/common/features"
)

// M5.6 / S8：默认值翻转与灰度。
//
// 判定顺序（ShouldRouteToRuntime）：
//  1. WS_BOT_HOST 必须是 runtime（默认 gateway 时一律走网关，灰度配置不生效）；
//  2. WS_V2_GRAY_BOTS 命中 botId → 直接放行（白名单）；
//  3. WS_V2_GRAY_USERS 命中 userId → 直接放行（用户维度只做白名单，不做百分比）；
//  4. WS_V2_GRAY_PERCENT（0–100）按 sha256(botId) % 100 稳定分桶命中。
//
// 同一 bot 的结果只由 botId 决定（白名单优先），保证会话/轮次之间不抖动。

// GrayPercentEnv / GrayBotsEnv / GrayUsersEnv 是灰度相关环境变量（与文档/脚本同口径）。
const (
	GrayPercentEnv = "WS_V2_GRAY_PERCENT"
	GrayBotsEnv    = "WS_V2_GRAY_BOTS"
	GrayUsersEnv   = "WS_V2_GRAY_USERS"
)

var warnedGrayEnv sync.Map

// ShouldRouteToRuntime 判断该 bot（及所属用户）是否应交给 runtime 执行。
// 返回 false 时调用方必须走既有网关 backend，且不得再向节点发 turn.prompt（避免双跑）。
func ShouldRouteToRuntime(botID, userID string) bool {
	if features.BotHost() != features.BotHostRuntime {
		return false
	}
	return grayHit(botID, userID)
}

func grayHit(botID, userID string) bool {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return false
	}
	if envListContains(GrayBotsEnv, botID) {
		return true
	}
	if user := strings.TrimSpace(userID); user != "" && envListContains(GrayUsersEnv, user) {
		return true
	}
	percent := grayPercent()
	if percent <= 0 {
		return false
	}
	if percent >= 100 {
		return true
	}
	return BotBucket(botID) < percent
}

// BotBucket 是 botId 的稳定分桶（sha256 前 8 字节 % 100），范围 0–99。
func BotBucket(botID string) int {
	sum := sha256.Sum256([]byte(strings.TrimSpace(botID)))
	return int(binary.BigEndian.Uint64(sum[:8]) % 100)
}

func grayPercent() int {
	raw := strings.TrimSpace(os.Getenv(GrayPercentEnv))
	if raw == "" {
		return 0
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		warnGrayOnce(GrayPercentEnv, raw, "不是整数，按 0 处理")
		return 0
	}
	if n < 0 {
		warnGrayOnce(GrayPercentEnv, raw, "小于 0，按 0 处理")
		return 0
	}
	if n > 100 {
		warnGrayOnce(GrayPercentEnv, raw, "大于 100，按 100 处理")
		return 100
	}
	return n
}

func envListContains(key, want string) bool {
	want = strings.TrimSpace(want)
	if want == "" {
		return false
	}
	for _, part := range strings.Split(os.Getenv(key), ",") {
		if strings.TrimSpace(part) == want {
			return true
		}
	}
	return false
}

func warnGrayOnce(key, value, reason string) {
	if _, seen := warnedGrayEnv.LoadOrStore(key+"="+value, struct{}{}); !seen {
		slog.Warn("灰度环境变量取值非法", "key", key, "value", value, "reason", reason)
	}
}
