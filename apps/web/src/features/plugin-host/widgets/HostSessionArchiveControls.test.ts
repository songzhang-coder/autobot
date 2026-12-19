import { describe, expect, it } from 'bun:test'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import {
  HostArchivedSessionsButton,
  HostSessionArchiveButton,
} from './HostSessionArchiveControls'

describe('HostSessionArchiveControls', () => {
  it('renders the reachable archive button with its recovery hint', () => {
    const html = renderToStaticMarkup(createElement(HostSessionArchiveButton, { sessionId: 's1' }))
    expect(html).toContain('归档当前会话')
    expect(html).toContain('可在左栏「已归档」恢复')
    expect(html).toContain('归档')
  })

  it('keeps the sidebar archived-sessions entry clickable when empty and explains how to fill it', () => {
    const html = renderToStaticMarkup(
      createElement(HostArchivedSessionsButton, { onRestored: () => undefined }),
    )
    expect(html).toContain('已归档会话')
    expect(html).not.toContain('disabled')
    expect(html).toContain('点击查看说明')
  })
})
