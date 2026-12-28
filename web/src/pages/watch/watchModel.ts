import { isExchangeFundCode, safeExternalURL } from '../../newsLogic.ts'
import { sellFraction } from '../../sellFraction.ts'
import type { FundComparison } from '../../api/types'
import type { GlossaryKey } from '../../glossary'
import { isPreOpenQuote } from '../../preOpenQuote.ts'
import { blankBefore, changeValue, clockOf, noTrade } from '../../quoteChange.ts'

export { clockOf, noTrade, noTradeNote } from '../../quoteChange.ts'
// V10：看盘页的展示口径（纯函数，便于 node --test）。
// 产品原则 8：交易时段标明数据时间和延迟，做不到实时就写“延迟 N 秒”，不伪装。

export type SecRef = { kind: string; code: string; name: string }

/** 价格小数位：场内基金 3 位，其余 2 位。 */
export const priceDigits = (kind: string): number => (kind === 'fund' ? 3 : 2)

export const SOURCE_TEXT: Record<string, string> = { tdx: '通达信', tencent: '腾讯', qq: '腾讯', sina: '新浪', eastmoney: '东财' }
export const sourceText = (source: string): string => SOURCE_TEXT[source.toLowerCase()] ?? (source ? source.toUpperCase() : '')

type AgeInput = { recvAt: number; arrivedAt: number }

/**
 * 快照“几秒前”：用服务端收到快照的时间（recvAt）算，含推送路上的时间。
 * 浏览器时钟与服务器明显不一致时（推送“早到”2 秒以上或“晚到”30 秒以上），改用浏览器收到的时间，避免显示负数或离谱的延迟。
 */
export function quoteAgeMs(q: AgeInput, now: number): number {
  const transit = q.arrivedAt - q.recvAt
  if (!(q.recvAt > 0) || transit < -2000 || transit > 30_000) return Math.max(0, now - q.arrivedAt)
  return Math.max(0, now - q.recvAt)
}

export function ageText(ms: number): string {
  if (ms < 60_000) return `${(Math.floor(ms / 100) / 10).toFixed(1)} 秒前`
  if (ms < 3600_000) return `${Math.floor(ms / 60_000)} 分钟前`
  return `${Math.floor(ms / 3600_000)} 小时前`
}

export type StreamState = 'idle' | 'connecting' | 'connected' | 'reconnecting' | 'offline'
export type StatusTone = 'live' | 'warn' | 'closed' | 'pending'
export type StatusView = { tone: StatusTone; text: string; detail: string }

type StatusQuote = AgeInput & { time: string; date: string; trading: boolean; feed: string; source: string; halted?: boolean; kind?: string; price?: number; open?: number; volume?: number }

/**
 * 交易时段内按快照时刻细分的状态，与顶栏 /api/market/status 的时段同口径：
 * 9:15–9:25 集合竞价、9:25–9:30 即将开盘、11:30–13:00 午间休市、14:57–15:00 收盘竞价、15:00 之后已收盘，其余交易中。
 */
export function sessionPhase(hm: string): string {
  if (hm < '09:25') return '集合竞价'
  if (hm < '09:30') return '即将开盘'
  if (hm >= '11:30' && hm < '13:00') return '午间休市'
  if (hm >= '14:57' && hm < '15:00') return '收盘竞价'
  if (hm >= '15:00') return '已收盘'
  return '交易中'
}

/**
 * 价格旁的状态与延迟：
 *   交易中 · 10:42:15 · 1.2 秒前 · 通达信
 *   延迟 8 秒（超过 5 秒标黄）/ 推送中断 · 轮询中 / 备用源 / 行情源异常
 *   盘前 · 最后快照 12-21 15:00:03（v9 L13-A：开盘前的状态用顶栏 /api/market/status 的说法，不写“已收盘”“未开盘”）
 *   午间休市 · 最后快照 11:30:00 / 已收盘 · 最后快照 15:00:03 / 已收盘 · 最后快照 12-10 15:00:03（不是今天）
 */
export function statusView(q: StatusQuote | undefined, stream: StreamState, now: number, today: string, market?: { phase: string; label: string } | null, closeDay = ''): StatusView {
  if (!q) {
    const close = closeDay ? `${closeDay.slice(5)} 收盘` : '' // 快照到之前先显示本地最近一根日线的收盘和涨跌，写明是哪天的
    if (stream === 'offline' || stream === 'reconnecting') return { tone: 'warn', text: '推送中断 · 轮询中', detail: close ? `还没有收到快照，价格是 ${close}` : '还没有收到快照' }
    return { tone: 'pending', text: close ? `${close} · 正在取实时快照…` : '正在取实时快照…', detail: '' }
  }
  const clock = clockOf(q.time)
  const src = sourceText(q.source)
  if (q.feed === 'suspect') return { tone: 'warn', text: '报价待核 · 行情源价格异常', detail: '各行情源给出的价格都偏离本地收盘过大（疑似单位错误），暂不显示，正常后自动恢复' }
  if (q.halted) return { tone: 'closed', text: '停牌', detail: '' }
  const idle = q.date === today && noTrade(q)
  if (!q.trading || q.feed === 'closed') {
    const hm = clock.slice(0, 5)
    const sameDay = q.date === today
    const when = sameDay ? clock : `${q.date.slice(5)} ${clock}`
    if (market && (market.phase === 'pre' || market.phase === 'auction' || market.phase === 'preopen')) return { tone: 'closed', text: `${market.label} · 最后快照 ${when}`, detail: src }
    if (sameDay && hm >= '11:30' && hm < '13:00') return { tone: 'closed', text: `午间休市 · ${idle ? '今天还没有成交' : `最后快照 ${when}`}`, detail: src }
    if (sameDay && hm < '09:30') return { tone: 'closed', text: `${hm < '09:15' ? '盘前' : sessionPhase(hm)} · 最后快照 ${when}`, detail: src }
    return { tone: 'closed', text: `已收盘 · ${idle ? '今天没有成交' : `最后快照 ${when}`}`, detail: src }
  }
  const age = quoteAgeMs(q, now)
  const parts = [`${sessionPhase(clock.slice(0, 5))} · ${clock}`, ageText(age)]
  if (src) parts.push(src)
  if (stream !== 'connected' && stream !== 'idle') return { tone: 'warn', text: '推送中断 · 轮询中', detail: parts.join(' · ') }
  if (q.feed === 'slow') return { tone: 'warn', text: `行情源异常 · 延迟 ${Math.round(age / 1000)} 秒`, detail: '主备源都失败，每 10 秒重试' }
  if (age > 5000) return { tone: 'warn', text: `延迟 ${Math.round(age / 1000)} 秒`, detail: parts.join(' · ') }
  if (idle) return { tone: 'closed', text: '今天还没有成交 · 价格是昨收', detail: '' } // 冷门基金：快照是刚收到的，价格却是昨天的，不能写成实时价
  if (q.feed === 'backup') return { tone: 'live', text: parts.join(' · '), detail: '主源暂不可用，备用源约 3 秒一档' }
  return { tone: 'live', text: parts.join(' · '), detail: '' }
}

/** 成交量（股）→ “2.84 万手”。 */
export function lotsText(shares: number): string {
  const lots = shares / 100
  if (!(lots > 0)) return '0 手'
  if (lots >= 1e8) return `${(lots / 1e8).toFixed(2)} 亿手`
  if (lots >= 1e4) return `${(lots / 1e4).toFixed(2)} 万手`
  return `${Math.round(lots)} 手`
}

/** 金额（元）→ “44.1 亿”“5,320 万”“1.97 万亿”。 */
export function yuanText(yuan: number): string {
  const a = Math.abs(yuan)
  if (a >= 1e12) return `${(yuan / 1e12).toFixed(2)} 万亿`
  if (a >= 1e8) return `${(yuan / 1e8).toFixed(a >= 1e10 ? 0 : 1)} 亿`
  if (a >= 1e4) return `${Math.round(yuan / 1e4).toLocaleString('zh-CN')} 万`
  return `${Math.round(yuan).toLocaleString('zh-CN')} 元`
}

/** 今天已经过去的交易分钟数（0–240）：午休不计，15:00 之后为 240。 */
export function elapsedTradingMinutes(clock: string): number {
  const [h, m] = clock.split(':').map(Number)
  if (!Number.isFinite(h) || !Number.isFinite(m)) return 0
  const t = h * 60 + m
  if (t <= 570) return 0
  if (t <= 690) return t - 570
  if (t <= 780) return 120
  if (t <= 900) return 120 + t - 780
  return 240
}

/** 量比 = 今天每分钟成交量 ÷ 过去 5 日平均每分钟成交量。样本不够时返回 null。 */
export function volumeRatio(todayVol: number, pastVols: (number | null | undefined)[], elapsedMin: number): number | null {
  const vols = pastVols.filter((v): v is number => typeof v === 'number' && v > 0).slice(-5)
  if (vols.length < 5 || !(elapsedMin > 0) || !(todayVol > 0)) return null
  const avgPerMin = vols.reduce((a, b) => a + b, 0) / vols.length / 240
  return todayVol / elapsedMin / avgPerMin
}

/** term：指标名挂的术语解释（glossary 键），报价头渲染成 <Term>。 */
export type Metric = { label: string; value: string; tone?: 'up' | 'down' | ''; hint?: string; term?: GlossaryKey }

type MetricQuote = { price: number; preClose: number; open: number; high: number; low: number; volume: number; amount: number; time: string; date: string; kind?: string; halted?: boolean }
/** peDate：市盈率取自哪一天（本地估值数据可能晚于日线几天甚至几周才同步）；lastDate：本地日线最后一天。 */
type MetricExtra = { pastVols?: (number | null)[]; peTtm?: number | null; peDate?: string; lastDate?: string; totalMv?: number | null; floatMv?: number | null }

const toneOf = (v: number, ref: number): 'up' | 'down' | '' => (v > ref ? 'up' : v < ref ? 'down' : '')

/**
 * 头部指标网格。没有数据的指标不显示（不用“—”占位），由调用方在网格下说明缺什么。
 * 市盈率与市值来自本地日线扩展数据（收盘口径），按现价折算到盘中；换手用成交额 ÷ 流通市值。
 */
export function headerMetrics(q: MetricQuote, kind: string, extra: MetricExtra = {}): { metrics: Metric[]; missing: string[] } {
  const d = priceDigits(kind)
  const px = (v: number) => v.toFixed(d)
  const metrics: Metric[] = []
  const missing: string[] = []
  if (q.open > 0) metrics.push({ label: '今开', value: px(q.open), tone: toneOf(q.open, q.preClose) })
  if (q.high > 0) metrics.push({ label: '最高', value: px(q.high), tone: toneOf(q.high, q.preClose) })
  if (q.low > 0) metrics.push({ label: '最低', value: px(q.low), tone: toneOf(q.low, q.preClose) })
  if (q.preClose > 0) metrics.push({ label: '昨收', term: 'prevClose', value: px(q.preClose) })
  metrics.push({ label: '成交量', value: lotsText(q.volume) })
  metrics.push({ label: '成交额', term: 'turnoverValue', value: yuanText(q.amount) })
  if (q.high > 0 && q.low > 0 && q.preClose > 0) metrics.push({ label: '振幅', term: 'amplitude', value: `${(((q.high - q.low) / q.preClose) * 100).toFixed(2)}%` })
  if (kind !== 'index') {
    const ratio = volumeRatio(q.volume, extra.pastVols ?? [], elapsedTradingMinutes(q.time.slice(11, 16)))
    if (ratio !== null) metrics.push({ label: '量比', term: 'volumeRatio', value: ratio.toFixed(2), hint: '今天每分钟成交量 ÷ 过去 5 日平均每分钟成交量' })
    else missing.push('量比')
  }
  if (kind === 'stock') {
    if (extra.floatMv && extra.floatMv > 0 && q.amount > 0) {
      metrics.push({ label: '换手', term: 'turnoverRate', value: `${((q.amount / (extra.floatMv * 1e8)) * 100).toFixed(2)}%`, hint: '成交额 ÷ 流通市值（按最近收盘的流通市值估算）' })
    } else missing.push('换手')
    const peAsOf = extra.peDate && extra.lastDate && extra.peDate < extra.lastDate ? `滚动 12 个月市盈率，截至 ${extra.peDate}（之后的估值数据还没同步，与下方估值页同一个值）` : '滚动 12 个月市盈率，来自最近一个交易日收盘'
    if (extra.peTtm && extra.peTtm > 0) metrics.push({ label: '市盈率 TTM', term: 'peTTM', value: extra.peTtm.toFixed(1), hint: peAsOf })
    else if (extra.peTtm !== undefined && extra.peTtm !== null && extra.peTtm <= 0) metrics.push({ label: '市盈率 TTM', term: 'peTTM', value: '亏损', hint: '近 12 个月净利润为负，市盈率没有意义' })
    else missing.push('市盈率')
    if (extra.totalMv && extra.totalMv > 0) metrics.push({ label: '总市值', value: yuanText(extra.totalMv * 1e8), hint: '最近一个交易日收盘口径' })
    else missing.push('总市值')
  }
  return { metrics, missing }
}

/** 报价头统计行的一格：有值、缺（悬停说明原因）、还在取（只写字段名，值留空）、补位（整格不可见，只占高度）。 */
export type StatCell = { label: string; metric?: Metric; range?: number; /** 缺的原因（悬停说明） */ reason?: string; state: 'value' | 'range' | 'missing' | 'waiting' | 'pad' }

/**
 * 缺的原因。量比、换手除了本地日线数据，还要有今天的成交：日线数据齐全时，9:30 之前缺量比、还没成交时缺换手都不是缺数据，不叫人去补。
 */
function missingReason(label: string, q: MetricQuote, extra: MetricExtra): string {
  if (label === '量比' || label === '换手') {
    if (noTrade(q)) return `${q.halted ? '停牌' : '当天'}没有成交，算不出${label}`
    if (label === '量比' && (extra.pastVols ?? []).filter((v) => typeof v === 'number' && v > 0).length >= 5) return '9:30 开盘后才算得出量比'
    if (label === '换手' && (extra.floatMv ?? 0) > 0) return '还没有成交，成交后显示换手'
  }
  return `${label}需要本地日线扩展数据，数据健康页可补`
}

const TRADED_CELLS: ReadonlySet<string> = new Set(['今开', '最高', '最低', '成交量', '成交额', '振幅', '量比', '换手'])

/** 各品种统计行固定有哪些格：指数没有量比，ETF 没有换手与估值。格子数固定，这一块的高度就只取决于品种和窗口宽度。 */
export function statLabels(kind: string): string[] {
  const base = ['今开', '最高', '最低', '昨收', '成交量', '成交额', '振幅']
  if (kind !== 'index') base.push('量比')
  if (kind === 'stock') base.push('换手', '市盈率 TTM', '总市值')
  return [...base, kind === 'fund' ? '收盘差' : '52 周']
}

// 等本地日线首次加载完成再查。空串表示本地确实无日线，仍可核对净值日期。
export function fundGapKey(code: string, day: string, lastDate?: string) {
  return lastDate === undefined ? null : `fund-gap:${code}:${day}:${lastDate}`
}

export function needsFundGapCheck(today: string, item: FundComparison | undefined, checked: string, now: number) {
  return !!item?.recheckAt && now >= item.recheckAt && item.date !== today && checked !== today
}

export function fundNoticeURL(code: string, item?: { code: string; date: string; url: string } | null) {
  if (!item || !code.startsWith('1') || !isExchangeFundCode(code) || item.code !== code) return ''
  const url = safeExternalURL(item.url)
  const match = /^https:\/\/static\.cninfo\.com\.cn\/finalpage\/(\d{4}-\d\d-\d\d)\/\d+\.[pP][dD][fF]$/.exec(url)
  return match && match[1] === item.date ? url : ''
}

export function fundGapText(code: string, data?: FundComparison) {
  if (!data?.date || data.code !== code) return '基金净值'
  const day = data.date.slice(5).replace('-', '/')
  if (data.gap == null) return `净值截至 ${day}`
  return `${day} 收盘差 ${fundGapPct(data.gap)}`
}

export function fundGapPct(gap: number) {
  const pct = Math.abs(gap * 100)
  const sign = gap > 0 ? '+' : gap < 0 ? '−' : ''
  return `${sign}${pct.toFixed(pct > 0 && pct < 0.1 ? 3 : 2)}%`
}

/**
 * 统计行的格子。行情（q）或本地日线（extraPending）还没到时先把字段名摆好，值留空——不写 0，也不写“—”（那表示确实没有）。
 * 停牌等没有今开、最高、最低的，这几格不显示，在末尾补看不见的格子：高度不变，图表不被推动。
 */
export function statCells(kind: string, q: MetricQuote | undefined, extra: MetricExtra, range: number | null, extraPending: boolean): StatCell[] {
  const labels = statLabels(kind)
  if (!q) return labels.map((label) => ({ label, state: 'waiting' }))
  const { metrics, missing } = headerMetrics(q, kind, extra)
  const byLabel = new Map(metrics.map((m) => [m.label, m]))
  const lacks = new Set(missing.map((label) => (label === '市盈率' ? '市盈率 TTM' : label)))
  const cells: StatCell[] = []
  const idle = isPreOpenQuote(q.time) // 今天还没有行情：由成交算出来的格子留空，不写 0
  for (const label of labels) {
    if (idle && TRADED_CELLS.has(label)) { cells.push({ label, state: 'waiting' }); continue }
    const metric = byLabel.get(label)
    if (metric) cells.push({ label, metric, state: 'value' })
    else if (label === '52 周' && range !== null) cells.push({ label, range, state: 'range' })
    else if (extraPending && (lacks.has(label) || label === '52 周')) cells.push({ label, state: 'waiting' })
    else if (lacks.has(label)) cells.push({ label, state: 'missing', reason: missingReason(label, q, extra) })
  }
  while (cells.length < labels.length) cells.push({ label: `pad-${cells.length}`, state: 'pad' })
  // 即使停牌后前面的指标被收起，也让场内基金的入口留在原位。
  if (kind === 'fund') cells[cells.length - 1] = { label: '收盘差', state: 'value' }
  return cells
}

/** 52 周区间位置（0–100）。 */
export function rangePosition(price: number, lo: number, hi: number): number | null {
  if (!(hi > lo) || !(price > 0)) return null
  return Math.min(100, Math.max(0, ((price - lo) / (hi - lo)) * 100))
}

/** 委比 = (买盘量 − 卖盘量) ÷ (买盘量 + 卖盘量)；委差 = 买盘量 − 卖盘量（手）。 */
export function bookStats(bids: { vol: number }[], asks: { vol: number }[]): { ratio: number; diff: number } | null {
  const b = bids.reduce((s, x) => s + x.vol, 0)
  const a = asks.reduce((s, x) => s + x.vol, 0)
  if (b + a <= 0) return null
  return { ratio: (b - a) / (b + a), diff: b - a }
}

/** 涨跌方向：用于闪烁与配色。 */
export const flashDir = (prev: number | undefined, next: number): 'up' | 'down' | '' =>
  prev === undefined || !(prev > 0) || prev === next ? '' : next > prev ? 'up' : 'down'

/** ↑↓ 在列表里移动（循环）。 */
export function stepIndex(len: number, current: number, delta: number): number {
  if (len <= 0) return -1
  if (current < 0) return delta > 0 ? 0 : len - 1
  return (((current + delta) % len) + len) % len
}

/** 快捷下单的数量：买入按可用资金 × 比例 ÷ 参考价，卖出按可卖数量 × 比例；买入向下取整到整手，卖出全部时允许零股。 */
export function quickQty(o: { side: 'buy' | 'sell'; fraction: number; cash: number; price: number; sellable?: number; lot: number }): number {
  const lot = o.lot > 0 ? o.lot : 100
  if (o.side === 'buy') {
    if (!(o.price > 0) || !(o.cash > 0)) return 0
    return Math.floor((o.cash * o.fraction) / o.price / lot) * lot
  }
  return sellFraction(o.sellable ?? 0, o.fraction, lot)
}

// ---- 多标的标签页 ----

export type WatchTab = { kind: string; code: string; name: string }
export const tabKey = (t: { kind: string; code: string }): string => `${t.kind}:${t.code}`

/** 打开（或切到）一个标的：已在就保留原位置并更新名称；最多 maxTabs 个，超出时去掉最早打开的非当前标签。 */
export function openTab(tabs: WatchTab[], next: WatchTab, maxTabs = 8): WatchTab[] {
  const key = tabKey(next)
  const idx = tabs.findIndex((t) => tabKey(t) === key)
  if (idx >= 0) {
    if (next.name && next.name !== tabs[idx].name) return tabs.map((t, i) => (i === idx ? { ...t, name: next.name } : t))
    return tabs
  }
  const out = [...tabs, next]
  return out.length > maxTabs ? out.slice(out.length - maxTabs) : out
}

/** 给还没有名称的标签补名称（非当前标签不会自己回写，刷新后会一直停在“名称同步中”）；没有可补的返回同一个数组。 */
export function fillTabNames(tabs: WatchTab[], nameOf: (t: WatchTab) => string): WatchTab[] {
  if (tabs.every((t) => t.name)) return tabs
  const next = tabs.map((t) => { const name = t.name || nameOf(t); return name === t.name ? t : { ...t, name } })
  return next.some((t, i) => t !== tabs[i]) ? next : tabs
}

/** 关掉一个标签，返回剩下的标签与应该切到的标签（关掉的是当前标签时切到右边一个，没有就左边一个）。 */
export function closeTab(tabs: WatchTab[], key: string, activeKey: string): { tabs: WatchTab[]; next: WatchTab | null } {
  const idx = tabs.findIndex((t) => tabKey(t) === key)
  if (idx < 0) return { tabs, next: tabs.find((t) => tabKey(t) === activeKey) ?? null }
  const rest = tabs.filter((_, i) => i !== idx)
  if (key !== activeKey) return { tabs: rest, next: rest.find((t) => tabKey(t) === activeKey) ?? null }
  return { tabs: rest, next: rest[idx] ?? rest[idx - 1] ?? null }
}

export function parseTabs(raw: unknown): WatchTab[] {
  if (!Array.isArray(raw)) return []
  return raw.filter((t): t is WatchTab => !!t && typeof t.kind === 'string' && typeof t.code === 'string' && typeof t.name === 'string').slice(0, 8)
}

// ---- 周期 ----

export type WatchPeriod = 'ts' | '5d' | '1m' | '5m' | '15m' | '30m' | '60m' | '1d' | '1w' | '1M'
export const PERIODS: { id: WatchPeriod; label: string }[] = [
  { id: 'ts', label: '分时' }, { id: '5d', label: '五日' }, { id: '1m', label: '1分' }, { id: '5m', label: '5分' }, { id: '15m', label: '15分' },
  { id: '30m', label: '30分' }, { id: '60m', label: '60分' }, { id: '1d', label: '日K' }, { id: '1w', label: '周K' }, { id: '1M', label: '月K' },
]
export const isMinutePeriod = (p: WatchPeriod): p is '1m' | '5m' | '15m' | '30m' | '60m' => p === '1m' || p === '5m' || p === '15m' || p === '30m' || p === '60m'
export const isDailyPeriod = (p: WatchPeriod): p is '1d' | '1w' | '1M' => p === '1d' || p === '1w' || p === '1M'

/** 通达信没有这几只中证指数的分时（2026-12-22 实测返回 0 点，中证1000、中证银行等都有）：只给日 / 周 / 月，不给空的分时页。 */
const NO_MINUTE_INDICES = new Set(['000922', '000985'])
export const hasMinuteChart = (kind: string, code: string): boolean => !(kind === 'index' && NO_MINUTE_INDICES.has(code))

/** 某类标的能看哪些周期：指数只有分时与日/周/月（没有分钟 K 接口），场外基金只有日/周/月。 */
export function periodsFor(kind: string, realtime: boolean): WatchPeriod[] {
  if (kind === 'ofund' || !realtime) return ['1d', '1w', '1M']
  if (kind === 'index') return ['ts', '1d', '1w', '1M']
  return PERIODS.map((p) => p.id)
}

export function parsePeriod(raw: unknown): WatchPeriod {
  return PERIODS.some((p) => p.id === raw) ? (raw as WatchPeriod) : 'ts'
}

/** 进入某个标的时的周期：记住的周期这只标的不支持时退回分时（再不行退回日 K）。 */
export function initialPeriod(kind: string, realtime: boolean, remembered: WatchPeriod, forceDaily = false): WatchPeriod {
  const allowed = periodsFor(kind, realtime)
  if (forceDaily) return '1d'
  if (allowed.includes(remembered)) return remembered
  return allowed.includes('ts') ? 'ts' : '1d'
}

/** F5 在分时与 K 线之间切换（K 线回到上次看的 K 线周期，默认日 K）。 */
export function togglePeriod(current: WatchPeriod, lastKline: WatchPeriod, allowed: WatchPeriod[]): WatchPeriod {
  if (current === 'ts' || current === '5d') return allowed.includes(lastKline) && lastKline !== 'ts' && lastKline !== '5d' ? lastKline : '1d'
  return allowed.includes('ts') ? 'ts' : current
}

// ---- v4 P9：自选列表汇总行 ----

export type SummaryItem = { kind: string; code: string; name: string; pct: number | null; weight?: number | null }
export type SummaryTop = { kind: string; code: string; name: string; pct: number; contrib: number }
export type WatchSummary = {
  /** 列表里的证券数。 */
  total: number
  /** 有今日涨跌（有实时行情）的只数。 */
  quoted: number
  /** 当日加权涨跌（小数）；没有任何行情时为 null。 */
  pct: number | null
  /** true：按持仓市值加权；false：等权平均（自选没有权重）。 */
  weighted: boolean
  /** 对汇总涨跌贡献最大的 3 只（按贡献绝对值），contrib 为贡献（小数，相加等于 pct）。 */
  top: SummaryTop[]
}

type SummarySnap = { price: number; preClose: number; time: string; date: string; trading?: boolean; halted?: boolean; kind?: string; open?: number; volume?: number }

/**
 * 汇总行算哪些、写哪一天。blank：日期早于它的不算进去——最新那条是 9:15 前的空报价，或已经在交易（写“今日”就不能混进昨天的）；
 * 周末、隔夜日期不齐时都算。day：算进去的报价里有早于今天的，写那一天“12-22”，否则写“今日”。
 */
export function summaryScope(snaps: readonly (SummarySnap | undefined)[], today: string): { blank: string; day: string } {
  let newest: SummarySnap | undefined
  for (const q of snaps) if (q && (!newest || q.time > newest.time)) newest = q
  const blank = blankBefore(snaps) || (newest?.trading ? newest.date : '')
  let past = ''
  for (const q of snaps) if (q && q.date < today && q.date > past && summaryPct(q, blank) !== null) past = q.date
  return { blank, day: past ? past.slice(5) : '今日' }
}

/**
 * 一只证券算进汇总的涨跌（比率）；停牌、9:15 前的空报价、当天没有成交、没有昨收时为 null。日期早于 day（summaryScope 的 blank）的也不算：
 * 9:10–9:15 有的已经是今天的空报价、有的还是昨天的，写“今日”就不能把昨天的涨跌算进去。
 */
export function summaryPct(snap: SummarySnap | undefined, day: string): number | null {
  return changeValue(snap, day)
}

/**
 * 当日加权涨跌与贡献最大的 3 只。useWeights=true（持仓）时按 weight（市值）加权，缺权重或权重全为 0 时退回等权；
 * 没有行情的不参与计算，界面写“M/N 只有行情”。
 */
export function watchSummary(items: SummaryItem[], useWeights: boolean): WatchSummary {
  const live = items.filter((it): it is SummaryItem & { pct: number } => typeof it.pct === 'number' && Number.isFinite(it.pct))
  const weighted = useWeights && live.length > 0 && live.every((it) => typeof it.weight === 'number' && it.weight > 0)
  const weights = live.map((it) => (weighted ? (it.weight as number) : 1))
  const sum = weights.reduce((a, b) => a + b, 0)
  if (!live.length || !(sum > 0)) return { total: items.length, quoted: live.length, pct: null, weighted, top: [] }
  const rows = live.map((it, i) => ({ kind: it.kind, code: it.code, name: it.name, pct: it.pct, contrib: (weights[i] / sum) * it.pct }))
  const pct = rows.reduce((a, r) => a + r.contrib, 0)
  const top = [...rows].filter((r) => r.contrib !== 0).sort((a, b) => Math.abs(b.contrib) - Math.abs(a.contrib) || a.code.localeCompare(b.code)).slice(0, 3)
  return { total: items.length, quoted: live.length, pct, weighted, top }
}

/**
 * 逐笔里集合竞价的虚拟撮合（9:15–9:25 每笔 0 手）连续多行时合并成一行“竞价试撮”（取最新一笔的价格，trial 为合并的笔数），
 * 不让 0 手空行挤满逐笔列表。真实成交（含 9:25 的开盘撮合）照常逐行显示。
 */
export function collapseAuctionTicks<T extends { lots: number }>(ticks: T[]): (T & { trial?: number })[] {
  const out: (T & { trial?: number })[] = []
  let pending = 0 // 连续 0 手的笔数
  ticks.forEach((t, i) => {
    if (!(t.lots > 0)) {
      pending += 1
      const next = ticks[i + 1]
      if (!next || next.lots > 0) out.push({ ...t, trial: pending }) // 一段连续 0 手只留最后一笔
      return
    }
    pending = 0
    out.push(t)
  })
  return out
}

/** 序列里最后一个有效值与它的日期（整段回看；报价头与估值页用同一个值，不再只看最近 10 根而显示“—”）。 */
export function lastValued(dates: string[], xs?: (number | null)[]): { value: number | null; date: string } {
  if (!xs) return { value: null, date: '' }
  for (let i = Math.min(xs.length, dates.length) - 1; i >= 0; i--) {
    const v = xs[i]
    if (v !== null && v !== undefined && Number.isFinite(v)) return { value: v, date: dates[i] }
  }
  return { value: null, date: '' }
}

// ---------- v7-W7：自选排序与推流名额 ----------

/** 左栏排序：默认（自选的顺序）/ 涨幅从高到低 / 跌幅从深到浅。 */
export type WatchSort = 'default' | 'up' | 'down'
export const WATCH_SORTS: { key: WatchSort; label: string }[] = [{ key: 'default', label: '默认' }, { key: 'up', label: '涨幅' }, { key: 'down', label: '跌幅' }]
export const parseWatchSort = (v: string | null | undefined): WatchSort => (v === 'up' || v === 'down' ? v : 'default')

/**
 * 按今日涨跌排序（稳定）：涨幅从高到低、跌幅从低到高；还没有涨跌的（取价中、停牌、无实时）排在最后，保持原顺序。
 * 默认排序原样返回同一个数组。
 */
export function sortWatchItems<T>(items: readonly T[], pctOf: (item: T) => number | null | undefined, sort: WatchSort): readonly T[] {
  if (sort === 'default') return items
  const dir = sort === 'up' ? -1 : 1
  return items
    .map((item, i) => ({ item, i, pct: pctOf(item) }))
    .sort((a, b) => {
      const ha = a.pct != null && Number.isFinite(a.pct), hb = b.pct != null && Number.isFinite(b.pct)
      if (ha !== hb) return ha ? -1 : 1
      if (ha && hb && a.pct !== b.pct) return dir * ((a.pct as number) - (b.pct as number))
      return a.i - b.i
    })
    .map((x) => x.item)
}

/**
 * 左栏订阅的上限（v7-W7）：单条推流连接最多 80 只证券（internal/web/stream.go 的 maxEngineQuoteKeys），超了整次被拒。
 * 列表 60 只 + 焦点 1 只，余下约 19 只留给叠在看盘页上的全局订阅：⌘K 证券组 6 只、设告警弹窗 1 只，以及以后加的全局组件。
 * 持仓页、选股页是别的路由（路由不保活，不和看盘页叠加）；持仓 5–20 只在它们自己的页面里也在 80 以内。
 */
export const LIST_TOPIC_CAP = 60

/** 外盘内盘的手数（v7-W7 紧凑写法，右栏窄时不折行）：8,520手、1.23万手、35.6万手、356万手。 */
export function compactLots(n: number): string {
  if (n >= 1e4) return `${(n / 1e4).toFixed(n >= 1e6 ? 0 : n >= 1e5 ? 1 : 2)}万手`
  return `${Math.round(n).toLocaleString('zh-CN')}手`
}

/**
 * 前复权收盘（v7-W7，v5 盘中补测 P2-4）：把复权序列按最后一天折算到最新价位，分红除权前后的价格可比。
 * 52 周最高、最低、区间位置都用这一条（以前位置用复权、最高最低用不复权，茅台除息后写“100% 位置”而最高是 1555）。
 * 复权序列缺失或长度不一致时退回不复权收盘。
 */
export function qfqCloses(close: readonly number[], adjusted: readonly (number | null | undefined)[] | null | undefined, anchor = close.at(-1)): number[] {
  const n = close.length
  if (!adjusted || adjusted.length !== n || !n) return [...close]
  const lastAdj = adjusted[n - 1]
  if (!(typeof lastAdj === 'number' && lastAdj > 0) || !(close[n - 1] > 0)) return [...close]
  const k = (anchor ?? close[n - 1]) / lastAdj
  return adjusted.map((x, i) => (typeof x === 'number' && x > 0 ? x * k : close[i]))
}

/** 最近 250 个交易日（约 52 周）的最高、最低（按 qfqCloses 的口径）；没有数据时为 null。 */
export function range52(closes: readonly number[]): { hi: number; lo: number } | null {
  const w = closes.slice(-250).filter((x) => x > 0)
  return w.length ? { hi: Math.max(...w), lo: Math.min(...w) } : null
}

/** 场内基金代码：手输 #/watch/stock/510300 时按场内基金打开（v5 盘中补测 P2-7）。前缀表只在 newsLogic 一处。 */
export { isExchangeFundCode } from '../../newsLogic.ts'

/**
 * 按已有顺序摆放（v7-W7 跟进，Fable 评审建议 1）：鼠标停在左栏上或键盘焦点在左栏里时，涨跌排序暂停重排，
 * 行按暂停那一刻的顺序摆，免得看准一行正要点时它被挪走。ids 里没有的新行接在后面（保持 items 里的先后），已经不在 items 里的 id 跳过。
 */
export function keepOrder<T>(items: readonly T[], ids: readonly string[], idOf: (item: T) => string): T[] {
  const byId = new Map(items.map((it) => [idOf(it), it]))
  const out: T[] = []
  for (const id of ids) {
    const it = byId.get(id)
    if (it) { out.push(it); byId.delete(id) }
  }
  for (const it of items) if (byId.has(idOf(it))) out.push(it)
  return out
}

/** 左栏涨跌排序冻结的顺序：按哪种排序、哪个分类、几只已有行情时拍下的行 ID。 */
export type SortFreeze = { sort: string; cat: string; ready: number; ids: string[] }

/**
 * H4 P1-3：暂停重排时要不要换一份冻结顺序。不暂停时为 null；换了排序、换了分类、
 * 有行情的只数变了（切分类后行情陆续到齐）时按当前顺序重新拍一次，其余时候沿用原来那份。
 */
export function nextSortFreeze(prev: SortFreeze | null, held: boolean, key: Omit<SortFreeze, 'ids'>, ids: () => string[]): SortFreeze | null {
  if (!held) return null
  if (prev && prev.sort === key.sort && prev.cat === key.cat && prev.ready === key.ready) return prev
  return { ...key, ids: ids() }
}

/** 冻结顺序是否适用于当前排序、分类与行情只数。 */
export function sortFreezeApplies(f: SortFreeze | null, key: Omit<SortFreeze, 'ids'>): f is SortFreeze {
  return !!f && f.sort === key.sort && f.cat === key.cat && f.ready === key.ready
}

/** 左栏列表行所在的容器（MarketList 的 .mlist-rows）；分类标签、排序按钮不算。 */
export const WATCH_ROWS_SELECTOR = '.mlist-rows'

/** 事件目标是否在列表行里（只有悬停或焦点在行上才暂停重排）。 */
export function isWatchRowTarget(target: unknown): boolean {
  const el = target as { closest?: (selector: string) => unknown } | null
  return !!el && typeof el.closest === 'function' && !!el.closest(WATCH_ROWS_SELECTOR)
}
