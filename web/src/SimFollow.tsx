import { fmtNumber, money, signedMoney, signedPct } from './fmt'
import { useEffect, useMemo, useState, type FormEvent } from 'react'
import { api, type CustomStrategyItem, type SimAttribution, type SimFollowMode, type SimProposal, type SimView } from './api'
import EChart, { type EChartsOption } from './EChart'
import { useChartTheme } from './hooks/useChartTheme'
import { useConfirm, useToast } from './ui/Feedback'
import { AIScreenButton } from './ui/AIWorkflowButtons'
import { SecName } from './ui/SecName'
import { ErrorState } from './ui/StateViews'
import { attributionAxisLabel } from './simHoldings'

const modes: Record<SimFollowMode, string> = { off: '关闭', proposal: '提案审批', auto_sim: '自动模拟' }
const statuses: Record<SimProposal['status'], string> = { pending: '待确认', submitted: '已提交模拟委托', rejected: '风控拦截', superseded: '已失效', dismissed: '已忽略', no_orders: '无需调仓' }
const tone = (value: number) => Math.abs(value) < .005 ? '' : value > 0 ? 'up' : 'down'

export function SimFollowPanel({ view, reload }: { view: SimView; reload: () => void }) {
  const { account, orders } = view
  const [mode, setMode] = useState<SimFollowMode>(account.followMode ?? 'off')
  const [strategyId, setStrategyId] = useState(account.followStrategyId ?? 0)
  const [strategies, setStrategies] = useState<CustomStrategyItem[]>([])
  const [proposals, setProposals] = useState<SimProposal[]>([])
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const confirm = useConfirm(), toast = useToast()

  useEffect(() => {
    let active = true
    api.customStrategies().then((data) => { if (active) setStrategies(data.items ?? []) }, (e: Error) => { if (active) setError(e.message) })
    return () => { active = false }
  }, [])
  useEffect(() => {
    let active = true
    api.simProposals(account.id).then((data) => { if (active) setProposals(data) }, (e: Error) => { if (active) setError(e.message) })
    return () => { active = false }
  }, [account.id, orders])

  const update = async (action: () => Promise<void>) => {
    setBusy(true)
    setError('')
    try { await action(); reload() }
    catch (e) { setError(e instanceof Error ? e.message : String(e)) }
    finally { setBusy(false) }
  }
  const changed = mode !== (account.followMode ?? 'off') || (mode !== 'off' && strategyId !== account.followStrategyId)
  const save = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    if (mode === 'auto_sim' && !await confirm({ title: '启用自动模拟', message: '每日收盘同步后，策略会通过核心风控向此模拟账户提交委托。', confirmText: '启用自动模拟' })) return
    await update(async () => {
      await api.setSimFollow(account.id, mode === 'off' ? 0 : strategyId, mode)
      toast.success('已保存策略跟随设置')
    })
  }
  const resolve = (proposal: SimProposal, approve: boolean) => void update(async () => {
    if (approve) {
      const result = await api.approveSimProposal(account.id, proposal.id)
      toast.success(`已提交 ${result.ids.length} 笔模拟委托`)
    } else {
      await api.dismissSimProposal(account.id, proposal.id)
      toast.info('已忽略调仓提案')
    }
  })
  return <section className="panel overflow-hidden" aria-label="模拟盘策略跟随">
    <div className="panel-head flex-wrap border-b border-[var(--line)]">
      <h2 className="m-0 text-base font-semibold">模拟盘策略跟随</h2>
      <span className="muted text-xs">收盘同步和撮合结束后评估</span>
    </div>
    <form onSubmit={save} className="flex flex-wrap items-end gap-3 p-4 text-sm">
      <label className="grid gap-1">跟随模式<select value={mode} onChange={(e) => setMode(e.target.value as SimFollowMode)}>
        {Object.entries(modes).map(([value, label]) => <option key={value} value={value}>{label}</option>)}
      </select></label>
      {mode !== 'off' && <label className="grid gap-1">已保存策略<select required value={strategyId || ''} onChange={(e) => setStrategyId(Number(e.target.value))}>
        <option value="">请选择策略</option>
        {strategies.map((item) => <option key={item.id} value={item.id}>{item.name}</option>)}
      </select></label>}
      <button className="btn btn-primary" type="submit" disabled={busy || !changed || (mode !== 'off' && !strategyId)}>保存跟随设置</button>
    </form>
    {error && <ErrorState error={error} className="mx-4 mb-3" />}
    {proposals.length === 0 ? <p className="muted m-0 border-t border-[var(--line)] px-4 py-3 text-xs">暂无调仓跟随记录。</p> : (
      <div className="max-h-96 divide-y divide-[var(--line)] overflow-auto border-t border-[var(--line)]">
        {proposals.map((p) => {
          const pending = p.mode === 'proposal' && p.status === 'pending'
          return <details key={p.id} open={pending || undefined} className="px-4 py-3 text-sm">
            <summary className="cursor-pointer">
              <time className="mono" dateTime={p.signalDate}>{p.signalDate}</time>
              <span className="ml-2">{strategies.find(({ id }) => id === p.strategyId)?.name ?? `策略 #${p.strategyId}`}</span>
              <span className={`tag ml-2 ${pending ? 'tag-warn' : p.status === 'rejected' ? 'tag-bad' : 'tag-muted'}`}>{statuses[p.status]}</span>
              <span className="muted ml-2 text-xs">{modes[p.mode]} · {p.plan.orders.length} 笔</span>
            </summary>
            {p.reason && <p className="muted my-2 whitespace-pre-line text-xs">{p.reason}</p>}
            {p.plan.orders.length > 0 && <ul className="mt-2 mb-0 grid gap-1 text-xs">
              {p.plan.orders.map((o, i) => <li key={`${o.code}:${i}`}><span className={o.side === 'buy' ? 'up' : 'down'}>{o.side === 'buy' ? '买入' : '卖出'}</span> <span className="mono">{o.code} · {o.qty.toLocaleString()} 股</span> <span className="muted">{o.note}</span></li>)}
            </ul>}
            {pending && <div className="mt-2 flex flex-wrap gap-2">
              <AIScreenButton orders={p.plan.orders} />
              <button type="button" className="btn btn-primary" disabled={busy} onClick={() => resolve(p, true)}>批准并提交模拟委托</button>
              <button type="button" className="btn btn-ghost" disabled={busy} onClick={() => resolve(p, false)}>忽略</button>
            </div>}
          </details>
        })}
      </div>
    )}
  </section>
}

export function SimAttributionPanel({ view }: { view: SimView }) {
  const [result, setResult] = useState<SimAttribution>()
  const [error, setError] = useState('')
  const chartTheme = useChartTheme()
  const accountId = view.account.id
  useEffect(() => {
    let active = true
    setResult(undefined)
    setError('')
    api.simAttribution(accountId).then((data) => { if (active) setResult(data) }, (e: Error) => { if (active) setError(e.message) })
    return () => { active = false }
  }, [accountId, view.orders])
  const option = useMemo<EChartsOption | undefined>(() => {
    if (!result?.items.length) return
    const net = (row: SimAttribution['items'][number]) => row.realized + row.unrealized
    const rows = [...result.items].sort((a, b) => Math.abs(net(b)) - Math.abs(net(a))).slice(0, 12).reverse()
    const ink = chartTheme.css('--ink-2')
    return {
      animation: false, grid: { left: 96, right: 24, top: 8, bottom: 28 },
      tooltip: { trigger: 'axis', valueFormatter: (v: number) => `${money(v)} 元` },
      xAxis: { type: 'value', axisLabel: { color: ink }, splitLine: { lineStyle: { color: chartTheme.css('--line'), type: 'dashed' } } },
      // v5 W10（方案 4.4、6.8）：纵轴写“名称 + 代码”两行（名称 T4、代码 T6 淡色），不再只写代码。
      yAxis: {
        type: 'category', data: rows.map((row) => attributionAxisLabel(row.code, row.name || view.names[row.code])),
        axisLabel: { color: ink, lineHeight: 13, rich: { code: { color: chartTheme.css('--ink-3'), fontSize: 10, fontFamily: chartTheme.css('--font-mono') || 'monospace' } } },
      },
      series: [{ name: '净盈亏', type: 'bar', data: rows.map((row) => ({ value: net(row), itemStyle: { color: chartTheme.css(net(row) >= 0 ? '--cn-up' : '--cn-down') } })) }],
    }
  }, [result, chartTheme, view.names])
  // 还没有卖出时，已实现、印花税、胜率、持有天数整列都是 0 或空：先不显示这些列，写明什么时候会有。
  const sold = (result?.items ?? []).some((row) => row.sales > 0)
  return <section className="panel overflow-hidden" aria-label="持仓收益归因">
    <div className="panel-head flex-wrap border-b border-[var(--line)]">
      <h2 className="m-0 text-base font-semibold">持仓收益归因</h2>
      {result?.asOf && <span className="muted text-xs">截至 {result.asOf} · 账户净盈亏 {signedMoney(result.equity - result.initialCash)} 元</span>}
    </div>
    {error ? <ErrorState error={error} className="m-3" /> : result && option ? <>
      <div className="px-3 pt-3">
        {result.items.length > 12 && <p className="muted m-0 text-xs">柱图展示净盈亏绝对值最高的 12 个标的。</p>}
        {!sold && <p className="muted m-0 text-xs">还没有卖出成交：已实现盈亏、印花税、卖出胜率和平均持有天数在第一笔卖出后出现。</p>}
        <EChart option={option} height={Math.max(120, Math.min(12, result.items.length) * 26 + 36)} />
      </div>
      <div className="table-scroll"><table className="table static text-xs">
        <thead><tr><th>证券</th>{sold && <th className="num">已实现</th>}<th className="num">浮动盈亏</th><th className="num">佣金</th>{sold && <><th className="num">印花税</th><th className="num">卖出胜率</th><th className="num">平均持有</th></>}<th className="num">净盈亏贡献</th></tr></thead>
        <tbody>{result.items.map((row) => <tr key={row.code}>
          <th scope="row" className="nowrap"><SecName code={row.code} name={row.name || view.names[row.code]} kind={row.kind} href={`#/quote/${row.kind}/${row.code}`} /></th>
          {sold && <td className={`num mono ${tone(row.realized)}`}>{signedMoney(row.realized)}</td>}<td className={`num mono ${tone(row.unrealized)}`}>{signedMoney(row.unrealized)}</td>
          <td className="num mono">{money(row.commission)}</td>{sold && <><td className="num mono">{money(row.stampDuty)}</td>
          <td className="num mono nowrap">{row.winRate === null ? '—' : `${fmtNumber(row.winRate * 100,1)}%（${row.sales} 笔）`}</td>
          <td className="num mono nowrap">{row.avgHoldDays === null ? '—' : `${fmtNumber(row.avgHoldDays,1)} 交易日`}</td></>}
          <td className="num mono">{row.contribution === null ? '—' : signedPct(row.contribution, 1)}</td>
        </tr>)}</tbody>
      </table></div>
    </> : <p className="muted px-4 text-sm" role="status">{result ? '暂无已成交委托，成交后可查看归因。' : '正在回放账户成交…'}</p>}
  </section>
}
