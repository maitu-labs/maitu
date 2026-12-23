import { useCallback, useEffect, useRef, useState, type CSSProperties, type KeyboardEvent, type MouseEvent, type PointerEvent, type ReactNode } from 'react'
import { ChevronsLeft, ChevronsRight, Maximize2, Minimize2, Pin } from 'lucide-react'
import { readStorage, writeStorage } from '../safeStorage'
import {
  BOTTOM_DEFAULT, BOTTOM_EXPANDED, BOTTOM_MAX, BOTTOM_MIN, LEFT_WIDTH, RIGHT_WIDTH, bottomKeyHeight, bottomMax, bottomStorageKey, clampBottom, dragBottom, isBottomExpanded,
  parseStoredBottom, parseStoredCollapsed, rightStorageKey, switchesSecurity, toggleBottom,
} from './terminalModel'
import { cx } from './stateViewsModel'

export type TerminalLayoutProps = {
  /** 左栏 240px：标的列表（通常是 MarketList）。 */
  left?: ReactNode
  /** 中间：报价头 + 图表。 */
  main: ReactNode
  /** 右栏 268px：盘口、逐笔、实况卡片。 */
  right?: ReactNode
  /** 下方面板的内容（资料标签页的正文）。不传时没有下方面板。 */
  bottom?: ReactNode
  /** 下方面板的标签栏（和“展开 / 收起”按钮在同一行）。 */
  bottomBar?: ReactNode
  /** 存储高度与右栏折叠状态用的键（每个看盘页各记各的，例如 watch、us、crypto）。 */
  storageKey?: string
  leftLabel?: string
  rightLabel?: string
  bottomLabel?: string
  className?: string
  style?: CSSProperties
  /** 中间主区的最小高度（展开下方面板时不再往上挤）；主区里报价头、周期栏较高的页面给大一些，保证主图可读。 */
  mainMin?: number
}

/**
 * v5 三栏看盘骨架（方案 4.6、5.5）：左 240 / 中 1fr / 右 268，外边距 8px，栏之间 1px 分割线贴合。
 * - 下方面板默认 216px，可拖动分隔条调整高度；“展开 / 收起”或双击、回车在 216 ↔ 440 之间切换；高度记在 localStorage。
 * - 分隔条支持键盘：↑↓ 调整（Shift 一次 40px），Home / End 最矮 / 最高，Enter 切换。
 * - 窗口不宽于 1366px（1280 档）时右栏可以折叠成右侧的一条窄轨，点开以抽屉形式盖在主图上（Esc 或点外面收起）。
 * - 窄屏（<1024px）上下排、整页滚动，顺序是主图、列表、资料、右栏；在列表或右栏里换了标的，页面滚回报价头。
 * 只负责布局；数据、标签页与快捷键由页面自己管。样式在 ui/terminal.css（经 styles.css 引入）。
 */
export function TerminalLayout({ left, main, right, bottom, bottomBar, storageKey = 'default', leftLabel = '标的列表', rightLabel = '盘口与实况', bottomLabel = '资料', className, style, mainMin }: TerminalLayoutProps) {
  // pref 是主人设的高度（存 localStorage）；实际高度再按容器可用的上限夹一下，窗口拉高后自动回到 pref。
  const [pref, setPref] = useState(() => parseStoredBottom(readStorage(bottomStorageKey(storageKey))))
  const [maxH, setMaxH] = useState(BOTTOM_MAX)
  const height = clampBottom(pref, maxH)
  const [collapsed, setCollapsed] = useState(() => parseStoredCollapsed(readStorage(rightStorageKey(storageKey))))
  const [peek, setPeek] = useState(false)
  const centerRef = useRef<HTMLDivElement>(null)
  const rightRef = useRef<HTMLElement>(null)
  const drag = useRef<{ startY: number; startHeight: number; max: number } | null>(null)
  const heightRef = useRef(height)
  heightRef.current = height

  const maxHeight = useCallback(() => bottomMax(centerRef.current?.clientHeight ?? 0, mainMin), [mainMin])
  const commit = useCallback((next: number) => {
    setPref(next)
    writeStorage(bottomStorageKey(storageKey), String(next))
  }, [storageKey])

  // 跟踪容器可用的上限：窗口变矮时面板跟着变矮，拉高后回到主人设的高度（pref 不变）。
  useEffect(() => {
    const el = centerRef.current
    if (!el || typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(() => setMaxH(maxHeight()))
    observer.observe(el)
    return () => observer.disconnect()
  }, [maxHeight])

  // 抽屉打开时：Esc 或点外面收起。
  useEffect(() => {
    if (!peek) return
    const onKey = (event: globalThis.KeyboardEvent) => { if (event.key === 'Escape') setPeek(false) }
    const onPointer = (event: globalThis.PointerEvent) => {
      const target = event.target as Element | null
      if (rightRef.current?.contains(target) || target?.closest?.('[data-term-rail]')) return
      setPeek(false)
    }
    document.addEventListener('keydown', onKey)
    document.addEventListener('pointerdown', onPointer)
    return () => { document.removeEventListener('keydown', onKey); document.removeEventListener('pointerdown', onPointer) }
  }, [peek])

  const setCollapsedStored = (next: boolean) => {
    setCollapsed(next)
    setPeek(false)
    writeStorage(rightStorageKey(storageKey), next ? '1' : '0')
  }

  const onPointerDown = (event: PointerEvent<HTMLDivElement>) => {
    if (event.button !== 0) return
    event.preventDefault()
    event.currentTarget.setPointerCapture(event.pointerId)
    drag.current = { startY: event.clientY, startHeight: heightRef.current, max: maxHeight() }
  }
  const onPointerMove = (event: PointerEvent<HTMLDivElement>) => {
    const d = drag.current
    if (!d) return
    setPref(dragBottom(d.startHeight, d.startY, event.clientY, d.max))
  }
  const onPointerUp = (event: PointerEvent<HTMLDivElement>) => {
    if (!drag.current) return
    drag.current = null
    if (event.currentTarget.hasPointerCapture(event.pointerId)) event.currentTarget.releasePointerCapture(event.pointerId)
    commit(heightRef.current)
  }
  const onKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    const next = bottomKeyHeight(event.key, event.shiftKey, heightRef.current, maxHeight())
    if (next == null) return
    event.preventDefault()
    commit(next)
  }
  const toggle = () => commit(toggleBottom(heightRef.current, maxHeight()))
  const expanded = isBottomExpanded(height, maxH)
  // 窗口太矮、展开也高不过默认档时按钮不可点（否则点了没反应），提示里写实际能展开到多高。
  const expandTo = clampBottom(BOTTOM_EXPANDED, maxH)
  const canExpand = expandTo > BOTTOM_DEFAULT

  // 窄屏时列表和右栏在图表下面：点了一只标的，把报价头滚回来，否则看不出换了什么。
  const onPick = (event: MouseEvent<HTMLDivElement>) => {
    if (event.ctrlKey || event.metaKey || event.shiftKey || !switchesSecurity(event.target as Element)) return
    if (window.matchMedia('(max-width: 1023px)').matches) event.currentTarget.scrollIntoView({ block: 'start' })
  }

  const vars = { '--term-left': `${LEFT_WIDTH}px`, '--term-right': `${RIGHT_WIDTH}px`, '--term-bottom': `${height}px`, ...style } as CSSProperties
  return (
    <div className={cx('term', !left && 'no-left', !right && 'no-right', !!right && collapsed && 'is-right-collapsed', peek && 'is-right-peek', className)}
      style={vars} data-terminal={storageKey} data-ux-block="terminal">
      <div className="term-grid" onClick={onPick}>
        {left && <aside className="term-left" aria-label={leftLabel}>{left}</aside>}
        <div className="term-center" ref={centerRef}>
          <div className="term-main">{main}</div>
          {bottom && (
            <section className="term-bottom" aria-label={bottomLabel} data-ux-block="terminal-bottom">
              <div className="term-split" role="separator" aria-orientation="horizontal" aria-label={`调整${bottomLabel}面板高度`}
              aria-valuemin={BOTTOM_MIN} aria-valuemax={bottomMax(0)} aria-valuenow={height} tabIndex={0}
              title="拖动调整高度；双击或回车在两档之间切换"
              onPointerDown={onPointerDown} onPointerMove={onPointerMove} onPointerUp={onPointerUp} onPointerCancel={onPointerUp}
              onKeyDown={onKeyDown} onDoubleClick={toggle} />
              <div className="term-bottom-head">
                <div className="term-bottom-bar">{bottomBar}</div>
                <button type="button" className="term-icon-btn" aria-pressed={expanded} onClick={toggle} disabled={!expanded && !canExpand}
                  title={expanded ? `收起到 ${BOTTOM_DEFAULT}px` : canExpand ? `展开到 ${expandTo}px` : '窗口太矮，再展开会把主图压得看不清；可拖动分隔条微调'}>
                  {expanded ? <Minimize2 size={13} aria-hidden="true" /> : <Maximize2 size={13} aria-hidden="true" />}
                  <span>{expanded ? '收起面板' : '展开面板'}</span>
                </button>
              </div>
              <div className="term-bottom-body">{bottom}</div>
            </section>
          )}
        </div>
        {right && <>
          <div className="term-rail" data-term-rail="">
            <button type="button" className="term-icon-btn" aria-expanded={peek} aria-label={`${peek ? '收起' : '打开'}${rightLabel}`} onClick={() => setPeek((v) => !v)}>
              <ChevronsLeft size={14} aria-hidden="true" /><span className="term-rail-label">{rightLabel}</span>
            </button>
          </div>
          <aside className="term-right" ref={rightRef} aria-label={rightLabel}>
            <div className="term-right-tools">
              {collapsed
                ? <button type="button" className="term-icon-btn" onClick={() => setCollapsedStored(false)} title="固定在右侧"><Pin size={13} aria-hidden="true" /><span>固定</span></button>
                : <button type="button" className="term-icon-btn" onClick={() => setCollapsedStored(true)} title="把右栏收成抽屉，给主图让出宽度"><ChevronsRight size={13} aria-hidden="true" /><span>收起右栏</span></button>}
            </div>
            {right}
          </aside>
        </>}
      </div>
    </div>
  )
}
