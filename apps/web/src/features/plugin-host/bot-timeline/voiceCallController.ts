/**
 * 按 sessionId 持有通话桥：关页签不挂断；显式 hangup / 换会话再清。
 */
import { startVoiceCall, type VoiceCallHandle, type VoiceCallStatus } from './voiceCall'
import { voiceCallFailureText } from './voiceCallFailureText'

export type VoiceCallSnapshot = {
  status: VoiceCallStatus
  detail: string
  handoffBusy: boolean
}

const IDLE: VoiceCallSnapshot = { status: 'idle', detail: '', handoffBusy: false }

type Slot = {
  handle: VoiceCallHandle | null
  snap: VoiceCallSnapshot
  starting: boolean
}

const slots = new Map<string, Slot>()
type Listener = (sessionId: string, snap: VoiceCallSnapshot) => void
const listeners = new Set<Listener>()

function emit(sessionId: string, snap: VoiceCallSnapshot): void {
  for (const fn of Array.from(listeners)) fn(sessionId, snap)
}

function slotOf(sessionId: string): Slot {
  const sid = String(sessionId || '').trim()
  let slot = slots.get(sid)
  if (!slot) {
    slot = { handle: null, snap: { ...IDLE }, starting: false }
    slots.set(sid, slot)
  }
  return slot
}

function setSnap(sessionId: string, patch: Partial<VoiceCallSnapshot>): VoiceCallSnapshot {
  const slot = slotOf(sessionId)
  slot.snap = { ...slot.snap, ...patch }
  emit(sessionId, slot.snap)
  return slot.snap
}

/** 订阅某会话（或全部）通话状态。 */
export function subscribeVoiceCall(fn: Listener): () => void {
  listeners.add(fn)
  return () => {
    listeners.delete(fn)
  }
}

export function getVoiceCallSnapshot(sessionId: string): VoiceCallSnapshot {
  const sid = String(sessionId || '').trim()
  if (!sid) return { ...IDLE }
  return { ...slotOf(sid).snap }
}

/** 接通；已在接通/通话中则忽略。 */
export async function startVoiceCallFor(sessionId: string): Promise<void> {
  const sid = String(sessionId || '').trim()
  if (!sid) return
  const slot = slotOf(sid)
  if (slot.starting) return
  if (slot.snap.status === 'live' || slot.snap.status === 'connecting') return
  slot.starting = true
  setSnap(sid, { status: 'connecting', detail: '', handoffBusy: false })
  try {
    const handle = await startVoiceCall(sid, (status, detail, handoffBusy) => {
      setSnap(sid, {
        status,
        detail: status === 'error' ? voiceCallFailureText(detail) : detail || '',
        handoffBusy: !!handoffBusy,
      })
      if (status === 'idle' || status === 'error') {
        const cur = slots.get(sid)
        if (cur?.handle === handle) cur.handle = null
      }
    })
    slot.handle = handle
  } catch (err) {
    setSnap(sid, {
      status: 'error',
      detail: voiceCallFailureText(err),
      handoffBusy: false,
    })
    slot.handle = null
  } finally {
    slot.starting = false
  }
}

/** 挂断当前会话通话。 */
export function hangupVoiceCall(sessionId: string): void {
  const sid = String(sessionId || '').trim()
  if (!sid) return
  const slot = slots.get(sid)
  if (!slot) return
  slot.handle?.stop()
  slot.handle = null
  slot.starting = false
  setSnap(sid, { ...IDLE })
}

/** 接通 ↔ 挂断切换。 */
export async function toggleVoiceCall(sessionId: string): Promise<void> {
  const sid = String(sessionId || '').trim()
  if (!sid) return
  const snap = getVoiceCallSnapshot(sid)
  if (snap.status === 'live' || snap.status === 'connecting') {
    hangupVoiceCall(sid)
    return
  }
  await startVoiceCallFor(sid)
}
