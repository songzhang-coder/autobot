/**
 * 宿主列宽夹紧 hook（P107-B 从 AutoAIHostApp 抽出）：
 * 窗口缩放 / 视口变化时夹紧左右列，避免窄窗下聊天列被挤没；拖拽中跳过。
 */
import { useEffect, type MutableRefObject, type RefObject } from 'react'
import { clampLayoutColumns, type HostTabLayout } from './hostContentTabs'
import { sidebarReservedWidth } from './autoAIHostAppModel'

export type HostColumnClampDeps = {
  shellRef: RefObject<HTMLDivElement | null>
  viewRowRef: RefObject<HTMLDivElement | null>
  layoutRef: MutableRefObject<HostTabLayout>
  commitLayout: (next: HostTabLayout) => void
  pluginMaximized: boolean
  /** layout.pluginPanelOpen（作为依赖项参与重挂载）。 */
  panelOpen: boolean
  /** 当前登录用户（chat.user），切换用户时重新夹紧。 */
  user: string | undefined
  /** 助手列表加载中（botsLoading），加载完成后重新夹紧。 */
  botsLoading: boolean
}

export function useHostColumnClamp({
  shellRef,
  viewRowRef,
  layoutRef,
  commitLayout,
  pluginMaximized,
  panelOpen,
  user,
  botsLoading,
}: HostColumnClampDeps): void {
  useEffect(() => {
    const shell = shellRef.current
    if (!shell) return

    const applyClamp = () => {
      if (shell.classList.contains('is-column-resizing')) return
      const shellWidth = shell.getBoundingClientRect().width
      const row = viewRowRef.current
      const rowWidth = row ? row.getBoundingClientRect().width : shellWidth
      const current = layoutRef.current
      const occupiedForSidebar = sidebarReservedWidth(
        current.pluginPanelOpen,
        pluginMaximized,
      )
      const next = clampLayoutColumns(
        current,
        shellWidth,
        rowWidth,
        occupiedForSidebar,
      )
      if (next !== current) commitLayout(next)
    }

    const ro = new ResizeObserver(() => applyClamp())
    ro.observe(shell)
    const row = viewRowRef.current
    if (row) ro.observe(row)
    window.visualViewport?.addEventListener('resize', applyClamp)
    window.addEventListener('resize', applyClamp)
    applyClamp()
    return () => {
      ro.disconnect()
      window.visualViewport?.removeEventListener('resize', applyClamp)
      window.removeEventListener('resize', applyClamp)
    }
    // 依赖与抽取前一致：仅这些值变化时重挂 ResizeObserver。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [commitLayout, pluginMaximized, panelOpen, user, botsLoading])
}
