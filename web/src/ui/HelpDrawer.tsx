import { useEffect, useId, useRef, type KeyboardEvent, type ReactNode } from 'react'
import { CircleHelp, X } from 'lucide-react'
import type { HelpEntry, PageHelpEntry, Shortcut } from '../help/registry'
import { useToastHost } from './Feedback'
import { HelpCard } from './HelpTip'
import { useHelpRegistry } from './helpLoader'
import { FOCUSABLE_SELECTOR, cancelHandler, isBackdropEvent, openModal, trapFocusTarget } from './modalModel'

// v5 L3 帮助抽屉（方案 4.5、D2d）：右侧滑出、宽 420px，放页面级“这页怎么用”、复杂规则、快捷键表与上手清单。
// 从页面标题的 ⓘ（PageHeader）、旧的“这页怎么用”按钮（PageHelp）、? 键（HelpCenter）打开；不常驻。
// 基于原生 <dialog>：Esc / 点遮罩 / 关闭按钮都回调 onClose，Tab 在抽屉内循环，关闭后焦点还给触发元素。

/** 快捷键列表：每行“说明 …… 按键”。 */
export function ShortcutList({ items }: { items: Shortcut[] }) {
  return (
    <ul className="shortcut-list">
      {items.map((item) => (
        <li key={item.keys.join('+') + item.desc}>
          <span>{item.desc}</span>
          <span className="shortcut-keys">{item.keys.map((key) => <kbd key={key} className="kbd">{key}</kbd>)}</span>
        </li>
      ))}
    </ul>
  )
}

/** “这页怎么用”的正文：怎么用（步骤）· 这页的每一块（帮助卡片）· 这一页的快捷键。 */
export function PageHelpContent({ page, blocks }: { page: PageHelpEntry; blocks: { key: string; entry: HelpEntry }[] }) {
  return (
    <div className="page-help">
      <h3 className="mt-0">怎么用</h3>
      <ol>{page.steps.map((step) => <li key={step}>{step}</li>)}</ol>
      {blocks.length > 0 && <>
        <h3>这页的每一块</h3>
        {blocks.map(({ key, entry }) => <HelpCard key={key} entry={entry} />)}
      </>}
      {page.shortcuts && page.shortcuts.length > 0 && <>
        <h3>这一页的快捷键</h3>
        <ShortcutList items={page.shortcuts} />
      </>}
    </div>
  )
}

/** 一页的帮助（第一次打开时加载注册表）：一句话 + 怎么用 + 每一块 + 快捷键。 */
export function PageHelpBody({ page }: { page: string }) {
  const [registry, failed] = useHelpRegistry(true)
  if (failed) return <p className="m-0 text-sm text-[var(--ink-2)]">帮助内容没有加载出来，请刷新页面后再试。</p>
  if (!registry) return <p className="m-0 text-sm text-[var(--ink-2)]" role="status">正在加载说明…</p>
  const entry = registry.pageHelpFor(page)
  if (!entry) return <p className="m-0 text-sm text-[var(--ink-2)]">这一页暂时还没有说明。按 ? 可以查看通用快捷键。</p>
  const blocks = entry.blocks.flatMap((key) => { const item = registry.helpFor(key); return item ? [{ key, entry: item }] : [] })
  return (
    <>
      <p className="mt-0 mb-3 text-[13px] text-[var(--ink-2)]">{entry.summary}</p>
      <PageHelpContent page={entry} blocks={blocks} />
    </>
  )
}

export type HelpDrawerProps = {
  /** 页面键（navigationModel 的 PAGE_META.path）；不传 children 时显示这一页的帮助。 */
  page?: string
  /** 抽屉标题；不传时用“这页怎么用”。 */
  title?: ReactNode
  /** 自定义正文（例如帮助中心：新功能、上手清单、全部快捷键）。 */
  children?: ReactNode
  onClose: () => void
}

/**
 * L3 帮助抽屉。调用方按条件渲染（和 Modal 一样，不需要 open 属性）：
 * `{open && <HelpDrawer page="overview" onClose={() => setOpen(false)} />}`
 */
export function HelpDrawer({ page, title = '这页怎么用', children, onClose }: HelpDrawerProps) {
  return <Drawer title={title} helpPage={page ?? ''} onClose={onClose} closeLabel="关闭帮助">
    {children ?? (page ? <PageHelpBody page={page} /> : null)}
  </Drawer>
}

export function Drawer({ title, children, helpPage, onClose, closeLabel }: {
  title: ReactNode; children: ReactNode; helpPage?: string; onClose: () => void; closeLabel: string
}) {
  const dialogRef = useRef<HTMLDialogElement>(null)
  const mounted = useRef(false)
  const titleId = useId()
  const registerToastHost = useToastHost()

  useEffect(() => {
    const dialog = dialogRef.current
    if (!dialog) return
    mounted.current = true
    const cleanup = openModal(dialog, document.activeElement)
    const unregisterToastHost = registerToastHost(dialog)
    return () => {
      mounted.current = false
      unregisterToastHost()
      cleanup()
    }
  }, [registerToastHost])

  const onKeyDown = (event: KeyboardEvent<HTMLDialogElement>) => {
    if (event.key !== 'Tab') return
    const items = Array.from(event.currentTarget.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR)).filter((element) => element.getClientRects().length > 0)
    const target = trapFocusTarget(items, document.activeElement, event.shiftKey)
    if (!target) return
    event.preventDefault()
    target.focus()
  }

  return (
    <dialog ref={dialogRef} className="mt-drawer" aria-modal="true" aria-labelledby={titleId} data-help-drawer={helpPage}
      onCancel={cancelHandler(onClose)}
      onClose={(event) => { if (mounted.current && !event.currentTarget.open) onClose() }}
      onMouseDown={(event) => { if (isBackdropEvent(event)) onClose() }}
      onKeyDown={onKeyDown}>
      <div className="mt-drawer-panel">
        <header className="mt-drawer-head">
          {helpPage !== undefined && <CircleHelp size={16} aria-hidden="true" className="shrink-0 text-[var(--ink-3)]" />}
          <h2 id={titleId}>{title}</h2>
          <button type="button" className="mt-drawer-close" aria-label={closeLabel} onClick={onClose}><X size={16} aria-hidden="true" /></button>
        </header>
        <div className="mt-drawer-body">{children}</div>
      </div>
    </dialog>
  )
}
