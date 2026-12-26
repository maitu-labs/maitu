import { useEffect, useId, useRef, useState, type ReactNode } from 'react'
import { hashHref } from '../../../ui/stateViewsModel'

export type MenuItem = {
  key: string
  label: ReactNode
  /** 站内链接（#/…）；和 onSelect 二选一。 */
  href?: string
  onSelect?: () => void
  danger?: boolean
  disabled?: boolean
  title?: string
  /** 和上一项之间画一条分隔线（第一项不画）。 */
  divided?: boolean
  /** 写进 data-action，评审脚本按它点（方案 7.1 的 V4、V9）。 */
  action?: string
}

/**
 * v6-W6：策略库与编辑页共用的小下拉菜单（卡片和编辑页的“⋯”、“+ 新建 ▾”）。
 * 点按钮开关；点外面、按 Esc 或选中一项后收起。没有可选项时不渲染。
 */
export function Menu({ label, items, title, className = 'btn btn-ghost h-8 px-2', align = 'right', buttonAttrs }: {
  label: ReactNode
  items: MenuItem[]
  title?: string
  className?: string
  align?: 'left' | 'right'
  buttonAttrs?: Record<string, string>
}) {
  const [open, setOpen] = useState(false)
  const box = useRef<HTMLDivElement>(null)
  const id = useId()
  useEffect(() => {
    if (!open) return
    const onDown = (e: MouseEvent) => { if (box.current && !box.current.contains(e.target as Node)) setOpen(false) }
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') setOpen(false) }
    document.addEventListener('mousedown', onDown)
    document.addEventListener('keydown', onKey)
    return () => { document.removeEventListener('mousedown', onDown); document.removeEventListener('keydown', onKey) }
  }, [open])
  if (!items.length) return null
  return (
    <div ref={box} className="strat-menu">
      <button type="button" className={className} aria-haspopup="menu" aria-expanded={open} aria-controls={open ? id : undefined} title={title}
        onClick={() => setOpen((v) => !v)} {...buttonAttrs}>
        {label}
      </button>
      {open && (
        <ul id={id} role="menu" className={`strat-menu-list ${align === 'left' ? 'left-0' : 'right-0'}`}>
          {items.map((it) => (
            <li key={it.key} role="none" className={it.divided ? 'is-divided' : undefined}>
              {it.href && !it.disabled
                ? <a role="menuitem" href={hashHref(it.href)} title={it.title} data-action={it.action} className={it.danger ? 'is-danger' : ''} onClick={() => setOpen(false)}>{it.label}</a>
                : <button type="button" role="menuitem" title={it.title} data-action={it.action} disabled={it.disabled} className={it.danger ? 'is-danger' : ''}
                  onClick={() => { setOpen(false); it.onSelect?.() }}>{it.label}</button>}
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}
