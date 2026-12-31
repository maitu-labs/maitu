import type { ReactNode } from 'react'
import type { RebalanceHolding, RebalanceScopeInfo, SimOrderInput } from '../api'
import { bigNum, money, pct } from '../fmt'
import type { ProposalWeights } from '../proposalWeights'
import { SecName } from './SecName'
import { cleanSecName } from './secNameModel'

/**
 * 统一的模拟调仓预览（方案 v6 §4.5、§6.5）：三个入口共用（页头“调仓 ▾”、提案“预览”、策略“上模拟盘跟踪”）。
 * 必有三样：来源一行、委托清单（只有范围内的证券）、“不会动的持仓”一行；目标组合方式下另有“目标之外的持仓”块，
 * 默认不卖，勾选“同时卖出”才由调用方重新请求带 confirmSellOthers 的预览。
 * 数字全部取自接口（金额 = 数量 × 接口给的最新收盘价，标“约”），按钮文字带“模拟”。
 */
export type RebalancePreviewProps = {
  emptyReason?: string
  orders: SimOrderInput[]
  info: RebalanceScopeInfo
  names?: Record<string, string>
  /** 委托证券的最新收盘价（估算金额）。 */
  prices?: Record<string, number>
  /** 只给待确认的提案显示整户占比，null 表示尚无可用回放。 */
  weights?: ProposalWeights | null
  /** 与 orders 对齐的风控预检结果，通过为空串；没有时写“提交时检查”。 */
  checks?: string[]
  /** 预览说明（plan.note），没有策略名时作为来源一行。 */
  note?: string
  /** 目标日期（策略信号日）。 */
  date?: string
  /** 目标组合方式：是否同时卖出目标之外的持仓。传 onSellOthersChange 才显示勾选框。 */
  sellOthers?: boolean
  onSellOthersChange?: (value: boolean) => void
  busy?: boolean
  onConfirm?: () => void
  /** 确认按钮旁的其他操作（如 AI 排雷）。 */
  actions?: ReactNode
}

const qtyText = (x: number) => x.toLocaleString('zh-CN', { maximumFractionDigits: 2 })

/** 来源一行：“来自策略「xxx」· 资金上限 30%（约 30.0 万）· 目标仓位 100%”；没有策略时用预览说明。 */
export function rebalanceSourceText(info: RebalanceScopeInfo, note?: string, proposal = false): string {
  if (!info.strategyName) return note ? `来源：${note}` : '来源：按目标权重调仓'
  const parts = [`来自策略「${info.strategyName}」`]
  if (info.allocPct != null) parts.push(`${proposal ? '策略上限' : '资金上限'} ${pct(info.allocPct, 0)}${info.budget ? `（约 ${bigNum(info.budget)}）` : ''}`)
  if (info.targetWeight != null) parts.push(`${proposal ? '策略目标占预算' : '目标仓位'} ${pct(info.targetWeight, 0)}`)
  return parts.join(' · ')
}

/** 名称 + 代码；名称缺失时只写代码。 */
function holdingLabel(h: RebalanceHolding, names?: Record<string, string>): string {
  const name = cleanSecName(h.code, h.name || names?.[h.code])
  return name ? `${name} ${h.code}` : h.code
}

/** “不会动的持仓”一行的摘要：列前 limit 只，多出的写“等 N 只”。 */
export function protectedSummary(list: RebalanceHolding[], names?: Record<string, string>, limit = 3): string {
  const head = list.slice(0, limit).map((h) => holdingLabel(h, names)).join('、')
  return list.length > limit ? `${head} 等 ${list.length} 只` : head
}

/** 确认按钮文字：带“模拟”；勾选卖出目标之外的持仓时写明只数。 */
export function rebalanceConfirmText(sellOthers: boolean, outOfTarget: number): string {
  return sellOthers && outOfTarget > 0 ? `确认模拟调仓（含卖出 ${outOfTarget} 只目标之外的持仓）` : '确认模拟调仓'
}

export function RebalancePreview({ orders, info, names, prices, weights, checks, note, date, sellOthers = false, onSellOthersChange, busy, onConfirm, actions, emptyReason }: RebalancePreviewProps) {
  const untouched = (info.protected ?? []).filter((h) => !h.inScope)
  const unowned = (info.protected ?? []).filter((h) => h.inScope)
  const outside = info.outOfTarget ?? []
  const outsideValue = outside.reduce((sum, h) => sum + h.value, 0)
  return (
    <div className="grid gap-2 text-xs" data-rebalance-preview>
      <div className="text-[var(--ink)]" data-rebalance-source>
        {rebalanceSourceText(info, note, weights !== undefined)}
        {date && <span className="muted">（目标日期 {date}）</span>}
      </div>
      {!!weights?.pending && <div className="text-[var(--warn)]">{weights.pending} 笔待成交委托未纳入估算</div>}
      {info.buyOnly && <div className="notice" role="note">未保存的策略只会买入、不会卖出，保存后才能按策略管理仓位。</div>}
      {orders.length > 0 ? (
        // 委托清单用可换行的行而不是宽表：同一组件既放在回测结果区（宽），也放在策略参数栏（窄）。
        <ul className="grid gap-1" aria-label="模拟委托清单" data-rebalance-orders>
          {orders.map((o, i) => {
            const price = prices?.[o.code]
            const weight = weights?.rows.get(o.code)
            const reason = checks?.[i] ?? ''
            return (
              <li key={`${o.code}-${o.side}-${i}`} className="flex flex-wrap items-baseline gap-x-3 gap-y-0.5 rounded-lg border border-[var(--line)] px-2.5 py-1.5">
                <span className={`tag ${o.side === 'buy' ? 'tag-up' : 'tag-down'}`}>{o.side === 'buy' ? '买入' : '卖出'}</span>
                <SecName className="text-[var(--ink)]" code={o.code} name={names?.[o.code]} href={`#/watch/${o.code}`} />
                <span className="mono">{qtyText(o.qty)} {o.kind === 'fund' ? '份' : '股'}</span>
                <span className="mono">{price && price > 0 ? `约 ${money(o.qty * price, 0)} 元` : <span className="muted">缺最新价，金额以成交为准</span>}</span>
                <span>{checks ? (reason ? <span className="text-[var(--bad)]">风控预检不通过：{reason}</span> : <span className="text-[var(--ok)]">风控预检通过</span>) : <span className="muted">提交时做风控检查</span>}</span>
                {o.note && <span className="muted">{o.note}</span>}
                {weight && <details className="basis-full">
                  <summary className="w-fit cursor-pointer py-1">{weight.text}</summary>
                  <div className="muted pb-1">{weight.tip}</div>
                </details>}
              </li>
            )
          })}
        </ul>
      ) : <span>{emptyReason ?? (info.buyOnly ? '范围内现有的持仓已不低于目标，不需要买入（未保存的策略不卖出）。' : '当前持仓已接近目标（差额不足一手），不用调仓。')}</span>}
      {untouched.length > 0 && (
        <details data-rebalance-protected>
          <summary className="cursor-pointer">不会动的持仓：{protectedSummary(untouched, names)}</summary>
          <ul className="mt-1 grid gap-0.5 pl-4">
            {untouched.map((h) => <li key={h.code}><SecName code={h.code} name={h.name || names?.[h.code]} /> <span className="muted mono">{qtyText(h.qty)} 股 · 约 {money(h.value, 0)} 元</span></li>)}
          </ul>
        </details>
      )}
      {unowned.map((h) => (
        <div key={`unowned-${h.code}`} className="muted" data-rebalance-unowned>
          账户里另有手工或其他策略持有的 {holdingLabel(h, names)} {qtyText(h.qty)} {orders.find(o => o.code === h.code)?.kind === 'fund' ? '份' : '股'}，不计入本策略。
        </div>
      ))}
      {outside.length > 0 && (
        <div className="rounded-lg border border-[var(--line)] px-3 py-2" data-rebalance-out-of-target>
          <strong>目标之外的持仓（{outside.length} 只，合计约 {money(outsideValue, 0)} 元）</strong>
          <div className="muted">{sellOthers ? '已并入上面的清单，确认后一并卖出。' : '默认不卖。'}</div>
          <ul className="mt-1 grid gap-0.5 pl-4">
            {outside.map((h) => <li key={h.code}><SecName code={h.code} name={h.name || names?.[h.code]} /> <span className="muted mono">{qtyText(h.qty)} 股 · 约 {money(h.value, 0)} 元</span></li>)}
          </ul>
          {onSellOthersChange && (
            <label className="mt-1 flex items-center gap-1.5">
              <input type="checkbox" checked={sellOthers} disabled={busy} onChange={(e) => onSellOthersChange(e.target.checked)} />
              同时卖出目标之外的 {outside.length} 只
            </label>
          )}
        </div>
      )}
      {(onConfirm || actions) && orders.length > 0 && (
        <div className="flex flex-wrap gap-2">
          {actions}
          {onConfirm && <button type="button" className="btn btn-primary" disabled={busy} onClick={onConfirm}>{rebalanceConfirmText(sellOthers, outside.length)}</button>}
        </div>
      )}
    </div>
  )
}
