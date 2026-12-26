import { useCallback, useEffect, useState } from 'react'
import { api, type OvernightContext } from './api'
import { bjDateTime, dir, fmtNumber } from './fmt'
import { useUSMarket } from './hooks/useUSMarket'
import { OpenComparison } from './OpenComparison'
import { pageHref } from './navigationModel'
import { Drawer } from './ui/HelpDrawer'
import { ErrorState, LoadingState } from './ui/StateViews'

const clock = (t: number | string) => bjDateTime(t, { year: false, seconds: false })
const signed = (n: number, digits = 2) => `${n > 0 ? '+' : ''}${fmtNumber(n, digits)}`

export function OvernightFacts({ data, recent, installed }: { data: OvernightContext; recent: boolean; installed: boolean }) {
  const { from, cutoff, open, base, sessions = [], ndx, mismatch, vix, us10y, news } = data
  const more = sessions.length > 1
  return <div className="grid gap-4 whitespace-normal text-sm">
    <section>
      <h3 className="m-0 text-base font-semibold">{recent || cutoff === open ? '上次' : '下次'} A 股开盘 · {clock(open)}</h3>
      <p className="muted mt-1 mb-0 text-xs">北京时间 {clock(from)} 收盘后，至 {clock(cutoff)}</p>
    </section>
    {!base ? <p className="m-0">美股交易日待核对</p>
      : !sessions.length ? <p className="m-0">这段时间没有新的美股收盘。</p>
        : <section>
          <h3 className="m-0 text-sm font-semibold">美股已收 {sessions.length} 场</h3>
          <p className="muted mt-1 mb-2 text-xs">美东收盘日 {base} → {sessions.at(-1)}</p>
          <div className="grid gap-2 rounded-lg border border-[var(--line)] p-3">
            <div className="flex flex-wrap items-baseline justify-between gap-1">
              <span>纳指100 <span className="mono muted">NDX</span></span>
              {ndx && <strong className={`mono ${dir(ndx.change)}`}>{more && '累计 '}{signed(ndx.change)}%</strong>}
              {!ndx && <span className="muted text-xs">{mismatch ? `${mismatch} 两源收盘价待核对` : '收盘日线待齐'}</span>}
            </div>
            {ndx && <div className="muted flex justify-between gap-1 text-xs">
              <span>{ndx.source}</span>
              {more && <span className={dir(ndx.last)}>最后一场 {signed(ndx.last)}%</span>}
            </div>}
            {vix && <div className="flex justify-between gap-1"><span>波动率 <span className="mono muted">VIX</span></span><span className={`mono ${dir(vix.change)}`}>{signed(vix.change)} 点</span></div>}
            {us10y && <div className="flex justify-between gap-1"><span>美债10年 <span className="mono muted">US10Y</span></span><span className={`mono ${dir(us10y.change)}`}>{signed(us10y.change, 1)} 基点</span></div>}
          </div>
          {installed && <a className="mt-2 inline-block text-xs" href={pageHref('us', { code: 'NDX' })}>看纳指100走势 →</a>}
        </section>}
    <OpenComparison data={data} recent={recent} />
    {!!news?.length && <section>
      <h3 className="m-0 text-sm font-semibold">海外与宏观快讯</h3>
      {news.map(item => <a className="mt-2 block no-underline" key={item.id} href={`#/news/${encodeURIComponent(item.id)}?category=all`} title={item.title}>
        <time className="mono muted block text-xs">{clock(item.ts)}</time>
        <span className="line-clamp-2 break-words">{item.title}</span>
      </a>)}
    </section>}
  </div>
}

// 只在点开之后挂载和读取，不进今日首屏。研究页固定回看上次开盘前的区间。
function OvernightDrawer({ recent, onClose }: { recent: boolean; onClose: () => void }) {
  const { installed } = useUSMarket()
  const [data, setData] = useState<OvernightContext>()
  const [error, setError] = useState('')
  useEffect(() => {
    const ac = new AbortController()
    api.overnightContext(recent, ac.signal).then(setData, () => {
      if (!ac.signal.aborted) setError('隔夜数据暂时无法读取，请稍后重试。')
    })
    window.addEventListener('hashchange', onClose)
    return () => { ac.abort(); window.removeEventListener('hashchange', onClose) }
  }, [recent, onClose])
  return <Drawer title="隔夜详情" closeLabel="关闭隔夜详情" onClose={onClose}>
    {error ? <ErrorState error={error} /> : data ? <OvernightFacts data={data} recent={recent} installed={installed} /> : <LoadingState rows={3} label="正在读取隔夜数据" />}
  </Drawer>
}

export function OvernightDetails({ recent = false }: { recent?: boolean }) {
  const [open, setOpen] = useState(false)
  const close = useCallback(() => setOpen(false), [])
  return <>
    <button type="button" className="shrink-0 cursor-pointer border-0 bg-transparent px-1 text-xs text-[var(--accent)] hover:underline" aria-haspopup="dialog" onClick={() => setOpen(true)}>
      {recent ? '上次开盘前' : '看我的 A 股'}
    </button>
    {open && <OvernightDrawer recent={recent} onClose={close} />}
  </>
}
