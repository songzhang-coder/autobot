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

  it('renders the sidebar archived-sessions entry button', () => {
    const html = renderToStaticMarkup(
      createElement(HostArchivedSessionsButton, { onRestored: () => undefined }),
    )
    expect(html).toContain('已归档会话')
  })
})
