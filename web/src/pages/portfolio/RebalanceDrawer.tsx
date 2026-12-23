import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react'
import { ChevronDown, Scale } from 'lucide-react'
import { api, ApiError, type PortfolioData, type SimPlanScoped, type SimProposal } from '../../api'
import { fmtNumber } from '../../fmt'
import { TIER_TEXT } from '../../temperature'
import { useToast } from '../../ui/Feedback'
import { Modal } from '../../ui/Modal'
import { HelpTip } from '../../ui/HelpTip'
import { EmptyState, LoadingState } from '../../ui/StateViews'
import { TrackRecordChip } from '../../ui/TrackRecordChip'
import { AIScreenButton } from '../../ui/AIWorkflowButtons'
import { RebalancePreview, rebalanceConfirmText } from '../../ui/RebalancePreview'
import { pageHref } from '../../navigationModel'
import { planRejections, rebalancePlacedMessage, rebalanceProblem, type RebalanceProblem } from './simHoldings'
import { matchDateText, outsideSellCodes, planScopeInfo, rebalanceRequest, unconfirmedOutsideSells } from './portfolioModel'

export type RebalanceMode = 'advice' | 'portfolio' | 'thermo_pf'
const MODES: { key: RebalanceMode; label: string; hint: string }[] = [
  { key: 'advice', label: '按首页建议调整总仓位', hint: '有持仓时把现有持仓等比例调到建议总仓位，不替你换股；空仓时用所选宽基 ETF 承接。' },
  { key: 'portfolio', label: '按目标组合调仓', hint: '按目标组合权重满仓再平衡，不看仓位建议；目标之外的持仓默认不动。' },
  { key: 'thermo_pf', label: '按目标组合 × 建议仓位', hint: '按目标组合的权重配置，总仓位乘以首页建议仓位；目标之外的持仓默认不动。' },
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
      <div className="absolute right-0 z-30 max-sm:right-auto max-sm:left-0 mt-1 grid min-w-52 gap-0.5 rounded-lg border border-[var(--line-strong)] bg-[var(--panel)] p-1 shadow-[var(--shadow-md)]" role="menu">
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

/**
 * 统一的调仓预览抽屉（方案 6.5）：内容是 W1a 的 ui/RebalancePreview（来源一行、委托清单、不会动的持仓、目标之外的持仓），
 * 外壳负责选组合 / 承接 ETF、测算与确认。
 * 测算走 planSimRebalanceScoped：目标组合两种方式默认不卖目标之外的持仓，勾选“同时卖出”才带 confirmSellOthers=true 重新测算；
 * “不会动的持仓”“目标之外的持仓”都用后端返回的 protected / outOfTarget，前端不再推算。
 * 确认走 placeSimOrders（后端再完整走一遍 sim.Checkers，任何一笔不过整批不提交）；有预检不通过、测算中都不能确认。
 */
export function RebalanceDrawer({ accountId, mode, empty, names, matchDate, onClose, onPlaced }: {
  accountId: number; mode: RebalanceMode; empty: boolean; names: Record<string, string>; onClose: () => void; onPlaced: () => void
  /** v7 W6：现在提交的委托的成交日（YYYY-MM-DD，GET /api/sim/accounts/{id}/live 的 nextMatchDate）。 */
  matchDate?: string
}) {
  const [portfolios, setPortfolios] = useState<PortfolioData[] | null>(mode === 'advice' ? [] : null)
  const [pid, setPid] = useState(0)
  const [proxy, setProxy] = useState('510300')
  const [customProxy, setCustomProxy] = useState(false)
  const proxyChoice = customProxy || !ETF_PROXIES.some((etf) => etf.code === proxy) ? OTHER_ETF : proxy
  const [plan, setPlan] = useState<SimPlanScoped | null>(null)
  const [problem, setProblem] = useState<RebalanceProblem | null>(null)
  const [placed, setPlaced] = useState('')
  const [loading, setLoading] = useState(false)
  const [busy, setBusy] = useState(false)
  const [sellOthers, setSellOthers] = useState(false)
  const toast = useToast()
  const needsPortfolio = mode !== 'advice'

  useEffect(() => {
    if (!needsPortfolio) return
    api.portfolios().then((l) => { setPortfolios(l); setPid((cur) => cur || l[0]?.id || 0) }, () => setPortfolios([]))
  }, [needsPortfolio])

  // 只认最后一次测算的结果：切组合、改承接 ETF、勾选“同时卖出”时，先发的请求晚到也不会盖掉新清单。
  const seq = useRef(0)
  const preview = useCallback(async (withOthers: boolean) => {
    const my = ++seq.current
    setProblem(null)
    setPlaced('')
    setPlan(null)
    setLoading(true)
    try {
      const next = await api.planSimRebalanceScoped(accountId, rebalanceRequest(mode, { proxy, portfolioId: pid, sellOthers: withOthers }))
      if (my === seq.current) setPlan(next)
    } catch (e) {
      if (my === seq.current) {
        setProblem(rebalanceProblem(e instanceof ApiError ? e.message : String(e)))
        // 勾选“同时卖出”后重新测算失败：复位勾选，免得勾着却没有对应的清单。
        if (withOthers) setSellOthers(false)
      }
    } finally {
      if (my === seq.current) setLoading(false)
    }
  }, [accountId, mode, pid, proxy])

  const canPreview = needsPortfolio ? pid > 0 : /^\d{6}$/.test(proxy)
  // 打开即测算；输入变了就作废旧清单；代码框里没填满 6 位时不算，也不留上一只 ETF 的清单可确认。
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

  const toggleOthers = (next: boolean) => {
    setSellOthers(next)
    void preview(next)
  }

  const planOrders = plan?.plan.orders ?? []
  const rejected = planRejections(plan)
  const info = plan ? planScopeInfo(plan) : null
  const outside = info?.outOfTarget ?? []
  const outsideSells = outsideSellCodes(planOrders, outside)
  const sp = plan?.strategy

  const confirmPlan = async () => {
    if (!plan) return
    const orders = plan.plan.orders ?? []
    // 前端防线（W5b 评审）：没勾选“同时卖出”却有目标之外的卖单时不提交，请重新测算。
    const stray = unconfirmedOutsideSells(orders, info?.outOfTarget ?? [], sellOthers)
    if (stray.length) {
      setProblem({ kind: 'other', title: '清单和勾选对不上，没有提交', detail: `没勾选“同时卖出目标之外的持仓”，清单里却有它们的卖单（${stray.join('、')}）。请重新测算后再确认。` })
      return
    }
    setBusy(true)
    setProblem(null)
    try {
      const { ids } = await api.placeSimOrders(
        accountId,
        plan.source ?? (mode === 'portfolio' ? 'rebalance' : 'strategy'),
        orders.map((o) => ({ code: o.code, side: o.side, qty: o.qty, note: `${plan.plan.note}：${o.note ?? ''}` })),
      )
      const message = rebalancePlacedMessage(ids, orders.length, matchDate)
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
  return (
    <Modal title={`模拟调仓 · ${label.label}`} description="先预览，逐笔过风控预检，确认后才下单" icon={<Scale className="h-4 w-4" />} size="3xl" onClose={onClose}
      footer={plan && planOrders.length > 0 ? <>
        <span className={`mr-auto small ${rejected.length ? 'text-[var(--bad)]' : 'muted'}`}>
          {rejected.length ? `${rejected.length} 笔过不了风控，整批不能提交：调整风控规则或换一种调仓方式后再测算` : `确认后整批提交，${matchDateText(matchDate) || '下一交易日'}按收盘价撮合`}
        </span>
        <AIScreenButton orders={planOrders} />
        <button type="button" className="btn" onClick={onClose}>取消</button>
        <button type="button" className="btn btn-primary" data-ux-block="confirm-rebalance" disabled={busy || loading || rejected.length > 0} onClick={() => void confirmPlan()}>
          {busy ? '提交中…' : rebalanceConfirmText(sellOthers, outsideSells.length)}
        </button>
      </> : placed ? <button type="button" className="btn btn-primary" onClick={onClose}>完成</button> : undefined}>
      <div className="grid gap-3" data-ux-block="rebalance-panel">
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
        {mode !== 'portfolio' && sp && <div className="ph-preview-source">
          首页建议仓位 <strong className="mono text-[var(--accent)]">{fmtNumber(sp.weight * 100, 0)}%</strong>（沪深300 · {sp.date}）：估值档 <strong className="text-[var(--ink)]">{TIER_TEXT[sp.tier] ?? sp.tier}</strong> 底仓 <strong className="mono text-[var(--ink)]">{fmtNumber(sp.base * 100, 0)}%</strong>{sp.overlay !== 0 && `，温度信号 ${sp.overlay > 0 ? '+' : ''}${fmtNumber(sp.overlay * 100, 0)}%`}，保留现金 {fmtNumber(100 - sp.weight * 100, 0)}%。
          <div className="mt-1.5"><TrackRecordChip kind="position" /></div>
        </div>}
        {placed && <div className="rounded-lg border border-[var(--ok)] bg-[var(--panel-2)] px-3 py-2 text-sm text-[var(--ink)]" role="status" data-ux-block="order-feedback">{placed}。成交后持仓和风控额度会自动更新；也可在“复盘 · 交易记录”里撤单。</div>}
        {problem && <div className={problem.kind === 'risk' || problem.kind === 'other' ? 'error' : 'notice'} role="alert" data-ux-block="order-feedback">
          <strong>{problem.title}</strong>
          <div className="mt-1 whitespace-pre-line text-xs">{problem.detail}</div>
          {problem.kind === 'valuation' && <a className="mt-1 inline-block text-xs" href={pageHref('overview')}>回首页看缺什么 →</a>}
          {problem.kind === 'nodata' && <a className="mt-1 inline-block text-xs" href={pageHref('data')}>去数据健康中心补齐 →</a>}
        </div>}
        {loading && <LoadingState rows={2} label="正在按最新收盘价测算并做风控预检…" />}
        {plan && info && <RebalancePreview orders={planOrders} info={info} names={{ ...names, ...plan.names }} prices={plan.plan.prices} checks={plan.checks} note={plan.plan.note}
          sellOthers={sellOthers} onSellOthersChange={needsPortfolio ? toggleOthers : undefined} busy={loading || busy} />}
      </div>
    </Modal>
  )
}

/**
 * 提案“预览”：同一个预览组件，清单与范围来自已经生成的提案（plan_json 里的 protected / strategyName），确认走原来的“批准 / 忽略”接口。
 */
export function ProposalDrawer({ title, source, proposal, names, busy, error, matchDate, onApprove, onDismiss, onClose }: {
  title: string; source: ReactNode; proposal: SimProposal; names: Record<string, string>; matchDate?: string
  busy: boolean; error: string; onApprove: () => void; onDismiss: () => void; onClose: () => void
}) {
  const orders = proposal.plan.orders ?? []
  const info = planScopeInfo({ plan: proposal.plan })
  return (
    <Modal title={title} description={`提案在收盘同步后生成；批准后照常经过核心风控，${matchDateText(matchDate) || '下一交易日'}按收盘价撮合`} icon={<Scale className="h-4 w-4" />} size="3xl" onClose={onClose}
      footer={<>
        <AIScreenButton orders={orders} />
        <button type="button" className="btn btn-ghost" disabled={busy} onClick={onDismiss}>忽略</button>
        <button type="button" className="btn btn-primary" disabled={busy || orders.length === 0} onClick={onApprove}>{busy ? '提交中…' : '批准并提交模拟委托'}</button>
      </>}>
      <div className="grid gap-3">
        {!info.strategyName && <div className="ph-preview-source">{source}</div>}
        {proposal.reason && <p className="muted m-0 whitespace-pre-line text-xs">{proposal.reason}</p>}
        {error && <div className="error" role="alert" data-ux-block="order-feedback">{error}</div>}
        <RebalancePreview orders={orders} info={info} names={names} prices={(proposal.plan as { prices?: Record<string, number> }).prices} note={proposal.plan.note} date={proposal.signalDate} busy={busy} />
      </div>
    </Modal>
  )
}
