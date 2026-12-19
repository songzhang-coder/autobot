/** 会话时间线显示模型（P51-B 从 ChatSession 抽出）：有后端 units 时灌进主 block。 */
import type { ChatTimelineSnapshot, ChatTimelineUnit } from '../timelineTypes'

export function timelineFromDisplayUnits(
  base: ChatTimelineSnapshot,
  units: ChatTimelineUnit[],
  attached: boolean,
): ChatTimelineSnapshot {
  const hasContent = units.length > 0 || !!base.pendingEcho || base.streams.length > 0
  return {
    mode: !attached ? 'loading' : hasContent ? 'content' : 'placeholder',
    blocks: units.length
      ? [
          {
            key: 'main:1',
            runId: 'main',
            summary: '',
            preview: '',
            main: true,
            scheduled: false,
            units,
          },
        ]
      : [],
    pendingEcho: base.pendingEcho,
    streams: base.streams,
    scrollToBottom: base.scrollToBottom,
    revision: base.revision,
  }
}
