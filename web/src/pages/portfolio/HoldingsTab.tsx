import { useEffect, useMemo, useState } from 'react'
import { api, type SimHoldingOwners, type SimView } from '../../api'
import { bigNum, fmtNumber, money, pct, signedMoney, signedPct, dir } from '../../fmt'
import { holdingRows, holdingsSummary, type HoldingRow } from '../../simHoldings'
import { sampleProgress } from '../../portfolioView'
import { SecName } from '../../ui/SecName'
import { HelpTip } from '../../ui/HelpTip'
import { HoverTip } from '../../ui/Term'
import { Segmented } from '../../ui/Segmented'
import { EmptyState } from '../../ui/StateViews'
import { readStorage, writeStorage } from '../../safeStorage'
import { groupHoldingsBySource, holdingSources, sourceText } from './portfolioModel'

const simDir = (x: number) => dir(x, 0.005)
const qtyText = (x: number) => x.toLocaleString('zh-CN', { maximumFractionDigits: 2 })
const MIN_ANNUAL_DAYS = 20

/**
 * v6 W5（方案 6.5）：资产条——一张面板四格：总资产、总收益 · 超额、股票仓位 · 现金（并排写首页建议，不写“偏离”）、最大回撤 · 运行天数。
 * 首页建议是沪深300 一个指数的仓位（审计场景 1 卡点 1），所以只并排写，不相减。
 */
export function AssetStrip({ view }: { view: SimView }) {
  const { account: a, state: s } = view
  const st = view.stats
  const rows = holdingRows(s.positions, s.equity, view.names)
  const sum = holdingsSummary(rows, s.equity, s.cash)
  const ret = a.cash > 0 ? s.equity / a.cash - 1 : 0
  const curve = s.curve ?? []
  const bench = view.bench ?? []
  const benchRet = curve.length > 1 && bench[0] > 0 ? bench[bench.length - 1] / bench[0] - 1 : null
  const days = st?.tradingDays ?? curve.length
  const annualOk = days >= MIN_ANNUAL_DAYS && st?.cagr != null
  const [advice, setAdvice] = useState<number | null>(null)
  useEffect(() => {
    let active = true
    // 只要首页在用的仓位建议这一个数：recent=1 只带最近 1 个交易日，比默认的 250 天轻得多。
    api.overviewRecent(1).then((o) => { if (active) setAdvice(o.position?.weight ?? null) }, () => { if (active) setAdvice(null) })
    return () => { active = false }
  }, [])
  return (
    <section className="panel ph-assets" aria-label="资产" data-ux-block="asset-bar">
      <div className="ph-asset">
        <div className="ph-asset-k"><span className="inline-flex items-center gap-1">总资产<HelpTip helpKey="asset-bar" label="资产条" /></span><span className="mono">初始 {money(a.cash)}</span></div>
        <div className="ph-asset-v mono">{money(s.equity)}</div>
        <div className="ph-asset-sub mono">持仓 {money(sum.value)} · 可用现金 {money(s.cash)}</div>
      </div>
      <div className="ph-asset">
        <div className="ph-asset-k"><span>总收益 · 超额</span></div>
        <div className={`ph-asset-v mono ${simDir(ret)}`}>{signedPct(ret, 2)}<small>{signedMoney(s.equity - a.cash)}</small></div>
        <div className="ph-asset-sub mono">
          {st?.excessRet != null ? <>超额 <span className={simDir(st.excessRet)}>{signedPct(st.excessRet, 2)}</span>（沪深300 {signedPct(st.benchRet ?? 0, 2)}）</>
            : benchRet != null ? `同期沪深300 ${signedPct(benchRet, 2)}` : '还没有对照区间'}
        </div>
      </div>
      <div className="ph-asset">
        <div className="ph-asset-k"><span>股票仓位 · 现金</span><span>{rows.length} 只</span></div>
        <div className="ph-asset-v mono">{sum.positionPct != null ? pct(sum.positionPct, 1) : '—'}<small className="text-[var(--ink-2)]">现金 {sum.cashPct != null ? pct(sum.cashPct, 1) : '—'}</small></div>
        <div className="ph-asset-sub">
          {advice != null
            ? <HoverTip tip="首页仓位建议只针对沪深300 这一个指数，不是整个账户的目标；这里并排写，不相减">首页建议（沪深300）<span className="mono">{pct(advice, 0)}</span></HoverTip>
            : '首页建议暂缺'}
        </div>
      </div>
      <div className="ph-asset">
        <div className="ph-asset-k"><span>最大回撤 · 运行</span><span className="mono">{days} 日</span></div>
        <div className={`ph-asset-v mono ${st && st.maxDD < -0.0005 ? 'down' : ''}`}>{st ? signedPct(st.maxDD, 2) : '—'}</div>
        <div className="ph-asset-sub mono">
          {annualOk ? `年化 ${signedPct(st!.cagr!, 1)}${st?.sharpe != null ? ` · 夏普 ${fmtNumber(st.sharpe, 2)}` : ''}` : sampleProgress(days, MIN_ANNUAL_DAYS)} · 费 {money(s.fees)}
        </div>
      </div>
    </section>
  )
}

type Grouping = 'all' | 'source'
const GROUPING_KEY = 'mt-sim-holdings-grouping'

/** v6 W5：持仓表加“来源”列（取委托上的策略名，没有就是“手工”），可按来源分组。 */
export function HoldingsTable({ view, onRebalance }: { view: SimView & { owned?: SimHoldingOwners }; onRebalance: () => void }) {
  const { state: s } = view
  const rows = holdingRows(s.positions, s.equity, view.names)
  const sum = holdingsSummary(rows, s.equity, s.cash)
  // 来源列读后端返回的名下数量（owned，与调仓同一口径），前端不再按委托重算。
  const sources = useMemo(() => holdingSources(s.positions, view.owned), [s.positions, view.owned])
  const [grouping, setGrouping] = useState<Grouping>(() => (readStorage(GROUPING_KEY) === 'source' ? 'source' : 'all'))
  const groups = useMemo(() => (grouping === 'source' ? groupHoldingsBySource(rows, sources, s.equity) : null), [grouping, rows, sources, s.equity])
  const pendingBuys = (view.orders ?? []).filter((o) => o.status === 'pending' && o.side === 'buy').length
  const row = (p: HoldingRow, src: string, key: string) => (
    <tr key={key}>
      <td><SecName code={p.code} name={p.name} kind={p.kind} href={`#/watch/${p.kind}/${p.code}`} /></td>
      <td className="num mono">{qtyText(p.qty)}</td>
      <td className="num mono nowrap" title={`成本价 / 最新收盘价（${p.priceDate}）；模拟盘按收盘价估值与撮合`}>
        {p.avgCost != null ? fmtNumber(p.avgCost, p.kind === 'fund' ? 3 : 2) : ''}<span className="muted"> / </span>{fmtNumber(p.price, p.kind === 'fund' ? 3 : 2)}
      </td>
      <td className="num mono">{money(p.value)}</td>
      <td className={`num mono nowrap ${simDir(p.pnl)}`}>{signedMoney(p.pnl)}{p.pnlPct != null && <span className="small ml-1.5">{signedPct(p.pnlPct, 2)}</span>}</td>
      <td className="num mono">{p.weight != null ? pct(p.weight, 1) : ''}</td>
      <td><span className={`ph-source ${src !== '手工' ? 'is-strategy' : ''}`}>{src}</span></td>
    </tr>
  )
  return (
    <section className="panel min-w-0" aria-label="持仓" data-ux-block="holdings">
      <div className="panel-head">
        <strong>持仓 {rows.length || ''}</strong>
        <HelpTip helpKey="holdings" label="持仓" />
        {rows.length > 0 && <Segmented<Grouping> size="sm" aria-label="持仓分组" value={grouping}
          options={[{ value: 'all', label: '全部' }, { value: 'source', label: '按来源' }]}
          onChange={(next) => { setGrouping(next); writeStorage(GROUPING_KEY, next) }} />}
        <span className="muted text-xs">{rows.length
          ? `市值 ${bigNum(sum.value, 2)}${pendingBuys ? ` · ${pendingBuys} 笔买单待成交` : ''}`
          : pendingBuys ? `${pendingBuys} 笔买单待成交` : '空仓'}</span>
        {rows.length > 0 && <span className={`ml-auto mono text-xs ${simDir(sum.pnl)}`}>浮动盈亏 {signedMoney(sum.pnl)}{sum.pnlPct != null && `（${signedPct(sum.pnlPct, 2)}）`}</span>}
      </div>
      {rows.length > 0 ? (
        <div className="table-scroll"><table className="table static">
          <thead><tr><th>证券</th><th className="num">数量</th><th className="num">成本 / 现价</th><th className="num">市值</th><th className="num">浮动盈亏</th><th className="num">占比</th><th>来源</th></tr></thead>
          {groups ? groups.map((g) => (
            <tbody key={g.key}>
              <tr className="ph-group-row"><th colSpan={7}>{g.manual ? '手工' : `策略「${g.label}」`} · {g.rows.length} 只 · 市值 {money(g.value)}{g.weight != null && `（${pct(g.weight, 1)}）`} · 浮动 <span className={simDir(g.pnl)}>{signedMoney(g.pnl)}</span></th></tr>
              {g.rows.map((p) => row(p, g.manual ? '手工' : g.label, `${g.key}:${p.code}`))}
            </tbody>
          )) : <tbody>{rows.map((p) => row(p, sourceText(sources.get(p.code)), p.code))}</tbody>}
        </table></div>
      ) : pendingBuys ? (
        <EmptyState title={`还没有成交的持仓：${pendingBuys} 笔买单待撮合`} hint="委托在提交后的下一个交易日按收盘价成交，成交结果在再下一个交易日出现。" action={null} />
      ) : (
        <EmptyState title="空仓" hint="先预览，确认后才下单。" action={{ label: '按建议仓位模拟调仓', onClick: onRebalance }} />
      )}
    </section>
  )
}
