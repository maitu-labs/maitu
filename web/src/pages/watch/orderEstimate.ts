import type { SecuritySeries, SimLive, SimOrderInput, SimView } from '../../api'
import type { QuoteSnap } from '../../hooks/quoteStoreCore'
import { beijingDate } from '../../tdxView.ts'
import { clockOf, noTrade, statusView } from './watchModel.ts'

type Inputs = {
  order: SimOrderInput
  kind: string
  price: number
  stalled: boolean
  snap?: QuoteSnap
  daily: SecuritySeries | null
  view: SimView
  valuation: SimLive | null
  now: number
}

// 日线成交额按日期对齐。取末尾完整的 20 格，不能跳过空格往前凑，也不能把盘中的今日累计当成全天。
function averageAmount(data: SecuritySeries, date: string, intraday: boolean) {
  const sessions = data.sessionWindow?.dates
  if (sessions?.length !== 20 || sessions.at(-1) !== data.sessionWindow?.lastComplete) return null
  if (!data.amount || data.needsRefresh || data.amount.length !== data.dates.length) return null
  const last = data.dates.at(-1)
  if (last !== date && !(intraday && last && last < date && data.nextSession === date)) return null
  const end = data.dates.length - (intraday && last === date ? 1 : 0)
  if (end < 20) return null
  let total = 0
  for (const [offset, session] of sessions.entries()) {
    const i = end - 20 + offset
    const amount = data.amount[i]
    if (data.dates[i] !== session || amount == null || !Number.isFinite(amount) || amount <= 0) return null
    total += amount
  }
  return Number.isFinite(total) ? total / 20 : null
}

function percent(v: number) {
  if (!v) return '0'
  // 宽基 ETF 的委托量占比可能只有 0.00071%，不能舍成 0.00%。
  return (v < 0.01 ? v.toLocaleString('zh-CN', { maximumSignificantDigits: 2 }) : v.toFixed(2)) + '%'
}

function accountEquity(view: SimView, live: SimLive, code: string, kind: string, held: number, price: number, day: string) {
  if (live.basis) {
    if (live.day !== day || !live.equity || live.waiting || live.missing || live.atClose || live.suspect?.length) return null
    if (!held) return live.equity
    // 账户按分钟刷新，标的报价更新更快。分子与净资产中的这笔持仓一起按参考价重估。
    const row = live.rows.find(r => r.code === code && r.kind === kind)
    if (!row || row.qty !== held || row.reason || row.suspect || row.noTrade || !(row.value && row.value > 0)) return null
    return live.equity - row.value + held * price
  }
  // 周末和盘前的 /live 只给可卖量。回放必须恰好到同一天收盘，不能挪用昨天净资产算盘中仓位。
  if (live.phase !== 'holiday' && live.phase !== 'pre') return null
  if (!view.state.asOf && !view.state.positions?.length && view.state.cash === view.state.equity) return view.state.cash
  if (view.state.asOf !== day || view.state.positions?.some(p => p.qty > 0 && p.priceDate !== day)) return null
  return view.state.equity
}

/** 只读本次表单和已加载的行情、账户。已挂未成交单留在原有风控和在途行，不参与本单推算。 */
export function orderEstimate({ order, kind, price, stalled, snap, daily, view, valuation: live, now }: Inputs) {
  const { code, side, qty } = order
  const amount = qty * price
  if (!(qty > 0 && price > 0 && Number.isFinite(amount))) return null
  // 参考价足以算金额，只有两项比例需要继续核对行情和账户。
  const base = { estimate: `预计 ${amount.toLocaleString('zh-CN', { maximumFractionDigits: 2 })} 元`, position: '' }
  if (stalled || !view.replayVersion || live?.replayVersion !== view.replayVersion) return base
  const data = daily?.kind === kind && daily.code === code ? daily : null
  const today = beijingDate(now)
  const calendar = data?.sessionWindow
  if (!data || calendar?.asOf !== today || !calendar.lastComplete) return base
  const day = snap?.date ?? data.dates.at(-1)
  if (!day || day > today || (data.dates.at(-1) ?? '') > day || (snap?.trading && day !== today)) return base
  if (!snap && (data.close.length !== data.dates.length || data.close.at(-1) !== price)) return base
  if (snap && (snap.kind !== kind || snap.code !== code || snap.price !== price || snap.halted || snap.suspect ||
    snap.feed === 'slow' || snap.feed === 'suspect' || noTrade(snap) || !snap.time.startsWith(day))) return base

  const intraday = day === today && (live.phase === 'lunch' || !!snap?.trading)
  if (intraday) {
    if (!calendar.tradingDay || calendar.lastComplete >= today || !snap || clockOf(snap.time) < '09:30') return base
    if (live.phase === 'lunch' ? clockOf(snap.time) < '11:30' : statusView(snap, 'connected', now, today).tone !== 'live') return base
  } else {
    if (day !== calendar.lastComplete || (snap && clockOf(snap.time) < '15:00')) return base
    if (day < today && ((live.phase !== 'holiday' && live.phase !== 'pre') || (view.state.asOf && view.state.asOf !== day))) return base
    if (day === today && live.phase !== 'closed') return base
  }

  const held = view.state.positions?.find(p => p.code === code && p.kind === kind)?.qty ?? 0
  const sellable = live.rows.find(r => r.code === code && r.kind === kind)?.sellable
  if (side === 'sell' && !(sellable != null && qty <= sellable && qty <= held)) return base
  const equity = accountEquity(view, live, code, kind, held, price, day)
  const after = held + (side === 'buy' ? qty : -qty)
  const average = averageAmount(data, day, intraday)
  return {
    estimate: base.estimate + (average ? ` · 占20日均额 ${percent(amount / average * 100)}` : ''),
    position: equity && equity > 0 && Number.isFinite(equity)
      ? `若本单成交 ${percent(held * price / equity * 100)} → ${percent(after * price / equity * 100)}` : '',
  }
}
