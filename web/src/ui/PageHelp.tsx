import { useState } from 'react'
import { CircleHelp } from 'lucide-react'
import { HelpDrawer } from './HelpDrawer'
import { cx } from './stateViewsModel'

// 内容渲染（快捷键列表、“这页怎么用”正文）v5 起放在 ui/HelpDrawer，这里保留旧的导出名。
export { PageHelpContent, ShortcutList } from './HelpDrawer'

export type PageHelpProps = {
  /** 页面键（navigationModel 的 PAGE_META.path，例如 overview、quote、news）。 */
  page: string
  label?: string
  defaultOpen?: boolean
  className?: string
}

/**
 * 页面标题旁的“这页怎么用”（v4 方案第 9 节②）。v5 D2d：保留导出名，点开改为打开右侧 L3 帮助抽屉（ui/HelpDrawer）；
 * 批次 1 的页面改用 PageHeader 的 ⓘ 之后，这个按钮会随页面一起去掉。内容第一次打开时才加载。
 */
export function PageHelp({ page, label = '这页怎么用', defaultOpen = false, className }: PageHelpProps) {
  const [open, setOpen] = useState(defaultOpen)
  return (
    <>
      <button type="button" className={cx('btn btn-ghost h-7 px-2 text-xs', className)} data-page-help={page} aria-haspopup="dialog" onClick={() => setOpen(true)}>
        <CircleHelp size={14} aria-hidden="true" />{label}
      </button>
      {open && <HelpDrawer page={page} onClose={() => setOpen(false)} />}
    </>
  )
}
