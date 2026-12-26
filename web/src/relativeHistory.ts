import type { RelativeHistory } from './api/types'
import { TIE, annualExcess } from './strategyVerdict.ts'

export function historyView(h?: RelativeHistory) {
  if (!h?.from || !h.to) return
  const valid = h.years.filter(y => !y.missing && !y.partial)
  const delta = (y: typeof valid[number]) => annualExcess(y.excess, 0)
  const wins = valid.filter(y => delta(y) > TIE)
  const losses = valid.filter(y => delta(y) < -TIE)
  const ties = valid.length - wins.length - losses.length
  const counts = valid.length ? `${wins.length} 胜 ${losses.length} 负${ties ? ` ${ties} 平` : ''}` : '暂无完整年度'
  const worst = losses.sort((a, b) => a.excess - b.excess)[0]
  const loss = worst ? `${worst.year} 年落后 ${(-worst.excess * 100).toFixed(2)}` : ''
  const still = h.current > 0 && h.current === h.longest
  const time = h.longest >= 242 ? `约 ${(h.longest / 242).toFixed(1)} 年` : `${h.longest} 个交易日`
  const duration = h.longest ? `最长落后${time}${still ? '，仍未收复' : h.current ? `，本次已 ${h.current} 个交易日未收复` : ''}` : ''
  const range = `${h.from} 至 ${h.to}`
  const missing = h.years.filter(y => y.missing).map(y => y.year)
  const tip = [`${range}，对照沪深300 全收益。`,
    '完整年份按扣费后收益率减去指数收益率，差距在 0.1 个百分点以内算平。首尾不足整年的部分只计天数。',
    '用组合净值除以指数净值，数出连续低于前高的交易日。回到前高当天不计入。',
    h.peak && `最长一段从 ${h.peak} 的前高算到 ${h.last}，共 ${h.longest} 个交易日，按每年 242 日折算。`,
    missing.length && `${missing.join('、')} 年没有候选股或有因子整年缺数据，跳过并重新计时。`,
    '历史名单缺少部分退市股，结果可能偏高。'].filter(Boolean).join('\n')
  const line = [`${h.from.slice(0, 4)} 起`, loss ? `最差 ${loss} 点` : counts,
    h.longest && `最长${h.longest < 242 ? ` ${h.longest} 日` : time}${still ? '未收复' : ''}`].filter(Boolean).join(' · ')
  return { line, range, counts, duration, worstYear: worst?.year, loss: loss && `最差 ${loss} 个百分点`, tip }
}
