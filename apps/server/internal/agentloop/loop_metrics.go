package agentloop

import (
	"time"

	"autoai/agent/internal/agentloop/llm"
)

func (s *Session) addUsage(u llm.Usage) {
	cur := normalizeSessionUsageMap(s.sessionUsage)
	in := intFromUsage(cur["inputTokens"]) + u.InputTokens
	out := intFromUsage(cur["outputTokens"]) + u.OutputTokens
	cacheRead := intFromUsage(cur["cacheReadTokens"]) + u.CacheReadTokens
	cacheCreation := intFromUsage(cur["cacheCreationTokens"]) + u.CacheCreationTokens
	cur["inputTokens"] = in
	cur["outputTokens"] = out
	cur["cacheReadTokens"] = cacheRead
	cur["cacheCreationTokens"] = cacheCreation
	cur["totalTokens"] = in + out + cacheRead + cacheCreation
	s.sessionUsage = cur
	if u.InputTokens > 0 {
		s.lastAPIInputTokens = u.InputTokens
		s.lastContextUsage = s.buildContextUsageSnapshot(u.InputTokens)
	}
}

// beginTiming 标记当前 loop 片段起点（api / tool）。
func (s *Session) beginTiming(kind string) {
	if s == nil {
		return
	}
	s.timingStartedAt = time.Now()
	s.timingKind = kind
}

// addDurationMs 按本次 loop 片段累加耗时：apiMs 计入 API，toolMs 计入 tool，二者都进 active。
func (s *Session) addDurationMs(apiMs, toolMs int) {
	if s == nil {
		return
	}
	if apiMs < 0 {
		apiMs = 0
	}
	if toolMs < 0 {
		toolMs = 0
	}
	s.timingStartedAt = time.Time{}
	s.timingKind = ""
	if apiMs == 0 && toolMs == 0 {
		return
	}
	cur := normalizeSessionUsageMap(s.sessionUsage)
	cur["apiDurationMs"] = intFromUsage(cur["apiDurationMs"]) + apiMs
	cur["toolDurationMs"] = intFromUsage(cur["toolDurationMs"]) + toolMs
	cur["activeDurationMs"] = intFromUsage(cur["activeDurationMs"]) + apiMs + toolMs
	s.sessionUsage = cur
}

// flushTimingSegment 中断路径：把未结算片段按当前 timingKind 落账。
func (s *Session) flushTimingSegment(apiMs, toolMs int) {
	if s == nil || s.timingStartedAt.IsZero() {
		return
	}
	live := int(time.Since(s.timingStartedAt).Milliseconds())
	if live < 0 {
		live = 0
	}
	if apiMs == 0 && toolMs == 0 {
		if s.timingKind == "tool" {
			toolMs = live
		} else {
			apiMs = live
		}
	}
	s.addDurationMs(apiMs, toolMs)
}
