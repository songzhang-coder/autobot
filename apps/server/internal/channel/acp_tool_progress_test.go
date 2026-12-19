package channel

import (
	"testing"
	"time"
)

// P43-B：工具进度耗时的边界夹取抽成纯函数后单独守住：
// startedAt 为零值或时钟回拨（未来时刻）都必须是 0，不能出现负的 elapsedTimeSeconds。
func TestACPToolElapsedSecondsSinceClampsNegativeAndZero(t *testing.T) {
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	cases := []struct {
		name    string
		started time.Time
		want    int
	}{
		{"zero start", time.Time{}, 0},
		{"future start", now.Add(2 * time.Second), 0},
		{"sub-second", now.Add(-900 * time.Millisecond), 0},
		{"three seconds", now.Add(-3 * time.Second), 3},
		{"one minute", now.Add(-60 * time.Second), 60},
	}
	for _, tc := range cases {
		if got := acpToolElapsedSecondsSince(tc.started, now); got != tc.want {
			t.Fatalf("%s: got %d, want %d", tc.name, got, tc.want)
		}
	}
}
