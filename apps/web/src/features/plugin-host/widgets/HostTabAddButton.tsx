import { useCallback, useState, type MouseEvent } from 'react'
import { Codicon, DS_ICON_MD, DropdownMenu, IconButton, useToast } from '@/shared/ui'
import { refreshPluginContributions } from '@/features/plugins/contributionHost'
import { pluginContributionsFailureText } from '../pluginContributionsFailureText'
import type { HostTabType } from '../hostContentTabs'
import { postNative } from '../native'

type HostTabAddButtonProps = {
  types: HostTabType[]
  onAdd: (typeId: string) => void
  className?: string
}

/**
 * 新增插件页签按钮：点 + 在按钮下方弹出页签类型下拉，选中后按类型新建页签。
 * 页签栏末尾使用。
 */
export function HostTabAddButton({ types, onAdd, className }: HostTabAddButtonProps) {
  const toast = useToast()
  const [menuOpen, setMenuOpen] = useState(false)
  const [anchorRect, setAnchorRect] = useState<DOMRect | null>(null)

  const openMenu = useCallback((event: MouseEvent<HTMLButtonElement>) => {
    setAnchorRect(event.currentTarget.getBoundingClientRect())
    setMenuOpen(true)
    // 原生浏览器层是独立 HWND，会盖住 Host 里的下拉；打开菜单时先把叠层藏起来。
    postNative({ type: 'hostChromeOpen', open: true })
    // 装插件后若未重连，点 + 时再拉一次贡献，页签类型立刻出现；
    // 失败时给出中文原因与下一步，而不是让下拉只显示「暂无可新增的插件」。
    void refreshPluginContributions(true, (err) => {
      toast.error(pluginContributionsFailureText(err))
    })
  }, [toast])

  return (
    <>
      <IconButton label="新增插件" title="新增插件" className={className} onClick={openMenu}>
        <Codicon name="add" size={DS_ICON_MD} />
      </IconButton>
      <DropdownMenu
        open={menuOpen}
        anchorRect={anchorRect}
        items={types.map((row) => ({ id: row.id, label: row.title }))}
        onSelect={onAdd}
        fitViewport
        onClose={() => {
          setMenuOpen(false)
          postNative({ type: 'hostChromeOpen', open: false })
        }}
        empty="暂无可新增的插件"
        aria-label="新增插件类型"
      />
    </>
  )
}
