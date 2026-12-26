import { useEffect, useId, useMemo, useRef, useState, type KeyboardEvent, type ReactNode } from 'react'
import { useDensity } from '../density'
import { DENSITY_ROW_PX } from '../densityMode'
import { displayColumns, legacyColumnsKey, hiddenColumnsKey, readHiddenColumns, readLegacyVisibleColumns, withLegacyHidden } from './dataTableColumns'
import { InsufficientState, type InsufficientStateProps } from './StateViews'
import { HoverTip } from './Term'
import { lacksData } from './stateViewsModel'

export type DataColumn<T> = {
  key: string; label: string; render: (row: T) => ReactNode; sortValue?: (row: T) => string | number | null | undefined; className?: string; width?: number; sortable?: boolean; alwaysVisible?: boolean
  /**
   * v5 W11：列名的 L1 说明（术语、口径）：列名加淡虚线，悬停 120ms 或键盘聚焦到列头时弹出（方案 4.5），不再用只认鼠标的原生 title。
   * 可以是富文本；title 是旧写法（纯文字），两者都给时用 tip。
   */
  tip?: ReactNode
  /** 旧写法：列名的说明文字，等同 tip。 */
  title?: string
  /** requireData 判定用的原始取值；不传时用 sortValue。只有取值全是数字或空的列才参与判定。 */
  dataValue?: (row: T) => unknown
}
type SortDirection = 'asc' | 'desc'
type Props<T> = {
  rows: readonly T[]
  columns: readonly DataColumn<T>[]
  rowKey: (row: T, index: number) => string | number
  storageKey: string
  empty?: ReactNode
  onRowClick?: (row: T) => void
  /** 在指定记录下方跨列展开，排序和显隐列都以当前表为准。 */
  expanded?: { key: string | number; render: (row: T) => ReactNode }
  sortKey?: string
  sortDir?: SortDirection
  onSortChange?: (key: string) => void
  /**
   * 传入后，若表格有行但所有数值列都是 0 或空（“0 墙 / — 墙”），整表换成“数据不足”状态（方案 11.4）。
   * 这是兜底守卫：后端能给出 sufficient:false 的面板应优先按后端标志显示 InsufficientState。
   */
  requireData?: InsufficientStateProps
}

/** requireData 守卫：每列优先用 dataValue，其次 sortValue 取值；没有取值函数的列不参与。 */
export function tableLacksData<T>(rows: readonly T[], columns: readonly DataColumn<T>[]): boolean {
  const accessors = columns.flatMap((column) => {
    const accessor = column.dataValue ?? column.sortValue
    return accessor ? [accessor] : []
  })
  return lacksData(rows, accessors)
}

const TIP_UNDERLINE = 'underline decoration-dotted decoration-[var(--ink-3)] underline-offset-2'

/** 列头文字：有说明（tip）时是 L1 悬停提示，排序按钮本身获得键盘焦点时也会弹出。 */
function HeaderLabel({ label, tip, sortable, onSort }: { label: string; tip?: ReactNode; sortable: boolean; onSort: () => void }) {
  const tipId = useId()
  if (tip == null || tip === '') return sortable ? <button type="button" className="btn btn-ghost" onClick={onSort}>{label}</button> : <span>{label}</span>
  if (!sortable) return <HoverTip tip={tip}>{label}</HoverTip>
  // 文字装饰不会从外层 span 传进按钮（行内块），淡虚线画在按钮里的文字上。
  return (
    <HoverTip tip={tip} focusable={false} tipId={tipId} className="no-underline">
      <button type="button" className="btn btn-ghost" aria-describedby={tipId} onClick={onSort}><span className={TIP_UNDERLINE}>{label}</span></button>
    </HoverTip>
  )
}

/** 列头的 aria-sort：放在 <th> 上（WAI-ARIA 只认 columnheader 上的 aria-sort）；不可排序的列不带。 */
export function headerAriaSort(sortable: boolean, active: { key: string; direction: SortDirection } | undefined, key: string): 'ascending' | 'descending' | 'none' | undefined {
  if (!sortable) return undefined
  if (active?.key !== key) return 'none'
  return active.direction === 'asc' ? 'ascending' : 'descending'
}

/** 可点击行的键盘激活：焦点在行本身时 Enter / 空格等同点击；行内按钮等子元素的按键不拦截。 */
export function isRowActivation(event: { key: string; target: unknown; currentTarget: unknown }) {
  return event.target === event.currentTarget && (event.key === 'Enter' || event.key === ' ')
}

export default function DataTable<T>({ rows, columns, rowKey, storageKey, empty = '暂无数据', onRowClick, sortKey, sortDir = 'asc', onSortChange, requireData, expanded }: Props<T>) {
  const [sort, setSort] = useState<{ key: string; direction: 'asc' | 'desc' }>()
  const legacyVisible = useRef<string[] | undefined>(undefined)
  const [hidden, setHidden] = useState(() => readHiddenColumns(storageKey))
  const [scrollTop, setScrollTop] = useState(0)
  // 虚拟滚动按当前界面密度估算行高（与 styles.css 的 --density-row 一致）。
  const rowHeight = DENSITY_ROW_PX[useDensity()]
  const visibleColumns = displayColumns(columns, hidden)
  const controlled = Boolean(onSortChange)
  const activeSort = controlled ? (sortKey ? { key: sortKey, direction: sortDir } : undefined) : sort
  const sorted = useMemo(() => {
    if (controlled) return [...rows]
    if (!sort) return [...rows]
    const column = columns.find((item) => item.key === sort.key)
    if (!column?.sortValue) return [...rows]
    return [...rows].sort((left, right) => {
      const a = column.sortValue!(left), b = column.sortValue!(right)
      const result = a == null ? (b == null ? 0 : -1) : b == null ? 1 : a < b ? -1 : a > b ? 1 : 0
      return sort.direction === 'asc' ? result : -result
    })
  }, [columns, controlled, rows, sort])
  useEffect(() => {
    legacyVisible.current = readLegacyVisibleColumns(storageKey)
    setHidden(readHiddenColumns(storageKey))
  }, [storageKey])
  useEffect(() => {
    const visible = legacyVisible.current
    if (!visible || columns.length === 0) return
    setHidden((current) => withLegacyHidden(current, columns.map((column) => column.key), visible))
    legacyVisible.current = undefined
    try { localStorage.removeItem(legacyColumnsKey(storageKey)) } catch { /* optional */ }
  }, [columns, storageKey])
  useEffect(() => { try { localStorage.setItem(hiddenColumnsKey(storageKey), JSON.stringify([...hidden])) } catch { /* optional */ } }, [storageKey, hidden])
  const toggleColumn = (key: string) => setHidden((current) => {
    const next = new Set(current)
    if (next.has(key)) next.delete(key)
    else if (visibleColumns.length > 1) next.add(key)
    return next
  })
  const sortColumn = (key: string) => {
    if (onSortChange) {
      onSortChange(key)
      return
    }
    setSort((current) => current?.key === key ? { key, direction: current.direction === 'asc' ? 'desc' : 'asc' } : { key, direction: 'asc' })
  }
  const insufficient = useMemo(() => Boolean(requireData) && tableLacksData(rows, columns), [columns, requireData, rows])
  const virtual = sorted.length > 500
  const detailIndex = expanded ? sorted.findIndex((row, i) => rowKey(row, i) === expanded.key) : -1
  const detailRef = useRef<HTMLTableRowElement>(null)
  const [height, setHeight] = useState(0)
  useEffect(() => {
    const row = detailRef.current
    if (!virtual || !row) return
    const observer = new ResizeObserver(() => { if (row.offsetHeight) setHeight(row.offsetHeight) })
    observer.observe(row)
    return () => observer.disconnect()
  }, [virtual, expanded?.key, detailIndex])
  if (insufficient && requireData) return <InsufficientState {...requireData} />
  // 展开行是唯一的额外高度。滚到它下面后，按扣掉这段高度的位置找首行。
  const extra = detailIndex < 0 ? 0 : height
  const passed = Math.min(extra, Math.max(0, scrollTop - (detailIndex + 1) * rowHeight))
  const first = virtual ? Math.max(0, Math.floor((scrollTop - passed) / rowHeight) - 5) : 0
  const top = first * rowHeight + (first > detailIndex ? extra : 0)
  const shown = sorted.slice(first, virtual ? Math.min(sorted.length, first + 26) : sorted.length)
  const header = <thead><tr>{visibleColumns.map((column) => <th key={column.key} className={column.className} style={{ width: column.width }} aria-sort={headerAriaSort(column.sortable !== false, activeSort, column.key)}><HeaderLabel label={column.label} tip={column.tip ?? column.title} sortable={column.sortable !== false} onSort={() => sortColumn(column.key)} /></th>)}</tr></thead>
  const rowKeyDown = (row: T) => (event: KeyboardEvent<HTMLTableRowElement>) => {
    if (!isRowActivation(event)) return
    event.preventDefault()
    onRowClick?.(row)
  }
  const rendered = shown.map((row, index) => <tr key={rowKey(row, first + index)} onClick={() => onRowClick?.(row)}
    {...(onRowClick ? { tabIndex: 0, onKeyDown: rowKeyDown(row), className: 'focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-[var(--accent)]' } : {})}>{visibleColumns.map((column) => <td key={column.key} className={column.className}>{column.render(row)}</td>)}</tr>)
  if (expanded && detailIndex >= 0) {
    const offset = detailIndex - first
    // 滚出虚拟窗口只隐藏，未保存的输入仍然跟着原记录。
    rendered.splice(Math.max(0, offset + 1), 0, <tr key={`detail:${expanded.key}`} ref={detailRef} hidden={offset < 0 || offset >= shown.length}>
      <td colSpan={visibleColumns.length}>{expanded.render(sorted[detailIndex])}</td>
    </tr>)
  }
  const body = <tbody>{rendered}</tbody>
  return <div className="grid gap-2"><details className="text-xs"><summary className="cursor-pointer text-[var(--ink-2)]">列显示</summary><div className="mt-1 flex flex-wrap gap-2">{columns.map((column) => <label key={column.key} className="inline-flex items-center gap-1"><input type="checkbox" disabled={column.alwaysVisible} checked={column.alwaysVisible || !hidden.has(column.key)} onChange={() => toggleColumn(column.key)} />{column.label}</label>)}</div></details>{sorted.length === 0 ? <div className="empty">{empty}</div> : <div className="table-scroll" onScroll={virtual ? (event) => setScrollTop(event.currentTarget.scrollTop) : undefined} style={virtual ? { maxHeight: 620, overflowY: 'auto' } : undefined}>{virtual ? <div style={{ height: sorted.length * rowHeight + extra, position: 'relative' }}><table className="table" style={{ position: 'absolute', top, left: 0, right: 0 }}>{header}{body}</table></div> : <table className="table">{header}{body}</table>}</div>}</div>
}
