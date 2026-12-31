import type { SimOrderInput, SimProposal, SimProposalV6, SimView } from './api/types/sim.ts'
import { pct } from './fmt.ts'

type WeightRow = { text: string; tip: string }
export type ProposalWeights = { rows: Map<string, WeightRow>; pending: number }
const qty = (n: number) => n.toLocaleString('zh-CN', { maximumFractionDigits: 2 })
const positive = (n: number | undefined): n is number => n != null && Number.isFinite(n) && n > 0

// 全账户持仓已含手工和别的策略。只叠加这份提案，不再加 protected，也不用含挂单的风控占用。
export function proposalWeights(p: SimProposal | SimProposalV6, view?: SimView): ProposalWeights | undefined {
  if (p.status !== 'pending' || p.mode !== 'proposal' || !view || p.accountId !== view.account.id) return
  const { plan, signalDate } = p
  const { state } = view
  const positions = state.positions ?? []
  const pending = view.orders.filter(o => o.status === 'pending')
  const last = state.curve?.at(-1)
  const grouped = new Map<string, SimOrderInput[]>()
  for (const order of plan.orders ?? []) {
    const list = grouped.get(order.code) ?? []
    list.push(order)
    grouped.set(order.code, list)
  }
  const rows = new Map<string, WeightRow>()
  for (const [code, orders] of grouped) {
    const held = positions.filter(h => h.code === code)
    const kind = orders[0].kind
    const missing = (tip: string) => rows.set(code, { text: '全账户占比待核', tip })
    if ((kind !== 'fund' && kind !== 'stock') || orders.some(o => o.kind !== kind) ||
        held.some(h => h.kind !== kind) || plan.targets?.some(t => t.Code === code && t.Kind !== kind)) {
      missing('同一代码的证券类型不明确，无法合计数量。')
      continue
    }
    const unit = kind === 'fund' ? '份' : '股'
    const before = held.reduce((sum, h) => sum + h.qty, 0)
    const delta = orders.reduce((sum, o) => sum + (o.side === 'buy' ? o.qty : -o.qty), 0)
    if (held.some(h => !positive(h.qty)) || orders.some(o => !positive(o.qty) || !['buy', 'sell'].includes(o.side)) ||
        !Number.isFinite(before + delta)) {
      missing('持仓或委托数量异常，无法估算。')
      continue
    }
    const other = pending.filter(o => o.code === code && o.kind === kind)
      .map(o => `${o.side === 'buy' ? '买入' : '卖出'} ${qty(o.qty)} ${unit}`).join('、')
    const excluded = other ? `未纳入待成交的${other}。` : ''
    // 漏过除权或成交日时，回放数量和提案数量不能相加。
    const heldAt = state.asOf ? `${state.asOf} 持有 ${qty(before)} ${unit}，` : ''
    const separate = `${heldAt}本提案 ${delta > 0 ? '+' : delta < 0 ? '−' : ''}${qty(Math.abs(delta))} ${unit}。${excluded}`
    const price = plan.prices?.[code]
    const date = plan.priceDates?.[code] ?? held[0]?.priceDate
    const gaps = view.replayMissingDays
    if (gaps?.length) {
      missing(separate + `回放缺少 ${gaps[0]}${gaps.length > 1 ? ` 等 ${gaps.length} 个交易日` : ''}。`)
    } else if (view.replayCalendarUnavailable) {
      missing(separate + '暂时无法核对交易日历。')
    } else if (!view.replayVersion || !positive(state.equity) || !last || !positive(last.equity) || last.date !== state.asOf || Math.abs(last.equity - state.equity) >= .005) {
      missing(separate + '账户回放或净资产不完整。')
    } else if (!signalDate || state.asOf !== signalDate) {
      missing(separate + '回放日与信号日不同。')
    } else if (before + delta < 0) {
      missing(separate + '合计数量为负，无法估算。')
    } else if (!positive(price) || held.some(h => h.price !== price)) {
      missing(separate + '提案缺价或与持仓收盘价不符。')
    } else if (date !== signalDate || positions.some(h => h.priceDate !== signalDate || !positive(h.price) || !positive(h.qty))) {
      missing(separate + '取价日缺失、与信号日不同或其他持仓估值不完整。')
    } else {
      const after = before + delta
      const change = `若本提案成交，全账户 ${qty(before)} → ${qty(after)} ${unit}。${excluded}`
      const weight = (n: number) => pct(n * price / state.equity)
      rows.set(code, {
        text: `全账户占比 ${weight(before)} → ${weight(after)}`,
        tip: change + `按 ${signalDate} 收盘价和当天净资产估算，未扣交易费用。`,
      })
    }
  }
  return { rows, pending: pending.length }
}
