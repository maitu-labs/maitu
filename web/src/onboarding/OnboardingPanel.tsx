import { lazy, Suspense, useEffect, useRef, useState, type RefObject } from 'react'
import { hashHref } from '../ui/stateViewsModel'
import { ArrowRight, CheckCircle2, Circle, X } from 'lucide-react'
import { HelpCard } from '../ui/HelpTip'
import { useHelpRegistry } from '../ui/helpLoader'
import { useToast } from '../ui/Feedback'
import { DAILY_ROUTINE, isDone, itemDetail, checklistTitle, onboardingProgress, visibleItems, type OnboardingItem, type OnboardingState } from './onboardingModel'
import { markOnboarding, refreshOnboarding, updateOnboarding } from './useOnboarding'
import { WatchSearch } from './WatchSearch'

const PasteWatchDialog = lazy(() => import('./PasteWatchDialog'))

/**
 * 上手清单面板（v4 P14）：顶栏“上手 n/m”下方的非模态浮层。
 * 上半部分“每天看哪里”：开盘前、盘中、收盘后各看哪一页、怎么帮你买卖；下半部分上手要做的几件事，做了自动打勾。
 */
export default function OnboardingPanel({ state, openPaste, anchor, onClose }: {
  state: OnboardingState
  openPaste: boolean
  anchor: RefObject<HTMLElement | null>
  onClose: () => void
}) {
  const panelRef = useRef<HTMLElement>(null)
  const [paste, setPaste] = useState(openPaste)
  const [positionHelp, setPositionHelp] = useState(false)
  const [registry, failed] = useHelpRegistry(positionHelp)
  const toast = useToast()
  const items = visibleItems()
  const progress = onboardingProgress(state, items)
  const pct = progress.total ? Math.round((progress.done / progress.total) * 100) : 0

  // 打开时重新取一次：刚在别的页面加了自选、设了告警，服务端现算的勾马上出现。
  useEffect(() => { refreshOnboarding() }, [])
  useEffect(() => { setPaste(openPaste) }, [openPaste])
  useEffect(() => { panelRef.current?.focus() }, [])

  useEffect(() => {
    if (paste) return
    const onKey = (event: KeyboardEvent) => { if (event.key === 'Escape' && !event.defaultPrevented) { event.preventDefault(); onClose(); anchor.current?.focus() } }
    const onPointer = (event: PointerEvent) => {
      const target = event.target as Node | null
      if (!target || panelRef.current?.contains(target) || anchor.current?.contains(target)) return
      // 帮助浮层、确认框、命令面板等不算点外面
      if (target instanceof Element && target.closest('[role="dialog"],[role="alertdialog"],dialog,.help-pop')) return
      onClose()
    }
    window.addEventListener('keydown', onKey)
    document.addEventListener('pointerdown', onPointer)
    return () => {
      window.removeEventListener('keydown', onKey)
      document.removeEventListener('pointerdown', onPointer)
    }
  }, [paste, onClose, anchor])

  const showPositionHelp = () => {
    setPositionHelp((open) => !open)
    markOnboarding(['position'])
  }
  const dismiss = () => {
    updateOnboarding({ dismissed: true }).then(
      () => { toast.info('已隐藏上手清单，可从顶栏 ? 重新打开'); onClose() },
      (err: Error) => toast.error(`没有保存成功：${err.message}`),
    )
  }
  const collapse = () => {
    updateOnboarding({ collapsed: !state.collapsed }).catch((err: Error) => toast.error(`没有保存成功：${err.message}`))
  }

  const actions = (item: OnboardingItem, done: boolean) => {
    const go = <a className={`btn ${done ? 'btn-ghost' : 'btn-primary'}`} href={hashHref(item.href)} onClick={onClose}>{item.hrefLabel}<ArrowRight className="h-3 w-3" aria-hidden /></a>
    switch (item.key) {
      case 'watchlist':
        return <><WatchSearch ready={state.facts.searchReady} muted={done} onClose={onClose} />
          <button type="button" className="btn btn-ghost" onClick={() => setPaste(true)}>粘贴代码批量添加</button></>
      case 'screener':
        return state.facts.screenerPending ? <span className="muted text-xs">{state.facts.screenerNote}</span> : go
      case 'position':
        return <>
          <button type="button" className={`btn ${done ? 'btn-ghost' : 'btn-primary'}`} aria-expanded={positionHelp} onClick={showPositionHelp}>{positionHelp ? '收起说明' : '看仓位建议的说明'}</button>
          {go}
        </>
      default:
        return go
    }
  }

  return (
    <aside ref={panelRef} className="onb-panel" aria-label="上手清单" tabIndex={-1}>
      <div className="flex items-start gap-2">
        <div className="min-w-0 flex-1">
          <h2>上手清单 <span className="mono text-[var(--accent)]">{progress.done}/{progress.total}</span></h2>
          <p className="m-0 mt-0.5 text-xs text-[var(--ink-2)]">5 分钟知道每天看哪里、每个功能怎么帮你买卖。做了自动打勾，不用点“完成”。</p>
        </div>
        <button type="button" className="flex h-7 w-7 shrink-0 items-center justify-center rounded-md text-[var(--ink-2)] hover:bg-[var(--panel-2)]" aria-label="关闭上手清单" onClick={onClose}>
          <X className="h-4 w-4" aria-hidden />
        </button>
      </div>
      <span className="onb-bar" aria-hidden><i style={{ width: `${pct}%` }} /></span>

      <section aria-label="每天看哪里">
        <h3>每天看哪里</h3>
        <ol className="onb-routine">
          {DAILY_ROUTINE.map((step) => (
            <li key={step.when}>
              <span className="onb-when">{step.when}</span>
              <strong className="text-[13px]">{step.title}</strong>
              <p>{step.detail} <a href={hashHref(step.href)} onClick={onClose}>{step.linkLabel} →</a></p>
            </li>
          ))}
        </ol>
      </section>

      <section aria-label="上手要做的事">
        <h3>{checklistTitle(items)}</h3>
        <ol className="onb-items">
          {items.map((item) => {
            const done = isDone(state, item.key)
            const detail = itemDetail(item.key, state.facts)
            return (
              <li key={item.key} data-done={done} data-onboarding-item={item.key}>
                {done
                  ? <CheckCircle2 className="onb-check h-4 w-4" aria-label="已完成" />
                  : <Circle className="onb-check h-4 w-4" aria-label="未完成" />}
                <div className="min-w-0">
                  <span className="onb-title font-medium">{item.title}</span>
                  {item.optional && <span className="tag ml-1.5">可选</span>}
                  {detail && <span className="onb-detail">{detail}</span>}
                  <p className="onb-why">{item.why}</p>
                  {item.key === 'position' && positionHelp && (
                    <div className="mt-2">
                      {failed
                        ? <p className="m-0 text-xs text-[var(--ink-2)]">说明没有加载出来，请刷新页面后再试。</p>
                        : registry?.helpFor('position')
                          ? <HelpCard entry={registry.helpFor('position')!} />
                          : <p className="m-0 text-xs text-[var(--ink-2)]">正在加载说明…</p>}
                    </div>
                  )}
                  <div className="onb-actions">{actions(item, done)}</div>
                </div>
              </li>
            )
          })}
        </ol>
      </section>

      <div className="onb-foot">
        <span>{progress.complete ? '都完成了。以后在顶栏 ? 里还能找到这份清单。' : '隐藏后可从顶栏 ? 重新打开。'}</span>
        <span className="flex gap-1.5">
          <button type="button" className="btn btn-ghost h-7 px-2 text-xs" onClick={collapse}>{state.collapsed ? '在首页显示上手条' : '首页不显示上手条'}</button>
          <button type="button" className="btn btn-ghost h-7 px-2 text-xs" onClick={dismiss}>隐藏清单</button>
        </span>
      </div>

      {paste && (
        <Suspense fallback={null}>
          <PasteWatchDialog onClose={() => { setPaste(false); panelRef.current?.focus() }} />
        </Suspense>
      )}
    </aside>
  )
}
