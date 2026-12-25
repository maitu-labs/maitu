// V10 右栏：快捷下单——只下模拟单。提交走 /api/sim/accounts/{id}/orders，由核心 sim.Checkers 强制风控校验（不可绕过）；
// 这里只按账户视图里的风控额度占用（与提交时同口径）显示单标的占比与当日买入额度，不做任何放行判断。
import { useCallback, useEffect, useRef, useState } from 'react'
import { api, type SimAccount, type SimView } from '../../api'
import { simLiveApi } from '../../api/endpoints'
import { useQuery } from '../../hooks/useQuery'
import { useVisibilityPoll } from '../../hooks/useVisibilityPoll'
import { beijingDate } from '../../tdxView'
import { matchSentence } from '../portfolio/portfolioModel'
import { simOrderPlacedMessage } from '../../simOrderNotice'
import { readStorage, writeStorage } from '../../safeStorage'
import { useToast } from '../../ui/Feedback'
import { HelpTip } from '../../ui/HelpTip'
import { quickQty, yuanText } from './watchModel'
import { riskQty } from './planModel'
import { useReadbar } from './RiskMapCard'
import { costLine, positionCost } from './decisionModel'

const ACCOUNT_KEY = 'mt-watch-sim-account'
const FRACTIONS: [number, string][] = [[0.25, '1/4'], [0.5, '1/2'], [0.75, '3/4'], [1, '全部']]

export type SimState = { status: 'off' | 'loading' | 'none' | 'ready' | 'error'; accounts: SimAccount[]; view: SimView | null; error: string }

/** 读取模拟盘账户（模块关闭时不请求）。持仓分组与快捷下单共用。 */
export function useSimAccount(enabled: boolean | null): SimState & { reload: () => void; choose: (id: number) => void } {
  const [state, setState] = useState<SimState>({ status: 'loading', accounts: [], view: null, error: '' })
  const [day, setDay] = useState(() => beijingDate(Date.now()))
  useVisibilityPoll(() => setDay(beijingDate(Date.now())), enabled ? 1000 : null)
  const [nonce, setNonce] = useState(0)
  const [chosen, setChosen] = useState(() => Number(readStorage(ACCOUNT_KEY) || 0))
  useEffect(() => {
    if (enabled === null) return
    if (!enabled) { setState({ status: 'off', accounts: [], view: null, error: '' }); return }
    setState(s => ({ ...s, status: 'loading', view: null }))
    let alive = true
    api.simAccounts().then(async ({ accounts }) => {
      if (!alive) return
      if (!accounts.length) { setState({ status: 'none', accounts: [], view: null, error: '' }); return }
      const acc = accounts.find((a) => a.id === chosen) ?? accounts[0]
      const view = await api.simAccount(acc.id)
      if (alive) setState({ status: 'ready', accounts, view, error: '' })
    }).catch((e: Error) => { if (alive) setState((s) => ({ ...s, status: 'error', error: e.message })) })
    return () => { alive = false }
  }, [enabled, chosen, nonce, day])
  const reload = useCallback(() => setNonce((n) => n + 1), [])
  const choose = useCallback((id: number) => { writeStorage(ACCOUNT_KEY, String(id)); setChosen(id) }, [])
  return { ...state, reload, choose }
}

function Usage({ label, used, cap, unit }: { label: string; used: number; cap: number; unit: 'pct' | 'yuan' }) {
  if (!(cap > 0)) return <div className="muted">{label}：不限</div>
  const ratio = Math.min(1, used / cap)
  const color = ratio >= 1 ? 'var(--bad)' : ratio >= 0.8 ? 'var(--warn)' : 'var(--ok)'
  const fmt = (v: number) => (unit === 'pct' ? `${v.toFixed(1)}%` : yuanText(v))
  return (
    <div title={`${label}：已用 ${fmt(used)}，上限 ${fmt(cap)}（核心风控按同一口径拦截）`}>
      <div className="muted">{label} {fmt(used)} / 上限 {fmt(cap)}</div>
      <div className="use" aria-hidden><span style={{ width: `${ratio * 100}%`, background: color }} /></div>
    </div>
  )
}

export function QuickOrder({ sec, price, live = false, stalled = '', sim, anchorRef, open, onToggle }: {
  sec: { kind: string; code: string; name: string }
  price: number
  /** price 是实时价（否则是最近收盘价）；带 data-live-price 供全站价格一致性检查。 */
  live?: boolean
  /** 推流中断时的说明（“推送中断，价格停在 10:41:07”），参考价变灰。 */
  stalled?: string
  sim: ReturnType<typeof useSimAccount>
  anchorRef?: React.Ref<HTMLElement>
  /** 收起时只显示一行可用资金与持有数量，给逐笔留出高度。 */
  open: boolean
  onToggle: () => void
}) {
  const toast = useToast()
  const [side, setSide] = useState<'buy' | 'sell'>('buy')
  const [qty, setQty] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  useEffect(() => { setQty(''); setError('') }, [sec.code, side, sim.view?.account.id])
  const tradable = sec.kind === 'stock' || sec.kind === 'fund'
  // v7-W7：成交日写具体日期（服务端 GET /api/sim/accounts/{id}/live 的 nextMatchDate，与持仓页同一字段与写法）；
  // 还没取到时写“下一交易日收盘成交”，含义不变。成交日按天变，一分钟内复用。
  const liveId = sim.status === 'ready' && tradable ? sim.view?.account.id ?? null : null
  const version = sim.view?.replayVersion
  const quote = useQuery(liveId !== null ? `sim-live:${liveId}:${version}` : null, () => simLiveApi.get(liveId as number),
    { staleMs: 60_000, intervalMs: open ? 60_000 : null })
  const valuation = !quote.error && quote.data?.replayVersion === version ? quote.data : null
  const mismatched = useRef('')
  const { reload } = sim
  useEffect(() => {
    if (!version || !quote.data || quote.error) return
    if (quote.data.replayVersion === version) mismatched.current = ''
    else if (mismatched.current !== quote.data.replayVersion) {
      mismatched.current = quote.data.replayVersion
      reload()
    }
  }, [version, quote.data, quote.error, reload])
  const sellable = valuation ? valuation.rows.find(r => r.code === sec.code)?.sellable ?? 0 : undefined
  const matchDate = valuation?.nextMatchDate ?? ''
  // 风险地图（与 K 线读盘页签共用缓存）：只在展开、可交易且有模拟盘账户时读。
  const risk = useReadbar(sec.kind, sec.code, open && tradable && sim.status === 'ready').data?.risk ?? null
  const head = (
    <div className="panel-head border-b border-[var(--line)]">
      <span className="inline-flex items-center gap-1"><strong>快捷下单</strong><HelpTip helpKey="quick-order" label="快捷下单" /></span>
      <span className="watch-meta">只下模拟单 · 经核心风控校验</span>
      {sim.status === 'ready' && (sec.kind === 'stock' || sec.kind === 'fund') && <button type="button" className="qo-toggle" aria-expanded={open} onClick={onToggle}>{open ? '收起' : '展开'}</button>}
    </div>
  )
  if (!tradable) return <section ref={anchorRef} className="panel" aria-label="快捷模拟下单">{head}<div className="qo muted">指数与场外基金不能在模拟盘下单。</div></section>
  if (sim.status === 'off') {
    return <section ref={anchorRef} className="panel" aria-label="快捷模拟下单">{head}<div className="qo"><span className="muted">模拟盘模块未启用。启用后可在这里一键模拟买卖，并看到风控额度占用。</span><a className="btn" href="#/portfolio">去启用模拟盘</a></div></section>
  }
  if (sim.status === 'loading') return <section ref={anchorRef} className="panel" aria-label="快捷模拟下单">{head}<div className="qo muted">正在读取模拟盘账户…</div></section>
  if (sim.status === 'error') return <section ref={anchorRef} className="panel" aria-label="快捷模拟下单">{head}<div className="qo"><span className="muted">模拟盘账户读不到：{sim.error}</span><button type="button" className="btn" onClick={sim.reload}>重试</button></div></section>
  if (sim.status === 'none' || !sim.view) {
    return <section ref={anchorRef} className="panel" aria-label="快捷模拟下单">{head}<div className="qo"><span className="muted">还没有模拟盘账户。建一个账户后就能在这里一键模拟买卖。</span><a className="btn" href="#/portfolio">去建模拟盘账户</a></div></section>
  }
  const view = sim.view
  const lot = view.account.params.lotSize || 100
  const cash = view.state.cash
  const held = (view.state.positions ?? []).find((p) => p.code === sec.code)?.qty ?? 0
  const usage = view.riskUsage
  const posPct = usage?.positions.find((p) => p.code === sec.code)?.pct ?? 0
  // v7-W7：有持仓时写“成本 93.38 · 浮盈 +0.5%”（成本取账户视图：成本合计 ÷ 数量，含买入费用）。
  const pos = positionCost(view, sec.kind, sec.code)
  const digits = sec.kind === 'fund' ? 3 : 2
  const costText = pos ? costLine(pos.avg, price, digits) : ''
  const n = Math.max(0, Math.floor(Number(qty) || 0))
  const est = n * price
  if (!open) {
    return (
      <section ref={anchorRef} className="panel" aria-label="快捷模拟下单" data-ux-block="quick-order">
        {head}
        <button type="button" className="qo qo-sum w-full text-left" onClick={onToggle}>
          <span className="muted">可用 {yuanText(cash)} · 持有 {held.toLocaleString('zh-CN')} 股{costText ? ` · ${costText}` : ''}{usage && usage.maxPositionPct > 0 ? ` · 单标的占比 ${posPct.toFixed(1)}% / 上限 ${usage.maxPositionPct}%` : ''} · 点开下单</span>
        </button>
      </section>
    )
  }
  const submit = () => {
    if (!(n > 0) || busy) return
    setBusy(true)
    setError('')
    api.placeSimOrders(view.account.id, 'manual', [{ code: sec.code, side, qty: n, note: '看盘页快捷下单' }]).then(({ ids }) => {
      toast.success(simOrderPlacedMessage({ ids: ids ?? [], code: sec.code, name: sec.name, side, qty: n, matchDate }))
      setQty('')
      sim.reload()
    }, (e: Error) => setError(e.message)).finally(() => setBusy(false))
  }
  return (
    <section ref={anchorRef} className="panel" aria-label="快捷模拟下单" data-ux-block="quick-order">
      {head}
      <div className="qo">
        {sim.accounts.length > 1 && (
          <label className="row"><span>账户</span>
            <select className="input h-[26px] flex-1 text-xs" value={view.account.id} onChange={(e) => sim.choose(Number(e.target.value))}>
              {sim.accounts.map((a) => <option key={a.id} value={a.id}>{a.name}</option>)}
            </select>
          </label>
        )}
        <div className="seg" role="radiogroup" aria-label="方向">
          <button type="button" className={side === 'buy' ? 'on up' : ''} aria-pressed={side === 'buy'} onClick={() => setSide('buy')}>买入</button>
          <button type="button" className={side === 'sell' ? 'on down' : ''} aria-pressed={side === 'sell'} onClick={() => setSide('sell')}>卖出</button>
        </div>
        <div className="row"><span>参考价</span><span className={`mono ${stalled ? 'text-[var(--ink-3)]' : ''}`} title={stalled || (live ? '实时价' : '最近收盘价')}
          {...(live && price > 0 ? { 'data-live-price': String(price), 'data-live-sec': `${sec.kind}:${sec.code}` } : {})} data-live-stale={stalled ? '' : undefined}>{price > 0 ? price.toFixed(digits) : '等待报价'}</span></div>
        {costText && <div className="row" data-quick-order="cost"><span>持仓</span><span className={`mono ${price > 0 && pos ? (price > pos.avg ? 'up' : price < pos.avg ? 'down' : '') : ''}`} title="成本取模拟盘账户（成本合计 ÷ 持有数量，含买入费用）；浮盈浮亏按参考价">{costText}</span></div>}
        <label className="row"><span>数量</span><input inputMode="numeric" value={qty} placeholder={`股，整手 ${lot}`} aria-label="委托数量（股）" onChange={(e) => setQty(e.target.value.replace(/[^\d]/g, ''))} /></label>
        <div className="seg" aria-label="按比例填数量">
          {FRACTIONS.map(([f, label]) => (
            <button key={label} type="button" disabled={side === 'sell' && !sellable} onClick={() => setQty(String(quickQty({ side, fraction: f, cash, price, sellable, lot })))}>{label}</button>
          ))}
        </div>
        {side === 'buy' && risk && (() => {
          const ref = price > 0 ? price : risk.entry
          const perShare = ref - risk.stop
          const d = sec.kind === 'fund' ? 3 : 2
          const suggested = riskQty({ equity: view.state.equity, cash, price: ref, risk: perShare, riskPct: risk.settings.riskPct, lot })
          return (
            <div className="qo-risk" title="风险地图：按账户净值 × 每笔风险% ÷（现价 − 止损价）算股数，整手向下取整；下单仍经核心风控校验">
              <span className="muted">风险地图 · 止损 {risk.stop.toFixed(d)} · 目标 {risk.target1.toFixed(d)} / {risk.target2.toFixed(d)}</span>
              {perShare > 0
                ? <button type="button" disabled={suggested <= 0} onClick={() => setQty(String(suggested))}>{suggested > 0 ? `按每笔风险 ${risk.settings.riskPct}% 填 ${suggested.toLocaleString('zh-CN')} 股` : '按风险算不够一手'}</button>
                : <span className="text-[var(--warn)]">现价已在止损价下方</span>}
            </div>
          )
        })()}
        <div className="muted">可用 {yuanText(cash)} · 持有 {held.toLocaleString('zh-CN')} 股 · 可卖 {sellable == null ? '待确认' : sellable.toLocaleString('zh-CN') + ' 股'}{n > 0 && price > 0 ? ` · 预计 ${yuanText(est)}` : ''}</div>
        {usage && <Usage label="单标的占比" used={posPct} cap={usage.maxPositionPct} unit="pct" />}
        {usage && side === 'buy' && <Usage label="今日买入" used={usage.dailyBuy} cap={usage.maxDailyBuy} unit="yuan" />}
        {usage?.halted && <div className="text-[var(--bad)]">模拟盘已熔断：{usage.haltReason || '暂停下单'}</div>}
        {error && <div className="text-[var(--bad)]" role="alert">未通过：{error}</div>}
        <button type="button" className="btn submit" style={{ background: side === 'buy' ? 'var(--cn-up)' : 'var(--cn-down)' }} disabled={!(n > 0) || busy || usage?.halted}
          onClick={submit}>{busy ? '提交中…' : `模拟${side === 'buy' ? '买入' : '卖出'}${n > 0 ? ` ${n.toLocaleString('zh-CN')} 股` : ''}`}</button>
        <div className="muted" data-match-date={matchDate || undefined}>模拟盘 {matchSentence(matchDate)}（含滑点与费用），账户：{view.account.name}</div>
      </div>
    </section>
  )
}
