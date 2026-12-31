import { signedPct } from './fmt.ts'

type LiveSample = { matured?: number; minSamples?: number; excessN?: number; verdict?: string; note?: string }

export function entryCoverage(days?: number): string {
  return days && days > 0 ? `覆盖 ${days.toLocaleString('zh-CN')} 个入场日` : ''
}

/** 其他信号仍看到期数。我的策略只看有实际超额的次数，真实零值也计入。 */
export function liveSamples(live?: LiveSample | null) {
  const need = live?.minSamples || 30
  const matured = live?.matured ?? 0
  const comparable = live?.excessN ?? matured
  const split = comparable !== matured
  const progress = split ? `到期 ${matured} · 可比 ${comparable}/${need}` : `到期 ${matured}/${need}`
  const verdict = !live?.note && comparable >= need ? live?.verdict : undefined
  return { need, matured, comparable, split, progress, verdict }
}

export function strategyComparison(live: LiveSample & { avgExcess?: number | null }, kind?: string) {
  const { verdict } = liveSamples(live)
  if (verdict !== 'win' && verdict !== 'lose' && verdict !== 'tie') return ''
  const baseline = kind === 'rotation' ? '标的池等权' : kind === 'multifactor' ? '沪深300 全收益（含分红）' : '满仓持有标的'
  if (verdict === 'tie') return `与${baseline}持平`
  const word = verdict === 'win' ? '跑赢' : '跑输'
  return live.avgExcess == null ? word : `${word}${baseline} ${signedPct(live.avgExcess)}`
}
