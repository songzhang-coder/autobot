import { useState } from 'react'
import { Button, Modal } from '@/shared/ui'
import { markTokenCopied, revealTokenText, type TokenRevealState } from './nodeModel'

/**
 * 一次性明文令牌弹层：只在内存里持有 plaintext，复制后立即提示，
 * 关闭时由父组件清空状态（不写 localStorage / 不打印 console）。
 */
export function TokenRevealDialog({
  state,
  onClose,
}: {
  state: TokenRevealState | null
  onClose: () => void
}) {
  const [copied, setCopied] = useState(false)

  if (!state) return null

  const plaintext = state.plaintext
  const view = copied ? markTokenCopied(state) : state

  const copy = async () => {
    if (!plaintext) return
    try {
      await navigator.clipboard.writeText(plaintext)
    } catch {
      /* 浏览器拒绝剪贴板权限时，用户仍可手动选中输入框里的明文 */
    }
    setCopied(true)
  }

  return (
    <Modal
      open
      title="节点令牌（只显示这一次）"
      size="md"
      onClose={onClose}
      footer={
        <Button variant="primary" onClick={onClose}>
          我已保存，关闭
        </Button>
      }
    >
      <div className="v2n-token-reveal">
        <p className="v2n-token-reveal-text">{revealTokenText(view)}</p>
        <div className="v2n-token-row">
          <input
            className="v2n-token-input"
            readOnly
            value={plaintext}
            aria-label="节点令牌明文"
            onFocus={(event) => event.currentTarget.select()}
          />
          <Button onClick={() => void copy()}>{copied ? '已复制' : '复制令牌'}</Button>
        </div>
        <p className="v2n-hint">
          令牌前缀 <code>{state.tokenPrefix || '—'}</code> 会留在节点列表里用于辨认；明文只在本次窗口可见。
        </p>
      </div>
    </Modal>
  )
}
