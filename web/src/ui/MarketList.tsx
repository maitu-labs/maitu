import { useRef, useState, type KeyboardEvent, type ReactNode } from 'react'
import { GripVertical, Search, Star } from 'lucide-react'
import { cleanSecName, secAttr, splitSecPrefix, type SecMarket } from './secNameModel'
import { HoverTip } from './Term'
import { changeDirection, listKeyIndex, pctText, reorderTarget } from './terminalModel'
import { cx } from './stateViewsModel'

export type MarketListRow = {
  /** 唯一键（通常就是代码或交易对）。 */
  id: string
  /** 代码 / 交易对（第二行左侧，等宽 --ink-3）。 */
  code: string
  /** 名称（第一行左侧）；没有时只显示代码（加密没有中文名时就是这样）。 */
  name?: string | null
  /** 传给名称清洗的类别（us 时英文名取简称）；不传时用列表的 market。 */
  kind?: string
  /** 现价（第一行右侧），调用方已格式化。 */
  price?: ReactNode
  /** 涨跌幅（百分数，3.22 表示 +3.22%），用来着色；缺失时第二行右侧不着色。 */
  change?: number | null
  /** 第二行右侧的文字；不传时按 change 写成“+3.22%”。 */
  changeText?: ReactNode
  /** 右侧状态点 ●（“有情况”），reason 悬停显示（例如“放量 2.4 倍 · 有公告”），来自接口。 */
  flag?: { reason: string; tone?: 'warn' | 'accent' } | null
  /** 已收藏（★ 实心）。 */
  starred?: boolean
}

export type MarketListTab = { key: string; label: ReactNode; count?: number }

export type MarketListProps = {
  rows: MarketListRow[]
  /** 当前选中的行。 */
  activeId?: string | null
  onSelect: (row: MarketListRow) => void
  /** 分类标签（自选 / 持仓 / 最近 …）。 */
  tabs?: MarketListTab[]
  tab?: string
  onTabChange?: (key: string) => void
  /** 搜索 / 添加框：受控输入，回车提交（例如“加入自选”或“打开”）。 */
  search?: { value: string; onChange: (value: string) => void; onSubmit?: (value: string) => void; placeholder?: string; label?: string }
  /** 点 ★ 收藏 / 取消；不传时不显示 ★。 */
  onStar?: (row: MarketListRow) => void
  /** 拖动排序或 Alt + ↑ / ↓：把 id 挪到 target 的位置；不传时不能排序。 */
  onReorder?: (id: string, target: string) => void
  /** 市场（a / us / crypto），用于名称清洗和体验评审的 data-sec 标记；默认 a。 */
  market?: SecMarket
  /** 涨跌配色：cn 红涨绿跌（默认），us 绿涨红跌（美股 / 加密的“绿涨红跌”开关）。 */
  palette?: 'cn' | 'us'
  /** 列表上方的内容（例如“快捷加入”芯片）。 */
  header?: ReactNode
  /** 底部汇总行插槽（例如“自选等权均值 +0.61%”）。 */
  footer?: ReactNode
  /** 列表为空时显示的内容（例如 EmptyState / EmptyQuickStart）。 */
  empty?: ReactNode
  loading?: boolean
  'aria-label'?: string
  className?: string
}

/**
 * v5 看盘左栏通用列表（方案 4.6、5.5）：分类标签、搜索 / 添加框、两行行项（名称 + 现价 / 代码 + 涨跌幅）、
 * 右侧状态点 ●（悬停看原因）、★ 收藏、拖动排序回调、底部汇总行插槽。A 股、美股、加密共用。
 * 只负责展示与交互，数据（行、分类、搜索结果）由调用方从各自的接口取来传入；不在这里造数或算涨跌。
 * 键盘：列表里 ↑↓ 切换选中（Home / End 首尾），Alt + ↑↓ 调整顺序（有 onReorder 时）。
 */
export function MarketList({ rows, activeId, onSelect, tabs, tab, onTabChange, search, onStar, onReorder, market = 'a', palette = 'cn', header, footer, empty, loading, className, ...rest }: MarketListProps) {
  const listRef = useRef<HTMLUListElement>(null)
  const [dragging, setDragging] = useState<string | null>(null)
  const [over, setOver] = useState<string | null>(null)
  const ids = rows.map((r) => r.id)
  const label = rest['aria-label'] ?? '标的列表'

  const focusRow = (id: string) => {
    const el = listRef.current?.querySelector<HTMLButtonElement>(`[data-row-id="${CSS.escape(id)}"]`)
    el?.focus()
  }

  const onListKey = (event: KeyboardEvent<HTMLUListElement>) => {
    const current = (event.target as HTMLElement).closest<HTMLElement>('[data-row-id]')?.dataset.rowId ?? activeId ?? null
    if (event.altKey && onReorder && current) {
      const target = reorderTarget(event.key, ids, current)
      if (target) { event.preventDefault(); onReorder(current, target); requestAnimationFrame(() => focusRow(current)) }
      return
    }
    const index = current ? ids.indexOf(current) : -1
    const next = listKeyIndex(event.key, index, rows.length)
    if (next == null) return
    event.preventDefault()
    const row = rows[next]
    onSelect(row)
    focusRow(row.id)
  }

  const up = palette === 'us' ? 'us-up' : 'up'
  const down = palette === 'us' ? 'us-down' : 'down'

  return (
    <div className={cx('mlist', className)} data-ux-block="market-list">
      {search && (
        <form className="mlist-search" role="search" onSubmit={(event) => { event.preventDefault(); search.onSubmit?.(search.value) }}>
          <Search size={13} aria-hidden="true" />
          <input className="mlist-input" type="search" value={search.value} placeholder={search.placeholder ?? '搜索或输入代码添加'}
            aria-label={search.label ?? search.placeholder ?? '搜索或添加'} onChange={(event) => search.onChange(event.target.value)} />
        </form>
      )}
      {tabs && tabs.length > 0 && (
        <div className="mlist-tabs" role="tablist" aria-label={`${label}分类`} onKeyDown={(event) => {
          const at = tabs.findIndex((t) => t.key === tab)
          const delta = event.key === 'ArrowRight' ? 1 : event.key === 'ArrowLeft' ? -1 : 0
          if (!delta) return
          event.preventDefault()
          const next = tabs[(at + delta + tabs.length) % tabs.length]
          onTabChange?.(next.key)
          ;(event.currentTarget.querySelector<HTMLButtonElement>(`[data-tab="${CSS.escape(next.key)}"]`))?.focus()
        }}>
          {tabs.map((t) => (
            <button key={t.key} type="button" role="tab" aria-selected={t.key === tab} tabIndex={t.key === tab ? 0 : -1} data-tab={t.key}
              onClick={() => onTabChange?.(t.key)}>
              {t.label}{t.count != null && <span className="mlist-count">{t.count}</span>}
            </button>
          ))}
        </div>
      )}
      {header}
      <div className="mlist-scroll">
        {rows.length === 0
          ? (loading ? <p className="mlist-note" role="status">正在加载…</p> : empty ?? null)
          : (
            <ul ref={listRef} className="mlist-rows" aria-label={label} onKeyDown={onListKey}>
              {rows.map((row) => {
                const kind = row.kind ?? (market === 'a' ? undefined : market)
                const name = cleanSecName(row.code, row.name, kind)
                const { prefix, name: shown } = splitSecPrefix(name)
                const dir = changeDirection(row.change)
                const changeNode = row.changeText ?? pctText(row.change)
                const active = row.id === activeId
                return (
                  <li key={row.id} data-sec={secAttr(row.code, kind)} className={cx('mlist-item', active && 'is-active', dragging === row.id && 'is-dragging', over === row.id && dragging !== row.id && 'is-over')}
                    draggable={!!onReorder}
                    onDragStart={onReorder ? (event) => { setDragging(row.id); event.dataTransfer.effectAllowed = 'move'; event.dataTransfer.setData('text/plain', row.id) } : undefined}
                    onDragOver={onReorder ? (event) => { event.preventDefault(); setOver(row.id) } : undefined}
                    onDragLeave={onReorder ? () => setOver((v) => (v === row.id ? null : v)) : undefined}
                    onDrop={onReorder ? (event) => { event.preventDefault(); const id = dragging ?? event.dataTransfer.getData('text/plain'); if (id && id !== row.id) onReorder(id, row.id); setDragging(null); setOver(null) } : undefined}
                    onDragEnd={onReorder ? () => { setDragging(null); setOver(null) } : undefined}>
                    {onReorder && <GripVertical className="mlist-grip" size={12} aria-hidden="true" />}
                    <button type="button" className="mlist-row" data-row-id={row.id} aria-current={active ? 'true' : undefined}
                      tabIndex={active || (!activeId && row === rows[0]) ? 0 : -1} onClick={() => onSelect(row)}>
                      <span className="mlist-l1">
                        <span className="mlist-name">
                          {prefix && <span className="sec-prefix" data-ux-block="sec-prefix">{prefix}</span>}
                          {name ? shown : <span className="mono">{row.code}</span>}
                        </span>
                        <span className="mlist-price mono">{row.price}</span>
                      </span>
                      <span className="mlist-l2">
                        <span className="mlist-code mono">{name ? row.code : ''}</span>
                        <span className={cx('mlist-change mono', dir === 'up' && up, dir === 'down' && down)}>{changeNode}</span>
                      </span>
                    </button>
                    {row.flag && (
                      <HoverTip tip={row.flag.reason} className={cx('mlist-flag', row.flag.tone === 'accent' && 'is-accent')} data-flag="">
                        <span aria-hidden="true">●</span><span className="sr-only">有情况</span>
                      </HoverTip>
                    )}
                    {onStar && (
                      <button type="button" className={cx('mlist-star', row.starred && 'is-on')} aria-pressed={!!row.starred}
                        aria-label={`${row.starred ? '取消收藏' : '收藏'} ${name || row.code}`} onClick={() => onStar(row)}>
                        <Star size={12} aria-hidden="true" fill={row.starred ? 'currentColor' : 'none'} />
                      </button>
                    )}
                  </li>
                )
              })}
            </ul>
          )}
      </div>
      {footer && <div className="mlist-footer">{footer}</div>}
    </div>
  )
}

export default MarketList
