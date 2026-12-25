// V10：看盘页实时数据的纯函数（与 React、图表库无关，便于 node --test）。
// 口径与服务端行情引擎（internal/quote）一致：
//   - 分时第 i 个交易分钟（0–239），T 为该分钟结束时刻的 Unix 秒（9:31 … 11:30、13:01 … 15:00）；
//   - K 线 T 为该根结束时刻的 Unix 秒，日线 T 为当日 15:00，label 为日期；
//   - 逐笔 id 当日单调递增，时间只到分钟。

import type { SecuritySeries } from '../../api'
import type { QuoteSnap } from '../../hooks/quoteStoreCore'
import { qfqCloses } from './watchModel.ts'

export type MinutePoint = { i: number; t: number; label: string; price: number; avg: number; vol: number }
export type MinuteEvent = { generation?: string; kind: string; code: string; date: string; preClose: number; seq?: number; full: boolean; synthetic?: boolean; points: MinutePoint[] | null }
export type MinuteState = { generation?: string; seq?: number; date: string; preClose: number; synthetic: boolean; points: MinutePoint[] }

export type Tick = { id: number; time: string; price: number; lots: number; num: number; side: 'buy' | 'sell' | 'neutral' | string }
export type TickEvent = { generation?: string; date?: string; kind: string; code: string; last: number; gap?: boolean; ticks: Tick[] | null }

export type LiveBar = { t: number; label: string; o: number; h: number; l: number; c: number; v: number }
export type BarEvent = { kind: string; code: string; period: string; bar: LiveBar; closed?: LiveBar | null; synthetic?: boolean; recvAt?: number }

export const SESSION_MINUTES = 240

export function acceptsSearchKey(event: Pick<KeyboardEvent, 'key' | 'isComposing' | 'keyCode'>, query: string, answered: string) {
  return !event.isComposing && event.keyCode !== 229 && (event.key === 'Escape' || query === answered)
}

/** 指数在行情引擎里带市场前缀（sh000001 上证指数，与深市 000001 平安银行区分）。399 深、899 北，其余按沪。 */
export function engineCode(kind: string, code: string): string {
  if (kind !== 'index') return code
  if (/^(sh|sz|bj)\d{6}$/.test(code)) return code
  if (!/^\d{6}$/.test(code)) return ''
  if (code.startsWith('399')) return `sz${code}`
  if (code.startsWith('899')) return `bj${code}`
  return `sh${code}`
}

/** 能否从行情引擎拿实时数据（场外基金、海外指数没有）。 */
export function hasRealtime(kind: string, code: string): boolean {
  return (kind === 'stock' || kind === 'fund' || kind === 'index') && engineCode(kind, code) !== ''
}

/** 有没有逐笔、分钟 K、五档：只有个股与场内基金。 */
export const hasDepth = (kind: string): boolean => kind === 'stock' || kind === 'fund'

/** 合并一条分时事件：全量替换；增量按分钟序号替换或追加；换了交易日的增量从这一批重新开始。 */
export function mergeMinute(state: MinuteState | null, ev: MinuteEvent): MinuteState {
  if (state && ev.date < state.date) return state
  const sameDay = state?.date === ev.date
  if (sameDay && state.generation && ev.generation && (ev.generation < state.generation ||
    (ev.generation === state.generation && (ev.seq ?? 0) < (state.seq ?? 0)))) return state
  const version = { generation: ev.generation, seq: ev.seq }
  const incoming = (ev.points ?? []).filter((p) => Number.isInteger(p.i) && p.i >= 0 && p.i < SESSION_MINUTES)
  if (ev.full || !state || state.date !== ev.date) {
    const points = [...incoming].sort((a, b) => a.i - b.i)
    return { ...version, date: ev.date, preClose: ev.preClose || (sameDay ? state.preClose : 0), synthetic: !!ev.synthetic, points }
  }
  const byI = new Map(state.points.map((p) => [p.i, p]))
  for (const p of incoming) byI.set(p.i, p)
  return {
    ...version, date: state.date,
    preClose: ev.preClose || state.preClose,
    synthetic: !!ev.synthetic,
    points: [...byI.values()].sort((a, b) => a.i - b.i),
  }
}

/** 分时里第 i 个交易分钟结束时刻（Unix 秒）；date 为 YYYY-MM-DD（北京时间）。 */
export function minuteSlotTime(date: string, i: number): number {
  const n = i + 1
  const [y, m, d] = date.split('-').map(Number)
  const base = n > 120 ? Date.UTC(y, m - 1, d, 13 - 8, 0) : Date.UTC(y, m - 1, d, 9 - 8, 30)
  return base / 1000 + (n > 120 ? n - 120 : n) * 60
}

/** 一个交易日全部 240 个分钟槽的时间（图表先铺满全天，分时线从左往右长）。 */
export function sessionSlots(date: string): number[] {
  return Array.from({ length: SESSION_MINUTES }, (_, i) => minuteSlotTime(date, i))
}

/** 分时的价格区间按昨收对称（同花顺口径）：返回相对昨收的最大偏离比例，至少 ±1%。 */
export function symmetricSpan(points: { price: number; avg?: number }[], preClose: number, floor = 0.01): number {
  if (!(preClose > 0)) return floor
  let span = 0
  for (const p of points) {
    if (p.price > 0) span = Math.max(span, Math.abs(p.price / preClose - 1))
    if (p.avg && p.avg > 0) span = Math.max(span, Math.abs(p.avg / preClose - 1))
  }
  return Math.max(floor, span * 1.05)
}

/** 合并逐笔：按 id 去重、升序，只保留最近 max 条。 */
export function mergeTicks(list: Tick[], incoming: Tick[] | null | undefined, max = 400): Tick[] {
  if (!incoming?.length) return list
  const byId = new Map(list.map((t) => [t.id, t]))
  for (const t of incoming) if (Number.isFinite(t.id)) byId.set(t.id, t)
  const out = [...byId.values()].sort((a, b) => a.id - b.id)
  return out.length > max ? out.slice(out.length - max) : out
}

/** 外盘（主动买）与内盘（主动卖）手数：按已载入的逐笔统计。 */
export function tickSideTotals(ticks: Tick[]): { buy: number; sell: number; n: number } {
  let buy = 0, sell = 0
  for (const t of ticks) {
    if (t.side === 'buy') buy += t.lots
    else if (t.side === 'sell') sell += t.lots
  }
  return { buy, sell, n: ticks.length }
}

/** 独立 REST 与焦点流的 seq 不可比。保留请求发出后收到的推送，同时补回早盘历史。 */
export function minuteSnapshot(state: MinuteState | null, ev: MinuteEvent, updates: MinuteState | null) {
  if (state && ev.date < state.date) return state
  if (!updates || ev.date > updates.date) return mergeMinute(state, ev)
  if (ev.date < updates.date) return state
  if (ev.generation && ev.generation === updates.generation && (ev.seq ?? 0) >= (updates.seq ?? 0)) return mergeMinute(state, ev)
  if (state && ev.generation && state.generation && ev.generation !== state.generation) return state
  // 同流旧帧只补缺失的分钟。不同来源没有可比序号，快照补底，再重放在途推送。
  if (state && ev.generation && ev.generation === state.generation) {
    return mergeMinute(mergeMinute(null, ev), { ...ev, ...state, full: false })
  }
  const base = mergeMinute(state, { ...ev, full: false })
  return mergeMinute(base, { ...ev, ...updates, full: false })
}

export function minuteBuffer(limit = 320) {
  let pending: LiveBar[] | null = []
  return {
    push(ev: BarEvent) {
      if (pending) pending = applyBarEvent(pending, ev).bars.slice(-limit)
    },
    fail() { pending = null },
    finish(history: LiveBar[]) {
      const bars = mergeBars(history, pending ?? [])
      pending = null
      return bars
    },
  }
}

export type BarOp = 'none' | 'update' | 'append' | 'reset'

/**
 * 把一条 bar 事件并入已有 K 线（按 t 升序）。先写入换根时带出的上一根最终值，再写当前这根：
 *   - 与最后一根同一时刻：原地更新（update）；
 *   - 比最后一根新：追加（append）；
 *   - 更早且已有：替换那一根（reset，图表需要整体重设）；更早但没有：忽略。
 */
export function applyBarEvent(bars: LiveBar[], ev: Pick<BarEvent, 'bar' | 'closed'>): { bars: LiveBar[]; op: BarOp } {
  let out = bars
  let op: BarOp = 'none'
  const put = (bar: LiveBar | null | undefined) => {
    if (!bar || !(bar.t > 0)) return
    const last = out[out.length - 1]
    if (!last || bar.t > last.t) {
      out = [...out, bar]
      op = op === 'reset' ? 'reset' : 'append'
      return
    }
    if (bar.t === last.t) {
      if (sameBar(last, bar)) return
      out = [...out.slice(0, -1), bar]
      if (op === 'none') op = 'update'
      return
    }
    const idx = out.findIndex((b) => b.t === bar.t)
    if (idx < 0 || sameBar(out[idx], bar)) return
    out = [...out.slice(0, idx), bar, ...out.slice(idx + 1)]
    op = 'reset'
  }
  put(ev.closed)
  put(ev.bar)
  return { bars: out, op }
}

const sameBar = (a: LiveBar, b: LiveBar) => a.o === b.o && a.h === b.h && a.l === b.l && a.c === b.c && a.v === b.v

/** REST 拉到的历史 K 线与实时并入的 K 线合并（按 t 去重，实时的优先）。 */
export function mergeBars(history: LiveBar[], live: LiveBar[]): LiveBar[] {
  if (!live.length) return history
  const byT = new Map(history.map((b) => [b.t, b]))
  for (const b of live) byT.set(b.t, b)
  return [...byT.values()].sort((a, b) => a.t - b.t)
}

/** 同一份快照依据同时供 K 线、报价头、概况使用。通达信时间是接收时间，不能单独证明除权。 */
export function dailySnapshot(snap: QuoteSnap) {
  const { date, time, source, exchangeTime, suspect, open, volume, preClose: pc } = snap
  return { date, time, source, exchangeTime, suspect, open, volume, pc }
}

export function dailyCaption(title: string, defer: boolean, live: boolean) {
  return defer ? { title: title + ' · 日线衔接待确认，暂不拼接实时价' }
    : { title, liveNote: live ? '当前这根实时' : undefined }
}

export function dailyBasis(data: SecuritySeries, mode: 'none' | 'qfq' | 'hfq', live: ReturnType<typeof dailySnapshot> | null) {
  const last = data.close.at(-1) ?? 0
  const pc = live?.pc ?? 0
  const append = !!live && live.date > (data.dates.at(-1) ?? '') && (data.kind === 'stock' || data.kind === 'fund')
  const validAnchor = data.adjusted.length === data.close.length && (data.adjusted.at(-1) ?? 0) > 0
  const clock = live?.time?.startsWith(live.date + ' ') && /^([01]\d|2[0-3]):[0-5]\d:[0-5]\d$/.test(live.time.slice(11))
    ? live.time.slice(11, 16) : ''
  // 盘前带量的快照可能是昨收。无交易所时间时只允许开盘后、有成交且无需重新定锚的行情。
  const confirmed = live?.source === 'tencent' ? live.exchangeTime === true && clock >= '09:25'
    : live?.source === 'tdx' && clock >= '09:30' && live.open > 0 && live.volume > 0 && pc === last
  const defer = append && (!confirmed || live.suspect || (mode !== 'none' &&
    (live.date !== data.nextSession || !(pc > 0) || !(last > 0) || !validAnchor)))
  const anchor = append && !defer ? pc : last
  const prices = mode === 'none' ? data.close : mode === 'hfq' || data.kind === 'ofund' ? data.adjusted
    : qfqCloses(data.close, data.adjusted, anchor)
  const ratio = mode === 'hfq' && anchor > 0 ? (prices.at(-1) ?? anchor) / anchor : 1
  return { prices, ratio, defer }
}

/** a：成交额（元），数据源没给时缺省或为 null。pc：前收（与 c 同一复权口径），缺省表示没给，null 表示算不出。 */
export type DailyRow = { date: string; o: number | null; h: number | null; l: number | null; c: number; v: number | null; a?: number | null; pc?: number | null }
export type PeriodBar = { date: string; o: number | null; h: number | null; l: number | null; c: number; v: number | null; a?: number | null; pc?: number | null }

/**
 * 日线的前收列：第 i 天的前收 = 当天收盘 ÷（复权价当天 ÷ 复权价前一天）。复权价的比值是含分红送转的真实涨跌，
 * 所以不复权口径下除权除息日的前收是除权后的昨收（和交易所、报价头一致），而不是上一根未除权的收盘。
 * 复权口径（前复权、后复权）下等于上一根收盘。第一天、复权价缺失或不为正时为 null。
 */
export function prevCloseColumn(prices: readonly number[], adjusted: readonly (number | null | undefined)[]): (number | null)[] {
  return prices.map((c, i) => {
    const a = adjusted[i], b = i > 0 ? adjusted[i - 1] : null
    if (i === 0 || a == null || b == null || !(a > 0) || !(b > 0) || !(c > 0)) return null
    return c / (a / b)
  })
}

/**
 * 哪几根只有收盘价（本地日线缺开高低与成交量）：图上照样画收盘价一横占位，图例不把收盘价冒充成开高低。
 * 全都有开高低时返回 undefined。
 */
export function closeOnlyFlags(rows: { o: number | null; h: number | null; l: number | null }[]): boolean[] | undefined {
  const flags = rows.map((r) => r.o === null || r.h === null || r.l === null)
  return flags.some(Boolean) ? flags : undefined
}

/** 周 K 的分组键：ISO 周（周一为一周开始），用该周周一的日期表示。 */
export function weekKey(date: string): string {
  const [y, m, d] = date.split('-').map(Number)
  const t = new Date(Date.UTC(y, m - 1, d))
  const dow = (t.getUTCDay() + 6) % 7
  t.setUTCDate(t.getUTCDate() - dow)
  return t.toISOString().slice(0, 10)
}

/** 日线合成周 K / 月 K：开取第一天、收取最后一天、高低取极值、量与额求和、前收取第一天的前收；标签用该周期最后一个交易日。 */
export function aggregateDaily(rows: DailyRow[], period: 'week' | 'month'): PeriodBar[] {
  const out: PeriodBar[] = []
  let key = ''
  for (const r of rows) {
    const k = period === 'week' ? weekKey(r.date) : r.date.slice(0, 7)
    const cur = out[out.length - 1]
    if (!cur || k !== key) {
      const bar: PeriodBar = { date: r.date, o: r.o, h: r.h, l: r.l, c: r.c, v: r.v }
      if (r.a != null) bar.a = r.a
      if (r.pc !== undefined) bar.pc = r.pc
      out.push(bar)
      key = k
      continue
    }
    cur.date = r.date
    cur.c = r.c
    if (cur.o === null) cur.o = r.o
    if (r.h !== null) cur.h = cur.h === null ? r.h : Math.max(cur.h, r.h)
    if (r.l !== null) cur.l = cur.l === null ? r.l : Math.min(cur.l, r.l)
    if (r.v !== null) cur.v = (cur.v ?? 0) + r.v
    if (r.a != null) cur.a = (cur.a ?? 0) + r.a
  }
  return out
}

/**
 * 把当日实时日 K（来自 bar:…:1d 或报价）并入日线：日期比最后一根新就追加，同一天就覆盖。
 * ratio 是复权换算系数（前复权为 1；后复权为最后一根的后复权价 / 不复权价）。
 */
export function withLiveDaily(rows: DailyRow[], live: { date: string; o: number; h: number; l: number; c: number; v: number; a?: number; pc?: number } | null, ratio = 1): DailyRow[] {
  if (!live || !live.date || !(live.c > 0)) return rows
  const o = (live.o > 0 ? live.o : live.c) * ratio
  const h = Math.max(live.h > 0 ? live.h : live.c, live.o > 0 ? live.o : live.c, live.c) * ratio
  const l = Math.min(live.l > 0 ? live.l : live.c, live.o > 0 ? live.o : live.c, live.c) * ratio
  const row: DailyRow = { date: live.date, o, h, l, c: live.c * ratio, v: live.v }
  if (live.a !== undefined && live.a > 0) row.a = live.a // 成交额是钱，不随复权换算
  // 实时那根的前收用行情快照的昨收（除权日已是除权后的昨收，和报价头一致），按复权系数换算。
  if (live.pc !== undefined) row.pc = live.pc > 0 ? live.pc * ratio : null
  const last = rows[rows.length - 1]
  if (!last || live.date > last.date) return [...rows, row]
  if (live.date === last.date) return [...rows.slice(0, -1), row]
  return rows
}

/** 去掉某一天的分钟 K（label 为 YYYY-MM-DD HH:MM）；day 为空时原样返回。今天还没有成交时，行情源仍会给昨收占位的分钟 K，画出来就是假的。 */
export function withoutDay<T extends { label: string }>(bars: T[], day: string): T[] {
  return day && bars.some((b) => b.label.startsWith(day)) ? bars.filter((b) => !b.label.startsWith(day)) : bars
}

/** “HH:MM”（该分钟结束时刻）→ 交易分钟序号 0–239；9:30 及以前的集合竞价并入第 0 分钟；午休与盘后返回 -1。 */
export function minuteIndexOfClock(hhmm: string): number {
  const [h, m] = hhmm.split(':').map(Number)
  if (!Number.isFinite(h) || !Number.isFinite(m)) return -1
  const t = h * 60 + m
  if (t >= 555 && t <= 571) return 0 // 9:15–9:31
  if (t > 571 && t <= 690) return t - 571
  if (t > 780 && t <= 900) return 120 + t - 781
  return -1
}

export type FiveDay = { date: string; preClose: number; points: MinutePoint[] }

/**
 * 1 分钟 K（label 为“YYYY-MM-DD HH:MM”，北京时间该分钟结束时刻）整理成最近 maxDays 个交易日的分时。
 * 每天的昨收是前一天最后一分钟的收盘；第一天用 firstPreClose（来自日线），没有就用当天第一分钟的价格。
 * 均价按分钟收盘价 × 成交量累计估算（分钟 K 不带成交额），图上注明。
 */
export function daysFromMinuteBars(bars: { label: string; c: number; v: number; t?: number }[], firstPreClose: (date: string) => number, maxDays = 5): FiveDay[] {
  const byDate = new Map<string, { label: string; c: number; v: number }[]>()
  for (const b of bars) {
    const date = b.label.slice(0, 10)
    if (!/^\d{4}-\d{2}-\d{2}$/.test(date) || !(b.c > 0)) continue
    const list = byDate.get(date) ?? []
    list.push(b)
    byDate.set(date, list)
  }
  const dates = [...byDate.keys()].sort()
  const keep = dates.slice(-maxDays)
  const out: FiveDay[] = []
  let prevClose = 0
  for (const date of dates) {
    const list = byDate.get(date)!.sort((a, b) => a.label.localeCompare(b.label))
    const keepDay = keep.includes(date)
    if (keepDay) {
      let amt = 0, vol = 0
      const byI = new Map<number, MinutePoint>()
      for (const b of list) {
        const i = minuteIndexOfClock(b.label.slice(11, 16))
        if (i < 0) continue
        amt += b.c * b.v
        vol += b.v
        byI.set(i, { i, t: minuteSlotTime(date, i), label: b.label.slice(11, 16), price: b.c, avg: vol > 0 ? amt / vol : b.c, vol: b.v })
      }
      const pre = prevClose > 0 ? prevClose : firstPreClose(date) || list[0].c
      out.push({ date, preClose: pre, points: [...byI.values()].sort((a, b) => a.i - b.i) })
    }
    prevClose = list[list.length - 1].c
  }
  return out
}

/** 北京时间 “YYYY-MM-DD HH:MM:SS” → Unix 秒；格式不对返回 null。 */
export function beijingSeconds(stamp: string): number | null {
  const m = /^(\d{4})-(\d{2})-(\d{2})[ T](\d{2}):(\d{2})(?::(\d{2}))?/.exec(stamp)
  if (!m) return null
  const [, y, mo, d, h, mi, s] = m.map(Number)
  return Date.UTC(y, mo - 1, d, h - 8, mi, s || 0) / 1000
}

/**
 * v7-W7（H1 评审转来）：分时的分钟点按结束时刻标注（“09:31”是 09:30–09:31 这一分钟），这个口径不改，只改显示：
 * - 09:30 开盘前（快照时刻早于 09:30:00）第一个点是集合竞价：09:25 撮合之后写“09:25 撮合”，09:25 之前（试撮）写快照时刻，
 *   都不出现“09:31”，也不写还没到的时刻；
 * - 正在走的那一分钟（快照时刻落在这一分钟里）写快照的实际时刻，如“10:03:27”，不写还没到的“10:04”。
 * 其余返回 null，用默认的结束时刻。slotEnd 是分钟槽的结束时刻（Unix 秒，minuteSlotTime 的口径）；
 * snapTime 是快照时刻（北京时间 “YYYY-MM-DD HH:MM:SS”），日期与分时日期不同时不改。
 */
export function liveSlotLabel(slotEnd: number, date: string, snapTime: string | undefined): string | null {
  if (!snapTime || snapTime.slice(0, 10) !== date) return null
  const snap = beijingSeconds(snapTime)
  if (snap === null) return null
  const open = minuteSlotTime(date, 0) - 60 // 09:30:00
  if (slotEnd === open + 60 && snap < open) return snap >= open - 300 ? '09:25 撮合' : snapTime.slice(11, 19)
  if (snap >= slotEnd - 60 && snap < slotEnd) return snapTime.slice(11, 19)
  return null
}

/**
 * 五日分时：今天这一天换成实时分时（更及时，且带真实均价）。
 * 指数的实时分时点的量是成交额（元，通达信指数分时口径），和前几天 1 分钟 K 的成交量不是一个单位：
 * 指数今天只取实时点的时间、价格与均价，量沿用 1 分钟 K 同一分钟的那份（1 分钟 K 还没有的分钟记 0），五天同一单位。
 * 个股、基金的实时点量本来就是股，整天替换。返回新数组，不改入参。
 */
export function withLiveToday(days: FiveDay[], live: { date: string; preClose: number; points: MinutePoint[] } | null, index: boolean, maxDays = 5): FiveDay[] {
  if (!live || !live.points.length) return days
  const out = [...days]
  const idx = out.findIndex((d) => d.date === live.date)
  let points = live.points
  if (index) {
    const volByI = new Map((idx >= 0 ? out[idx].points : []).map((p) => [p.i, p.vol]))
    points = live.points.map((p) => ({ ...p, vol: volByI.get(p.i) ?? 0 }))
  }
  if (idx >= 0) {
    const seen = new Set(points.map(p => p.i))
    const missing = out[idx].points.filter(p => !seen.has(p.i))
    if (missing.length) points = [...missing, ...points].sort((a, b) => a.i - b.i)
  }
  const today: FiveDay = { date: live.date, preClose: live.preClose || out[idx]?.preClose || 0, points }
  if (idx >= 0) out[idx] = today
  else if (!out.length || live.date > out[out.length - 1].date) { out.push(today); if (out.length > maxDays) out.shift() }
  return out
}
