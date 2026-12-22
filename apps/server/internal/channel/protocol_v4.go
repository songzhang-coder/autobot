package channel

import "strings"

// v4 事件类型与直播/落库边界（见 docs/ws-v4-protocol.md）。

const (
	TypeChannelReady       = "channel.ready"
	TypeSessionSnapshot    = "session.snapshot"
	TypeSessionReady       = "session.ready"
	TypeSessionError       = "session.error"
	TypeSessionEnvChanged  = "session.env.changed"
	TypeTurnProgress       = "turn.progress"
	TypeTurnTerminal       = "turn.terminal"
	TypeItemStarted        = "item.started"
	TypeItemDelta          = "item.delta"
	TypeItemCompleted      = "item.completed"
	TypeItemRemoved        = "item.removed"
	TypeToolProgress       = "tool.progress"
	TypePermissionRequest  = "permission.request"
	TypePluginCall         = "plugin.call"
	TypePluginCallProgress = "plugin.call.progress"
	TypeChannelReply       = "channel.reply"
	// TypeWakeReply 唤醒通道上的一份出站。listen 里每个唤醒绑定各发一份。
	TypeWakeReply = "wake.reply"
	// TypeChannelIngress 忙时 Steer 入站预览：只推 WS，IM 立刻出用户气泡。
	TypeChannelIngress = "channel.ingress"
	// TypeBotWakeChanged 插件 append 唤醒词后：推块表，下次醒来面板即时刷新。
	TypeBotWakeChanged       = "bot.wake.changed"
	TypeContextCheckpoint    = "context.checkpoint"
	TypeContextRotated       = "context.rotated"
	TypeRunLifecycle         = "run.lifecycle"
	TypeCursorExtension      = "cursor.extension"
	TypeVoiceSessionStarted  = "voice.session.started"
	TypeVoiceSessionEnded    = "voice.session.ended"
	TypeVoiceUtterance       = "voice.utterance"
	TypeVoiceHandoffStarted  = "voice.handoff.started"
	TypeVoiceHandoffEnded    = "voice.handoff.ended"
	TypeVoiceHandoffProgress = "voice.handoff.progress"
)

// liveOnlyEnvelope 只推 WS、不进 session_events。
func liveOnlyEnvelope(typ string) bool {
	switch strings.TrimSpace(typ) {
	case TypeTurnProgress, TypeToolProgress, TypePluginCallProgress,
		TypeSessionEnvChanged, TypeItemDelta, TypeRunLifecycle,
		TypeCursorExtension, TypeChannelReady, EventFailed,
		TypeVoiceHandoffProgress, TypeChannelIngress, TypeBotWakeChanged, TypePermissionRequest:
		return true
	default:
		return false
	}
}
