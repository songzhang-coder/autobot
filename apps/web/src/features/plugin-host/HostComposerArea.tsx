import type { RefObject } from 'react'
import { ModelStatusBanner } from '@/features/llm-config/ModelStatusBanner'
import type { ContextUsage } from '@/features/chat/contextUsage'
import type { ChatTurnStage } from '@/features/chat/turnStage'
import { HostComposer } from './widgets/HostChat'
import { HostFormSlot } from './widgets/HostFormSlot'
import { HostContextRingButton } from './widgets/HostContextUsage'
import { HostWakePanel, HostWakeRingButton } from './widgets/HostWakeUsage'
import { HostLongTasksButton } from './widgets/HostLongTasks'
import { HostBotEventDetailButton } from './widgets/HostBotEventDetail'
import { HostSessionArchiveButton } from './widgets/HostSessionArchiveControls'
import { HostVoiceCallButton, voiceCallTypeId } from './widgets/HostVoiceCall'
import { sessionDetailTypeId } from './widgets/HostSessionDetailTab'
import { CONTEXT_USAGE_TAB_TYPE_ID, LONG_TASKS_TAB_TYPE_ID } from './widgets/HostMetaTabs'
import type { BotListItem } from './botListApi'
import { buildComposerMetaState } from './hostComposerAreaModel'

/**
 * P39-C：聊天列底部的 composer 区域（状态条 + 输入框 + 元信息圆环按钮 + 唤醒面板）。
 * 从 AutoAIHostApp 的 JSX 闭包抽出；派生状态在 hostComposerAreaModel（有单测）。
 */
export type HostComposerAreaProps = {
  sessionId: string
  bots: BotListItem[]
  assistantSessionIds: string[]
  migratingBotId: string
  draft: string
  inputRef: RefObject<HTMLTextAreaElement | null>
  contextUsage: ContextUsage | null
  turn: string
  stage: ChatTurnStage | null
  notice: string
  wakeOpen: boolean
  cancellingWake: boolean
  deletingCronId: string | null
  isBuiltinTabActive: (typeId: string) => boolean
  onOpenModelSettings: () => void
  onDraftChange: (text: string) => void
  onSend: (text: string) => void
  onCloseWake: () => void
  onToggleWake: (bot: BotListItem | null) => void
  onCancelWake: (bot: BotListItem) => void
  onDeleteWakeCron: (bot: BotListItem, cronId: string) => void
  onOpenContextUsage: () => void
  onOpenVoiceCall: () => void
  onOpenLongTasks: (bot: BotListItem) => void
  onOpenSessionDetail: () => void
  onSessionArchived?: (sessionId: string) => void
}

export function HostComposerArea({
  sessionId: sid,
  bots,
  assistantSessionIds,
  migratingBotId,
  draft,
  inputRef,
  contextUsage,
  turn,
  stage,
  notice,
  wakeOpen,
  cancellingWake,
  deletingCronId,
  isBuiltinTabActive,
  onOpenModelSettings,
  onDraftChange,
  onSend,
  onCloseWake,
  onToggleWake,
  onCancelWake,
  onDeleteWakeCron,
  onOpenContextUsage,
  onOpenVoiceCall,
  onOpenLongTasks,
  onOpenSessionDetail,
  onSessionArchived,
}: HostComposerAreaProps) {
  const { ownerBot, activeBot, ownerTasks, wakeParts, migratingLocked } = buildComposerMetaState(
    bots,
    assistantSessionIds,
    migratingBotId,
    sid,
  )
  return (
    <div className="composer-wrap">
      <ModelStatusBanner onOpenModelSettings={onOpenModelSettings} />
      <HostFormSlot
        leading={
          wakeOpen && activeBot && !migratingLocked ? (
            <HostWakePanel
              parts={wakeParts || { when: '', text: '', blocks: [], cron: [] }}
              cancelling={cancellingWake}
              deletingCronId={deletingCronId}
              onCancel={wakeParts ? () => onCancelWake(activeBot) : undefined}
              onDeleteCron={
                wakeParts?.cron?.length
                  ? (cronId) => onDeleteWakeCron(activeBot, cronId)
                  : undefined
              }
              onClose={onCloseWake}
            />
          ) : null
        }
      />
      <div className="host-composer-card">
        <div className="composer-meta">
          <div className="composer-meta-left">
            {assistantSessionIds.includes(sid) && !migratingLocked ? (
              <HostWakeRingButton
                bot={activeBot}
                active={wakeOpen}
                onClick={() => onToggleWake(activeBot)}
              />
            ) : null}
            <HostContextRingButton
              sessionId={sid}
              usage={contextUsage}
              active={isBuiltinTabActive(CONTEXT_USAGE_TAB_TYPE_ID)}
              onClick={onOpenContextUsage}
            />
            {assistantSessionIds.includes(sid) && !migratingLocked ? (
              <HostVoiceCallButton
                sessionId={sid}
                active={isBuiltinTabActive(voiceCallTypeId(sid))}
                onClick={onOpenVoiceCall}
              />
            ) : null}
            {ownerBot ? (
              <HostLongTasksButton
                tasks={ownerTasks}
                active={isBuiltinTabActive(LONG_TASKS_TAB_TYPE_ID)}
                onClick={() => onOpenLongTasks(ownerBot)}
              />
            ) : null}
            <HostBotEventDetailButton
              snapshot={{ turn, stage, notice }}
              active={isBuiltinTabActive(sessionDetailTypeId(sid))}
              onClick={onOpenSessionDetail}
            />
            <HostSessionArchiveButton sessionId={sid} onArchived={onSessionArchived} />
          </div>
        </div>
        <HostComposer
          sessionId={sid}
          draft={draft}
          onDraftChange={onDraftChange}
          onSend={onSend}
          inputRef={inputRef}
          lockedReason={migratingLocked ? '工作环境迁移中，完成后可继续对话' : undefined}
        />
      </div>
    </div>
  )
}
