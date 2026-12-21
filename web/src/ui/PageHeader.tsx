import { useEffect, useId, useRef, useState, type ReactNode } from 'react'
import { Info } from 'lucide-react'
import { HelpDrawer } from './HelpDrawer'
import { useHelpRegistry } from './helpLoader'
import { HOVER_DELAY_MS } from './Term'
import { cx } from './stateViewsModel'

export type PageHeaderProps = {
  /** 页面标题（T3 15/600）。 */
  title: ReactNode
  /** 页面键（navigationModel 的 PAGE_META.path）：标题旁的 ⓘ 悬停显示“这页帮你做什么”，点击打开右侧帮助抽屉。 */
  page?: string
  /** 悬停时的一句话；不传时读帮助注册表里这一页的 summary（悬停时才加载）。 */
  summary?: string
  /** 右侧操作区。 */
  actions?: ReactNode
  /** 标题左侧的小标签（例如“模拟”“休市”），只放白名单里的状态，不放介绍句。 */
  badge?: ReactNode
  className?: string
}

/**
 * 页面头（v5 方案 4.6、D2d）：标题 + ⓘ（悬停一句“这页帮你做什么”、点击打开 L3 帮助抽屉）+ 右侧操作区。
 * 没有副标题插槽：页面标题下的介绍句按 L0 删除，口径与说明进 ⓘ。
 */
export function PageHeader({ title, page, summary, actions, badge, className }: PageHeaderProps) {
  const [hover, setHover] = useState(false)
  const [drawer, setDrawer] = useState(false)
  const timer = useRef(0)
  const tipId = useId()
  const [registry] = useHelpRegistry(hover && !summary && !!page)
  const line = summary ?? (page ? registry?.pageHelpFor(page)?.summary : undefined)
  useEffect(() => () => window.clearTimeout(timer.current), [])
  const show = (delay: number) => { window.clearTimeout(timer.current); timer.current = window.setTimeout(() => setHover(true), delay) }
  const hide = () => { window.clearTimeout(timer.current); setHover(false) }

  return (
    <header className={cx('mt-page-header', className)} data-page-header={page ?? ''}>
      <h1>{title}</h1>
      {badge}
      {page && (
        <span className="relative inline-flex">
          <button type="button" className="help-tip-btn" aria-label="这页帮你做什么（打开帮助）" aria-haspopup="dialog" aria-describedby={hover ? tipId : undefined}
            data-page-help={page}
            onMouseEnter={() => show(HOVER_DELAY_MS)} onMouseLeave={hide} onFocus={() => show(0)} onBlur={hide}
            onClick={() => { hide(); setDrawer(true) }}>
            <Info size={14} aria-hidden="true" />
          </button>
          {hover && (
            <span role="tooltip" id={tipId} className="mt-tip mt-page-header-tip">
              {line ?? '正在加载…'}<span className="mt-tip-meta">点击打开帮助</span>
            </span>
          )}
        </span>
      )}
      {actions && <div className="mt-page-header-actions">{actions}</div>}
      {drawer && page && <HelpDrawer page={page} onClose={() => setDrawer(false)} />}
    </header>
  )
}

export default PageHeader
