// v5 W3 右栏的两张卡（方案 5.5）：
// - 指数：成分涨跌前 5 / 后 5 + 涨跌家数。复用云图的范围接口（同一个查询缓存键，和云图页共用一份数据）；
//   指数对不上云图范围（如中证 500）或接口不可用时，不渲染这张卡（右栏整列收起），不画空表。
// - 场外基金：净值、净值日期、本地条数，以及“同步净值”“移出”（取数与场外基金页相同）。
import { useEffect, useMemo, useState } from 'react'
import { api, type MarketCloud, type WatchedFund } from '../../api'
import { fmtNumber } from '../../fmt'
import { useQuery } from '../../hooks/useQuery'
import { pageHref } from '../../navigationModel'
import { quoteHash } from '../../quoteTargets'
import { HelpTip } from '../../ui/HelpTip'
import { SecName } from '../../ui/SecName'
import { cloudPollMs, cloudQueryKey, pctText, refreshText, toneOf } from '../cloud/cloudModel'
import type { OtcFunds } from './otcFunds'
import { INDEX_SCOPE, memberBoard, scopeForIndex, type MemberBoard, type MemberRow } from './watchTerminalModel'

export type IndexMembers = { scopeName: string; board: MemberBoard; refresh: string }

/** 指数的成分涨跌榜数据；code 为 null（不是指数）或对不上云图范围时不请求，返回 null。 */
export function useIndexMembers(code: string | null): { data: IndexMembers | null; loading: boolean } {
  const scope = code ? INDEX_SCOPE[code] : undefined
  // 交易时段每分钟刷新（与云图同频）；休市时不轮询。间隔按上一份数据的交易阶段定。
  const [poll, setPoll] = useState<number | null>(null)
  const q = useQuery<MarketCloud>(scope ? cloudQueryKey(scope, 'mv') : null, () => api.marketCloud(scope ?? 'all', 'mv'), { staleMs: 30_000, intervalMs: poll })
  const cloud = scope ? q.data ?? null : null
  useEffect(() => { setPoll(cloudPollMs(cloud)) }, [cloud])
  // 解码整个范围（上千只）只在数据变了时做一次。
  const data = useMemo<IndexMembers | null>(() => {
    if (!code || !cloud) return null
    const view = scopeForIndex(code, cloud.scopes)
    const board = view ? memberBoard(cloud) : null
    return view && board ? { scopeName: view.name, board, refresh: refreshText(cloud) } : null
  }, [code, cloud])
  // loading：有对应范围、数据还没到也没报错（服务刚启动、全市场还在扫描时也算）。右栏在这期间先占住，免得图表先变宽再变窄。
  if (!code || !scope || !cloud) return { data: null, loading: !!scope && !q.error }
  return { data, loading: !data && cloud.scanning }
}

function MemberList({ rows }: { rows: MemberRow[] }) {
  return (
    <ul className="wmem-list">
      {rows.map((r) => (
        <li key={r.code}>
          <SecName code={r.code} name={`${r.prefix}${r.name}`} href={quoteHash({ kind: 'stock', code: r.code })} className="wmem-name" />
          <span className={`mono ${toneOf(r.pct)}`}>{pctText(r.pct)}</span>
        </li>
      ))}
    </ul>
  )
}

export function IndexMembersCard({ data }: { data: IndexMembers }) {
  const { board } = data
  const b = board.breadth
  const total = b ? b.up + b.flat + b.down : 0
  return (
    <section className="panel wmem" aria-label="成分涨跌" data-ux-block="index-members">
      <div className="panel-head border-b border-[var(--line)]">
        <span className="inline-flex items-center gap-1"><strong>成分涨跌</strong><HelpTip helpKey="index-members" label="成分涨跌" /></span>
        <span className="watch-meta">{data.scopeName}</span>
      </div>
      {b && total > 0 && (
        <div className="wmem-breadth" data-ux-block="breadth" aria-label={`上涨 ${b.up} 家，平盘 ${b.flat} 家，下跌 ${b.down} 家`}>
          <div className="wmem-bar" aria-hidden>
            <span className="up-bg" style={{ width: `${(b.up / total) * 100}%` }} />
            <span className="flat-bg" style={{ width: `${(b.flat / total) * 100}%` }} />
            <span className="down-bg" style={{ flex: 1 }} />
          </div>
          <div className="wmem-counts mono">
            <span className="up">涨 {b.up}</span><span className="muted">平 {b.flat}</span><span className="down">跌 {b.down}</span>
            {b.halted > 0 && <span className="muted">停 {b.halted}</span>}
          </div>
        </div>
      )}
      <div className="wmem-sub">领涨</div>
      <MemberList rows={board.top} />
      {board.bottom.length > 0 && <><div className="wmem-sub">领跌</div><MemberList rows={board.bottom} /></>}
      <div className="wmem-foot">
        <span className="muted">{data.refresh}</span>
        <a href={pageHref('cloud')}>云图</a>
      </div>
    </section>
  )
}

/** 场外基金：按日公布净值，没有盘口和逐笔。 */
export function OtcFundCard({ code, funds }: { code: string; funds: OtcFunds }) {
  const f: WatchedFund | undefined = funds.watched?.find((w) => w.code === code)
  return (
    <section className="panel" aria-label="场外基金净值" data-ux-block="otc-funds">
      <div className="panel-head border-b border-[var(--line)]">
        <strong>净值</strong>
        {f?.type && <span className="watch-meta">{f.type}</span>}
      </div>
      {!funds.configured ? (
        <div className="wpad"><a className="btn btn-primary h-7 px-3 text-xs" href={pageHref('plugins')}>去插件页启用场外基金数据源</a></div>
      ) : !f ? (
        <div className="wpad grid gap-2">
          <span className="muted">还没有加入场外基金自选</span>
          <button type="button" className="btn btn-ghost h-7 px-2 text-xs" onClick={() => { void funds.add(code) }}>加入自选并同步</button>
        </div>
      ) : (
        <div className="wpad grid gap-2">
          {f.count > 0 ? (
            <div className="wkv wkv-1">
              <div><span className="k">单位净值</span><span className="v">{fmtNumber(f.nav, 4)}</span></div>
              <div><span className="k">累计净值</span><span className="v">{fmtNumber(f.accNav, 4)}</span></div>
              <div><span className="k">净值日期</span><span className="v">{f.last}</span></div>
              <div><span className="k">本地记录</span><span className="v">{f.first} 起 · {f.count.toLocaleString('zh-CN')} 条</span></div>
            </div>
          ) : <span className="muted">还没有净值，点“同步净值”拉取</span>}
          <div className="flex flex-wrap gap-2">
            <button type="button" className="btn btn-ghost h-7 px-2 text-xs" disabled={funds.running} onClick={funds.sync}>{funds.running ? '同步中…' : '同步净值'}</button>
            <button type="button" className="btn btn-ghost h-7 px-2 text-xs text-[var(--bad)]" onClick={() => { void funds.remove(code) }}>移出</button>
          </div>
          {funds.error && <p className="m-0 text-xs text-[var(--bad)]" role="alert">{funds.error}</p>}
        </div>
      )}
    </section>
  )
}

export type { MemberBoard }
