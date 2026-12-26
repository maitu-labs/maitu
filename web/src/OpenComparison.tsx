import { useEffect, useState } from 'react'
import { api, type OvernightComparison, type OvernightContext, type OvernightRow } from './api'
import { dir, fmtNumber } from './fmt'
import { pageHref } from './navigationModel'
import { quoteHash } from './quoteTargets'
import { HoverTip } from './ui/Term'
import { SecName } from './ui/SecName'

const pct = (n: number) => <span className={dir(n)}>{n > 0 ? '+' : n < 0 ? '−' : ''}{fmtNumber(Math.abs(n))}%</span>
type Page = { group: 'watch' | 'hold'; page: number }

export function SampleDetails({ row, back }: { row: OvernightRow; back: () => void }) {
  const showMult = row.recent?.some(x => x.mult !== 1)
  return <section className="grid gap-2 text-xs">
    <div className="flex items-center justify-between">
      <SecName name={row.name} kind={row.kind} code={row.code} href={quoteHash(row)} />
      <button type="button" className="btn h-6 text-xs" onClick={back}>返回列表</button>
    </div>
    <div>
      {row.count > 0 ? `${row.start} 至 ${row.end} · 共 ${row.count} 次，样本外 ${row.test} 次` : '暂无可用样本'}
      <HoverTip tip={<>
        {row.status !== 'few' && <span className="mb-1 block">样本外平均绝对误差（百分点） · 平时 {fmtNumber(row.baseMae, 3)}，同向 {fmtNumber(row.groupMae, 3)}。后一年逐日只用此前开盘中位数估计，误差越小越好。</span>}
        剔除 · 缺连续收盘或乘数 {row.missingBar} 次，缺开盘或成交 {row.missingOpen} 次
      </>}>
        <button type="button" className="btn btn-ghost h-6 px-1" aria-label="核对样本统计口径">ⓘ</button>
      </HoverTip>
    </div>
    {row.status === 'stable' && <div>过去这种晚上，次日开盘中位数 {pct(row.gap)}（平时 {pct(row.normal)}），共 {row.count} 次。</div>}
    {row.status === 'few' && <div>至少需 30 次、样本外 10 次，且前两年有样本。</div>}
    {!!row.recent?.length && <table className="w-full text-right tabular-nums" aria-label="最近五次开盘">
      <thead className="muted"><tr><th className="text-left">日期</th><th>昨收</th><th>开盘</th>{showMult && <th>除权乘数</th>}<th>缺口</th></tr></thead>
      <tbody>{row.recent.map(x => <tr key={x.date} className="h-[calc(var(--density-row)*0.75)]">
        <td className="text-left">{x.date.slice(2)}</td><td>{x.prev}</td><td>{x.open}</td>{showMult && <td>{Number(x.mult.toFixed(5))}</td>}<td>{pct(x.gap)}</td>
      </tr>)}</tbody>
    </table>}
  </section>
}

export function ComparisonRows({ result, switchPage }: { result: OvernightComparison; switchPage: (p: Page) => void }) {
  const [selected, select] = useState<OvernightRow>()
  if (selected) return <SampleDetails row={selected} back={() => select(undefined)} />
  const { group, hold, watch, rows, page } = result
  if (!rows?.length) return <a href={pageHref('quote')}>去看盘页加自选</a>
  return <>
    <div className="flex items-center justify-between gap-1">
      <div className="seg">
        <button type="button" className={group === 'hold' ? 'on' : ''} disabled={!hold} aria-pressed={group === 'hold'} onClick={() => switchPage({ group: 'hold', page: 0 })}>持仓 {hold}</button>
        <button type="button" className={group === 'watch' ? 'on' : ''} disabled={!watch} aria-pressed={group === 'watch'} onClick={() => switchPage({ group: 'watch', page: 0 })}>自选 {watch}</button>
      </div>
      {result[group] > 10 && <div className="flex gap-1">
        <button type="button" className="btn h-6 text-xs" disabled={!page} onClick={() => switchPage({ group, page: page - 1 })}>上一页</button>
        <button type="button" className="btn h-6 text-xs" disabled={(page + 1) * 10 >= result[group]} onClick={() => switchPage({ group, page: page + 1 })}>下一页</button>
      </div>}
    </div>
    <table className="w-full table-fixed text-right text-xs tabular-nums" aria-label="近三年开盘中位数">
      <thead className="muted"><tr>
        <th className="w-[36%] text-left">名称与代码</th><th className="w-[12%]">次数</th>
        <th title="当日开盘乘除权乘数，除以上一个交易日收盘，再减 1">开盘</th><th title="全部有效单场日的开盘中位数">平时</th><th title="同方向样本当日开盘至收盘的中位数">日内</th>
      </tr></thead>
      <tbody>{rows.map(row => <tr key={row.code}>
        <td className="truncate text-left"><SecName className="max-w-full" code={row.code} name={row.name} kind={row.kind} href={quoteHash(row)} /></td>
        <td><button type="button" className="h-[calc(var(--density-row)*0.75)] w-full cursor-pointer border-0 bg-transparent p-0 text-right text-[var(--accent)] underline" aria-label={`核对 ${row.code} 的 ${row.count} 次样本`} onClick={() => select(row)}>{row.count}</button></td>
        {row.status === 'stable' ? <><td>{pct(row.gap)}</td><td>{pct(row.normal)}</td><td>{pct(row.day)}</td></>
          : <td colSpan={3} className="muted">{row.status === 'few' ? '样本不足' : '未见稳定差别'}</td>}
      </tr>)}</tbody>
    </table>
  </>
}

function Samples({ side, date, recent }: { side: string; date: string; recent: boolean }) {
  const [page, switchPage] = useState<Page>({ group: 'hold', page: 0 })
  const [result, setResult] = useState<OvernightComparison>()
  const [error, setError] = useState('')
  useEffect(() => {
    const ac = new AbortController()
    const args = { recent: recent ? '1' : '0', date, side, group: page.group, page: String(page.page) }
    api.overnightOpen(args, ac.signal).then(data => {
      if (!ac.signal.aborted) setResult(data)
    }, () => {
      if (!ac.signal.aborted) setError('暂时无法对照，请重新打开详情。')
    })
    return () => ac.abort()
  }, [date, recent, side, page])
  return <section className="grid gap-1.5">
    <h3 className="m-0 text-sm font-semibold">
      纳指100 单场{side === 'up' ? '涨' : '跌'} ≥1% 后 · 近三年中位数
      <HoverTip tip="只统计当前名单。每次只取美股恰好收盘一场的日子。样本外误差降低且前后两段差异同向才展示。低开不等于全天走弱，日内一栏单独看开盘到收盘的变化。点次数核对样本。">
        <button type="button" className="btn btn-ghost h-6 px-1" aria-label="开盘对照统计口径">ⓘ</button>
      </HoverTip>
    </h3>
    {result ? <ComparisonRows result={result} switchPage={next => { setResult(undefined); switchPage(next) }} />
      : <span className="muted text-xs" role="status">{error || '正在核对历史开盘…'}</span>}
  </section>
}

export function OpenComparison({ data, recent }: { data: OvernightContext; recent: boolean }) {
  if (data.sessions && data.sessions.length > 1) return <p className="muted m-0 text-xs">跨 {data.sessions.length} 场，单场样本不适用。</p>
  if (!data.ndx || data.mismatch || data.sessions?.length !== 1) return null
  if (Math.abs(data.ndx.change) < 1) return <p className="muted m-0 text-xs">纳指100 单场变动不足 1%，不作开盘对照。</p>
  return <Samples date={data.sessions[0]} side={data.ndx.change > 0 ? 'up' : 'down'} recent={recent} />
}
