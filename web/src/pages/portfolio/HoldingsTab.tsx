import { useEffect, useMemo, useState, type ReactNode } from 'react'
import { api, type SimHoldingOwners, type SimLive, type SimLiveRow, type SimView } from '../../api'
import { quoteStatusApi } from '../../api/endpoints'
import { bigNum, fmtNumber, money, pct, signedMoney, signedPct, dir } from '../../fmt'
import { holdingRows, holdingsSummary, type HoldingRow } from './simHoldings'
import { sampleProgress } from './portfolioView'
import { quoteKey, quoteStore, useQuoteFeed, useQuoteSnap } from '../../hooks/quoteStore'
import { useStreamStatus } from '../../hooks/streamHub'
import { useQuery } from '../../hooks/useQuery'
import { liveFeedCap, liveFeedItems, liveFeedState } from '../../screener/liveModel'
import { noTradeNote } from '../../quoteChange'
import { beijingDate } from '../../tdxView'
import { useNarrowTable } from '../../hooks/useNarrowTable'
import { SecName } from '../../ui/SecName'
import { simQuoteHash } from '../../quoteTargets'
import { HelpTip } from '../../ui/HelpTip'
import { HoverTip } from '../../ui/Term'
import { Segmented } from '../../ui/Segmented'
import { FlashCell } from '../../ui/FlashCell'
import { EmptyState } from '../../ui/StateViews'
import { readStorage, writeStorage } from '../../safeStorage'
import {
  basisBadge, basisTip, feedNote, groupHoldingsBySource, holdingSources, matchDateText, priceHeader, shownChange, shownPrice, sourceValuation, sourceText, atCloseNote, atCloseTip, atCloseWhy, AT_CLOSE_TEXT, type AtCloseReason,
} from './portfolioModel'

const simDir = (x: number | null | undefined) => dir(x, 0.005)
const qtyText = (x: number) => x.toLocaleString('zh-CN', { maximumFractionDigits: 2 })
const priceDigits = (kind: string) => (kind === 'fund' ? 3 : 2)
const MIN_ANNUAL_DAYS = 20
const mmdd = (date: string | null | undefined) => /^\d{4}-(\d{2}-\d{2})/.exec(String(date ?? ''))?.[1] ?? ''

/**
 * 接口给了当天的金额（v7 W6 盘中估值；v9 L13-A 起收盘后到零点也给）才按当天显示；否则整页是账户视图的收盘口径。
 * 账户视图只回放到上一个交易日，当天日线入库后仍要用这里的数，否则当天的盈亏到第二天才看得到。
 */
export function liveValued(live: SimLive | null | undefined): live is SimLive & { equity: number } {
  return !!live && live.equity != null
}

/**
 * v6 W5（方案 6.5）：资产条——一张面板四格：总资产、总收益 · 超额、股票仓位 · 现金（并排写首页建议，不写“偏离”）、最大回撤 · 运行天数。
 * 首页建议是沪深300 一个指数的仓位（审计场景 1 卡点 1），所以只并排写，不相减。
 * v7 W6（方案 5.1、C1）：交易时段第一格的总资产按实时价估算（服务端算），角标“盘中估算 hh:mm”，副行写今日盈亏；
 * 其余三格不动，仍是收盘口径。不加第五格。
 * v9 L13-A：收盘后角标换成“收盘 15:00”，日线入库后“收盘 12-22”；这时“总收益”还是上一个收盘日的，标明日期（P2-9）。
 */
export function AssetStrip({ view, live }: { view: SimView; live?: SimLive | null }) {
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
  const est = liveValued(live)
  const tagged = est && live.estimated ? '' : undefined // 只有盘中估算的金额带 data-estimated
  // 取不到报价、报价待核、停牌、今日除权的持仓按收盘价计入总资产（Fable 评审 #153 第 1 条），角标写几只
  const atClose = est ? atCloseNote(live.atClose ?? 0) : ''
  const atCloseHover = est ? atCloseTip(live.rows, live.closeDate) : ''
  const closeDay = mmdd(s.asOf)
  return (
    <section className="panel ph-assets" aria-label="资产" data-ux-block="asset-bar">
      <div className="ph-asset">
        <div className="ph-asset-k">
          <span className="inline-flex items-center gap-1 whitespace-nowrap">总资产<HelpTip helpKey="asset-bar" label="资产条" />
            {est ? (
              <HoverTip tip={basisTip(live.basis)} className={`ph-asset-tag ${live.estimated ? 'is-live' : ''}`}>
                <span data-estimated-label={tagged} data-live-basis-badge={live.basis}>{basisBadge(live)}</span>
              </HoverTip>
            ) : closeDay ? <span className="ph-asset-tag">收盘 {closeDay}</span> : null}
          </span>
          {atClose
            ? <HoverTip tip={atCloseHover} className="whitespace-nowrap text-[var(--warn)]">{atClose}</HoverTip>
            : <span className="mono">初始 {money(a.cash)}</span>}
        </div>
        {est ? <>
          <div className="ph-asset-v mono" data-estimated={tagged}>{money(live.equity)}</div>
          <div className="ph-asset-sub mono" data-estimated={tagged} title={`可用现金 ${money(live.cash)}`}>
            今日 {live.waiting ? `${live.waiting} 只待报价` : <span className={dir(live.dayPnLPct)}>{signedMoney(live.dayPnL)}{live.dayPnLPct != null && `（${signedPct(live.dayPnLPct, 2)}）`}</span>}
          </div>
        </> : <>
          <div className="ph-asset-v mono">{money(s.equity)}</div>
          <div className="ph-asset-sub mono">{live?.waiting ? `今日 ${live.waiting} 只待报价` : <>持仓 {money(sum.value)} · 可用现金 {money(s.cash)}</>}</div>
        </>}
      </div>
      <div className="ph-asset">
        <div className="ph-asset-k"><HoverTip tip="超额为账户总收益率减去同期沪深300 价格指数收益率，不含指数分红。">总收益 · 超额</HoverTip>{est && closeDay && <span className="ph-asset-tag" title="总收益与超额按上一个收盘日的净值算，不含左边的今日盈亏">截至 {closeDay} 收盘</span>}</div>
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

/** 行尾“买”“卖”：只预填右侧快捷下单，不提交（方案 5.1）。 */
export type HoldingTrade = { code: string; name: string; kind: string; side: 'buy' | 'sell'; sellable: number }

/**
 * v7 W6：交易时段订阅持仓的实时推送（与看盘页、今日页同一份快照）。上限沿用选股页的口径：开了行情引擎时 25 只，
 * 没开时 12 只（推流单连接 80 只，超了整条被拒）；超出上限的持仓用 /live 接口 5 秒一次的价。
 */
function useHoldingsFeed(rows: readonly { kind: string; code: string }[], enabled: boolean): ReadonlySet<string> {
  const status = useQuery<{ enabled: boolean }>(enabled ? 'quote-engine-status' : null, () => quoteStatusApi.get(), { staleMs: 600_000 })
  const engine: boolean | null | undefined = status.data ? status.data.enabled : status.error ? null : undefined
  const items = useMemo(() => (enabled && engine !== undefined ? liveFeedItems(rows, liveFeedCap(engine === true)) : []), [enabled, engine, rows])
  useQuoteFeed(items, { fallbackMs: 15_000, fallbackLimit: 0 })
  return useMemo(() => new Set(items.map((it) => quoteKey(it.kind, it.code))), [items])
}

/** v6 W5：持仓表加“来源”列（取委托上的策略名，没有就是“手工”），可按来源分组。v7 W6：交易时段加“今日涨跌、今日盈亏”，行尾买卖。 */
export function HoldingsTable({ view, live, liveFailed = false, onRebalance, onTrade }: {
  view: SimView & { owned?: SimHoldingOwners }
  live?: SimLive | null
  /** 最近一次 /live 轮询失败（推流也断时价格就真的停住了）。 */
  liveFailed?: boolean
  onRebalance: () => void
  onTrade: (t: HoldingTrade) => void
}) {
  const { state: s } = view
  const rows = useMemo(() => holdingRows(s.positions, s.equity, view.names), [s.positions, s.equity, view.names])
  const sum = holdingsSummary(rows, s.equity, s.cash)
  // 来源列读后端返回的名下数量（owned，与调仓同一口径），前端不再按委托重算。
  const sources = useMemo(() => holdingSources(s.positions, view.owned), [s.positions, view.owned])
  const [grouping, setGrouping] = useState<Grouping>(() => (readStorage(GROUPING_KEY) === 'source' ? 'source' : 'all'))
  const groups = useMemo(() => (grouping === 'source' ? groupHoldingsBySource(rows, sources, s.equity) : null), [grouping, rows, sources, s.equity])
  const pendingBuys = (view.orders ?? []).filter((o) => o.status === 'pending' && o.side === 'buy').length
  const est = liveValued(live)
  // 盘中才订阅推送；收盘后价格用接口给的（收盘报价或入库的日线），和市值、盈亏是同一个数
  const pushing = est && live.estimated
  const tagged = pushing ? '' : undefined
  const liveBy = useMemo(() => new Map((live?.rows ?? []).map((r) => [r.code, r])), [live])
  const feedRows = useMemo(() => rows.map((r) => ({ kind: r.kind, code: r.code })), [rows])
  const subscribed = useHoldingsFeed(feedRows, pushing)
  const streamStalled = liveFeedState(useStreamStatus(), []).stalled && subscribed.size > 0
  const note = pushing ? feedNote(streamStalled, liveFailed, [...subscribed].map((k) => quoteStore.get(k)?.time).concat((live?.rows ?? []).map((r) => r.quoteTime))) : ''
  const atClose = est ? atCloseNote(live.atClose ?? 0) : ''
  const narrow = useNarrowTable()
  const cols = est ? 10 : 8
  const tradeButtons = (p: HoldingRow, lr: SimLiveRow | undefined) => {
    if (groups) return <td className="ph-trade nowrap"><button type="button" className="btn btn-ghost"
      title="手工买卖按账户执行，切换到全部持仓后操作" onClick={() => { setGrouping('all'); writeStorage(GROUPING_KEY, 'all') }}>看整仓</button></td>
    const sellable = lr?.sellable ?? 0
    const label = `${p.name || p.code} ${p.code}`
    return (
      <td className="ph-trade nowrap">
        <button type="button" className="btn btn-ghost" aria-label={`模拟买入 ${label}（预填右侧快捷下单）`} title="预填右侧快捷下单，不会直接提交"
          onClick={() => onTrade({ code: p.code, name: p.name, kind: p.kind, side: 'buy', sellable })}>买</button>
        <button type="button" className="btn btn-ghost" aria-label={`模拟卖出 ${label}（预填可卖数量）`} disabled={!(sellable > 0)}
          title={sellable > 0 ? `预填可卖 ${qtyText(sellable)}，不会直接提交` : lr ? '没有可卖数量（已有待成交卖单）' : '暂未取得可卖数量'}
          onClick={() => onTrade({ code: p.code, name: p.name, kind: p.kind, side: 'sell', sellable })}>卖</button>
      </td>
    )
  }
  const row = (p: HoldingRow, src: string, key: string) => {
    const lr = groups ? sourceValuation(liveBy.get(p.code), p.qty) : liveBy.get(p.code)
    const href = simQuoteHash(p, view.account.id)
    if (est) return <LiveHoldingRow key={key} href={href} narrow={narrow} p={p} lr={lr} src={src} equity={live.equity} subscribed={subscribed.has(quoteKey(p.kind, p.code))} stalled={streamStalled} basis={live.basis} trade={tradeButtons(p, lr)} />
    return (
      <tr key={key}>
        <td className="pinned-security"><SecName layout={narrow ? 'stack' : 'inline'} code={p.code} name={p.name} kind={p.kind} href={href} /></td>
        <td className="num mono">{qtyText(p.qty)}</td>
        <td className="num mono nowrap" title={`成本价 / 最新收盘价（${p.priceDate}）；模拟盘按收盘价估值与撮合`}>
          {p.avgCost != null ? fmtNumber(p.avgCost, priceDigits(p.kind)) : ''}<span className="muted"> / </span>{fmtNumber(p.price, priceDigits(p.kind))}
        </td>
        <td className="num mono" title={p.weight != null ? `占总资产 ${pct(p.weight, 1)}` : undefined}>{money(p.value)}</td>
        <td className={`num mono nowrap ${simDir(p.pnl)}`}>{signedMoney(p.pnl)}{p.pnlPct != null && <span className="small ml-1.5">{signedPct(p.pnlPct, 2)}</span>}</td>
        <td className="num mono ph-col-weight">{p.weight != null ? pct(p.weight, 1) : ''}</td>
        <td><span className={`ph-source ${src !== '手工' ? 'is-strategy' : ''}`}>{src}</span></td>
        {tradeButtons(p, lr)}
      </tr>
    )
  }
  const head = est
    ? `市值 ${bigNum(live.value ?? 0, 2)}${pendingBuys ? ` · ${pendingBuys} 笔买单待成交` : ''}`
    : `市值 ${bigNum(sum.value, 2)}${pendingBuys ? ` · ${pendingBuys} 笔买单待成交` : ''}`
  return (
    <section className="panel min-w-0" aria-label="持仓" data-ux-block="holdings">
      <div className="panel-head">
        <strong>持仓 {rows.length || ''}</strong>
        <HelpTip helpKey="holdings" label="持仓" />
        {rows.length > 0 && <Segmented<Grouping> size="sm" aria-label="持仓分组" value={grouping}
          options={[{ value: 'all', label: '全部' }, { value: 'source', label: '按来源' }]}
          onChange={(next) => { setGrouping(next); writeStorage(GROUPING_KEY, next) }} />}
        <span className="muted text-xs">{rows.length ? head : pendingBuys ? `${pendingBuys} 笔买单待成交` : '空仓'}</span>
        {est && <span className="ph-live-basis" data-estimated={tagged}>{basisBadge(live)}{atClose && <HoverTip tip={atCloseTip(live.rows, live.closeDate)} className="text-[var(--warn)]"> · {atClose}</HoverTip>}</span>}
        {note && <span className="ph-live-stalled" role="status" data-live-stalled="">{note}</span>}
        {!est && live?.note && <span className="ph-live-stalled" role="status">{live.note}</span>}
        {rows.length > 0 && (est
          ? <span className={`ml-auto mono text-xs ${simDir(live.pnl)}`} data-estimated={tagged}>浮动盈亏 {signedMoney(live.pnl)}{live.pnlPct != null && `（${signedPct(live.pnlPct, 2)}）`}</span>
          : <span className={`ml-auto mono text-xs ${simDir(sum.pnl)}`}>浮动盈亏 {signedMoney(sum.pnl)}{sum.pnlPct != null && `（${signedPct(sum.pnlPct, 2)}）`}</span>)}
      </div>
      {rows.length > 0 ? (
        <div className="table-scroll"><table className={`table static ph-holdings ${est ? 'is-live' : ''}`}>
          <thead><tr>
            <th className="pinned-security">证券</th><th className="num">数量</th><th className="num">{priceHeader(pushing, (est ? live.day : live?.closeDate) || rows[0]?.priceDate)}</th><th className="num">市值</th>
            {est && <><th className="num">今日涨跌</th><th className="num">今日盈亏</th></>}
            <th className="num">浮动盈亏</th><th className="num ph-col-weight">占比</th><th>来源</th><th><span className="sr-only">模拟买卖</span></th>
          </tr></thead>
          {groups ? groups.map((g) => (
            <tbody key={g.key}>
              <tr className="ph-group-row"><th colSpan={cols}>{g.manual ? '手工' : `策略「${g.label}」`} · {g.rows.length} 只
                {/* 交易时段分组小计按收盘口径会和行里的盘中数字混在一起，这时只写名称和只数 */}
                {!est && <> · 市值 {money(g.value)}{g.weight != null && `（${pct(g.weight, 1)}）`} · 浮动 <span className={simDir(g.pnl)}>{signedMoney(g.pnl)}</span></>}</th></tr>
              {g.rows.map((p) => row(p, g.manual ? '手工' : g.label, `${g.key}:${p.code}`))}
            </tbody>
          )) : <tbody>{rows.map((p) => row(p, sourceText(sources.get(p.code)), p.code))}</tbody>}
        </table></div>
      ) : pendingBuys ? (
        <EmptyState title={`还没有成交的持仓：${pendingBuys} 笔买单待撮合`} hint="已提交的委托在提交后的下一个交易日按收盘价成交，成交结果在再下一个交易日出现。" action={null} />
      ) : (
        <EmptyState title="空仓" hint={live?.nextMatchDate ? `先预览，确认后才下单；现在提交的委托在 ${matchDateText(live.nextMatchDate)}按收盘价成交。` : '先预览，确认后才下单。'}
          action={{ label: '按建议仓位模拟调仓', onClick: onRebalance }} />
      )}
    </section>
  )
}

/**
 * 交易时段的一行：现价与今日涨跌取推送快照（推流断了或没订阅时用 /live 的价），市值、今日盈亏、浮动盈亏取服务端。
 * 现价元素带 data-live-price / data-live-sec（方案 7.2 第 1 项），金额带 data-estimated（第 2 项）。
 */
function LiveHoldingRow({ href, narrow, p, lr, src, equity, subscribed, stalled, basis, trade }: {
  href: string
  narrow: boolean; p: HoldingRow; lr: SimLiveRow | undefined; src: string; equity: number; subscribed: boolean; stalled: boolean; basis: SimLive['basis']; trade: ReactNode
}) {
  const live = basis === 'live'
  const tagged = live ? '' : undefined
  const snap = useQuoteSnap(subscribed ? quoteKey(p.kind, p.code) : null)
  const shown = shownPrice(live ? snap : null, stalled, lr)
  const digits = priceDigits(p.kind)
  const change = shownChange(p.kind, shown, snap, lr)
  const dayPct = change.state === 'value' ? change.pct : null
  const reason: AtCloseReason = lr?.reason ?? (shown.suspect ? 'suspect' : snap?.halted ? 'halted' : 'missing')
  const why = AT_CLOSE_TEXT[reason]
  const whyTip = atCloseWhy(reason)
  const atCloseRow = !!lr && !lr.quoted && lr.value != null
  const weight = lr?.value != null && equity > 0 ? lr.value / equity : null
  const time = shown.time ? shown.time.slice(11, 19) : ''
  const priceSource = lr?.daily ? '今天已入库的收盘价' : !live ? '今天的收盘报价' : shown.from === 'push' ? '实时推送' : '每 5 秒刷新'
  return (
    <tr>
      <td className="pinned-security"><SecName layout={narrow ? 'stack' : 'inline'} code={p.code} name={p.name} kind={p.kind} href={href} /></td>
      <td className="num mono">{qtyText(p.qty)}</td>
      <td className="num mono nowrap">
        {p.avgCost != null ? fmtNumber(p.avgCost, digits) : ''}<span className="muted"> / </span>
        {shown.price != null ? (
          <FlashCell value={shown.price}>
            <span data-live-price={shown.price} data-live-sec={`${p.kind}:${p.code}`} data-live-from={live ? shown.from : 'close'}
              title={`${priceSource}${time ? ` · 行情时间 ${time}` : ''}；上一个收盘 ${fmtNumber(p.price, digits)}（${p.priceDate}）`}>
              {fmtNumber(shown.price, digits)}
            </span>
          </FlashCell>
        ) : <HoverTip tip={whyTip} className={`text-xs ${reason === 'suspect' ? 'text-[var(--warn)]' : 'text-[var(--ink-2)]'}`}>{why}</HoverTip>}
      </td>
      <td className="num mono" data-estimated={tagged}
        title={[atCloseRow ? `按上一个收盘价 ${fmtNumber(p.price, digits)}（${p.priceDate}）计` : '', weight != null ? `占${live ? '盘中估算' : ''}总资产 ${pct(weight, 1)}` : ''].filter(Boolean).join('；') || undefined}>
        {lr?.value != null ? <span className={atCloseRow ? 'text-[var(--ink-2)]' : ''}>{money(lr.value)}</span> : ''}
      </td>
      <td className={`num mono nowrap ${dir(dayPct)}`}>
        {change.state === 'noTrade'
          ? <span className="muted text-[11px]" title={noTradeNote({ date: shown.time.slice(0, 10), time: shown.time }, beijingDate(Date.now())).price}>{change.text}</span>
          : dayPct != null ? signedPct(dayPct, 2) : ''}
      </td>
      <td className={`num mono nowrap ${dir(lr?.pct)}`} data-estimated={tagged}>{lr?.dayPnL != null ? signedMoney(lr.dayPnL) : ''}</td>
      <td className={`num mono nowrap ${simDir(lr?.pnlPct)}`} data-estimated={tagged} title={lr?.pnlPct != null ? `浮动盈亏 ${signedPct(lr.pnlPct, 2)}（相对成本）` : undefined}>
        {lr?.pnl != null ? <>{signedMoney(lr.pnl)}{lr.pnlPct != null && <span className="small ml-1.5 ph-pnl-pct">{signedPct(lr.pnlPct, 2)}</span>}</> : ''}
      </td>
      <td className="num mono ph-col-weight">{weight != null ? pct(weight, 1) : ''}</td>
      <td><span className={`ph-source ${src !== '手工' ? 'is-strategy' : ''}`}>{src}</span></td>
      {trade}
    </tr>
  )
}
