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
 * 下方面板的页签：用户点过就按用户的；没点过时永续可用默认“合约指标”，没开（或这个币不在永续品种里）默认“归档状态”——
 * “开启永续”只在右栏资金费率卡里出现一次，不在下方再放一份（12-21 实测两处重复）。
 */
export function cryptoBottomTab(chosen: CryptoBottomTab | null, perpReady: boolean): CryptoBottomTab {
  return chosen ?? (perpReady ? 'perp' : 'archive')
}

/** 共振里的一个周期点了能不能切主图：只有主图周期里有的才行（4 小时由 1 小时线合成，主图没同步时切不过去）。 */
export function resonancePick(interval: string, intervals: readonly string[]): { ok: boolean; reason: string } {
  return intervals.includes(interval)
    ? { ok: true, reason: '' }
    : { ok: false, reason: '主图没有同步这个周期的 K 线，切不过去；共振里的 4 小时由 1 小时线合成' }
}
