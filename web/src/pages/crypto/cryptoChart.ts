import type { CryptoKlineMeta, CryptoKlinesResponse, CryptoTick, CryptoUnavailable, Kline } from '../../api'
import { mergeTail, recoverClosedTail } from '../../kline/recoverTail.ts'
import { acceptChartTick, cryptoTopic, effectiveVenue, matchesChartSource } from './cryptoVenue.ts'

type Query = { symbol: string; interval: string; venue: string; market: string; duration: number }
type Read = (symbol: string, interval: string, to: number, limit: number, live: boolean | 'local', venue: string, market: string) => Promise<CryptoKlinesResponse>
type Minute = { symbol: string; market?: string; venue?: string; bar: Kline; closed: boolean }
type Chart = {
  meta: CryptoKlineMeta | null; bars: Kline[]; closed?: Kline; topic: string
  liveTick?: { tick: CryptoTick; pushed: boolean }; unavailable?: CryptoUnavailable
  more: boolean; loading: boolean; loadingMore: boolean; historyGap: boolean; error: string
}
const empty: Chart = { meta: null, bars: [], closed: undefined, liveTick: undefined, unavailable: undefined, topic: '', more: false, loading: false, loadingMore: false, historyGap: false, error: '' }

// 每组页面选择独享一张图。同一选择下整图重取也换代，成功才同时换数据、来源和订阅。
export function createCryptoChart({ symbol, interval, venue, market, duration }: Query, read: Read, warn: (message: string) => void) {
  let view = empty
  const listeners = new Set<() => void>()
  function update(patch: Partial<Chart>) {
    view = { ...view, ...patch }
    if (patch.closed && view.liveTick && Date.parse(view.liveTick.tick.time) < patch.closed.t + duration) view.liveTick = undefined
    listeners.forEach(fn => fn())
  }
  let generation = 0
  let syncing: AbortController | undefined
  let missingFrom = 0, openMinute = 0
  let lastTick: CryptoTick | null = null
  function stop() {
    generation++
    syncing?.abort()
    syncing = undefined
  }
  async function reload(local = false) {
    stop()
    const id = generation
    update({ loading: true, loadingMore: false })
    try {
      const r = await read(symbol, interval, 0, 600, local ? 'local' : true, venue, market)
      if (id !== generation) return
      const { klines: bars, more, ...meta } = r
      const actual = effectiveVenue(meta)
      if (!bars.length || !actual) {
        if (view.topic) throw new Error('未取到新图，保留原行情')
        update({ ...empty, meta })
        return
      }
      if (local && view.topic && actual !== venue) return
      missingFrom = openMinute = 0
      lastTick = null
      const now = Date.now()
      const closed = bars.findLast(b => b.t + duration <= now)
      update({ ...empty, meta, bars, more, closed, topic: cryptoTopic(meta, market, symbol) })
    } catch (e) {
      if (id === generation) update({ error: (e as Error).message })
    } finally {
      if (id === generation && view.loading) update({ loading: false })
    }
  }

  async function older() {
    const actual = effectiveVenue(view.meta)
    const before = view.bars[0]?.t
    if (!actual || !before || !view.more || view.loading || view.loadingMore) return
    const id = generation
    update({ loadingMore: true })
    try {
      const r = await read(symbol, interval, before, 500, false, actual, market)
      if (generation !== id) return
      if (r.klines.length && effectiveVenue(r) !== actual) throw new Error('更早的 K 线来自其他交易所，未拼入当前图表')
      const fresh = r.klines.filter(b => b.t < view.bars[0].t)
      update(fresh.length ? { bars: [...fresh, ...view.bars], more: r.more } : { more: false })
    } catch (e) {
      if (generation === id) update({ error: (e as Error).message })
    } finally {
      if (generation === id) update({ loadingMore: false })
    }
  }

  // 临时报价跨过收盘时刻也不能自行转正。只有历史、补尾和明确收盘的分钟线可推进收盘价。
  const confirm = (bar: Kline) => !view.closed || bar.t >= view.closed.t ? bar : view.closed
  async function syncTail() {
    const actual = effectiveVenue(view.meta)
    if (!actual || syncing || view.loading) return
    const controller = syncing = new AbortController()
    const { signal } = controller
    missingFrom ||= view.bars.at(-1)?.t ?? 0
    try {
      const result = await recoverClosedTail(missingFrom, duration, async to => {
        const r = await read(symbol, interval, to, to ? 500 : 20, !to, actual, market)
        if (signal.aborted || effectiveVenue(r) !== actual) throw new Error()
        return { bars: r.klines, more: r.more, next: r.klines[0]?.t ?? 0 }
      }, { signal })
      if (signal.aborted) return
      missingFrom = result.nextAnchor
      if (result.historyGap) update({ historyGap: true })
      else if (result.gap) warn('交易所 K 线尚未更新到最近收盘')
      const last = result.bars.at(-1)
      // 补尾只返回已收盘的根，也要覆盖请求途中重放的临时报价。
      if (last) update({ closed: confirm(last), bars: mergeTail(view.bars, view.bars, result.bars) })
    } catch {
      if (!signal.aborted) warn('未能从当前交易所补齐 K 线')
    } finally { if (syncing === controller) syncing = undefined }
  }

  function tick(tick: CryptoTick, topic: string) {
    if (!acceptChartTick(tick, lastTick, view.meta, market, symbol)) return
    const t = Math.floor(Date.parse(tick.time) / duration) * duration
    if (view.closed && t <= view.closed.t) return
    lastTick = tick
    const { bars } = view
    const last = bars.at(-1)
    const quote = { liveTick: { tick, pushed: !!topic }, unavailable: undefined }
    if (!last || t < last.t || t === openMinute) return update(quote)
    if (t > last.t && last.t !== view.closed?.t) void syncTail()
    const c = tick.price
    if (t === last.t) return update({ ...quote, bars: [...bars.slice(0, -1), { ...last, c, h: Math.max(last.h, c), l: Math.min(last.l, c) }] })
    const o = t - last.t === duration ? last.c : c
    update({ ...quote, bars: [...bars, { t, o, h: Math.max(o, c), l: Math.min(o, c), c, v: NaN, q: NaN }] })
  }

  function minute(event: Minute) {
    if (interval !== '1m' || !matchesChartSource(event, view.meta, market, symbol)) return
    const { bar } = event
    if (!event.closed && view.closed && bar.t <= view.closed.t) return
    const bars = view.bars.slice()
    const last = bars.at(-1)
    if (!last || bar.t > last.t) bars.push(bar)
    else if (bar.t === last.t) bars[bars.length - 1] = bar
    else if (event.closed && bars.at(-2)?.t === bar.t) bars[bars.length - 2] = bar
    else return
    if (!event.closed) {
      if (last && bar.t > last.t && last.t !== view.closed?.t) void syncTail()
      openMinute = bar.t
    }
    update({ bars, closed: event.closed ? confirm(bar) : view.closed })
  }
  function unavailable(u: CryptoUnavailable) {
    if (!matchesChartSource(u, view.meta, market, symbol)) return
    if (u.purpose === 'bar') openMinute = 0
    if (!u.purpose || u.purpose === 'quote') update({ liveTick: undefined, unavailable: u })
  }
  return {
    get: () => view, subscribe(fn: () => void) { listeners.add(fn); return () => { listeners.delete(fn) } },
    reload, stop, older, syncTail, clearTick: () => update({ liveTick: undefined }),
    handlers: { crypto_tick: tick, crypto_bar: minute, crypto_unavailable: unavailable },
  }
}
