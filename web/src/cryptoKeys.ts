// v7-W2（方案 0.4 W2、D8）：加密页报价头的“最新”时间、下方面板默认页签、多周期共振点行切周期。纯函数，node --test 见 cryptoKeys.test.mjs。
// 键盘（[ ] 切周期）走 ui/terminalKeys.ts。
import { bjDateTime } from './fmt.ts'

/**
 * 报价头的时间。12-21 盘中实测：推流 09:27 在推、K 线已到 09:00，头部却写“最新 08:00”——读的是最后一根已收盘 K 线的开盘时间。
 *   - 有实时价：写实时价的时间（“最新 12-21 09:27:13 北京”），和现价同一来源；
 *   - 没有实时价：写最后一根 K 线的收盘时间（开盘时间 + 周期，不超过现在），“K 线至 12-21 09:00 北京”；
 *   - 都没有：空串（不显示）。
 */
export function cryptoHeadStamp(input: { tickTime?: string | null; lastT?: number | null; intervalMs: number; now: number }): { text: string; title: string } {
  const tick = input.tickTime ? Date.parse(input.tickTime) : Number.NaN
  if (Number.isFinite(tick)) {
    return { text: `最新 ${bjDateTime(tick, { year: false })} 北京`, title: '实时推流里最近一笔价格的时间（北京时间），和现价同一来源' }
  }
  if (input.lastT != null && Number.isFinite(input.lastT) && input.lastT > 0) {
    const closeAt = Math.min(input.lastT + Math.max(0, input.intervalMs), input.now)
    return { text: `K 线至 ${bjDateTime(closeAt, { year: false, seconds: false })} 北京`, title: '还没收到实时价：这是本地最后一根 K 线的收盘时间（北京时间）' }
  }
  return { text: '', title: '' }
}

export type CryptoBottomTab = 'perp' | 'archive'

/**
 * 下方面板的页签。永续可用时：用户点过按用户的，没点过默认“合约指标”。
 * 永续没开（或这个币不在永续品种里）时只有“归档状态”：“开启永续”只在右栏资金费率卡里出现一次，下方不再放引导（12-21 实测两处重复）。
 */
export function cryptoBottomTab(chosen: CryptoBottomTab | null, perpReady: boolean): CryptoBottomTab {
  return perpReady ? chosen ?? 'perp' : 'archive'
}

/** 周期从短到长（与 ds.KlineIntervals 一致）。 */
const IV_ORDER = ['1m', '3m', '5m', '15m', '30m', '1h', '2h', '4h', '6h', '8h', '12h', '1d', '3d', '1w', '1M']

/**
 * 主图工具条的周期：同步的周期（state.intervals）再补上“4 小时”。多周期共振里有 4 小时，工具条里却没有（12-21 实测），
 * 看到 4 小时背离切不过去。K 线接口按需向交易所补拉没同步的周期，不需要改同步配置。没有同步任何周期（还没开启）时原样返回。
 */
export function cryptoChartIntervals(intervals: readonly string[]): string[] {
  if (!intervals.length || intervals.includes('4h')) return [...intervals]
  const rank = (iv: string) => { const at = IV_ORDER.indexOf(iv); return at < 0 ? IV_ORDER.length : at }
  return [...intervals, '4h'].sort((a, b) => rank(a) - rank(b))
}

/** 共振里的一个周期点了能不能切主图：只有主图工具条里有的周期才行。 */
export function resonancePick(interval: string, intervals: readonly string[]): { ok: boolean; reason: string } {
  return intervals.includes(interval)
    ? { ok: true, reason: '' }
    : { ok: false, reason: '主图工具条里没有这个周期，切不过去' }
}

/**
 * 归档状态表里的一行是不是“按需拉取”（Fable 评审 #145 第 3 条）：不在同步周期（state.intervals）里的周期——
 * 比如工具条补上的 4 小时——只在打开那个周期的图时才向交易所补拉，平时不更新，“最新时间”停在上次打开时，不是同步卡住了。
 */
export function onDemandInterval(interval: string, syncIntervals: readonly string[]): boolean {
  return syncIntervals.length > 0 && !syncIntervals.includes(interval)
}
