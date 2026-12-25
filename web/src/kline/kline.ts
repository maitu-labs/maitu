// K 线渲染器插件：行情页只组装与图表库无关的 KlineData，具体画法由可替换的渲染器实现。
// 新增渲染器 = 实现 KlineProps 组件 + 在 RENDERERS 里登记一行；按需懒加载，不进主包。
import { lazy, useState, type ComponentType, type LazyExoticComponent } from 'react'
import type { Market } from '../marketPalette'
import { readStorage, writeStorage } from '../safeStorage.ts'

export type Num = number | null
export type KlineLine = { name: string; color: string; data: Num[] }
export type KlineBand = { lower: Num[]; upper: Num[]; color: string }
export type KlineTradeFocus = { from: string; to: string; open: boolean }
export type KlinePane = {
  name: string
  lines: KlineLine[]
  bars?: { name: string; values: Num[]; colors: string[] }
  levels?: number[]
}

export type KlineMarker = {
  date: string
  side: 'buy' | 'sell'
  text: string
  price?: number
  detail?: string
}

/** 已按当前复权方式换算好的价格数据，与日期一一对应。 */
/**
 * 水平价位线。tone：风险地图的入场、止损、目标；v7-W7 加模拟盘持仓成本（中性色）与价格告警（琥珀色）。
 * edgeText：线超出当前价格轴范围时在主图上沿或下沿画的箭头标签（不给则不画，风险线保持原样）。
 */
export type KlinePriceLevel = { price: number; title: string; tone: 'entry' | 'stop' | 'target' | 'cost' | 'alert'; edgeText?: string }

export type KlineData = {
  dates: string[]
  close: number[]
  open: Num[] | null // 没有开高低（如场外基金、无扩展数据）时为 null，渲染器画收盘价折线
  high: Num[] | null
  low: Num[] | null
  volume: Num[] | null // 股
  /** 成交额（与 currency 同币种）；数据源给了才有，悬停信息框才显示，不按收盘 × 量估算。 */
  amount?: Num[] | null
  /**
   * 前收（与 dates 对齐，和 close 同一复权口径）：给了就用它算悬停信息框的涨跌、涨跌幅、振幅，null 表示算不出（显示“—”）；
   * 不给时取上一根收盘。不复权日 K 必须给，否则除权除息日那一根会算错。
   */
  prevClose?: Num[] | null
  /** 价格与成交额的币种（元、美元、USDT…）；指数等没有币种时不给。悬停信息框里注明。 */
  currency?: string
  /** 这一根只有收盘价（本地缺开高低）：开高低按收盘价占位画一横，图例显示“开高低缺失”，不编造数值 */
  closeOnly?: boolean[]
  lines: KlineLine[] // 均线等叠加线
  band?: KlineBand
  pane?: KlinePane
  tradeFocus?: KlineTradeFocus
  markers?: KlineMarker[] // 模拟盘成交买卖点等事件标记
  /** 水平价位线（风险地图的入场、止损、目标）；只有 LWC 渲染器画。 */
  priceLevels?: KlinePriceLevel[]
  title: string // 主序列名，如 “K 线（前复权）”
  /** 最后一根在实时变化时的说明（如“当前这根实时”）：图例只在显示最后一根时接在标题后，悬停历史 K 线时不显示，免得把历史值当成实时值。 */
  liveNote?: string
  /** 日内 K 线的 Unix 秒（UTC），tz 为显示时相对 UTC 的秒数。 */
  times?: number[]
  tz?: number
  digits?: number // 价格小数位，默认 3
  volUnit?: string // 成交量单位，默认 “股”（按万 / 亿股显示）；给出时按原值加单位显示
  /** 初次显示最近多少根（默认 250）。美股 1 分钟一个常规时段有 390 根，按默认会把开盘后的 2 个多小时藏在左边。 */
  initialBars?: number
}

export type KlineProps = {
  data: KlineData
  height: number
  palette?: Market
  /** 标识同一条标的/周期序列；变化时重置视图，不变时原地更新数据并保持当前视口 */
  seriesKey?: string
  /** 向左拖动接近左边缘时触发，用于无缝自动加载更早的历史 K 线 */
  onReachLeft?: () => void
  /** 正在向左加载更早历史时展示轻量提示 */
  loadingMore?: boolean
  /** 日线及以上周期：可见日期区间回调（渲染器内 rAF 节流）；分时/分钟线不触发。可选，不传时行为不变。 */
  onVisibleRange?: (range: { from: string; to: string } | null) => void
  /** 日线及以上周期：十字光标所在日期，离开图表时为 null。可选，不传时行为不变。 */
  onCrosshairDate?: (date: string | null) => void
  /** V10：撑满父容器高度（父容器须是 flex 列布局），此时忽略 height。 */
  fill?: boolean
  /** v7 K1：悬停时显示这根的信息框（默认显示）；小图（板块云图浮窗）关掉，只在价格轴标高低。 */
  hoverInfo?: boolean
  /**
   * 日线及以上：双击某根 K 线，或图表获得焦点时按 Enter（取十字线所在那根，没有十字线时取最新一根），回调这一天；
   * at 为双击处的视口坐标（键盘打开时为图表中心）。分时 / 分钟线不触发。可选，不传时行为不变（目前只有 TradingView 渲染器支持）。
   */
  onBarActivate?: (date: string, at: { x: number; y: number }) => void
}

export type KlineRenderer = {
  id: string
  label: string
  Component: LazyExoticComponent<ComponentType<KlineProps>>
}

export const RENDERERS: KlineRenderer[] = [
  { id: 'lwc', label: 'TradingView', Component: lazy(() => import('./LwcKline')) },
  { id: 'echarts', label: 'ECharts', Component: lazy(() => import('./EChartsKline')) },
]

const KEY = 'mt.klineRenderer'

/** 当前选用的渲染器（记在浏览器本地，默认第一个）。 */
export function useKlineRenderer(): [KlineRenderer, (id: string) => void] {
  const [id, setId] = useState(() => readStorage(KEY) ?? RENDERERS[0].id)
  const r = RENDERERS.find((x) => x.id === id) ?? RENDERERS[0]
  return [r, (next: string) => { writeStorage(KEY, next); setId(next) }]
}

/** 初次显示的第一根下标：默认最近 250 根，data.initialBars 给出时按它（美股 1 分钟整段显示）。 */
export function initialVisibleFrom(n: number, initialBars?: number): number {
  return Math.max(0, n - (initialBars ?? 250))
}

/** 成交量未知（实时价拼出、还没收盘的 K 线记为 NaN）时返回 null：图上不画这一根的量，图例不显示“量 0”。 */
export function knownVolume(v: number): number | null {
  return Number.isFinite(v) ? v : null
}

export function tradeFocusBounds(data: KlineData) {
  const focus = data.tradeFocus
  if (!focus) return undefined
  const first = data.dates.findIndex((date) => date >= focus.from)
  const last = data.dates.findLastIndex((date) => date <= focus.to)
  if (first < 0 || last < first) return undefined
  return { first, last }
}

/** RL0b：ECharts getOption() 的可见区间取值纯函数；setOption 之前 option 为 undefined，必须判空。 */
export function klineVisibleRange(option: unknown, dates: string[]): { from: string; to: string } | null {
  const opt = option as { dataZoom?: { startValue?: number; endValue?: number }[] } | undefined
  const dz = opt?.dataZoom?.[0]
  if (!dz || typeof dz.startValue !== 'number' || typeof dz.endValue !== 'number' || dates.length === 0) return null
  const n = dates.length
  const first = Math.max(0, Math.min(n - 1, Math.round(dz.startValue)))
  const last = Math.max(0, Math.min(n - 1, Math.round(dz.endValue)))
  if (first > last) return null
  return { from: dates[first], to: dates[last] }
}

/** rAF 节流：同一帧内多次 push 只按最后一个参数执行一次；cancel 用于卸载清理。 */
export function rafThrottle<A>(fn: (arg: A) => void): { push: (arg: A) => void; cancel: () => void } {
  let frame = 0
  let pending: A
  return {
    push(arg: A) {
      pending = arg
      if (frame) return
      frame = requestAnimationFrame(() => {
        frame = 0
        fn(pending)
      })
    },
    cancel() {
      if (frame) cancelAnimationFrame(frame)
      frame = 0
    },
  }
}

/** RM3：K 线 tooltip 价格格式化——按标的精度（data.digits：A 股 2、基金 3、加密按价格量级 2–6）。
 * K 线值为数组时逐项格式化并以双空格连接（与 ECharts 默认分隔一致）；缺失/非法值显示 —。 */
export function klineTooltipPrice(value: unknown, digits: number): string {
  const one = (v: unknown) => (typeof v === 'number' && Number.isFinite(v) ? v.toFixed(digits) : '—')
  return Array.isArray(value) ? value.map(one).join('  ') : one(value)
}

/** RM3：K 线 tooltip 成交量格式化——与 LwcKline fmtVol 同口径：有单位按原值加单位，无单位按万/亿股。
 * 入参已校验为有限数，toFixed 与 fmtNumber 输出一致。 */
export function klineTooltipVol(value: unknown, unit?: string): string {
  if (typeof value !== 'number' || !Number.isFinite(value)) return '—'
  if (unit) return `${value >= 1e4 ? value.toFixed(0) : value.toPrecision(4)} ${unit}`
  return value >= 1e8 ? `${(value / 1e8).toFixed(2)} 亿股` : `${(value / 1e4).toFixed(0)} 万股`
}

/** V10：渲染器上一次写入的序列形状（用于判断能否原地更新）。 */
export type KlineShape = { n: number; first: string; last: string; beforeLast: string; extra: string; data: KlineData }

/**
 * V10：数据变化时怎么写入图表。
 *   - last：只有最后一根变了（当前这根实时跳动）→ series.update(最后一根)；
 *   - append：右侧多了一根（换根）→ series.update(新的一根)；
 *   - full：其余情况（换标的、加载更早历史、叠加线或标记变化）→ setData。
 * extra 是叠加线名称、标记等结构签名，变化时一律 full。
 */
// 对照上次真正写入的不可变数组。只比较将被 update 跳过的前缀，避免每帧序列化历史。
function samePrefix(a: KlineData, b: KlineData, n: number): boolean {
  const same = (x?: readonly unknown[] | null, y?: readonly unknown[] | null) => {
    if (x === y) return true
    if (!x || !y) return false
    for (let i = 0; i < n; i++) if (x[i] !== y[i] && !Object.is(x[i], y[i])) return false
    return true
  }
  const lines = (x: KlineLine[] = [], y: KlineLine[] = []) =>
    x.length === y.length && x.every((l, i) => l.color === y[i].color && same(l.data, y[i].data))
  return same(a.times ?? a.dates, b.times ?? b.dates) && same(a.close, b.close)
    && same(a.open, b.open) && same(a.high, b.high) && same(a.low, b.low) && same(a.volume, b.volume)
    && same(a.pane?.bars?.values, b.pane?.bars?.values) && same(a.pane?.bars?.colors, b.pane?.bars?.colors)
    && lines(a.lines, b.lines) && lines(a.pane?.lines, b.pane?.lines)
}

export function klineUpdateMode(prev: KlineShape | null, next: KlineShape): 'last' | 'append' | 'full' {
  if (!prev || prev.n === 0 || next.n === 0 || prev.first !== next.first || prev.extra !== next.extra) return 'full'
  if (next.n === prev.n && next.last === prev.last && next.beforeLast === prev.beforeLast && samePrefix(prev.data, next.data, prev.n - 1)) return 'last'
  if (next.n === prev.n + 1 && next.beforeLast === prev.last && samePrefix(prev.data, next.data, prev.n)) return 'append'
  return 'full'
}
