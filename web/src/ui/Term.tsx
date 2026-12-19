import { lazy, Suspense, useEffect, useId, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { glossary, LABEL_TERMS, termLabel, type GlossaryKey } from '../glossary'
import { aiPageContext } from '../aiChat'
import { placePopover } from './controlsModel'
import { termExampleSubject } from './termExampleModel'
import { cx } from './stateViewsModel'

// v4 P13：能用当前股票举例的术语，悬停浮层里多一个“用当前这只举个例子”（解读卡懒加载）。
const TermExample = lazy(() => import('./TermExample'))

/** v5 方案 4.5 L1：悬停 120ms 出现（键盘聚焦立即出现），移开或 Esc 关闭。 */
export const HOVER_DELAY_MS = 120

const UNDERLINE = 'cursor-help underline decoration-dotted decoration-[var(--ink-3)] underline-offset-2'

/**
 * L1 悬停提示（v5 方案 4.5）：行内淡虚线下划线 + 提示框（宽 ≤240px）。悬停 120ms 出现，键盘聚焦同样触发，Esc 关闭。
 * 提示框挂在 body（或所在的打开的弹窗）上，fixed 定位并夹在视口内；关着时用 hidden 文本给读屏软件（aria-describedby）。
 * 服务端渲染与 node 测试里只输出锚点和 hidden 文本，不碰 document / location。
 */
export function HoverTip({ tip, children, className, focusable = true, tipId: externalTipId, ...rest }: {
  tip: ReactNode
  children: ReactNode
  className?: string
  /**
   * v5 W11：包住的内容自己就能聚焦（例如表头的排序按钮）时传 false：外层不再多一个 Tab 停靠点，
   * 里面的元素获得焦点时照样弹出（focus 事件会冒泡到这里），并由里面的元素用 aria-describedby={tipId} 指向提示。
   */
  focusable?: boolean
  /** 提示框的 id（focusable=false 时由调用方挂到里面可聚焦的元素上）；不传时自动生成。 */
  tipId?: string
  'data-evidence'?: string
  'data-term'?: string
  'data-flag'?: string
}) {
  const [open, setOpen] = useState(false)
  const [pos, setPos] = useState<{ top: number; left: number } | null>(null)
  const [host, setHost] = useState<HTMLElement | null>(null)
  const anchor = useRef<HTMLSpanElement>(null)
  const pop = useRef<HTMLSpanElement>(null)
  const timer = useRef(0)
  const ownTipId = useId()
  const tipId = externalTipId ?? ownTipId

  const show = (delay: number) => {
    window.clearTimeout(timer.current)
    timer.current = window.setTimeout(() => {
      setHost(anchor.current?.closest<HTMLElement>('dialog[open]') ?? null)
      setPos(null)
      setOpen(true)
    }, delay)
  }
  const hide = () => { window.clearTimeout(timer.current); setOpen(false); setPos(null) }
  useEffect(() => () => window.clearTimeout(timer.current), [])

  useLayoutEffect(() => {
    if (!open) return
    const place = () => {
      const rect = anchor.current?.getBoundingClientRect()
      const el = pop.current
      if (!rect || !el) return
      const at = placePopover(rect, { width: el.offsetWidth, height: el.offsetHeight }, { width: window.innerWidth, height: window.innerHeight }, 6, 8)
      setPos({ top: at.top, left: at.left })
    }
    place()
    window.addEventListener('resize', place)
    window.addEventListener('scroll', place, true)
    return () => { window.removeEventListener('resize', place); window.removeEventListener('scroll', place, true) }
  }, [open])

  return (
    <span ref={anchor} tabIndex={focusable ? 0 : undefined} aria-describedby={focusable ? tipId : undefined} className={cx(UNDERLINE, className)}
      data-evidence={rest['data-evidence']} data-term={rest['data-term']} data-flag={rest['data-flag']}
      onMouseEnter={() => show(HOVER_DELAY_MS)} onMouseLeave={hide} onFocus={() => show(0)} onBlur={hide}
      onKeyDown={(event) => { if (event.key === 'Escape' && open) { event.stopPropagation(); hide() } }}>
      {children}
      {open && typeof document !== 'undefined'
        ? createPortal(
          <span ref={pop} role="tooltip" id={tipId} className="mt-tip"
            style={{ top: pos?.top ?? -9999, left: pos?.left ?? -9999, visibility: pos ? 'visible' : 'hidden' }}>
            {tip}
          </span>,
          host ?? document.body,
        )
        : <span role="tooltip" id={tipId} hidden>{tip}</span>}
    </span>
  )
}

/** 出处提示的内容：名称 / 原值 / 时间 · 来源（接替 F 角标，v5 D2a）。 */
export function SourceTip({ label, value, asOf, source }: { label?: ReactNode; value?: ReactNode; asOf?: string; source?: string }) {
  const meta = [asOf, source].filter(Boolean).join(' · ')
  return (
    <>
      {label && <span className="mt-tip-label">{label}</span>}
      {value != null && value !== '' && <span className="mt-tip-value mono">{value}</span>}
      {meta && <span className="mt-tip-meta">{meta}</span>}
    </>
  )
}

export type GlossaryTermProps = { k: GlossaryKey; kind?: 'term'; children: ReactNode }
export type SourceTermProps = {
  /** v5：出处模式，悬停显示“来源 · 原值 · 时间”，接替正文里的 F 角标。 */
  kind: 'source'
  /** 这个数字是什么（例如“沪深成交额”）。 */
  label?: ReactNode
  /** 原值（例如“1.71 万亿元”）。 */
  value?: ReactNode
  asOf?: string
  source?: string
  children: ReactNode
}

/**
 * 带白话解释的术语（L1）：虚线下划线，悬停 120ms（或键盘聚焦）显示解释。
 * kind="source" 时显示单个数字的出处（来源 · 原值 · 时间），供 EvidenceText 与页面上的单个数字用。
 */
export function Term(props: GlossaryTermProps | SourceTermProps) {
  if (props.kind === 'source') {
    const { label, value, asOf, source, children } = props
    return <HoverTip tip={<SourceTip label={label} value={value} asOf={asOf} source={source} />}>{children}</HoverTip>
  }
  return <GlossaryTerm k={props.k}>{props.children}</GlossaryTerm>
}

function GlossaryTerm({ k, children }: { k: GlossaryKey; children: ReactNode }) {
  const text = glossary(k)
  const subject = termExampleSubject(k, aiPageContext(typeof location === 'undefined' ? '' : location.hash))
  if (subject) return <ExampleTerm k={k} text={text} subject={subject}>{children}</ExampleTerm>
  return <HoverTip tip={text} data-term={k}>{children}</HoverTip>
}

/**
 * 当前页面有一只股票时的术语：悬停或聚焦打开浮层（白话解释 + “用当前这只举个例子”），移开或 Esc 关闭。
 * 浮层挂在 body 上（表头的 overflow 不会裁掉它），位置跟着术语走。
 */
function ExampleTerm({ k, text, subject, children }: { k: GlossaryKey; text: string; subject: string; children: ReactNode }) {
  const [open, setOpen] = useState(false)
  const [example, setExample] = useState(false)
  const [pos, setPos] = useState<{ top: number; left: number } | null>(null)
  const anchor = useRef<HTMLSpanElement>(null)
  const pop = useRef<HTMLDivElement>(null)
  const timer = useRef(0)
  const popId = useId()
  const label = termLabel(k)
  const code = subject.split(':')[1]

  const show = () => { window.clearTimeout(timer.current); timer.current = window.setTimeout(() => setOpen(true), HOVER_DELAY_MS) }
  const hide = () => { window.clearTimeout(timer.current); timer.current = window.setTimeout(() => { setOpen(false); setExample(false) }, 250) }
  useEffect(() => () => window.clearTimeout(timer.current), [])

  useLayoutEffect(() => {
    if (!open) return
    const place = () => {
      const rect = anchor.current?.getBoundingClientRect()
      const el = pop.current
      if (!rect || !el) return
      const at = placePopover(rect, { width: el.offsetWidth, height: el.offsetHeight }, { width: window.innerWidth, height: window.innerHeight })
      setPos({ top: at.top, left: at.left })
    }
    place()
    window.addEventListener('resize', place)
    window.addEventListener('scroll', place, true)
    return () => { window.removeEventListener('resize', place); window.removeEventListener('scroll', place, true) }
  }, [open, example])

  useEffect(() => {
    if (!open) return
    const onKey = (event: KeyboardEvent) => {
      if (event.key !== 'Escape') return
      event.preventDefault()
      setOpen(false)
      setExample(false)
      anchor.current?.focus()
    }
    const onPointer = (event: PointerEvent) => {
      const target = event.target as Node | null
      if (!target || anchor.current?.contains(target) || pop.current?.contains(target)) return
      // 解读卡里 ⓘ 的说明浮层也挂在 body 上，点它不算点外面。
      if (target instanceof Element && target.closest('.help-pop')) return
      setOpen(false)
      setExample(false)
    }
    document.addEventListener('keydown', onKey)
    document.addEventListener('pointerdown', onPointer)
    return () => { document.removeEventListener('keydown', onKey); document.removeEventListener('pointerdown', onPointer) }
  }, [open])

  return (
    <>
      <span ref={anchor} tabIndex={0} aria-describedby={open ? popId : undefined} aria-label={`${typeof children === 'string' ? children : label}：${text}`}
        onMouseEnter={show} onMouseLeave={hide} onFocus={() => setOpen(true)} onClick={() => setOpen(true)}
        className={UNDERLINE} data-term={k}>
        {children}
      </span>
      {open && typeof document !== 'undefined' && createPortal(
        <div ref={pop} id={popId} role="tooltip" className="help-pop" onMouseEnter={show} onMouseLeave={hide}
          style={{ top: pos?.top ?? -9999, left: pos?.left ?? -9999, visibility: pos ? 'visible' : 'hidden' }}>
          <div className="help-card">
            <div className="help-card-head"><h4>{label}</h4></div>
            <p className="m-0">{text}</p>
            {!example && (
              <button type="button" className="btn mt-2 h-7 px-2.5 text-xs" onClick={() => setExample(true)}>
                用当前这只举个例子（{code}）
              </button>
            )}
          </div>
          {example && (
            <Suspense fallback={<p className="help-card m-0">正在读取 {code} 的数据…</p>}>
              <TermExample subject={subject} label={label} />
            </Suspense>
          )}
        </div>,
        anchor.current?.closest<HTMLElement>('dialog[open]') ?? document.body,
      )}
    </>
  )
}

/** 已有的指标标签：有对应术语时带解释，否则原样输出。 */
export function TermLabel({ label }: { label: string }) {
  const k = LABEL_TERMS[label]
  return k ? <Term k={k}>{label}</Term> : <>{label}</>
}
