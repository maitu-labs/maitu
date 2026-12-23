// 一份报价的“今日涨跌”该写什么：全站（看盘页自选、选股页、⌘K、资讯页、今日页）共用这一处判断。可被 node --test 直接导入。
import { isPreOpenQuote } from './preOpenQuote.ts'

/** 秒级时间：取 “YYYY-MM-DD HH:MM:SS” 的时分秒。 */
export const clockOf = (time: string): string => (time.length >= 19 ? time.slice(11, 19) : time)

/**
 * 快照那一天 9:30 之后（或停牌）一笔都没成交：没有开盘价、成交量为 0，行情源给的“现价”就是前一次收盘。
 * 这时不写涨跌、不写“交易中”，也不画那一天的分时和 K 线。指数不算；开盘前与集合竞价不算（价格是试撮价）。
 * 只看快照自己，不比对今天：周末、次日盘前看到的是上一交易日的快照，那天的假 K 线同样不能画；要写“今天”的文字用 noTradeNote。
 * 后端同一条规则：internal/web/home_myday.go 的 noTradeQuote，改一处要一起改。
 */
export function noTrade(q: { kind?: string; price?: number; open?: number; volume?: number; time: string; halted?: boolean } | undefined): boolean {
  return !!q && q.kind !== 'index' && (q.price ?? 0) > 0 && q.open === 0 && q.volume === 0 && (!!q.halted || clockOf(q.time) >= '09:30')
}

/** 零成交的说明：price 用于价格旁，chart 用于分时的位置。快照不是今天的写那天的日期，不写“今天”；收盘后不写“还没有”。 */
export function noTradeNote(q: { date: string; time: string; halted?: boolean }, today: string): { price: string; chart: string } {
  const day = q.date === today ? '今天' : `${q.date.slice(5)} `
  if (q.halted) return { price: `${day}停牌，价格是前一次收盘`, chart: `${day}停牌，没有分时` }
  if (q.date === today && clockOf(q.time) < '15:00') return { price: '今天还没有成交，价格是昨收', chart: '今天还没有成交，成交后显示分时' }
  return { price: `${day}没有成交，价格是前一次收盘`, chart: `${day}没有成交，没有分时` }
}

/** 9:15 前的空报价：时刻在 9:15 前，而且没有成交。带着成交量的是上一交易日的收盘（通达信报价的时刻是收到它的时间，隔夜也会早于 9:15）。 */
function isEmptyQuote(q: { time: string; open?: number; volume?: number }): boolean {
  return isPreOpenQuote(q.time) && !((q.open ?? 0) > 0) && !((q.volume ?? 0) > 0)
}

/**
 * 同一个列表里，日期早于哪一天的行要留空涨跌；为空表示都照常写。只有最新那条是 9:00–9:15 的空报价时才有：
 * 行情源换到了今天，还停在昨天的行不能和它混着写。周末、隔夜某只由通达信补报价时，它的日期也会比其余的新，那不算，涨跌都照常。
 */
export function blankBefore(quotes: readonly ({ time?: string; open?: number; volume?: number } | undefined)[]): string {
  let newest: { time: string; open?: number; volume?: number } | undefined
  for (const q of quotes) if (q?.time && (!newest || q.time > newest.time)) newest = { ...q, time: q.time }
  return newest && isEmptyQuote(newest) && clockOf(newest.time) >= '09:00' ? newest.time.slice(0, 10) : ''
}

export type ChangeQuote = {
  kind?: string; price?: number | null; preClose?: number | null
  /** 涨跌（比率）；没有给昨收时用它。 */
  changePct?: number | null
  time?: string; open?: number; volume?: number; halted?: boolean
  /** 接口已判好的零成交（不带开盘价和成交量的接口）。 */
  noTrade?: boolean
}
/** value：写涨跌；halted、noTrade：写 text；none：留空。 */
export type QuoteChange = { state: 'value'; pct: number } | { state: 'halted' | 'noTrade'; text: string } | { state: 'none' }

const NONE: QuoteChange = { state: 'none' }

/**
 * 顺序：停牌（9:15 之前也写）→ 日期早于 day 的留空（9:10–9:15 同一个列表里有的已经是今天的空报价、有的还是昨天的）→
 * 9:15 之前的空报价留空 → 当天没有成交写“无成交”→ 涨跌。day 由 blankBefore 给，为空时不比日期。
 */
export function quoteChange(q: ChangeQuote | null | undefined, day = ''): QuoteChange {
  if (!q) return NONE
  if (q.halted) return { state: 'halted', text: '停牌' }
  const time = q.time ?? ''
  if (day && time && time.slice(0, 10) < day) return NONE
  if (isEmptyQuote({ time, open: q.open, volume: q.volume })) return NONE
  if (q.noTrade || noTrade({ kind: q.kind, price: q.price ?? 0, open: q.open, volume: q.volume, time })) return { state: 'noTrade', text: '无成交' }
  const pct = q.preClose == null ? q.changePct : q.preClose > 0 && (q.price ?? 0) > 0 ? q.price! / q.preClose - 1 : null
  return pct != null && Number.isFinite(pct) ? { state: 'value', pct } : NONE
}

/** 只要数值（排序、汇总用）；停牌、无成交、留空都是 null。 */
export function changeValue(q: ChangeQuote | null | undefined, day = ''): number | null {
  const c = quoteChange(q, day)
  return c.state === 'value' ? c.pct : null
}
