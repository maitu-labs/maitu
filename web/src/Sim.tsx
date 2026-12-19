import { bigNum, fmtNumber, dir, money, pct, signedMoney, signedPct } from './fmt'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Info, Plus, RefreshCw, Scale, Search, Trash2, Wallet, X } from 'lucide-react'
import { api, ApiError, type PortfolioData, type SecurityHit, type SimAccount, type SimOrder, type SimParams, type SimPlan, type SimView } from './api'
import EChart, { type EChartsOption } from './EChart'
import { TIER_TEXT } from './temperature'
import { useChartTheme } from './hooks/useChartTheme'
import { useConfirm, useToast } from './ui/Feedback'
import { useLatest } from './hooks/useLatest'
import { simOrderPlacedMessage } from './simOrderNotice'
import { SimAttributionPanel, SimFollowPanel } from './SimFollow'
import { SimJournalPanel, SimReview } from './SimJournal'
import DataTable, { type DataColumn } from './ui/DataTable'
import SimRiskPanel from './SimRiskPanel'
import HoldingsNews from './HoldingsNews'
import SimMultiFactorPanel from './SimMultiFactorPanel'
import { publishAIContext } from './aiChat'
import { AIDiagnosePortfolioButton, AIScreenButton } from './ui/AIWorkflowButtons'
import { SecName } from './ui/SecName'
import { HelpTip } from './ui/HelpTip'
import { AIInsightCard } from './ui/AIInsight'
import { TrackRecordChip } from './ui/TrackRecordChip'
import { EmptyState, LoadingState, ErrorState } from './ui/StateViews'
import SimHoldingEvents from './SimHoldingEvents'
import { holdingRows, holdingsSummary, planRejections, rebalancePlacedMessage, rebalanceProblem, type RebalanceProblem } from './simHoldings'
import { pageHref } from './navigationModel'
import { replaceHashQuery } from './hashRoute'
import { PageHeader } from './ui/PageHeader'
import { HoverTip } from './ui/Term'
import { PortfolioSegment } from './PortfolioSegment'
import { useUIModules } from './hooks/useUIModules'
import { sampleProgress, simParamsText } from './portfolioView'

const STATUS: Record<string, [string, string]> = {
  pending: ['待成交', 'tag-warn'],
  filled: ['已成交', 'tag-ok'],
  rejected: ['已拒绝', 'tag-bad'],
  expired: ['已过期', 'tag-muted'],
  canceled: ['已撤单', 'tag-muted'],
}
const SOURCE: Record<string, string> = { manual: '手工', rebalance: '调仓（人工确认）', strategy: '策略调仓' }
const qtyText = (x: number) => x.toLocaleString('zh-CN', { maximumFractionDigits: 2 })

const simDir = (x: number) => dir(x, 0.005)
const MIN_ANNUAL_DAYS = 20

export default function Sim() {
  const [accounts, setAccounts] = useState<SimAccount[]>([])
  const [defaults, setDefaults] = useState<SimParams | null>(null)
  const [selected, setSelected] = useState(0)
  // P10-C1：把当前账户告知 AI 副驾抽屉（账户不在 hash 中）。
  useEffect(() => {
    publishAIContext('sim', selected ? { accountId: selected } : null)
    return () => publishAIContext('sim', null)
  }, [selected])
  const [viewState, setView] = useState<SimView | null>(null)
  const [creating, setCreating] = useState(false)
  const [error, setError] = useState('')
  const confirm = useConfirm()
  const toast = useToast()
  const viewRequest = useLatest()
  const view = viewState?.account.id === selected ? viewState : null

  const loadList = useCallback(() => api.simAccounts().then((r) => {
    setAccounts(r.accounts)
    setDefaults(r.defaults)
    setSelected((cur) => (r.accounts.some((a) => a.id === cur) ? cur : r.accounts[0]?.id ?? 0))
  }, (e) => setError(e.message)), [])
  useEffect(() => { loadList() }, [loadList])

  const loadView = useCallback(() => {
    const task = viewRequest.start()
    if (!selected) { setView(null); return }
    setError('')
    api.simAccount(selected, task.signal).then((view) => {
      if (task.current()) setView(view)
    }, (e: Error) => {
      if (task.current()) { setView(null); setError(e.message) }
    })
  }, [selected, viewRequest])
  useEffect(() => {
    loadView()
    return viewRequest.cancel
  }, [loadView, viewRequest])

  const remove = async () => {
    if (!view) return
    const ok = await confirm({
      title: '删除模拟账户',
      message: `删除模拟账户「${view.account.name}」及其全部委托记录？不可恢复。`,
      confirmText: '删除账户',
      danger: true,
    })
    if (!ok) return
    try {
      await api.deleteSimAccount(view.account.id)
      toast.success(`已删除模拟账户「${view.account.name}」`)
      await loadList()
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    }
  }

  const createQuickDefault = async () => {
    if (!defaults) return
    setError('')
    try {
      const r = await api.createSimAccount({ name: '默认跟单模拟盘', cash: 1000000, start: '', params: defaults })
      toast.success('已创建 100 万元默认模拟账户')
      await loadList()
      setSelected(r.id)
    } catch (e) {
      setError(e instanceof ApiError ? e.message : String(e))
    }
  }

  // V15：首页“按建议调仓”（#/portfolio?action=rebalance）与页头按钮都发一次调仓请求；调仓区挂载后只消费一次。
  const [adviceRequest, setAdviceRequest] = useState(() => (parseSimQuery().action === 'rebalance' ? 1 : 0))
  const consumedAdvice = useRef(0)
  const consumeAdvice = useCallback((request: number) => {
    if (!request || consumedAdvice.current === request) return false
    consumedAdvice.current = request
    replaceHashQuery('sim', { action: null }) // 刷新页面不再重复触发
    return true
  }, [])
  useEffect(() => {
    const onHash = () => { if (parseSimQuery().action === 'rebalance') setAdviceRequest((n) => n + 1) }
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [])

  return (
    <div className="page">
      {/* v5 W10（方案 6.8）：页面标题下的介绍句收进标题旁 ⓘ（L3 帮助）；“模拟盘 ｜ 目标组合”分段在有目标组合时出现。 */}
      <PageHeader title="持仓" page="sim" badge={<PortfolioSegment current="sim" />}
        actions={accounts.length > 0 && <>
          <button type="button" className="btn btn-primary" data-ux-block="rebalance" disabled={!view} onClick={() => { setCreating(false); setAdviceRequest((n) => n + 1) }}
            title="按首页的建议仓位测算模拟调仓清单（预览确认后才下单）">
            <Scale className="h-4 w-4" />
            按建议模拟调仓
          </button>
          <NewMenu disabled={creating} onAccount={() => setCreating(true)} />
        </>} />
      {error && <div className="error" role="alert" onClick={() => setError('')}>{error}</div>}
      {accounts.length > 1 && <div className="seg flex-wrap" role="group" aria-label="模拟账户">
        {accounts.map((a) => (
          <button key={a.id} type="button" className={a.id === selected && !creating ? 'on' : ''} aria-pressed={a.id === selected && !creating}
            title={`初始 ${money(a.cash)} · ${a.start} 起`} onClick={() => { setCreating(false); setSelected(a.id) }}>{a.name}</button>
        ))}
      </div>}

      {accounts.length === 0 && defaults ? <section className="panel flex min-h-[320px] flex-col items-center justify-center gap-4 p-8 text-center" data-ux-block="sim-empty">
        <Wallet className="h-10 w-10 text-[var(--accent)]" />
        <HelpTip helpKey="sim-empty" label="模拟盘" />
        <div><h2 className="m-0 text-lg">{adviceRequest ? '先开一个模拟账户，再按建议模拟调仓' : '开始你的模拟盘'}</h2><p className="muted m-0 mt-2 text-sm">虚拟资金，按下一交易日收盘撮合。</p></div>
        <button type="button" className="btn btn-primary" onClick={createQuickDefault}>{adviceRequest ? '一键开启 100 万模拟盘并测算调仓' : '一键开启 100 万模拟盘'}</button>
      </section> : creating && defaults ? (
        <CreateForm defaults={defaults} onCancel={() => setCreating(false)} onCreated={(id) => { setCreating(false); loadList().then(() => setSelected(id)) }} />
      ) : view ? (
        <Account view={view} reload={loadView} onDelete={remove} onError={setError} adviceRequest={adviceRequest} consumeAdvice={consumeAdvice} />
      ) : accounts.length > 0 && !error ? <div className="panel p-4"><LoadingState rows={3} label="正在回放模拟账户…" /></div> : null}
    </div>
  )
}

/** v5 W10（方案 5.3）：“新建”菜单——模拟账户，或目标组合（没有目标组合时，目标组合只从这里进）。 */
function NewMenu({ disabled, onAccount }: { disabled: boolean; onAccount: () => void }) {
  const ref = useRef<HTMLDetailsElement>(null)
  const { modules } = useUIModules()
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
    <details ref={ref} className="sim-new-menu relative">
      <summary className={`btn list-none ${disabled ? 'pointer-events-none opacity-60' : ''}`} aria-disabled={disabled || undefined}>
        <Plus className="h-4 w-4" />
        新建
      </summary>
      <div className="absolute right-0 z-30 mt-1 grid min-w-36 gap-0.5 rounded-lg border border-[var(--line-strong)] bg-[var(--panel)] p-1 shadow-[var(--shadow-md)]" role="menu">
        <button type="button" role="menuitem" className="btn btn-ghost justify-start" onClick={() => { close(); onAccount() }}>模拟账户</button>
        {modules?.portfolio !== false && <a role="menuitem" className="btn btn-ghost justify-start no-underline" href={pageHref('portfolio')} onClick={close}>目标组合</a>}
      </div>
    </details>
  )
}

function CreateForm({ defaults, onCancel, onCreated }: { defaults: SimParams; onCancel: () => void; onCreated: (id: number) => void }) {
  const [name, setName] = useState('')
  const [cash, setCash] = useState(1000000)
  const [start, setStart] = useState('')
  const [p, setP] = useState<SimParams>(defaults)
  const [error, setError] = useState('')
  const num = (k: Exclude<keyof SimParams, 'checkPriceLimit'>, label: string, step: number, scale = 1, help = '') => (
    <label className="field">
      <span>{label}</span>
      <input type="number" step={step} value={+(((p[k] as number) ?? 0) * scale).toFixed(6)} onChange={(e) => setP({ ...p, [k]: (e.target.valueAsNumber || 0) / scale })} />
      {help && <small className="muted">{help}</small>}
    </label>
  )
  const create = async () => {
    setError('')
    try {
      const r = await api.createSimAccount({ name, cash, start, params: p })
      onCreated(r.id)
    } catch (e) {
      setError(e instanceof ApiError ? e.message : String(e))
    }
  }
  return (
    <section className="panel pf-editor">
      <div className="panel-head"><strong>新建模拟账户</strong><span className="muted">参数创建后不可修改（改参数会让历史成交失去依据）</span></div>
      <div className="form-grid">
        <label className="field"><span>名称</span><input value={name} maxLength={40} onChange={(e) => setName(e.target.value)} /></label>
        <label className="field"><span>初始资金（元）</span><input type="number" step={10000} value={cash} onChange={(e) => setCash(e.target.valueAsNumber || 0)} /></label>
        <label className="field"><span>起始日（可空）</span><input type="date" value={start} onChange={(e) => setStart(e.target.value)} /><small className="muted">空为今天；净值曲线从这天开始</small></label>
        {num('commissionRate', '佣金费率（万分之）', 0.1, 10000)}
        {num('minCommission', '最低佣金（元）', 1)}
        {num('stampDuty', '印花税（万分之，股票卖出）', 0.5, 10000)}
        {num('slippageBps', '滑点（基点）', 1, 1, '买入价上浮、卖出价下浮')}
        {num('lotSize', '每手股数', 100)}
        {num('expireDays', '委托有效期（交易日）', 1, 1, '停牌等原因超过这么多交易日未成交则过期')}
        {num('maxOrderAmount', '单笔金额上限（元，0 不限）', 10000, 1, '风控：超过则拒绝提交')}
        <label className="field">
          <span>涨跌停撮合约束</span>
          <label className="flex items-center gap-2 text-xs text-[var(--ink)] pt-1.5">
            <input type="checkbox" checked={!!p.checkPriceLimit} onChange={(e) => setP({ ...p, checkPriceLimit: e.target.checked })} />
            启用（涨停不买、跌停不卖，顺延至次日）
          </label>
          <small className="muted">主板按 ±9.8%，创业板/科创板按 ±19.8% 判定</small>
        </label>
      </div>
      {error && <ErrorState error={error} className="mx-4 mb-3" />}
      <div className="form-foot" style={{ padding: '0 16px 16px' }}>
        <span style={{ flex: 1 }} />
        <button className="btn" onClick={onCancel}>取消</button>
        <button className="btn btn-primary" disabled={!name.trim()} onClick={create}>创建</button>
      </div>
    </section>
  )
}

function Account({ view, reload, onDelete, onError, adviceRequest, consumeAdvice }: { view: SimView; reload: () => void; onDelete: () => void; onError: (s: string) => void; adviceRequest: number; consumeAdvice: (request: number) => boolean }) {
  const { account: a, state: s } = view
  const chartTheme = useChartTheme()
  const ret = s.equity / a.cash - 1
  const curve = useMemo(() => s.curve ?? [], [s.curve])
  const bench = useMemo(() => view.bench ?? [], [view.bench])
  const benchRet = curve.length > 1 && bench[0] > 0 ? bench[bench.length - 1] / bench[0] - 1 : null
  const name = (code: string) => view.names[code] ?? ''

  const option = useMemo<EChartsOption | null>(() => {
    if (curve.length < 2) return null
    const ink = chartTheme.css('--ink-2'), inkMain = chartTheme.css('--ink'), line = chartTheme.css('--chart-grid') || chartTheme.css('--line')
    return {
      animation: false,
      tooltip: {
        trigger: 'axis',
        backgroundColor: chartTheme.css('--tooltip-bg') || chartTheme.css('--panel'),
        borderColor: chartTheme.css('--tooltip-border') || chartTheme.css('--line-strong'),
        borderWidth: 1,
        textStyle: { color: inkMain, fontSize: 12 },
        valueFormatter: (v: unknown) => (typeof v === 'number' ? fmtNumber(v,4) : String(v)),
      },
      legend: { top: 0, left: 0, textStyle: { color: ink, fontSize: 12 }, itemWidth: 14, itemHeight: 3 },
      grid: { left: 54, right: 24, top: 34, bottom: 50 },
      xAxis: { type: 'category', data: curve.map((p) => p.date), boundaryGap: false, axisLine: { lineStyle: { color: line } }, axisTick: { show: false }, axisLabel: { color: ink, fontSize: 11 } },
      yAxis: { type: 'value', scale: true, splitLine: { lineStyle: { color: line, type: 'dashed' } }, axisLabel: { color: ink, fontSize: 11 } },
      dataZoom: [{ type: 'inside' }, { type: 'slider', height: 18, bottom: 8, borderColor: chartTheme.css('--line'), textStyle: { color: ink } }],
      series: [
        { name: '账户净值', type: 'line', data: curve.map((p) => p.equity / a.cash), showSymbol: false, lineStyle: { width: 2, color: chartTheme.css('--accent') }, itemStyle: { color: chartTheme.css('--accent') } },
        { name: '沪深300', type: 'line', data: bench.map((b) => (bench[0] > 0 ? b / bench[0] : null)), showSymbol: false, lineStyle: { width: 1.3, color: ink }, itemStyle: { color: ink } },
      ],
    }
  }, [curve, bench, a.cash, chartTheme])

  const st = view.stats
  // 一两个交易日算出的年化、夏普只是噪声（例如 −0.3%、夏普 −42），样本够了再显示。
  const annualOk = (st?.tradingDays ?? 0) >= MIN_ANNUAL_DAYS
  const tiles: { k: string; v: string; sub: string; cls?: string }[] = [
    { k: '总资产', v: money(s.equity), sub: `初始 ${money(a.cash)} · 可用现金 ${money(s.cash)}` },
    {
      k: '总收益 / 超额',
      v: signedPct(ret, 2),
      sub:
        st?.excessRet != null
          ? `超额 ${signedPct(st.excessRet, 2)}（沪深300 ${signedPct(st.benchRet ?? 0, 2)}）`
          : benchRet === null
            ? ''
            : `同期沪深300 ${signedPct(benchRet, 2)}`,
      cls: simDir(ret),
    },
    {
      k: '年化 / 夏普',
      v: annualOk && st?.cagr != null ? signedPct(st.cagr, 1) : '待积累',
      sub: annualOk && st?.sharpe != null ? `夏普 ${fmtNumber(st.sharpe,2)} · 波动 ${pct(st.vol ?? 0, 1)}` : sampleProgress(st?.tradingDays ?? curve.length, MIN_ANNUAL_DAYS),
      cls: annualOk && st?.cagr != null ? simDir(st.cagr) : '',
    },
    {
      k: '最大回撤 / 费用',
      v: st ? signedPct(st.maxDD, 2) : '—',
      sub: `已实现 ${signedMoney(s.realized)} · 成交 ${st?.filledOrders ?? 0} 笔 · 费 ${money(s.fees)}`,
      cls: st && st.maxDD < -0.0005 ? 'down' : '',
    },
  ]
  const rows = holdingRows(s.positions, s.equity, view.names)
  const sum = holdingsSummary(rows, s.equity, s.cash)
  const pendingBuys = (view.orders ?? []).filter((o) => o.status === 'pending' && o.side === 'buy').length
  const holdingCodes = useMemo(() => [...new Set([...(s.positions ?? []).map((p) => p.code), ...(view.orders ?? []).filter((o) => o.status === 'pending' && o.side === 'buy').map((o) => o.code)])], [s.positions, view.orders])
  return (
    <>
      <section className="panel" aria-label="模拟账户" data-ux-block="sim-account">
        <div className="panel-head">
          <strong>{a.name}</strong>
          {/* v5 W10（方案 6.8）：费率参数从账户行常驻小字收进账户名旁的 ⓘ。 */}
          <HoverTip tip={simParamsText(a.params, view.cutoff)} className="inline-flex items-center no-underline text-[var(--ink-3)]">
            <Info className="h-3.5 w-3.5" aria-label="账户参数" />
          </HoverTip>
          <HelpTip helpKey="sim-account" label="模拟账户" />
          <span className="muted mono text-xs">{a.start} 起 · 回放到 {s.asOf || a.start}</span>
          <span style={{ flex: 1 }} />
          <AIDiagnosePortfolioButton accountId={a.id} className="btn-ghost" />
          <button className="btn btn-ghost" onClick={reload}>
            <RefreshCw className="h-3.5 w-3.5" />
            刷新
          </button>
          <button className="btn btn-ghost text-[var(--bad)]" onClick={onDelete}>
            <Trash2 className="h-3.5 w-3.5" />
            删除
          </button>
        </div>
      </section>
      {/* v5 W10（方案 6.8）：顺序改为 资产卡 → 持仓 → 复盘医生（一句话 + 依据）→ 调仓。 */}
      <div className="grid grid-cols-2 gap-3.5 xl:grid-cols-4">
        {tiles.map((t) => (
          <div key={t.k} className="panel p-4">
            <div className="text-xs text-[var(--ink-2)]">{t.k}</div>
            <div className={`mt-1 text-2xl font-bold tracking-tight mono ${t.cls ?? ''}`}>{t.v}</div>
            <div className="mt-1 text-xs text-[var(--ink-3)]">{t.sub}</div>
          </div>
        ))}
      </div>
      <div className="grid items-start gap-3.5 xl:grid-cols-[minmax(0,1fr)_380px]">
        <section className="panel min-w-0" aria-label="持仓" data-ux-block="holdings">
          <div className="panel-head">
            <strong>持仓</strong>
            <HelpTip helpKey="holdings" label="持仓" />
            <span className="muted text-xs">{rows.length
              ? `${rows.length} 只 · 市值 ${bigNum(sum.value, 2)} · 仓位 ${pct(sum.positionPct, 1)} · 现金 ${pct(sum.cashPct, 1)}${pendingBuys ? ` · ${pendingBuys} 笔买单待成交` : ''}`
              : pendingBuys ? `${pendingBuys} 笔买单待成交` : '空仓'}</span>
            {rows.length > 0 && <span className={`ml-auto mono text-xs ${simDir(sum.pnl)}`}>浮动盈亏 {signedMoney(sum.pnl)}{sum.pnlPct != null && `（${signedPct(sum.pnlPct, 2)}）`}</span>}
          </div>
          {rows.length > 0 ? (
            <div className="table-scroll"><table className="table static">
              <thead><tr><th>证券</th><th className="num">数量</th><th className="num">成本价</th><th className="num">现价</th><th className="num">市值</th><th className="num">浮动盈亏</th><th className="num">占比</th></tr></thead>
              <tbody>
                {rows.map((p) => (
                  <tr key={p.code}>
                    <td><SecName code={p.code} name={p.name} kind={p.kind} href={`#/watch/${p.kind}/${p.code}`} /></td>
                    <td className="num mono">{qtyText(p.qty)}</td>
                    <td className="num mono">{p.avgCost != null ? fmtNumber(p.avgCost, p.kind === 'fund' ? 3 : 2) : ''}</td>
                    <td className="num mono" title={`最新收盘价（${p.priceDate}）；模拟盘按收盘价估值与撮合`}>{fmtNumber(p.price, p.kind === 'fund' ? 3 : 2)} <span className="muted small">{p.priceDate.slice(5)}</span></td>
                    <td className="num mono">{money(p.value)}</td>
                    <td className={`num mono nowrap ${simDir(p.pnl)}`}>{signedMoney(p.pnl)}{p.pnlPct != null && <span className="small ml-1.5">{signedPct(p.pnlPct, 2)}</span>}</td>
                    <td className="num mono">{p.weight != null ? pct(p.weight, 1) : ''}</td>
                  </tr>
                ))}
              </tbody>
            </table></div>
          ) : pendingBuys ? (
            <EmptyState title={`还没有成交的持仓：${pendingBuys} 笔买单待撮合`} hint="委托在提交后的下一个交易日按收盘价成交，成交结果在再下一个交易日出现。" action={null} />
          ) : (
            <EmptyState title="空仓" hint="先预览，确认后才下单。" action={{ label: '按建议仓位模拟调仓', href: '#/portfolio?action=rebalance' }} />
          )}
        </section>
        <div className="grid min-w-0 grid-cols-[minmax(0,1fr)] gap-3.5">
          <SimRiskPanel usage={view.riskUsage} names={view.names} onChanged={reload} />
          <SimHoldingEvents codes={holdingCodes} names={view.names} />
        </div>
      </div>
      {/* v4 P16（方案 7.7）：“复盘医生”结论卡：持仓风险、集中度与排雷规则一句话，没配模型时是规则摘要；数字的出处在“依据”里。 */}
      <AIInsightCard kind="portfolio_doctor" subject={String(a.id)} title="复盘医生：持仓风险一句话" />
      <RebalanceForm accountId={a.id} onPlaced={reload} adviceRequest={adviceRequest} consumeAdvice={consumeAdvice} />
      <OrderForm accountId={a.id} onPlaced={reload} />
      <Orders key={a.id} orders={view.orders ?? []} name={name} accountId={a.id} onChanged={reload} onError={onError} />
      {option && (
        <section className="panel chart-panel">
          <div className="panel-head"><strong><HoverTip tip="账户总资产 ÷ 初始资金；沪深300 为价格指数">净值</HoverTip></strong></div>
          <EChart option={option} height={300} />
        </section>
      )}
      <HoldingsNews codes={(view.state.positions ?? []).map((p) => p.code)} names={view.names} />
      <SimAttributionPanel view={view} />
      <SimJournalPanel key={a.id} accountId={a.id} orders={view.orders} />
      <SimFollowPanel key={a.id} view={view} reload={reload} />
      <SimMultiFactorPanel key={`mf-${a.id}`} accountId={a.id} onPlaced={reload} />
    </>
  )
}

function parseSimQuery() {
  const idx = location.hash.indexOf('?')
  if (idx < 0) return { code: '', name: '', action: '' }
  const sp = new URLSearchParams(location.hash.slice(idx + 1))
  return { code: sp.get('code') ?? '', name: sp.get('name') ?? '', action: sp.get('action') ?? '' }
}

function OrderForm({ accountId, onPlaced }: { accountId: number; onPlaced: () => void }) {
  const [q, setQ] = useState('')
  const [hits, setHits] = useState<SecurityHit[]>([])
  const [open, setOpen] = useState(false)
  const [code, setCode] = useState(() => parseSimQuery().code)
  const [selectedName, setSelectedName] = useState(() => parseSimQuery().name)
  const [side, setSide] = useState<'buy' | 'sell'>('buy')
  const [qty, setQty] = useState(100)
  const [note, setNote] = useState('')
  const [busy, setBusy] = useState(false)
  const [feedback, setFeedback] = useState<{ ok: boolean; title: string; detail: string } | null>(null)
  const toast = useToast()
  const boxRef = useRef<HTMLDivElement>(null)
  const secRef = useRef<HTMLElement>(null)

  useEffect(() => {
    const syncQuery = () => {
      const parsed = parseSimQuery()
      if (parsed.code) {
        setCode(parsed.code)
        setSelectedName(parsed.name)
        setTimeout(() => secRef.current?.scrollIntoView({ behavior: 'smooth', block: 'center' }), 120)
      }
    }
    syncQuery()
    window.addEventListener('hashchange', syncQuery)
    return () => window.removeEventListener('hashchange', syncQuery)
  }, [])

  useEffect(() => {
    const onClick = (e: MouseEvent) => {
      if (boxRef.current && !boxRef.current.contains(e.target as Node)) setOpen(false)
    }
    document.addEventListener('mousedown', onClick)
    return () => document.removeEventListener('mousedown', onClick)
  }, [])

  useEffect(() => {
    if (!q.trim()) { setHits([]); setOpen(false); return }
    const t = setTimeout(() => api.searchSecurities(q).then((r) => { setHits(r.items.filter((h) => h.kind !== 'ofund')); setOpen(true) }, () => {}), 220)
    return () => clearTimeout(t)
  }, [q])
  const submit = async () => {
    setBusy(true)
    setFeedback(null)
    try {
      const { ids } = await api.placeSimOrders(accountId, 'manual', [{ code, side, qty, note }])
      setNote('')
      // WP-5 U4：下单成功后明确提示代码、方向、数量与排队状态；V15 起同时在面板内留一条结果，不只靠一闪而过的 toast。
      const message = simOrderPlacedMessage({ ids: ids ?? [], code, name: selectedName, side, qty })
      toast.success(message)
      setFeedback({ ok: true, title: message, detail: '' })
      onPlaced()
    } catch (e) {
      const problem = rebalanceProblem(e instanceof ApiError ? e.message : String(e))
      setFeedback({ ok: false, title: problem.kind === 'risk' ? '被核心风控拦下，委托没有提交' : '委托没有提交', detail: problem.detail })
    } finally {
      setBusy(false)
    }
  }
  return (
    <section ref={secRef} className="panel">
      <div className="panel-head">
        <strong>手工下单</strong>
        {code && (
          <span className="tag tag-cold mono">
            已选 {code} {selectedName}
          </span>
        )}
        <span className="muted text-xs">下一交易日收盘成交</span>
      </div>
      <div className="sim-order">
        <div ref={boxRef} className="relative min-w-60 flex-1">
          <Search className="pointer-events-none absolute top-1/2 left-3 h-3.5 w-3.5 -translate-y-1/2 text-[var(--ink-3)]" />
          <input
            aria-label="搜索下单标的"
            placeholder={code ? `已选 ${code}${selectedName ? ' ' + selectedName : ''}，可重新搜索` : '搜索股票或场内基金…'}
            value={q}
            onFocus={() => hits.length > 0 && setOpen(true)}
            onChange={(e) => setQ(e.target.value)}
            className="h-8.5 w-full rounded-lg border border-[var(--line-strong)] bg-[var(--bg-subtle)] pr-8 pl-9 text-sm text-[var(--ink)] placeholder:text-[var(--ink-3)] focus:border-[var(--accent)] focus:ring-2 focus:ring-[var(--accent-soft)] focus:outline-none"
          />
          {q && (
            <button type="button" aria-label="清空搜索" onClick={() => { setQ(''); setHits([]); setOpen(false) }} className="absolute top-1/2 right-2.5 -translate-y-1/2 text-[var(--ink-3)] hover:text-[var(--ink)]">
              <X className="h-3.5 w-3.5" />
            </button>
          )}
          {open && hits.length > 0 && (
            <ul className="absolute top-full right-0 left-0 z-30 mt-1.5 max-h-64 list-none overflow-y-auto rounded-xl border border-[var(--line-strong)] bg-[var(--panel)] p-1.5 shadow-[var(--shadow-md)]">
              {hits.map((h) => (
                <li key={h.kind + h.code}>
                  <button
                    type="button"
                    onClick={() => { setCode(h.code); setSelectedName(h.name || ''); setQ(''); setHits([]); setOpen(false) }}
                    className="flex w-full items-center justify-between gap-2 rounded-lg px-2.5 py-2 text-left text-sm text-[var(--ink)] hover:bg-[var(--panel-2)]"
                  >
                    <SecName className="min-w-0" code={h.code} name={h.name} kind={h.kind} />
                    {!h.hasData && <span className="tag tag-warn">本地无数据</span>}
                  </button>
                </li>
              ))}
            </ul>
          )}
        </div>
        <div className="seg" role="group" aria-label="委托方向">
          <button type="button" className={side === 'buy' ? 'on' : ''} aria-pressed={side === 'buy'} onClick={() => setSide('buy')}>买入</button>
          <button type="button" className={side === 'sell' ? 'on' : ''} aria-pressed={side === 'sell'} onClick={() => setSide('sell')}>卖出</button>
        </div>
        <input className="pf-weight" type="number" step={100} min={0} value={qty} aria-label="委托股数" title="委托股数（股）" onChange={(e) => setQty(e.target.valueAsNumber || 0)} />
        <input className="sim-note" placeholder="备注（可空）" aria-label="委托备注" value={note} maxLength={200} onChange={(e) => setNote(e.target.value)} />
        <button type="button" className="btn btn-primary" disabled={busy || !code || qty <= 0} onClick={submit}>提交模拟委托</button>
      </div>
      {feedback && <div className={`${feedback.ok ? 'rounded-lg border border-[var(--ok)] bg-[var(--panel-2)] px-3 py-2 text-sm text-[var(--ink)]' : 'error'} mx-4 mb-3`} role={feedback.ok ? 'status' : 'alert'} data-ux-block="order-feedback">
        <strong>{feedback.title}</strong>{feedback.detail && <div className="mt-1 whitespace-pre-line text-xs">{feedback.detail}</div>}
      </div>}
    </section>
  )
}

const ETF_PROXIES = [
  { code: '510300', label: '沪深300ETF' },
  { code: '510500', label: '中证500ETF' },
  { code: '515080', label: '中证红利ETF' },
  { code: '159915', label: '创业板ETF' },
]

const OTHER_ETF = 'other'

type RebalanceMode = 'advice' | 'thermo_pf' | 'strategy' | 'portfolio'
const REBALANCE_MODES: { key: RebalanceMode; label: string; hint: string }[] = [
  { key: 'advice', label: '按首页建议（推荐）', hint: '有持仓时把现有持仓等比例调到建议总仓位，不替你换股；空仓时用所选宽基 ETF 承接。' },
  { key: 'thermo_pf', label: '目标组合 × 建议仓位', hint: '按目标组合的权重配置，总仓位乘以首页建议仓位；组合里没有的持仓会卖出。' },
  { key: 'strategy', label: '单只宽基 ETF', hint: '把建议仓位全部放进一只宽基 ETF；其他持仓会全部卖出。' },
  { key: 'portfolio', label: '目标组合满仓', hint: '按目标组合权重满仓再平衡，不看仓位建议；组合里没有的持仓会卖出。' },
]

// V15：调仓预览。测算 → 逐笔风控预检 → 确认后整批提交（后端 PlaceSimOrders 再完整走一遍 sim.Checkers，任何一笔不过整批不提交）。
function RebalanceForm({ accountId, onPlaced, adviceRequest, consumeAdvice }: { accountId: number; onPlaced: () => void; adviceRequest: number; consumeAdvice: (request: number) => boolean }) {
  const [portfolios, setPortfolios] = useState<PortfolioData[]>([])
  const [mode, setMode] = useState<RebalanceMode>('advice')
  const [pid, setPid] = useState(0)
  const [proxy, setProxy] = useState('510300')
  const [customProxy, setCustomProxy] = useState(false)
  const proxyChoice = customProxy || !ETF_PROXIES.some((etf) => etf.code === proxy) ? OTHER_ETF : proxy
  const [plan, setPlan] = useState<SimPlan | null>(null)
  const [problem, setProblem] = useState<RebalanceProblem | null>(null)
  const [placed, setPlaced] = useState('')
  const [loading, setLoading] = useState(false)
  const [busy, setBusy] = useState(false)
  const rebRef = useRef<HTMLElement>(null)
  const toast = useToast()

  useEffect(() => {
    api.portfolios().then((l) => { setPortfolios(l); setPid((cur) => cur || l[0]?.id || 0) }, () => setPortfolios([]))
  }, [])

  const preview = useCallback(async (m: RebalanceMode) => {
    setProblem(null)
    setPlaced('')
    setPlan(null)
    setLoading(true)
    try {
      const body = m === 'advice' ? { followAdvice: true, strategyCode: proxy }
        : m === 'strategy' ? { strategyCode: proxy }
          : { portfolioId: pid, useThermometer: m === 'thermo_pf' }
      setPlan(await api.planSimRebalance(accountId, body))
    } catch (e) {
      setProblem(rebalanceProblem(e instanceof ApiError ? e.message : String(e)))
    } finally {
      setLoading(false)
    }
  }, [accountId, pid, proxy])
  const previewRef = useRef(preview)
  useEffect(() => { previewRef.current = preview }, [preview])

  // 首页“按建议调仓”或页头按钮：切到“按首页建议”并立即测算，滚到这里。
  useEffect(() => {
    if (!consumeAdvice(adviceRequest)) return
    setMode('advice')
    void previewRef.current('advice')
    const timer = setTimeout(() => rebRef.current?.scrollIntoView({ behavior: 'smooth', block: 'start' }), 120)
    return () => clearTimeout(timer)
  }, [adviceRequest, consumeAdvice])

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

  const sp = plan?.strategy
  const planOrders = plan?.plan.orders ?? []
  const rejected = planRejections(plan)
  const needsPortfolio = mode === 'thermo_pf' || mode === 'portfolio'
  const canPreview = needsPortfolio ? pid > 0 : /^\d{6}$/.test(proxy)
  return (
    <section ref={rebRef} className="panel" aria-label="按建议调仓" data-ux-block="rebalance-panel">
      <div className="panel-head">
        <Scale className="h-4 w-4 text-[var(--accent)]" />
        <strong>模拟调仓</strong>
        <HelpTip helpKey="rebalance-panel" label="模拟调仓" />
        <span className="muted text-xs">预览并通过风控后才下单</span>
      </div>
      <div className="sim-order flex-wrap">
        {/* v4 P16（方案 7.7）：原来一行 9 个按钮（4 种方式 + 4 只 ETF + 代码框），收成“调仓方式 ▾”+ 承接标的 ▾ +“测算调仓清单”。 */}
        <label className="flex items-center gap-1.5 text-xs text-[var(--ink-2)]">
          <HoverTip tip={REBALANCE_MODES.find((m) => m.key === mode)?.hint}>调仓方式</HoverTip>
          <select className="sim-select" aria-label="调仓方式" value={mode} title={REBALANCE_MODES.find((m) => m.key === mode)?.hint}
            onChange={(e) => { setMode(e.target.value as RebalanceMode); setPlan(null); setProblem(null) }}>
            {REBALANCE_MODES.map((m) => <option key={m.key} value={m.key}>{m.label}</option>)}
          </select>
        </label>
        {needsPortfolio ? (
          portfolios.length > 0 ? (
            <label className="flex items-center gap-1.5 text-xs text-[var(--ink-2)]">
              目标组合
              <select className="sim-select" aria-label="目标组合" value={pid} onChange={(e) => { setPid(+e.target.value); setPlan(null) }}>
                {portfolios.map((p) => <option key={p.id} value={p.id}>{p.name}（{p.items.length} 只标的）</option>)}
              </select>
            </label>
          ) : (
            <a href={pageHref('portfolio')} className="btn btn-ghost text-xs no-underline">还没有目标组合，去建一个 →</a>
          )
        ) : (
          <label className="flex items-center gap-1.5 text-xs text-[var(--ink-2)]">
            {mode === 'advice' ? '空仓时买入' : '宽基 ETF'}
            <select className="sim-select" aria-label={mode === 'advice' ? '空仓时承接的宽基 ETF' : '宽基 ETF'} value={proxyChoice}
              onChange={(e) => { const v = e.target.value; setPlan(null); if (v === OTHER_ETF) setCustomProxy(true); else { setCustomProxy(false); setProxy(v) } }}>
              {ETF_PROXIES.map((etf) => <option key={etf.code} value={etf.code}>{etf.label} {etf.code}</option>)}
              <option value={OTHER_ETF}>其他 ETF（填代码）</option>
            </select>
            {proxyChoice === OTHER_ETF && <input className="pf-weight mono text-xs" aria-label="其他 ETF 代码" placeholder="6位代码" value={proxy} maxLength={6} autoFocus onChange={(e) => { setProxy(e.target.value.trim()); setPlan(null) }} />}
          </label>
        )}
        <button type="button" className="btn btn-primary" disabled={!canPreview || loading} onClick={() => void preview(mode)}>
          {loading ? '测算中…' : '测算调仓清单'}
        </button>
      </div>
      {placed && <div className="mx-4 mb-3 rounded-lg border border-[var(--ok)] bg-[var(--panel-2)] px-3 py-2 text-sm text-[var(--ink)]" role="status" data-ux-block="order-feedback">{placed}。成交后持仓和风控额度会自动更新；也可在下方“委托”里撤单。</div>}
      {problem && <div className={`${problem.kind === 'risk' || problem.kind === 'other' ? 'error' : 'notice'} mx-4 mb-3`} role="alert" data-ux-block="order-feedback">
        <strong>{problem.title}</strong>
        <div className="mt-1 whitespace-pre-line text-xs">{problem.detail}</div>
        {problem.kind === 'valuation' && <a className="mt-1 inline-block text-xs" href={pageHref('overview')}>回首页看缺什么 →</a>}
        {problem.kind === 'nodata' && <a className="mt-1 inline-block text-xs" href={pageHref('data')}>去数据健康中心补齐 →</a>}
      </div>}
      {loading && <div className="px-4 pb-3"><LoadingState rows={2} label="正在按最新收盘价测算并做风控预检…" /></div>}
      {sp && (
        <div className="mx-4 mb-3 grid gap-2 rounded-xl border border-[var(--line)] bg-[var(--bg-subtle)] px-3.5 py-2.5 text-xs text-[var(--ink-2)]">
          <div>
            首页建议仓位 <strong className="mono text-[var(--accent)]">{fmtNumber(sp.weight * 100, 0)}%</strong>（{sp.date}）：估值档 <strong className="text-[var(--ink)]">{TIER_TEXT[sp.tier] ?? sp.tier}</strong> 底仓{' '}
            <strong className="mono text-[var(--ink)]">{fmtNumber(sp.base * 100, 0)}%</strong>
            {sp.overlay !== 0 && `，温度信号 ${sp.overlay > 0 ? '+' : ''}${fmtNumber(sp.overlay * 100, 0)}%`}，保留现金 {fmtNumber(100 - sp.weight * 100, 0)}%。
          </div>
          <TrackRecordChip kind="position" />
        </div>
      )}
      {plan && (planOrders.length === 0 ? (
        <EmptyState title="不用调仓" hint="当前持仓已经接近建议仓位（差额不足一手）。" action={null} />
      ) : (
        <>
          <div className="table-scroll"><table className="table static">
            <thead><tr><th>方向</th><th>证券</th><th className="num">数量（股 / 份）</th><th>说明</th><th>风控预检</th></tr></thead>
            <tbody>
              {planOrders.map((o, i) => {
                const reason = plan.checks?.[i] ?? ''
                return (
                  <tr key={i}>
                    <td><span className={`tag ${o.side === 'buy' ? 'tag-up' : 'tag-down'}`}>{o.side === 'buy' ? '买入' : '卖出'}</span></td>
                    <td><SecName className="text-[var(--ink)]" code={o.code} name={plan.names?.[o.code]} href={`#/watch/${o.code}`} /></td>
                    <td className="num mono font-semibold">{qtyText(o.qty)}</td>
                    <td className="muted small">{o.note}</td>
                    <td className="small">{plan.checks ? (reason ? <span className="text-[var(--bad)]">不通过：{reason}</span> : <span className="text-[var(--ok)]">通过</span>) : <span className="muted">提交时检查</span>}</td>
                  </tr>
                )
              })}
            </tbody>
          </table></div>
          <div className="form-foot" style={{ padding: '8px 16px 16px' }}>
            <span className={`small ${rejected.length ? 'text-[var(--bad)]' : 'muted'}`}>
              {rejected.length ? `${rejected.length} 笔过不了风控，整批不能提交：调整风控规则或换一种调仓方式后再测算` : plan.plan.note}
            </span>
            <span style={{ flex: 1 }} />
            <AIScreenButton orders={planOrders} />
            <button type="button" className="btn" onClick={() => setPlan(null)}>取消</button>
            <button type="button" className="btn btn-primary" data-ux-block="confirm-rebalance" disabled={busy || rejected.length > 0} onClick={() => void confirmPlan()}>
              {busy ? '提交中…' : `确认提交 ${planOrders.length} 笔模拟委托`}
            </button>
          </div>
        </>
      ))}
    </section>
  )
}

function Orders({ orders, name, accountId, onChanged, onError }: { orders: SimOrder[]; name: (c: string) => string; accountId: number; onChanged: () => void; onError: (s: string) => void }) {
  const [reviewId, setReviewId] = useState<number>()
  const list = [...(orders ?? [])].reverse()
  const cancel = useCallback(async (o: SimOrder) => {
    try {
      await api.cancelSimOrder(accountId, o.id)
      onChanged()
    } catch (e) {
      onError(e instanceof ApiError ? e.message : String(e))
    }
  }, [accountId, onChanged, onError])
  const columns = useMemo<DataColumn<SimOrder>[]>(() => [
    { key: 'id', label: '#', render: (o) => <span className="mono muted">{o.id}</span>, sortValue: (o) => o.id },
    { key: 'placed', label: '提交', render: (o) => <span className="mono nowrap">{o.placedDate}</span>, sortValue: (o) => o.placedDate },
    { key: 'security', label: '证券', render: (o) => <SecName code={o.code} name={name(o.code)} kind={o.kind} href={`#/watch/${o.kind}/${o.code}`} /> },
    { key: 'side', label: '方向', render: (o) => <span className={o.side === 'buy' ? 'up' : 'down'}>{o.side === 'buy' ? '买入' : '卖出'}</span> },
    { key: 'qty', label: '数量', render: (o) => qtyText(o.qty), sortValue: (o) => o.qty, className: 'num mono' },
    { key: 'status', label: '状态', render: (o) => { const [label, cls] = STATUS[o.status] ?? [o.status, 'tag-muted']; return <><span className={`tag ${cls}`}>{label}</span>{o.reason && <div className="muted small">{o.reason}</div>}</> } },
    // 未成交的委托没有成交价、金额与费用：留空而不是用“—”占位，状态列已说明原因。
    { key: 'fillDate', label: '成交', render: (o) => o.fillDate || (o.status === 'pending' ? <span className="muted">待撮合</span> : '') },
    { key: 'price', label: '成交价', render: (o) => o.status === 'filled' ? fmtNumber(o.fillPrice ?? 0, 3) : '', sortValue: (o) => o.fillPrice, className: 'num mono' },
    { key: 'amount', label: '金额', render: (o) => o.status === 'filled' ? money(o.amount ?? 0) : '', sortValue: (o) => o.amount, className: 'num mono' },
    { key: 'fee', label: '费用', render: (o) => o.status === 'filled' ? money(o.fee ?? 0) : '', sortValue: (o) => o.fee, className: 'num mono' },
    { key: 'source', label: '来源 / 说明', render: (o) => <><span className="muted">{SOURCE[o.source] ?? o.source}</span>{o.note && <div className="muted">{o.note}</div>}</> },
    { key: 'actions', label: '操作 / 复盘', render: (o) => <div onClick={(e) => e.stopPropagation()}>{o.status === 'pending' && <button className="btn btn-ghost" onClick={() => cancel(o)}>撤单</button>}{o.status === 'filled' && (reviewId === o.id ? <SimReview accountId={accountId} order={o} onClose={() => setReviewId(undefined)} onSaved={onChanged} /> : <><button className="btn btn-ghost" onClick={() => setReviewId(o.id)}>复盘</button>{o.reviewTags && <div className="small">{o.reviewTags.replaceAll(',', ' · ')}</div>}{o.reviewNote && <div className="muted small whitespace-pre-wrap break-words max-w-60">{o.reviewNote}</div>}</>)}</div> },
  ], [accountId, cancel, name, onChanged, reviewId])
  return (
    <section className="panel">
      <div className="panel-head"><strong><HoverTip tip="委托只新增、不删除；未成交的可以撤单">委托</HoverTip></strong><span className="muted mono text-xs">{orders.length} 笔</span></div>
      {list.length === 0 ? <EmptyState title="还没有委托" hint="所有委托都先经过模拟盘风控检查。" action={null} /> : (<>
        <DataTable rows={list} columns={columns} rowKey={(o) => o.id} storageKey="sim-orders" />
      </>)}
    </section>
  )
}
