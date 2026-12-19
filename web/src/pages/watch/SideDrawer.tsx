// v5 W3：看盘页右侧抽屉（方案 6.2：个股、ETF 的“个股诊断”统一成右侧抽屉）。外观沿用 W1 帮助抽屉的 .mt-drawer 样式，
// 宽度在 watch.css 里放宽到 560px；基于原生 <dialog>：Esc / 点遮罩 / 关闭按钮都回调 onClose，Tab 在抽屉内循环，关闭后焦点还给触发元素。
import { useEffect, useId, useRef, type KeyboardEvent, type ReactNode } from 'react'
import { X } from 'lucide-react'
import { useToastHost } from '../../ui/Feedback'
import { FOCUSABLE_SELECTOR, cancelHandler, isBackdropEvent, openModal, trapFocusTarget } from '../../ui/modalModel'

export function SideDrawer({ title, icon, children, onClose, className = '' }: { title: ReactNode; icon?: ReactNode; children: ReactNode; onClose: () => void; className?: string }) {
  const dialogRef = useRef<HTMLDialogElement>(null)
  const mounted = useRef(false)
  const titleId = useId()
  const registerToastHost = useToastHost()

  useEffect(() => {
    const dialog = dialogRef.current
    if (!dialog) return
    mounted.current = true
    const cleanup = openModal(dialog, document.activeElement)
    const unregister = registerToastHost(dialog)
    return () => {
      mounted.current = false
      unregister()
      cleanup()
    }
  }, [registerToastHost])

  const onKeyDown = (event: KeyboardEvent<HTMLDialogElement>) => {
    if (event.key !== 'Tab') return
    const items = Array.from(event.currentTarget.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR)).filter((el) => el.getClientRects().length > 0)
    const target = trapFocusTarget(items, document.activeElement, event.shiftKey)
    if (!target) return
    event.preventDefault()
    target.focus()
  }

  return (
    <dialog ref={dialogRef} className={`mt-drawer ${className}`.trim()} aria-modal="true" aria-labelledby={titleId}
      onCancel={cancelHandler(onClose)}
      onClose={(event) => { if (mounted.current && !event.currentTarget.open) onClose() }}
      onMouseDown={(event) => { if (isBackdropEvent(event)) onClose() }}
      onKeyDown={onKeyDown}>
      <div className="mt-drawer-panel">
        <header className="mt-drawer-head">
          {icon}
          <h2 id={titleId}>{title}</h2>
          <button type="button" className="mt-drawer-close" aria-label="关闭" onClick={onClose}><X size={16} aria-hidden="true" /></button>
        </header>
        <div className="mt-drawer-body">{children}</div>
      </div>
    </dialog>
  )
}
