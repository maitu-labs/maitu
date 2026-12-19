import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react'
import { ChevronDown, Scale } from 'lucide-react'
import { api, ApiError, type PortfolioData, type SimOrderInput, type SimPosition } from '../../api'
import { fmtNumber, money } from '../../fmt'
import { TIER_TEXT } from '../../temperature'
import { useToast } from '../../ui/Feedback'
import { Modal } from '../../ui/Modal'
import { SecName } from '../../ui/SecName'
import { HelpTip } from '../../ui/HelpTip'
import { EmptyState, LoadingState } from '../../ui/StateViews'
import { TrackRecordChip } from '../../ui/TrackRecordChip'
import { AIScreenButton } from '../../ui/AIWorkflowButtons'
import { pageHref } from '../../navigationModel'
import { planRejections, rebalancePlacedMessage, rebalanceProblem, type RebalanceProblem } from '../../simHoldings'
import { confirmRebalanceText, outOfTargetHoldings, untouchedHoldings, untouchedText, type HoldingBrief, type ScopedPlan } from './portfolioModel'

const qtyText = (x: number) => x.toLocaleString('zh-CN', { maximumFractionDigits: 2 })

export type RebalanceMode = 'advice' | 'portfolio' | 'thermo_pf'
const MODES: { key: RebalanceMode; label: string; hint: string }[] = [
  { key: 'advice', label: '按首页建议调整总仓位', hint: '有持仓时把现有持仓等比例调到建议总仓位，不替你换股；空仓时用所选宽基 ETF 承接。' },
  { key: 'portfolio', label: '按目标组合调仓', hint: '按目标组合权重满仓再平衡，不看仓位建议。' },
  { key: 'thermo_pf', label: '按目标组合 × 建议仓位', hint: '按目标组合的权重配置，总仓位乘以首页建议仓位。' },
]

/**
 * v6 W5（方案 6.5）：页头“模拟调仓 ▾”。原来的主按钮“按建议模拟调仓”和下方“模拟调仓”区块合成这一个菜单，
 * 三项都打开同一个预览抽屉。“单只宽基 ETF 承接”变成“按首页建议”在空仓时的选项，不单列。
 */
export function RebalanceMenu({ disabled, onPick }: { disabled: boolean; onPick: (mode: RebalanceMode) => void }) {
  const ref = useRef<HTMLDetailsElement>(null)
  const close = () => { if (ref.current) ref.current.open = false }
  useEffect(() => {
    const onDown = (e: MouseEvent) => {
      const el = ref.current
      if (el?.open && !el.contains(e.target as Node)) el.open = false
    }
    document.addEventListener('mousedown', onDown)
    return () => document.removeEventListener('mousedown', onDown)
  }, [])
  return (
    <details ref={ref} className="relative">
      <summary className={`btn btn-primary list-none ${disabled ? 'pointer-events-none opacity-60' : ''}`} aria-disabled={disabled || undefined} data-ux-block="rebalance"
        title="按规则测算模拟调仓清单（预览确认后才下单）">
        <Scale className="h-4 w-4" />
        模拟调仓
        <ChevronDown className="h-3.5 w-3.5" />
      </summary>
      <div className="absolute right-0 z-30 mt-1 grid min-w-52 gap-0.5 rounded-lg border border-[var(--line-strong)] bg-[var(--panel)] p-1 shadow-[var(--shadow-md)]" role="menu">
        {MODES.map((m) => (
          <button key={m.key} type="button" role="menuitem" className="btn btn-ghost justify-start" title={m.hint} onClick={() => { close(); onPick(m.key) }}>{m.label}</button>
        ))}
      </div>
    </details>
  )
}

const ETF_PROXIES = [
  { code: '510300', label: '沪深300ETF' },
  { code: '510500', label: '中证500ETF' },
  { code: '515080', label: '中证红利ETF' },
  { code: '159915', label: '创业板ETF' },
]
const OTHER_ETF = 'other'

type PlanBody = { portfolioId?: number; strategyCode?: string; useThermometer?: boolean; followAdvice?: boolean }

/**
 * 统一的调仓预览抽屉（方案 6.5）：来源一行 → 委托清单（名称 + 代码、方向、股数、风控预检）→“不会动的持仓”一行
 * →（目标组合方式）“目标之外的持仓”单独一块，默认不卖。
 * 请求与原“模拟调仓”区块相同：测算走 POST /rebalance，确认走 placeSimOrders（后端再完整走一遍 sim.Checkers，任何一笔不过整批不提交）。
 * 方案 4.4 的 outOfTarget / confirmSellOthers 由 W1a 加到后端；没有这个字段时（W1a 合入前）目标之外的卖单已经在清单里，
 * 这里照样单列，并要求勾选“同时卖出”才能确认。
 */
export function RebalanceDrawer({ accountId, mode, positions, names, onClose, onPlaced }: {
  accountId: number; mode: RebalanceMode; positions: SimPosition[] | null; names: Record<string, string>; onClose: () => void; onPlaced: () => void
}) {
  const [portfolios, setPortfolios] = useState<PortfolioData[] | null>(mode === 'advice' ? [] : null)
  const [pid, setPid] = useState(0)
  const [proxy, setProxy] = useState('510300')
  const [customProxy, setCustomProxy] = useState(false)
  const proxyChoice = customProxy || !ETF_PROXIES.some((etf) => etf.code === proxy) ? OTHER_ETF : proxy
  const [plan, setPlan] = useState<ScopedPlan | null>(null)
  const [problem, setProblem] = useState<RebalanceProblem | null>(null)
  const [placed, setPlaced] = useState('')
  const [loading, setLoading] = useState(false)
  const [busy, setBusy] = useState(false)
  const [sellOthers, setSellOthers] = useState(false)
  const toast = useToast()
  const needsPortfolio = mode !== 'advice'
  const empty = !(positions ?? []).some((p) => p.qty > 0)

  useEffect(() => {
    if (!needsPortfolio) return
    api.portfolios().then((l) => { setPortfolios(l); setPid((cur) => cur || l[0]?.id || 0) }, () => setPortfolios([]))
  }, [needsPortfolio])

  // 只认最后一次测算的结果：切组合、改承接 ETF、勾选“同时卖出”时，先发的请求晚到也不会盖掉新清单（来源行与清单始终对得上）。
  const seq = useRef(0)
  const preview = useCallback(async (withOthers: boolean) => {
    const my = ++seq.current
    setProblem(null)
    setPlaced('')
    setPlan(null)
    setLoading(true)
    try {
      const body: PlanBody & { confirmSellOthers?: boolean } = mode === 'advice' ? { followAdvice: true, strategyCode: proxy }
        : { portfolioId: pid, useThermometer: mode === 'thermo_pf', ...(withOthers ? { confirmSellOthers: true } : {}) }
      const next = await api.planSimRebalance(accountId, body)
      if (my === seq.current) setPlan(next)
    } catch (e) {
      if (my === seq.current) setProblem(rebalanceProblem(e instanceof ApiError ? e.message : String(e)))
    } finally {
      if (my === seq.current) setLoading(false)
    }
  }, [accountId, mode, pid, proxy])

  const canPreview = needsPortfolio ? pid > 0 : /^\d{6}$/.test(proxy)
  // 打开即测算：按首页建议直接算；目标组合等组合列表读回来、选中第一个后再算。
  // 输入变了就作废旧清单；代码框里没填满 6 位时不算，也不留上一只 ETF 的清单可确认。
  useEffect(() => {
    setSellOthers(false)
    if (!canPreview) {
      seq.current++
      setPlan(null)
      setLoading(false)
      return
    }
    void preview(false)
  }, [canPreview, preview])

  const outside = outOfTargetHoldings(needsPortfolio ? plan : null, positions, { ...names, ...plan?.names })
  const scoped = Array.isArray(plan?.outOfTarget)
  const planOrders = plan?.plan.orders ?? []
  const rejected = planRejections(plan)
  const untouched = untouchedHoldings(planOrders, positions, { ...names, ...plan?.names }, outside.items.map((h) => h.code))
  // 按钮只在勾选了“同时卖出”后才写“含卖出 N 只”；旧接口下没勾选时按钮不可点，文字仍是“确认提交 N 笔模拟委托”（评审 #122 第 3 条）。
  const includesOthers = outside.items.length > 0 && sellOthers
  const blockedByOthers = outside.legacy && !sellOthers
  const sp = plan?.strategy
  const portfolioName = portfolios?.find((p) => p.id === pid)?.name ?? ''

  const toggleOthers = (next: boolean) => {
    setSellOthers(next)
    // 后端支持 confirmSellOthers 时，勾选与否重新测算一次（清单里加上或去掉目标之外的卖单）。
    if (scoped) void preview(next)
  }

  const confirmPlan = async () => {
    if (!plan) return
    const orders = plan.plan.orders ?? []
    setBusy(true)
    setProblem(null)
    try {
      const { ids } = await api.placeSimOrders(
        accountId,
        plan.source ?? (mode === 'portfolio' ? 'rebalance' : 'strategy'),
        orders.map((o) => ({ code: o.code, side: o.side, qty: o.qty, note: `${plan.plan.note}：${o.note ?? ''}` })),
      )
      const message = rebalancePlacedMessage(ids, orders.length)
      toast.success(message)
      setPlaced(message)
      setPlan(null)
      onPlaced()
    } catch (e) {
      setProblem(rebalanceProblem(e instanceof ApiError ? e.message : String(e)))
    } finally {
      setBusy(false)
    }
  }

  const label = MODES.find((m) => m.key === mode)!
  const source = mode === 'advice'
    ? sp ? <>来源：首页建议仓位 <strong className="mono text-[var(--accent)]">{fmtNumber(sp.weight * 100, 0)}%</strong>（沪深300 · {sp.date}）：估值档 <strong className="text-[var(--ink)]">{TIER_TEXT[sp.tier] ?? sp.tier}</strong> 底仓 <strong className="mono text-[var(--ink)]">{fmtNumber(sp.base * 100, 0)}%</strong>{sp.overlay !== 0 && `，温度信号 ${sp.overlay > 0 ? '+' : ''}${fmtNumber(sp.overlay * 100, 0)}%`}，保留现金 {fmtNumber(100 - sp.weight * 100, 0)}%。{empty ? '' : '现有持仓等比例缩放，不换股。'}</> : <>来源：首页建议仓位（沪深300）。{empty ? '空仓时用所选宽基 ETF 承接。' : '现有持仓等比例缩放，不换股。'}</>
    : <>来源：目标组合「{portfolioName || '—'}」{mode === 'thermo_pf' ? <> × 首页建议仓位{sp ? <strong className="mono text-[var(--accent)]"> {fmtNumber(sp.weight * 100, 0)}%</strong> : null}</> : ' 满仓再平衡'}。</>

  return (
    <Modal title={`模拟调仓 · ${label.label}`} description="先预览，逐笔过风控预检，确认后才下单" icon={<Scale className="h-4 w-4" />} size="3xl" onClose={onClose}
      footer={plan && planOrders.length > 0 ? <>
        <span className={`mr-auto small ${rejected.length ? 'text-[var(--bad)]' : 'muted'}`}>
          {rejected.length ? `${rejected.length} 笔过不了风控，整批不能提交：调整风控规则或换一种调仓方式后再测算` : blockedByOthers ? '清单里含目标之外持仓的卖单：勾选“同时卖出”后才能确认' : plan.plan.note}
        </span>
        <AIScreenButton orders={planOrders} />
        <button type="button" className="btn" onClick={onClose}>取消</button>
        <button type="button" className="btn btn-primary" data-ux-block="confirm-rebalance" disabled={busy || loading || rejected.length > 0 || blockedByOthers} onClick={() => void confirmPlan()}>
          {busy ? '提交中…' : confirmRebalanceText(planOrders.length, includesOthers ? outside.items.length : 0)}
        </button>
      </> : placed ? <button type="button" className="btn btn-primary" onClick={onClose}>完成</button> : undefined}>
      <div className="grid gap-3" data-rebalance-preview="" data-ux-block="rebalance-panel" data-other-holdings={plan ? untouched.length + outside.items.length : undefined}>
        <div className="flex flex-wrap items-center gap-2 text-xs text-[var(--ink-2)]">
          <span title={label.hint}>{label.hint}</span>
          <HelpTip helpKey="rebalance-panel" label="模拟调仓" />
        </div>
        {needsPortfolio ? (
          portfolios == null ? <LoadingState rows={1} label="正在读取目标组合…" />
            : portfolios.length > 0 ? (
              <label className="flex items-center gap-1.5 text-xs text-[var(--ink-2)]">
                目标组合
                <select className="sim-select" aria-label="目标组合" value={pid} onChange={(e) => setPid(+e.target.value)}>
                  {portfolios.map((p) => <option key={p.id} value={p.id}>{p.name}（{p.items.length} 只标的）</option>)}
                </select>
              </label>
            ) : <EmptyState title="还没有目标组合" hint="先在目标组合页建一个组合（股票或 ETF 加目标权重），再回来按它调仓。" action={{ label: '去建目标组合', href: '#/portfolio/plans' }} />
        ) : empty && (
          <label className="flex flex-wrap items-center gap-1.5 text-xs text-[var(--ink-2)]">
            空仓时买入
            <select className="sim-select" aria-label="空仓时承接的宽基 ETF" value={proxyChoice}
              onChange={(e) => { const v = e.target.value; if (v === OTHER_ETF) setCustomProxy(true); else { setCustomProxy(false); setProxy(v) } }}>
              {ETF_PROXIES.map((etf) => <option key={etf.code} value={etf.code}>{etf.label} {etf.code}</option>)}
              <option value={OTHER_ETF}>其他 ETF（填代码）</option>
            </select>
            {proxyChoice === OTHER_ETF && <input className="pf-weight mono text-xs" aria-label="其他 ETF 代码" placeholder="6位代码" value={proxy} maxLength={6} autoFocus onChange={(e) => setProxy(e.target.value.trim())} />}
          </label>
        )}
        {(plan || mode === 'advice') && <div className="ph-preview-source" data-preview-source="">
          {source}
          {mode === 'advice' && sp && <div className="mt-1.5"><TrackRecordChip kind="position" /></div>}
        </div>}
        {placed && <div className="rounded-lg border border-[var(--ok)] bg-[var(--panel-2)] px-3 py-2 text-sm text-[var(--ink)]" role="status" data-ux-block="order-feedback">{placed}。成交后持仓和风控额度会自动更新；也可在“复盘 · 交易记录”里撤单。</div>}
        {problem && <div className={problem.kind === 'risk' || problem.kind === 'other' ? 'error' : 'notice'} role="alert" data-ux-block="order-feedback">
          <strong>{problem.title}</strong>
          <div className="mt-1 whitespace-pre-line text-xs">{problem.detail}</div>
          {problem.kind === 'valuation' && <a className="mt-1 inline-block text-xs" href={pageHref('overview')}>回首页看缺什么 →</a>}
          {problem.kind === 'nodata' && <a className="mt-1 inline-block text-xs" href={pageHref('data')}>去数据健康中心补齐 →</a>}
        </div>}
        {loading && <LoadingState rows={2} label="正在按最新收盘价测算并做风控预检…" />}
        {plan && <PreviewOrders orders={planOrders} names={{ ...names, ...plan.names }} checks={plan.checks} outside={outside.items.map((h) => h.code)} />}
        {plan && outside.items.length > 0 && <OutsideBlock items={outside.items} value={outside.value} legacy={outside.legacy} checked={sellOthers} disabled={loading || busy} onChange={toggleOthers} />}
        {plan && <UntouchedLine items={untouched} />}
      </div>
    </Modal>
  )
}

/** 委托清单：名称 + 代码、方向、股数、风控预检；目标之外的卖单标出来。 */
export function PreviewOrders({ orders, names, checks, outside = [] }: { orders: SimOrderInput[]; names: Record<string, string>; checks?: string[]; outside?: string[] }) {
  if (orders.length === 0) return <EmptyState title="不用调仓" hint="当前持仓已经接近目标（差额不足一手）。" action={null} />
  const out = new Set(outside)
  return (
    <div className="table-scroll"><table className="table static">
      <thead><tr><th>方向</th><th>证券</th><th className="num">数量（股 / 份）</th><th>说明</th><th>风控预检</th></tr></thead>
      <tbody>
        {orders.map((o, i) => {
          const reason = checks?.[i] ?? ''
          return (
            <tr key={i} data-preview-order="" data-side={o.side}>
              <td><span className={`tag ${o.side === 'buy' ? 'tag-up' : 'tag-down'}`}>{o.side === 'buy' ? '买入' : '卖出'}</span></td>
              <td><SecName className="text-[var(--ink)]" code={o.code} name={names[o.code]} href={`#/watch/${o.code}`} />{o.side === 'sell' && out.has(o.code) && <span className="tag tag-warn ml-1.5">目标之外</span>}</td>
              <td className="num mono font-semibold">{qtyText(o.qty)}</td>
              <td className="muted small">{o.note}</td>
              <td className="small">{checks ? (reason ? <span className="text-[var(--bad)]">不通过：{reason}</span> : <span className="text-[var(--ok)]">通过</span>) : <span className="muted">提交时检查</span>}</td>
            </tr>
          )
        })}
      </tbody>
    </table></div>
  )
}

function OutsideBlock({ items, value, legacy, checked, disabled, onChange }: { items: HoldingBrief[]; value: number; legacy: boolean; checked: boolean; disabled: boolean; onChange: (next: boolean) => void }) {
  return (
    <div className="ph-outside" data-out-of-target="" data-preview-out-of-target="">
      <div><strong>目标之外的持仓（{items.length} 只，合计 {money(value)} 元）</strong>：{untouchedText(items, 5)}</div>
      <div className="muted mt-1">{legacy ? '这次清单已经包含它们的卖单；不想卖就取消，换“按首页建议”调整总仓位。' : '默认不卖；勾选后才会加进清单。'}</div>
      <label className="mt-1.5 flex items-center gap-2">
        <input type="checkbox" checked={checked} disabled={disabled} onChange={(e) => onChange(e.target.checked)} />
        同时卖出目标之外的 {items.length} 只
      </label>
    </div>
  )
}

/** “不会动的持仓”一行：名称 + 代码，前 3 只加“等 N 只”，可展开。 */
export function UntouchedLine({ items }: { items: HoldingBrief[] }) {
  if (!items.length) return null
  const text = untouchedText(items)
  if (items.length <= 3) return <p className="ph-untouched m-0" data-preview-protected="">不会动的持仓：{text}</p>
  return (
    <details className="ph-untouched" data-preview-protected="">
      <summary>不会动的持仓：{text}</summary>
      <ul className="m-0 mt-1 grid list-none gap-0.5 p-0">
        {items.map((h) => <li key={h.code}><SecName code={h.code} name={h.name} /> <span className="muted mono">{qtyText(h.qty)} 股 · {money(h.value)}</span></li>)}
      </ul>
    </details>
  )
}

/** 提案“预览”：同一个抽屉外壳，清单来自已经生成的提案，确认走原来的“批准 / 忽略”接口。 */
export function ProposalDrawer({ title, source, orders, names, positions, reason, busy, error, onApprove, onDismiss, onClose }: {
  title: string; source: ReactNode; orders: SimOrderInput[]; names: Record<string, string>; positions: SimPosition[] | null; reason?: string
  busy: boolean; error: string; onApprove: () => void; onDismiss: () => void; onClose: () => void
}) {
  return (
    <Modal title={title} description="提案在收盘同步后生成；批准后照常经过核心风控，下一交易日按收盘价撮合" icon={<Scale className="h-4 w-4" />} size="3xl" onClose={onClose}
      footer={<>
        <AIScreenButton orders={orders} />
        <button type="button" className="btn btn-ghost" disabled={busy} onClick={onDismiss}>忽略</button>
        <button type="button" className="btn btn-primary" disabled={busy || orders.length === 0} onClick={onApprove}>{busy ? '提交中…' : '批准并提交模拟委托'}</button>
      </>}>
      <div className="grid gap-3" data-rebalance-preview="" data-other-holdings={untouchedHoldings(orders, positions, names).length}>
        <div className="ph-preview-source" data-preview-source="">{source}</div>
        {reason && <p className="muted m-0 whitespace-pre-line text-xs">{reason}</p>}
        {error && <div className="error" role="alert" data-ux-block="order-feedback">{error}</div>}
        <PreviewOrders orders={orders} names={names} />
        <UntouchedLine items={untouchedHoldings(orders, positions, names)} />
      </div>
    </Modal>
  )
}
