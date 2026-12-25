import type { PMOrder, PMOrderReq, PMSimParams } from '../../api'

type Draft = Required<Pick<PMOrderReq, 'account' | 'slug' | 'conditionId' | 'outcome' | 'side'>> & {
  mode: 'amount' | 'shares'; qty: string; limit: string
}

export function orderRequest({ mode, qty, limit, ...target }: Draft): PMOrderReq {
  const n = Number(qty)
  if (!Number.isFinite(n) || n <= 0) throw new Error('数量应为正数')
  const price = limit === '' ? undefined : Number(limit) / 100
  if (price !== undefined && !(price > 0 && price < 1)) throw new Error('限价须大于 0 且小于 100 美分')
  if (!target.account || !target.conditionId) throw new Error('请选择账户和市场')
  const size = target.side === 'buy' && mode === 'amount' ? { amount: n } : { shares: n }
  return { ...target, ...size, limit: price, dryRun: true }
}

export function confirmRequest(request: PMOrderReq, preview: PMOrder): PMOrderReq {
  const prices = preview.fill.levels?.map(x => x.price) ?? []
  const limit = request.limit ?? (request.side === 'buy' ? Math.max(...prices) : Math.min(...prices))
  if (preview.status === 'rejected' || !(limit > 0 && limit < 1)) throw new Error('试算未取得有效成交价，请重新试算')
  return { ...request, limit, dryRun: false }
}

export type RiskDraft = Partial<Record<Exclude<keyof PMSimParams, 'halted'>, string>>

export function riskParams(saved: PMSimParams, changes: RiskDraft, toggle: boolean): Partial<PMSimParams> {
  if (toggle) return { halted: !saved.halted }
  const next: Partial<PMSimParams> = {}
  for (const key of Object.keys(changes) as (keyof RiskDraft)[]) {
    const raw = changes[key]
    if (!raw?.trim() || !Number.isFinite(Number(raw)) || Number(raw) < 0) throw new Error('请填写有效的非负限额')
    next[key] = Number(raw)
  }
  return next
}

export type Trial = { request: PMOrderReq; order: PMOrder }
export type Receipt = { label: string; order: PMOrder }

// 输入变化只撤销试算。确认发出后保留提交时的上下文，连网络异常也重新读取账本核对。
export async function submitOrder(
  trial: Trial, accountName: string, send: (request: PMOrderReq) => Promise<PMOrder>, refresh: () => void,
): Promise<Receipt> {
  const request = confirmRequest(trial.request, trial.order)
  const label = `${accountName} (#${request.account}) · ${trial.order.question} · ${request.side === 'buy' ? '买' : '卖'} ${trial.order.outcomeName}`
  try {
    return { label, order: await send(request) }
  } catch (e) {
    throw new Error(`${label} 未收到委托回执，请先核对委托记录。${(e as Error).message}`)
  } finally {
    refresh()
  }
}
