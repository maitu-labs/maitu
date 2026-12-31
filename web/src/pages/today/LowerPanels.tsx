import { useCallback, useEffect, useRef, useState } from 'react'
import { ChevronDown } from 'lucide-react'
import { api } from '../../api'
import type { HomeMarket, TdxTopBoardResp, TdxUnusualResp, Watchworthy } from '../../api/types'
import { useLatest } from '../../hooks/useLatest'
import { useVisibilityPoll } from '../../hooks/useVisibilityPoll'
import { pageHref } from '../../navigationModel'
import { quoteHash } from '../../quoteTargets'
import { unusualCardState, unusualDirClass } from '../../tdxView'
import { HelpTip } from '../../ui/HelpTip'
import { SecName } from '../../ui/SecName'
import { Term } from '../../ui/Term'
import { hashHref } from '../../ui/stateViewsModel'
import { LoadingState, MissingBlock } from '../../ui/StateViews'
import { limitBrief, pctText, priceText, toneOf, watchGroups, watchTrackShort, watchTrackText, type WeekEvent } from './todayModel'

const RANKS = [
  { type: 'rise', label: '涨幅', unit: 'pct' },
  { type: 'fall', label: '跌幅', unit: 'pct' },
  { type: 'volumeRatio', label: '量比', unit: 'x' },
  { type: 'turnover', label: '换手', unit: 'pct' },
] as const

const errText = (e: unknown) => (e instanceof Error ? e.message : String(e))

/**
 * 中栏云图下面的“涨跌榜”（方案 6.1：默认折叠）：标题行写涨停、跌停、炸板率（来自市场带同一份家数）；
 * 涨跌幅前 8 名随市场带更新；只有量比、换手在展开时单独取。
 */
export function RankPanel({ market, live }: { market: HomeMarket | null; live: boolean }) {
  const breadth = market?.sufficient ? market.breadth : undefined
  const [open, setOpen] = useState(false)
  const [type, setType] = useState<(typeof RANKS)[number]['type']>('rise')
  const [board, setBoard] = useState<TdxTopBoardResp | null>(null)
  const data = board?.type === type ? board : null
  const byScan = type === 'rise' || type === 'fall'
  const [error, setError] = useState('')
  const latest = useLatest()
  const load = useCallback(async () => {
    // 首次展开时也可能马上切榜，旧请求不能盖掉当前榜单。
    const req = latest.start()
    try {
      const next = await api.tdxTopBoard(type, 8, req.signal)
      if (!req.current()) return
      setBoard(next)
      setError('')
    } catch (e) {
      if (req.current()) setError(errText(e))
    }
  }, [latest, type])
  useEffect(() => {
    if (!open || byScan) return
    void load()
    return latest.cancel
  }, [latest, load, open, byScan])
  useVisibilityPoll(() => load(), open && live && !byScan ? 30_000 : null, { key: type })
  const unit = RANKS.find((r) => r.type === type)?.unit
  const items = byScan ? market?.ranks?.[type] ?? [] : data?.available ? data.items : []
  return (
    <section className="panel today-rank" aria-label="涨跌榜" data-ux-block="rank">
      <div className="panel-head border-b border-[var(--line)]">
        <button type="button" className="today-fold" aria-expanded={open} onClick={() => setOpen((v) => !v)}>
          <ChevronDown className={`h-3.5 w-3.5 transition-transform ${open ? '' : '-rotate-90'}`} aria-hidden />
          <strong>涨跌榜</strong>
        </button>
        <HelpTip helpKey="rank" label="涨跌榜" />
        {breadth && <span className="muted text-xs mono">{limitBrief(breadth)}</span>}
        {open && (
          <div className="ml-auto seg" role="group" aria-label="榜单">
            {RANKS.map((r) => <button key={r.type} type="button" aria-pressed={type === r.type} onClick={() => setType(r.type)}>{r.label}</button>)}
          </div>
        )}
      </div>
      {market?.stale && <p className="today-warn" role="status">{byScan ? market.staleReason : `涨跌停统计 · ${market.snapshotLabel}`}</p>}
      {open && (byScan && !items.length ? <p className="note px-4 py-3">{market?.reason || (market?.sufficient ? '暂无符合条件的股票' : '正在扫描全市场行情…')}</p>
        : data && !data.available ? <MissingBlock className="m-3" reason={<span title={data.reason}>排行暂时取不到，稍后自动重试</span>} action={{ label: '重试', onClick: () => void load() }} />
        : !byScan && error && !data ? <MissingBlock className="m-3" reason={`排行加载失败：${error}`} action={{ label: '重试', onClick: () => void load() }} />
          : !byScan && !data ? <LoadingState inline label="正在读取排行…" className="px-4 py-4" />
            : <table className="table static today-tbl">
              <thead><tr><th>名称 / 代码</th><th className="num">{byScan && market?.stale ? '快照价' : '现价'}</th><th className="num">{RANKS.find((r) => r.type === type)?.label}</th></tr></thead>
              <tbody>{items.map((it) => {
                const v = unit === 'pct' ? it.value / 100 : it.value
                const tone = type === 'rise' || type === 'fall' ? toneOf(v) : 'flat'
                return (
                  <tr key={it.code}>
                    <td className="max-w-0"><SecName code={it.code} name={it.name} href={quoteHash({ kind: 'stock', code: it.code })} /></td>
                    <td className="num mono">{priceText(it.price)}</td>
                    <td className={`num mono ${tone}`}>{unit === 'pct' ? (type === 'turnover' ? `${it.value.toFixed(2)}%` : pctText(v)) : `${it.value.toFixed(2)} 倍`}</td>
                  </tr>
                )
              })}</tbody>
            </table>)}
    </section>
  )
}

/** 右栏“盘中异动”标签（没装专题数据插件时代替“涨停连板”）：自选与持仓相关的排在前面并标“我的”；采集中写“采集中”，不把超时原文给用户看。 */
export function UnusualList({ live, initial }: { live: boolean; initial?: TdxUnusualResp }) {
  const [mineOnly, setMineOnly] = useState(false)
  const [data, setData] = useState<TdxUnusualResp | null>(initial ?? null)
  const primed = useRef(!!initial)
  const [error, setError] = useState('')
  const load = useCallback(async () => {
    try {
      setData(await api.tdxUnusual(8, undefined, { mineOnly }))
      setError('')
    } catch (e) {
      setError(errText(e))
    }
  }, [mineOnly])
  useEffect(() => {
    if (primed.current) { primed.current = false; return }
    void load()
  }, [load])
  useVisibilityPoll(() => load(), data?.warming ? 3_000 : live ? 20_000 : null, { key: mineOnly ? 1 : 0 })
  const state = data ? unusualCardState(data, mineOnly) : null
  return (
    <div data-ux-block="unusual" aria-label="盘中异动">
      <div className="today-tab-tools">
        <span className="muted text-xs"><Term k="unusualMove">异动</Term></span>
        <HelpTip helpKey="unusual" label="盘中异动" />
        <div className="ml-auto seg" role="group" aria-label="异动范围">
          <button type="button" aria-pressed={!mineOnly} onClick={() => setMineOnly(false)}>全部</button>
          <button type="button" aria-pressed={mineOnly} onClick={() => setMineOnly(true)}>我的</button>
        </div>
      </div>
      {state?.kind === 'ok' && state.staleNote && <p className="today-warn" title={state.staleDetail || undefined}>{state.staleNote}</p>}
      {!data ? (error ? <MissingBlock className="m-3" reason={`异动加载失败：${error}`} action={{ label: '重试', onClick: () => void load() }} /> : <LoadingState inline label="正在读取盘中异动…" className="px-4 py-4" />)
        : state?.kind === 'warming' ? <p className="today-empty" role="status">{state.label}</p>
          : state?.kind === 'unavailable' ? <p className="today-empty" title={state.detail}>{state.title}</p>
            : state?.kind === 'empty' ? <p className="today-empty" title={state.hint}>{state.title}</p>
              : <ul className="today-mini">{data.items.map((it, i) => (
                <li key={`${it.code}-${it.time}-${i}`} title={[it.desc, it.value].filter(Boolean).join(' ')}>
                  <div className="flex min-w-0 items-baseline gap-1.5">
                    <span className="mono shrink-0 text-[var(--ink-3)]">{it.time.slice(0, 5)}</span>
                    <SecName code={it.code} name={it.name} href={quoteHash({ kind: 'stock', code: it.code })} />
                    {it.mine && <span className="tag tag-info shrink-0">我的</span>}
                  </div>
                  <span className={`text-right ${unusualDirClass(it.dir)}`}>{it.text || it.desc}</span>
                </li>
              ))}</ul>}
    </div>
  )
}

function WatchHeading({ item, minSamples }: { item: Watchworthy['items'][number]; minSamples: number }) {
  const { track, tradeDate, preset, presetLabel } = item
  return <>
    <details>
      <summary className="today-watch-head">
        <span>{presetLabel}</span>
        <span className="mt-track-chip border-[var(--line-strong)]" data-ux-block="track-record" data-compact="">
          {watchTrackShort(item)}<ChevronDown size={13} aria-hidden="true" />
        </span>
      </summary>
      <div className="px-3 py-1 text-xs leading-5 text-[var(--ink-2)]">
        <div>{track.from.slice(0, 4)}–{track.to.slice(0, 4)} · {track.rebalances} 期 · 沪深300 全收益</div>
        <div>方案最大回撤 {pctText(track.maxDD, 1)}</div>
        <div>{watchTrackText(item, minSamples)}</div>
        <a className="inline-block py-1 text-[var(--accent)] underline" href={hashHref(pageHref('signals', { preset }))}>核对上线记录</a>
      </div>
    </details>
    <div className="flex justify-between gap-1 px-3 text-xs text-[var(--ink-3)]">
      <span>{tradeDate.slice(5)} 名单</span>
      {track.updating && <span className="text-[var(--warn)]">回测截至 {track.to}，正在更新</span>}
      <span>行情</span>
    </div>
  </>
}

/** 右栏“值得关注”：每个方案一枚徽章，展开后核对方案回测与上线表现。 */
export function WatchList({ initial }: { initial?: Watchworthy }) {
  const [data, setData] = useState<Watchworthy | null>(initial ?? null)
  const [error, setError] = useState('')
  const load = useCallback(async () => {
    try {
      setData(await api.homeWatchworthy())
      setError('')
    } catch (e) {
      setError(errText(e))
    }
  }, [])
  const primed = !!initial
  useEffect(() => { if (!primed) void load() }, [load, primed])
  const skipped = data?.skipped ?? []
  const groups = data?.sufficient ? watchGroups(data.items) : []
  useVisibilityPoll(load, data?.updating && 60_000)
  return (
    <div data-ux-block="watchworthy" aria-label="值得关注">
      {!data ? (error ? <MissingBlock className="m-3" reason={`值得关注加载失败：${error}`} action={{ label: '重试', onClick: () => void load() }} /> : <LoadingState inline label="正在读取候选…" className="px-4 py-4" />)
        : !data.sufficient || groups.length === 0 ? (
          <MissingBlock className="m-3" reason={<span title={skipped.map((s) => `${s.label}：${s.reason}`).join('\n') || undefined}>{data.reason || '今天没有可推荐的候选'}</span>}
            action={{ label: '看选股方案', href: hashHref(pageHref('screener')) }} />
        ) : groups.map((g) => (
          <div key={g.preset} className="today-watch-group">
            <WatchHeading item={g.items[0]} minSamples={data.minSamples} />
            <ul className="today-mini">{g.items.map((it) => (
              <li key={it.code}>
                <SecName code={it.code} name={it.name} href={quoteHash({ kind: 'stock', code: it.code })} />
                <span className="text-[var(--ink-2)]">{it.newEntry && '新进 · '}第 {it.rank}</span>
                <span className={`mono text-right ${toneOf(it.pct)}`}>{pctText(it.pct) || '待报价'}</span>
              </li>
            ))}</ul>
          </div>
        ))}
    </div>
  )
}

/**
 * 本周与我相关的事件（协调方定：右栏标签组上方常显 1–3 行）：取自“我的今天”接口里的事件原因，不另发请求；
 * 超过 3 件时末尾“全部 N 件 →”链到事件日历；没有事件时整块不渲染。
 */
export function WeekEventsBlock({ events }: { events: WeekEvent[] }) {
  if (events.length === 0) return null
  const shown = events.slice(0, 3)
  return (
    <section className="panel today-events" aria-label="本周与我相关的事件" data-ux-block="week-events">
      <div className="panel-head border-b border-[var(--line)]">
        <strong>本周事件</strong>
        <HelpTip helpKey="week-events" label="本周与我相关的事件" />
        {events.length > 3 && <a className="ml-auto text-xs no-underline" href={pageHref('news', { tab: 'calendar' })}>全部 {events.length} 件 →</a>}
      </div>
      <ul className="today-mini">{shown.map((e) => (
        <li key={e.key} title={e.detail || undefined}>
          <SecName code={e.code} name={e.name} href={quoteHash({ kind: e.kind, code: e.code })} />
          <span className={`text-right ${e.tone === 'warn' ? 'text-[var(--warn)]' : 'text-[var(--ink-2)]'}`}>{e.text}</span>
        </li>
      ))}</ul>
    </section>
  )
}
