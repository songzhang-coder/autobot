/**
 * 会话滚动策略（P51-B 从 ChatSession 抽出）：
 * 贴底跟随、强制滚底、上翻历史时按高度差保锚点。
 */
export type AutoScrollMode = 'STICKY_BOTTOM' | 'DETACHED' | 'FORCE_ON_SEND'

export type ScrollAnchor = {
  prevHeight: number
  prevTop: number
  /** 装不满视口自动上翻时钉在底部，避免高度补偿把最新内容顶出视口。 */
  pinBottom?: boolean
}

/** 距底部 24px 内视为贴底。 */
export function isNearBottom(
  el: Pick<HTMLElement, 'scrollHeight' | 'scrollTop' | 'clientHeight'> | null,
): boolean {
  if (!el) return true
  return el.scrollHeight - (el.scrollTop + el.clientHeight) <= 24
}

/** 滚动事件后的自动滚动模式；发送中的 FORCE_ON_SEND 不被滚动打断。 */
export function nextAutoScrollMode(mode: AutoScrollMode, nearBottom: boolean): AutoScrollMode {
  if (mode === 'FORCE_ON_SEND') return mode
  return nearBottom ? 'STICKY_BOTTOM' : 'DETACHED'
}

/** 上翻历史后的新 scrollTop：钉底则到底，否则按新增高度保持原位置。 */
export function anchoredScrollTop(anchor: ScrollAnchor, nextScrollHeight: number): number {
  if (anchor.pinBottom) return nextScrollHeight
  return anchor.prevTop + Math.max(0, nextScrollHeight - anchor.prevHeight)
}

export class ChatSessionScroller {
  private el: HTMLElement | null = null
  private mode: AutoScrollMode = 'STICKY_BOTTOM'
  private anchor: ScrollAnchor | null = null

  get element(): HTMLElement | null {
    return this.el
  }

  /** 绑定聊天滚动容器：离开底部后不再强制跟随新消息。 */
  bind(el: HTMLElement): () => void {
    this.el = el
    const onScroll = () => {
      this.mode = nextAutoScrollMode(this.mode, isNearBottom(el))
    }
    el.addEventListener('scroll', onScroll)
    return () => {
      el.removeEventListener('scroll', onScroll)
      if (this.el === el) this.el = null
    }
  }

  /** 用户发送消息：下一次渲染强制滚到底。 */
  forceOnSend(): void {
    this.mode = 'FORCE_ON_SEND'
  }

  /** 读取本次渲染的滚动意图；FORCE_ON_SEND 消费后回到贴底模式。 */
  consumeIntent(): { force: boolean; stick: boolean } {
    const force = this.mode === 'FORCE_ON_SEND'
    const stick = this.mode === 'STICKY_BOTTOM' && isNearBottom(this.el)
    if (force) this.mode = 'STICKY_BOTTOM'
    return { force, stick }
  }

  /** 记录上翻历史前的滚动位置；成功加载后再 restore 到新内容上。 */
  captureForOlder(pinBottom?: boolean): ScrollAnchor {
    const el = this.el
    return {
      prevHeight: el?.scrollHeight || 0,
      prevTop: el?.scrollTop || 0,
      pinBottom: pinBottom === true || isNearBottom(el),
    }
  }

  restoreAnchor(anchor: ScrollAnchor): void {
    this.anchor = anchor
  }

  takeAnchor(): ScrollAnchor | null {
    const anchor = this.anchor
    this.anchor = null
    return anchor
  }
}
