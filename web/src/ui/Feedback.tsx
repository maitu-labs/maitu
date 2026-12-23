import { createContext, useCallback, useContext, useEffect, useRef, useState, type CSSProperties, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { AlertTriangle, CheckCircle2, Info, X, XCircle } from 'lucide-react'
import { toastTop, TOAST_TOP_PX } from './feedbackPlacement'

export type ToastKind = 'success' | 'error' | 'warn' | 'info'

/** v4 P3：toast 可带一个动作按钮（例如设置即时生效后的“撤销”）与自定义停留时长。 */
export type ToastOptions = {
  action?: { label: string; onClick: () => void }
  durationMs?: number
}

type ToastItem = {
  id: number
  kind: ToastKind
  message: string
  action?: ToastOptions['action']
}

export type ConfirmOptions = {
  title?: string
  message: string
  confirmText?: string
  cancelText?: string
  danger?: boolean
}

type ToastApi = {
  show: (kind: ToastKind, message: string, options?: ToastOptions) => void
  success: (message: string, options?: ToastOptions) => void
  error: (message: string, options?: ToastOptions) => void
  warn: (message: string, options?: ToastOptions) => void
  info: (message: string, options?: ToastOptions) => void
}

type ConfirmFn = (opts: string | ConfirmOptions) => Promise<boolean>
type ConfirmRequest = ConfirmOptions & { resolve: (value: boolean) => void }

type FeedbackCtx = {
  toast: ToastApi
  confirm: ConfirmFn
}

const noopToast: ToastApi = {
  show: () => {},
  success: () => {},
  error: () => {},
  warn: () => {},
  info: () => {},
}

const Ctx = createContext<FeedbackCtx>({
  toast: noopToast,
  confirm: () => Promise.resolve(false),
})

// WP-10：模态 <dialog> 在浏览器顶层渲染，并让页面其余部分 inert（读屏也读不到）。
// 打开中的模态弹窗把自己登记为 toast 宿主，toast 堆叠就 portal 进最上层的弹窗里，既不被遮罩压住，也仍可读、可关。
export type RegisterToastHost = (host: HTMLElement) => () => void
const ToastHostCtx = createContext<RegisterToastHost>(() => () => {})

/** 供模态弹窗在打开期间登记为 toast 宿主；返回注销函数。没有 FeedbackProvider 时为空操作。 */
export function useToastHost(): RegisterToastHost {
  return useContext(ToastHostCtx)
}

export function FeedbackProvider({ children }: { children: ReactNode }) {
  const [toasts, setToasts] = useState<ToastItem[]>([])
  const [hosts, setHosts] = useState<HTMLElement[]>([])
  const registerHost = useCallback<RegisterToastHost>((host) => {
    setHosts((current) => [...current.filter((item) => item !== host), host])
    return () => setHosts((current) => current.filter((item) => item !== host))
  }, [])
  useEffect(() => { showing.current = toasts.length }, [toasts])
  const [dialog, setDialog] = useState<ConfirmRequest | null>(null)
  const pending = useRef<ConfirmRequest | null>(null)
  const nextId = useRef(1)
  const showing = useRef(0) // 正显示几条轻提示
  const [top, setTop] = useState(TOAST_TOP_PX)
  const dialogRef = useRef<HTMLDialogElement>(null)
  const cancelBtnRef = useRef<HTMLButtonElement>(null)
  const confirmBtnRef = useRef<HTMLButtonElement>(null)

  const dismiss = useCallback((id: number) => {
    setToasts((cur) => cur.filter((t) => t.id !== id))
  }, [])

  const show = useCallback(
    (kind: ToastKind, message: string, options?: ToastOptions) => {
      if (!message) return
      const id = nextId.current++
      // 首页有待修复横幅时挪到它下面，不盖住“修复全部”“详情”。只在一条都没显示时量：已经显示的不能在点击过程中移动。
      if (showing.current === 0) setTop(toastTop(document.querySelector('.mt-data-banner')?.getBoundingClientRect()))
      setToasts((cur) => [...cur.slice(-3), { id, kind, message, action: options?.action }])
      window.setTimeout(() => dismiss(id), options?.durationMs ?? (kind === 'error' ? 5200 : 3400))
    },
    [dismiss],
  )

  const toast = useRef<ToastApi>({
    show,
    success: (m, o) => show('success', m, o),
    error: (m, o) => show('error', m, o),
    warn: (m, o) => show('warn', m, o),
    info: (m, o) => show('info', m, o),
  })
  toast.current.show = show
  toast.current.success = (m, o) => show('success', m, o)
  toast.current.error = (m, o) => show('error', m, o)
  toast.current.warn = (m, o) => show('warn', m, o)
  toast.current.info = (m, o) => show('info', m, o)

  const confirm = useCallback<ConfirmFn>((opts) => {
    const cfg: ConfirmOptions = typeof opts === 'string' ? { message: opts } : opts
    return new Promise<boolean>((resolve) => {
      const previous = pending.current
      const request = { ...cfg, resolve }
      pending.current = request
      setDialog(request)
      previous?.resolve(false)
    })
  }, [])

  const closeDialog = useCallback(
    (ok: boolean) => {
      const request = pending.current
      pending.current = null
      if (dialogRef.current?.open) dialogRef.current.close()
      setDialog(null)
      request?.resolve(ok)
    },
    [],
  )

  useEffect(() => {
    const element = dialogRef.current
    if (!dialog || !element) return
    if (!element.open) element.showModal()
    const initial = dialog.danger ? cancelBtnRef : confirmBtnRef
    initial.current?.focus()
    return registerHost(element)
  }, [dialog, registerHost])

  useEffect(() => () => {
    pending.current?.resolve(false)
    pending.current = null
  }, [])

  return (
    <Ctx.Provider value={{ toast: toast.current, confirm }}>
     <ToastHostCtx.Provider value={registerHost}>
      {children}

      {/* 右上角 Toast 轻提示堆叠；有模态弹窗打开时渲染进最上层弹窗（见 useToastHost）；消息中心打开时让到它左边（ui/shell.css） */}
      {portalInto(hosts.at(-1), <div
        className="mt-toast-stack pointer-events-none fixed top-(--toast-top) right-4 left-4 z-[60] flex flex-col gap-2 sm:left-auto sm:w-96 sm:max-w-sm"
        style={{ '--toast-top': `${top}px` } as CSSProperties}
        aria-live="polite"
        aria-relevant="additions"
      >
        {toasts.map((t) => {
          const meta = {
            success: { Icon: CheckCircle2, cls: 'border-[color-mix(in_srgb,var(--ok)_35%,var(--line))] text-[var(--ok)]' },
            error: { Icon: XCircle, cls: 'border-[color-mix(in_srgb,var(--bad)_35%,var(--line))] text-[var(--bad)]' },
            warn: { Icon: AlertTriangle, cls: 'border-[color-mix(in_srgb,var(--warn)_35%,var(--line))] text-[var(--warn)]' },
            info: { Icon: Info, cls: 'border-[color-mix(in_srgb,var(--accent)_35%,var(--line))] text-[var(--accent)]' },
          }[t.kind]
          const Icon = meta.Icon
          return (
            <div
              key={t.id}
              role={t.kind === 'error' ? 'alert' : 'status'}
              className={`pointer-events-auto flex items-start gap-2.5 rounded-xl border bg-[var(--panel)]/95 px-3.5 py-2.5 text-xs shadow-[var(--shadow-md)] backdrop-blur-md ${meta.cls}`}
            >
              <Icon className="mt-0.5 h-4 w-4 shrink-0" />
              <span className="min-w-0 flex-1 leading-relaxed text-[var(--ink)]">{t.message}</span>
              {t.action && (
                <button
                  type="button"
                  onClick={() => { const action = t.action; dismiss(t.id); action?.onClick() }}
                  className="shrink-0 rounded px-1.5 py-0.5 text-xs font-semibold text-[var(--ink)] underline underline-offset-2 hover:bg-[var(--panel-2)]"
                >
                  {t.action.label}
                </button>
              )}
              <button
                type="button"
                onClick={() => dismiss(t.id)}
                className="shrink-0 rounded p-0.5 text-[var(--ink-3)] hover:text-[var(--ink)]"
                aria-label="关闭提示"
              >
                <X className="h-3.5 w-3.5" />
              </button>
            </div>
          )
        })}
      </div>)}

      {/* 居中模态确认框 */}
      {dialog && (
        <dialog
          ref={dialogRef}
          className="m-auto w-[calc(100%_-_2rem)] max-w-md overflow-hidden rounded-2xl border border-[var(--line-strong)] bg-[var(--panel)] text-[var(--ink)] shadow-[var(--shadow-md)] backdrop:bg-black/55"
          onClick={(e) => { if (e.target === e.currentTarget) closeDialog(false) }}
          onCancel={(e) => { e.preventDefault(); closeDialog(false) }}
          onKeyDown={(e) => {
            if (e.key !== 'Tab') return
            const last = e.shiftKey ? cancelBtnRef.current : confirmBtnRef.current
            const first = e.shiftKey ? confirmBtnRef.current : cancelBtnRef.current
            if (document.activeElement === last && first) { e.preventDefault(); first.focus() }
          }}
          role="alertdialog"
          aria-modal="true"
          aria-labelledby="mt-confirm-title"
          aria-describedby="mt-confirm-desc"
        >
          <div>
            <div className="flex items-start gap-3 px-5 pt-5 pb-4">
              <span
                className={`mt-0.5 flex h-9 w-9 shrink-0 items-center justify-center rounded-xl ${
                  dialog.danger
                    ? 'bg-[color-mix(in_srgb,var(--bad)_14%,transparent)] text-[var(--bad)]'
                    : 'bg-[color-mix(in_srgb,var(--accent)_14%,transparent)] text-[var(--accent)]'
                }`}
              >
                <AlertTriangle className="h-4.5 w-4.5" />
              </span>
              <div className="min-w-0 flex-1">
                <h2 id="mt-confirm-title" className="m-0 text-sm font-semibold text-[var(--ink)]">
                  {dialog.title || (dialog.danger ? '高风险操作确认' : '请确认操作')}
                </h2>
                <p id="mt-confirm-desc" className="mt-1.5 mb-0 whitespace-pre-line text-xs leading-relaxed text-[var(--ink-2)]">
                  {dialog.message}
                </p>
              </div>
            </div>
            <div className="flex items-center justify-end gap-2 border-t border-[var(--line)] bg-[var(--bg-subtle)] px-5 py-3">
              <button ref={cancelBtnRef} type="button" className="btn" onClick={() => closeDialog(false)}>
                {dialog.cancelText || '取消'}
              </button>
              <button
                ref={confirmBtnRef}
                type="button"
                className={
                  dialog.danger
                    ? 'btn border-[var(--bad)] bg-[var(--bad)] text-white hover:opacity-90'
                    : 'btn btn-primary'
                }
                onClick={() => closeDialog(true)}
              >
                {dialog.confirmText || '确认'}
              </button>
            </div>
          </div>
        </dialog>
      )}
     </ToastHostCtx.Provider>
    </Ctx.Provider>
  )
}

function portalInto(host: HTMLElement | undefined, node: ReactNode) {
  return host ? createPortal(node, host) : node
}

export function useToast() {
  return useContext(Ctx).toast
}

export function useConfirm() {
  return useContext(Ctx).confirm
}
