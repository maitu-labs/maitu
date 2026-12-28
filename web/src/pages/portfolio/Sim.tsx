import { beijingDate } from '../../tdxView'
import { money } from '../../fmt'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { MoreHorizontal, Plus, RefreshCw, Trash2, Wallet } from 'lucide-react'
import { api, ApiError, type SimAccount, type SimHoldingOwners, type SimLive, type SimParams, type SimView } from '../../api'
import { simLiveApi } from '../../api/endpoints'
import { useConfirm, useToast } from '../../ui/Feedback'
import { useLatest } from '../../hooks/useLatest'
import { useVisibilityPoll } from '../../hooks/useVisibilityPoll'
import { useMarketStatus } from '../../ui/MarketStatus'
import { SimFollowPanel, SimReadError } from './SimFollow'
import SimRiskPanel from './SimRiskPanel'
import { publishAIContext } from '../../aiChat'
import { HelpTip } from '../../ui/HelpTip'
import { ErrorState, LoadingState } from '../../ui/StateViews'
import { pageHref, resolveHash } from '../../navigationModel'
import { replaceHashQuery } from '../../hashRoute'
import { PageHeader } from '../../ui/PageHeader'
import { HoverTip } from '../../ui/Term'
import { PortfolioSegment } from './PortfolioSegment'
import { useUIModules } from '../../hooks/useUIModules'
import { simParamsText } from './portfolioView'
import { useJobFinished } from '../../hooks/useJobFinished'
import { livePollMs, parsePortfolioTab, portfolioAccount, type PortfolioTab } from './portfolioModel'
import { AssetStrip, HoldingsTable, type HoldingTrade } from './HoldingsTab'
import TodayTodo from './TodayTodo'
import SimQuickOrder, { parseSimQuery, type QuickOrderPrefill } from './SimQuickOrder'
import ReviewTab from './ReviewTab'
import { RebalanceDrawer, RebalanceMenu, type RebalanceMode } from './RebalanceDrawer'
import './portfolio.css'

const currentTab = () => parsePortfolioTab(resolveHash(location.hash).query)

/** v7 W6：交易时段每 5 秒取一次盘中估值（后台标签页暂停），其余时段不轮询，只在进页、换账户、下单后和状态切换时取一次。 */

/**
 * 市场状态的钩子每秒走一次时钟；放在这个不渲染任何东西的小组件里，只在状态（盘前、交易中、已收盘……）变了时通知持仓页，
 * 整页不跟着每秒重绘（同选股页的 LiveGate）。
 */
function PhaseGate({ onChange }: { onChange: (phase: string, day: string) => void }) {
  const { status, serverNow } = useMarketStatus()
  const day = beijingDate(serverNow)
  const phase = status ? (status.tradingDay ? status.phase : 'holiday') : ''
  useEffect(() => { onChange(phase, day) }, [phase, day, onChange])
  return null
}

/**
 * 持仓页（v6 W5，方案 6.5、D9）：页内一层分段“持仓 ｜ 策略跟踪 ｜ 复盘 ｜ 目标组合”。
 * - 持仓（默认）：资产条 → 风控一行（可展开）→ 持仓表（来源列）+ 右栏“今日待办”“快捷模拟下单”。首屏回答“赚了吗、持有什么、今天要做什么”。
 * - 策略跟踪（?tab=follow）：现有的策略跟随与多因子调仓（W1b 换成绑定列表）。
 * - 复盘（?tab=review）：净值与超额、复盘医生、归因、交易记录、行为统计。
 * - 目标组合：#/portfolio/plans，不改内容。
 * 页头“模拟调仓 ▾”三项都打开同一个预览抽屉。只改布局和入口，下单、撤单、风控的请求与校验不变。
 */
export default function Sim() {
  const [accounts, setAccounts] = useState<SimAccount[]>([])
  const [defaults, setDefaults] = useState<SimParams | null>(null)
  const [selected, setSelected] = useState(0)
  // P10-C1：把当前账户告知 AI 副驾抽屉（账户不在 hash 中）。
  useEffect(() => {
    publishAIContext('sim', selected ? { accountId: selected } : null)
    return () => publishAIContext('sim', null)
  }, [selected])
  // 账户视图带 owned（每只持仓按策略拆分的名下数量），持仓表“来源”列直接用它。
  const [viewState, setView] = useState<(SimView & { owned?: SimHoldingOwners }) | null>(null)
  const [creating, setCreating] = useState(false)
  const [error, setError] = useState('')
  const [tab, setTab] = useState<PortfolioTab>(currentTab)
  const [drawer, setDrawer] = useState<RebalanceMode | null>(null)
  const confirm = useConfirm()
  const toast = useToast()
  const viewRequest = useLatest()
  const [listError, setListError] = useState('')
  const [viewLoading, setViewLoading] = useState(false)
  const [viewError, setViewError] = useState<Error | null>(null)
  const [day, setDay] = useState(() => beijingDate(Date.now()))
  const view = viewState?.account.id === selected ? viewState : null
  const account = accounts.find(a => a.id === selected)
  // v7 W6（方案 5.1）：盘中估值、可卖数量与下一个成交日。金额都由服务端算，这里只取来显示。
  const [liveState, setLive] = useState<{ id: number; data: SimLive } | null>(null)
  const [liveFailed, setLiveFailed] = useState(false)
  const [phase, setPhase] = useState('')
  const [prefill, setPrefill] = useState<QuickOrderPrefill | null>(null)
  const liveRequest = useLatest()
  const live = liveState?.id === selected && view && liveState.data.replayVersion === view.replayVersion ? liveState.data : null
  const onMarket = useCallback((phase: string, day: string) => { setPhase(phase); setDay(day) }, [])

  const loadList = useCallback(async () => {
    setListError('')
    try {
      const r = await api.simAccounts()
      setAccounts(r.accounts)
      setDefaults(r.defaults)
      setSelected(cur => portfolioAccount(r.accounts, history.state, cur))
    } catch (e) { setListError(e instanceof Error ? e.message : String(e)) }
  }, [])
  useEffect(() => { void loadList() }, [loadList])

  const loadView = useCallback(() => {
    liveRequest.cancel()
    const task = viewRequest.start()
    setViewError(null)
    setViewLoading(!!selected)
    if (!selected) { setView(null); return }
    api.simAccountOwned(selected, task.signal).then((next) => {
      if (task.current()) { setView(next); setViewLoading(false) }
    }, (e: Error) => {
      if (task.current()) { setView(null); setViewLoading(false); setViewError(e) }
    })
  }, [selected, viewRequest, liveRequest])
  useEffect(() => {
    loadView()
    return viewRequest.cancel
  }, [loadView, viewRequest, day])

  const mismatched = useRef('')
  const loadLive = useCallback(() => {
    if (!view) return
    const task = liveRequest.start()
    return simLiveApi.get(selected, task.signal).then((data) => {
      if (!task.current()) return
      setLive({ id: selected, data })
      setLiveFailed(false)
      // 跨页委托或回放变化时重新取详情，避免相同的旧估值反复触发回放。
      if (view.replayVersion === data.replayVersion) mismatched.current = ''
      else if (mismatched.current !== data.replayVersion) {
        mismatched.current = data.replayVersion
        loadView()
      }
    }, () => { if (task.current()) setLiveFailed(true) })
  }, [selected, liveRequest, view, loadView])
  useEffect(() => { void loadLive() }, [loadLive, phase])
  useVisibilityPoll(loadLive, tab === 'holdings' ? livePollMs(phase, live) : null)
  useJobFinished(({ kind }) => { if (kind !== 'init-stocks') loadView() })
  const onTrade = useCallback((t: HoldingTrade) => {
    const lot = viewState?.account.params.lotSize || 100
    setPrefill({ code: t.code, name: t.name, side: t.side, qty: t.side === 'sell' ? t.sellable : lot, seq: Date.now() })
  }, [viewState])
  const sellable = useMemo(() => Object.fromEntries((live?.rows ?? []).map((r) => [r.code, r.sellable])), [live])
  // 预填只用一次：切分段、换账户后快捷下单重新挂载，不再重放上一次的“买 / 卖”。
  useEffect(() => { setPrefill(null) }, [tab, selected, day])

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

  // V15：首页“按建议调仓”（#/portfolio?action=rebalance）发一次调仓请求：账户就绪后打开“按首页建议”的预览抽屉，只消费一次。
  // 带 ?code= 的“模拟下单”跳转落在“持仓”分段（快捷下单在那里）。
  const [adviceRequest, setAdviceRequest] = useState(() => parseSimQuery().action === 'rebalance')
  useEffect(() => {
    const onHash = () => {
      if (resolveHash(location.hash).page !== 'sim') return
      setTab(currentTab())
      if (accounts.length) setSelected(cur => portfolioAccount(accounts, history.state, cur))
      if (parseSimQuery().action === 'rebalance') setAdviceRequest(true)
    }
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [accounts])
  useEffect(() => {
    if (!selected || resolveHash(location.hash).page !== 'sim') return
    try { history.replaceState({ ...history.state, portfolioAccount: selected }, '') } catch { /* 嵌入环境可能禁写历史 */ }
  }, [selected, tab])
  useEffect(() => {
    if (!adviceRequest || !view) return
    setAdviceRequest(false)
    replaceHashQuery('sim', { action: null, tab: null }) // 刷新页面不再重复触发
    setTab('holdings')
    setCreating(false)
    setDrawer('advice')
  }, [adviceRequest, view])

  const segment = <PortfolioSegment current={tab} />
  return (
    <div className="page">
      <PhaseGate onChange={onMarket} />
      {/* 页头：标题 + 分段 + 页面 ⓘ 在左；账户（名称 + 自己的 ⓘ + 起止日期）与“模拟调仓 ▾”“新建 ▾”在右，两个 ⓘ 不挨着。 */}
      <PageHeader title="持仓" page="sim" badge={segment}
        actions={accounts.length > 0 && <>
          {!view && !creating && accounts.length > 0 && <AccountPick accounts={accounts} account={account} onSelect={setSelected} />}
          {view && !creating && <AccountBar view={view} accounts={accounts} onSelect={(id) => { setCreating(false); setSelected(id) }} onRefresh={loadView} onDelete={remove} />}
          <RebalanceMenu disabled={!view} onPick={(mode) => { setCreating(false); setDrawer(mode) }} />
          <NewMenu disabled={creating} onAccount={() => setCreating(true)} />
        </>} />
      {listError && <ErrorState error={listError} onRetry={loadList} />}
      {!defaults && !listError && <LoadingState rows={2} label="正在读取模拟账户…" />}
      {viewError && !creating && <SimReadError error={viewError} onRetry={loadView} />}
      {error && <div className="error" role="alert" onClick={() => setError('')}>{error}</div>}

      {accounts.length === 0 && defaults ? <section className="panel flex min-h-[320px] flex-col items-center justify-center gap-4 p-8 text-center" data-ux-block="sim-empty">
        <Wallet className="h-10 w-10 text-[var(--accent)]" />
        <HelpTip helpKey="sim-empty" label="模拟盘" />
        <div><h2 className="m-0 text-lg">{adviceRequest ? '先开一个模拟账户，再按建议模拟调仓' : '开始你的模拟盘'}</h2><p className="muted m-0 mt-2 text-sm">虚拟资金，按下一交易日收盘撮合。</p></div>
        <button type="button" className="btn btn-primary" onClick={createQuickDefault}>{adviceRequest ? '一键开启 100 万模拟盘并测算调仓' : '一键开启 100 万模拟盘'}</button>
      </section> : creating && defaults ? (
        <CreateForm defaults={defaults} onCancel={() => setCreating(false)} onCreated={(id) => { setCreating(false); loadList().then(() => setSelected(id)) }} />
      ) : view ? (
        // v6-W7：多因子方案和别的策略一样在“策略跟踪”的绑定列表里（W1b），独立的多因子调仓面板删掉。
        tab === 'follow' ? <SimFollowPanel key={view.account.id} view={view} reload={loadView} /> : tab === 'review' ? (
          <ReviewTab view={view} reload={loadView} onError={setError} />
        ) : <>
          <AssetStrip view={view} live={live} />
          <SimRiskPanel usage={view.riskUsage} names={view.names} onChanged={loadView} />
          <div className="ph-main">
            <HoldingsTable view={view} live={live} liveFailed={liveFailed} onRebalance={() => setDrawer('advice')} onTrade={onTrade} />
            <div className="ph-side">
              <TodayTodo view={view} matchDate={live?.nextMatchDate} onChanged={loadView} onError={setError} />
              <SimQuickOrder accountId={view.account.id} onPlaced={loadView} prefill={prefill} sellable={sellable} matchDate={live?.nextMatchDate} lot={view.account.params.lotSize || 100} />
            </div>
          </div>
        </>
      ) : viewLoading ? <div className="panel p-4"><LoadingState rows={3} label="正在回放模拟账户…" /></div> : null}
      {drawer && view && <RebalanceDrawer key={`${view.account.id}-${drawer}`} accountId={view.account.id} mode={drawer} empty={!(view.state.positions ?? []).some((p) => p.qty > 0)} names={view.names} matchDate={live?.nextMatchDate}
        onClose={() => setDrawer(null)} onPlaced={loadView} />}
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

/**
 * 页头里的账户：名称（多账户时是下拉）+ 一个 ⓘ + 起止日期（悬停看费率参数）+ 刷新、删除。
 * v5 终审 P2-4：账户名旁只留一个 ⓘ；费率参数是这个账户的口径，放在“起止日期”的悬停里（L1，淡虚线）。
 */
function AccountBar({ view, accounts, onSelect, onRefresh, onDelete }: { view: SimView; accounts: SimAccount[]; onSelect: (id: number) => void; onRefresh: () => void; onDelete: () => void }) {
  const a = view.account
  return (
    <span className="ph-account" aria-label="模拟账户" data-ux-block="sim-account">
      <AccountPick accounts={accounts} account={a} onSelect={onSelect} />
      <HelpTip helpKey="sim-account" label="模拟账户" />
      <HoverTip tip={`账户参数：${simParamsText(a.params, view.cutoff)}`} className="muted mono text-xs" data-term="sim-params">{a.start} 起 · 回放到 {view.state.asOf || a.start}</HoverTip>
      <AccountMenu onRefresh={onRefresh} onDelete={onDelete} />
    </span>
  )
}

/** 账户的低频操作（刷新、删除）收进一个“⋯”（评审 #122 第 5 条）；删除仍有确认框。 */
function AccountMenu({ onRefresh, onDelete }: { onRefresh: () => void; onDelete: () => void }) {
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
      <summary className="btn btn-ghost list-none" aria-label="账户操作" title="账户操作"><MoreHorizontal className="h-3.5 w-3.5" /></summary>
      <div className="absolute right-0 z-30 mt-1 grid min-w-32 gap-0.5 rounded-lg border border-[var(--line-strong)] bg-[var(--panel)] p-1 shadow-[var(--shadow-md)]" role="menu">
        <button type="button" role="menuitem" className="btn btn-ghost justify-start" onClick={() => { close(); onRefresh() }}><RefreshCw className="h-3.5 w-3.5" />刷新</button>
        <button type="button" role="menuitem" className="btn btn-ghost justify-start text-[var(--bad)]" onClick={() => { close(); onDelete() }}><Trash2 className="h-3.5 w-3.5" />删除账户</button>
      </div>
    </details>
  )
}

function AccountPick({ accounts, account, onSelect }: { accounts: SimAccount[]; account?: SimAccount; onSelect: (id: number) => void }) {
  if (account && accounts.length < 2) return <span className="ph-account-name">{account.name}</span>
  return (
    <label className="inline-flex items-center gap-1">
      账户
      <select aria-label="模拟账户" value={account?.id ?? 0} onChange={(e) => onSelect(Number(e.target.value))}>
        {!account && <option value={0} disabled>原账户已失效，请重新选择</option>}
        {accounts.map((x) => <option key={x.id} value={x.id} title={`初始 ${money(x.cash)} · ${x.start} 起`}>{x.name}</option>)}
      </select>
    </label>
  )
}
