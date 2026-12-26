// 风险地图与交易计划的纯函数（计划要点按前缀拆节、价位表、K 线图上的价位线、按风险算股数）。单测见 planModel.test.mjs。
// 注意：本文件需能被 node --test 直接导入（只用可擦除的类型语法）。
// 结构参照 GPT-6.3 Astra 的信号格式（MIT）：结论、价位、理由、顾虑、失效条件、可能失败、下一步。
import { usDigits } from './usWatchModel.ts'
import type { AIInsight, RiskMap } from '../../api/types'

/** 计划要点的小节（与后端 plan.go 规则版文本里的前缀一致）。 */
export const PLAN_SECTIONS = ['价位', '涨跌停', '缺的条件', '理由', '顾虑', '失效条件', '可能失败', '下一步'] as const

export type PlanSection = { title: string; text: string }

/** 按“小节：”前缀拆要点；兼容半角冒号与多余空格。对不上任何小节的要点放进 extra。 */
export function planSections(points: string[] | null | undefined): { sections: PlanSection[]; extra: string[] } {
  const sections: PlanSection[] = []
  const extra: string[] = []
  for (const p of points ?? []) {
    const title = PLAN_SECTIONS.find((t) => new RegExp(`^\\s*${t}\\s*[：:]`).test(p))
    if (title) sections.push({ title, text: p.replace(new RegExp(`^\\s*${title}\\s*[：:]\\s*`), '').trim() })
    else extra.push(p)
  }
  return { sections, extra }
}

/** 从结论行里认出结论词（可买 / 观望 / 放弃），认不出时为空串。 */
export function decisionWord(headline: string | null | undefined): '可买' | '观望' | '放弃' | '' {
  const text = headline ?? ''
  let best: '可买' | '观望' | '放弃' | '' = ''
  let at = Infinity
  for (const w of ['可买', '观望', '放弃'] as const) {
    const i = text.indexOf(w)
    if (i >= 0 && i < at) { at = i; best = w }
  }
  return best
}

export const decisionTone = (w: string): 'ok' | 'warn' | 'muted' => (w === '可买' ? 'ok' : w === '观望' ? 'warn' : 'muted')

const pctFrom = (price: number, entry: number) => {
  const v = (price / entry - 1) * 100
  return `${v > 0 ? '+' : v < 0 ? '−' : ''}${Math.abs(v).toFixed(1)}%`
}

export type RiskAlert = { threshold: number; op: 'lte' | 'gte' }
export type RiskRow = { label: string; alert?: RiskAlert; value: string; hint: string; tone?: 'up' | 'down' | 'warn' }

/** 风险地图的金额单位与最小买入单位：A 股元、100 股一手；美股美元、1 股起买。 */
export type RiskUnit = { money: string; lot: number }
export const riskUnit = (currency?: string): RiskUnit => (currency === 'USD' ? { money: '美元', lot: 1 } : { money: '元', lot: 100 })

/** 风险地图卡底部的计算口径。 */
export function riskFootText(risk: RiskMap, unit: RiskUnit = riskUnit()): string {
  const s = risk.settings
  const lot = unit.lot === 1 ? '1 股起买，按股向下取整' : `${unit.lot} 股一手向下取整`
  return `按账户 ${Math.round(s.account).toLocaleString('zh-CN')} ${unit.money}、每笔风险 ${s.riskPct}%、止损 ${s.atrMult} 倍 ATR 计算，${lot}`
}

/** 风险地图的价位与仓位表。digits 是价格小数位，unit 是金额单位与最小买入单位。 */
export function riskRows(risk: RiskMap | null | undefined, digits = 2, unit: RiskUnit = riskUnit()): RiskRow[] {
  if (!risk) return []
  const usd = unit.money === '美元'
  const level = (v: number) => v.toFixed(usd ? usDigits(v) : digits)
  const alert = (v: number, op: RiskAlert['op']) => {
    const threshold = Number(level(v))
    return usd && Number.isFinite(threshold) && threshold > 0 ? { alert: { threshold, op } } : {}
  }
  const p = (v: number) => v.toFixed(digits)
  const rows: RiskRow[] = [
    { label: '参考入场', value: p(risk.entry), hint: '最近一根已收盘日 K 的收盘价' },
    { label: '止损', ...alert(risk.stop, 'lte'), value: `${level(risk.stop)}（${pctFrom(risk.stop, risk.entry)}）`, hint: `入场减 ${risk.settings.atrMult} 倍 ATR（ATR ${p(risk.atr)}）`, tone: risk.stopBelowLimit ? 'warn' : 'down' },
    { label: '第一目标', ...alert(risk.target1, 'gte'), value: `${level(risk.target1)}（${pctFrom(risk.target1, risk.entry)}）`, hint: `入场加每股风险的 ${risk.settings.target1R} 倍`, tone: risk.target1AboveLimit ? 'warn' : 'up' },
    { label: '第二目标', ...alert(risk.target2, 'gte'), value: `${level(risk.target2)}（${pctFrom(risk.target2, risk.entry)}）`, hint: `入场加每股风险的 ${risk.settings.target2R} 倍`, tone: risk.target2AboveLimit ? 'warn' : 'up' },
    { label: '每股风险', value: p(risk.risk), hint: '入场价 − 止损价' },
  ]
  if (risk.shares > 0) {
    rows.push({
      label: '仓位', value: `${risk.shares.toLocaleString('zh-CN')} 股`,
      hint: `占账户 ${risk.positionPct.toFixed(1)}%，触发止损约亏 ${Math.round(risk.riskAmount).toLocaleString('zh-CN')} ${unit.money}${risk.cappedByCash ? '（按风险算的股数超过账户能买的，已按账户截断）' : ''}`,
    })
  } else {
    const short = unit.lot === 1 ? '不够 1 股' : '不够一手'
    rows.push({ label: '仓位', value: short, hint: `按账户 ${Math.round(risk.settings.account).toLocaleString('zh-CN')} ${unit.money}、每笔风险 ${risk.settings.riskPct}% 算不够 ${unit.lot} 股`, tone: 'warn' })
  }
  return rows
}

/** 止损、目标超出下一交易日涨跌停价的提示。 */
export function limitWarnings(risk: RiskMap | null | undefined, digits = 2): string[] {
  if (!risk || !(risk.limitUp > 0)) return []
  const out: string[] = []
  if (risk.stopBelowLimit) out.push(`止损低于下一交易日跌停价 ${risk.limitDown.toFixed(digits)}：单日跌停封死时可能卖不出`)
  if (risk.target1AboveLimit) out.push(`第一目标高于下一交易日涨停价 ${risk.limitUp.toFixed(digits)}：一个交易日内到不了`)
  else if (risk.target2AboveLimit) out.push(`第二目标高于下一交易日涨停价 ${risk.limitUp.toFixed(digits)}：一个交易日内到不了`)
  return out
}

/** 风险地图的价位线；v7-W7 起看盘页另画持仓成本（cost）与价格告警（alert），见 decisionModel。 */
export type PriceLevel = { price: number; title: string; tone: 'entry' | 'stop' | 'target' | 'cost' | 'alert'; edgeText?: string }

/** K 线图上的价位线（入场、止损、两个目标）。 */
export function riskLevels(risk: RiskMap | null | undefined): PriceLevel[] {
  if (!risk) return []
  return [
    { price: risk.entry, title: '入场', tone: 'entry' },
    { price: risk.stop, title: '止损', tone: 'stop' },
    { price: risk.target1, title: '目标1', tone: 'target' },
    { price: risk.target2, title: '目标2', tone: 'target' },
  ]
}

/** 按模拟盘账户净值与每笔风险% 算买入股数（整手向下取整，且不超过可用资金能买的手数）。 */
export function riskQty({ equity, cash, price, risk, riskPct, lot = 100 }: { equity: number; cash: number; price: number; risk: number; riskPct: number; lot?: number }): number {
  if (!(equity > 0) || !(risk > 0) || !(price > 0) || !(riskPct > 0) || !(lot > 0)) return 0
  const byRisk = Math.floor((equity * riskPct) / 100 / risk / lot) * lot
  const byCash = Math.floor(cash / price / lot) * lot
  return Math.max(0, Math.min(byRisk, byCash))
}

/** 计划卡标题旁的模式说明：AI 版写模型名，规则版写“规则版”。 */
export function planModeText(insight: Pick<AIInsight, 'mode' | 'model'> | null): string {
  if (!insight) return ''
  return insight.mode === 'ai' ? `AI${insight.model ? ` · ${insight.model}` : ''}` : '规则版'
}
