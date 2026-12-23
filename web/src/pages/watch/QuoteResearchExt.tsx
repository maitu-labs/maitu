import { useEffect, useState } from 'react'
import { api, type ResearchExtResp } from '../../api'
import { useLatest } from '../../hooks/useLatest'
import { RESEARCH_TABS, consensusText, cyqBars, cyqRows, partError, price, safeHref, yuan } from '../../researchExtView'

export type TabKey = (typeof RESEARCH_TABS)[number]['key']
type Parts = ResearchExtResp['parts']

// P10-A3：看盘页的「筹码 / 研报 / 互动 / 龙虎榜 / 公告」。V10：改为底部页签里直接展示（不再折叠），
// keys 决定这一页签包含哪几部分（多于一部分时上方有小页签）；只请求当前部分（筹码为纯本地计算），切换个股取消未完成请求。
// 全部纯文本渲染，外链只放行 http/https 并带 rel="noopener noreferrer"。
export default function QuoteResearchExt({ code, keys }: { code: string; keys: TabKey[] }) {
  const [picked, setTab] = useState<TabKey>(keys[0])
  const tab = keys.includes(picked) ? picked : keys[0]
  const [parts, setParts] = useState<Parts>({})
  const [loading, setLoading] = useState(false)
  const latest = useLatest()
  useEffect(() => { setParts({}) }, [code])
  useEffect(() => {
    const task = latest.start()
    setLoading(true)
    api.researchExt(code, [tab], task.signal).then(
      (resp) => { if (task.current()) setParts((prev) => ({ ...prev, ...resp.parts })) },
      (e: Error) => { if (task.current()) setParts((prev) => ({ ...prev, [tab]: { available: false, error: e.message } })) },
    ).finally(() => { if (task.current()) setLoading(false) })
  }, [code, tab, latest])
  const part = parts[tab]
  return (
    <div className="grid gap-2 px-3 py-2 text-xs">
      {keys.length > 1 && <div className="flex flex-wrap gap-1" role="tablist" aria-label="投研扩展">
        {RESEARCH_TABS.filter((t) => keys.includes(t.key)).map((t) => <button key={t.key} type="button" role="tab" aria-selected={tab === t.key} className={`tab-btn ${tab === t.key ? 'on' : ''}`} onClick={() => setTab(t.key)}>{t.label}</button>)}
      </div>}
      {loading && !part ? <div className="muted">加载中…</div> : part && !part.available ? <div className="muted">{partError(part)}</div> : <TabBody tab={tab} parts={parts} />}
    </div>
  )
}

function ExternalLink({ href, children }: { href?: string; children: string }) {
  const safe = safeHref(href)
  return safe ? <a href={safe} target="_blank" rel="noopener noreferrer">{children}</a> : <span>{children}</span>
}

function TabBody({ tab, parts }: { tab: TabKey; parts: Parts }) {
  if (tab === 'cyq') {
    const cyq = parts.cyq?.data
    if (!cyq) return null
    return <div className="grid gap-1.5">
      <div className="grid grid-cols-2 gap-x-2 gap-y-0.5">{cyqRows(cyq).map(([label, value]) => <div key={label} className="flex justify-between"><span className="text-[var(--ink-3)]">{label}</span><span className="mono">{value}</span></div>)}</div>
      <div className="grid gap-px" aria-label="筹码分布">{cyqBars(cyq).map((b) => <div key={b.price} className="flex items-center gap-1"><span className="mono w-12 text-right text-[var(--ink-3)]">{price(b.price)}</span><span className={b.profit ? 'up' : 'down'} style={{ display: 'inline-block', height: 4, width: `${b.width}%`, background: 'currentColor', opacity: 0.6 }} /></div>)}</div>
      <div className="muted">截至 {cyq.asOf}，{cyq.days} 个交易日。{cyq.note}</div>
    </div>
  }
  if (tab === 'reports') {
    const rep = parts.reports?.data
    if (!rep) return null
    return <div className="grid gap-1.5">
      {rep.consensus && <div>{consensusText(rep.consensus)}</div>}
      {rep.note && <div className="muted">{rep.note}</div>}
      {rep.items.length === 0 && <div className="muted">暂无研报</div>}
      {rep.items.slice(0, 12).map((r, i) => <div key={`${r.date}-${i}`}><span className="mono text-[var(--ink-3)]">{r.date}</span> {r.org}{r.rating ? `（${r.rating}）` : ''} <ExternalLink href={r.url}>{r.title}</ExternalLink></div>)}
      <div className="muted">来源：{rep.source === 'sina' ? '新浪研报（备胎）' : '东方财富研报'}</div>
    </div>
  }
  if (tab === 'qa') {
    const qa = parts.qa?.data
    if (!qa) return null
    return <div className="grid gap-2">
      {qa.items.length === 0 && <div className="muted">近期暂无问答</div>}
      {qa.items.map((q) => <div key={q.id}>
        <div><span className="mono text-[var(--ink-3)]">{q.questionTime}</span> 问：{q.question}</div>
        {q.answer ? <div className="text-[var(--ink-2)]">答{q.answerer ? `（${q.answerer}）` : ''}：{q.answer}</div> : <div className="muted">未回复</div>}
      </div>)}
      <div className="muted">来源：{qa.source === 'sse_e' ? '上证e互动' : '深交所互动易'}</div>
    </div>
  }
  if (tab === 'lhb') {
    const lhb = parts.lhb?.data
    if (!lhb) return null
    return <div className="grid gap-1">
      {lhb.items.length === 0 && <div className="muted">近 {lhb.days} 天未上龙虎榜</div>}
      {lhb.items.map((r, i) => <div key={`${r.date}-${i}`}><span className="mono text-[var(--ink-3)]">{r.date}</span> {r.reason} <span className={r.netBuy != null && r.netBuy >= 0 ? 'up' : 'down'}>净买 {yuan(r.netBuy)}</span></div>)}
    </div>
  }
  const anns = parts.announcements?.data
  if (!anns) return null
  return <div className="grid gap-1">
    {anns.length === 0 && <div className="muted">暂无公告</div>}
    {anns.map((a) => <div key={a.id}><span className="mono text-[var(--ink-3)]">{a.date}</span> [{a.category}] <ExternalLink href={a.pdfUrl || a.url}>{a.title}</ExternalLink></div>)}
    <div className="muted">来源：巨潮资讯</div>
  </div>
}
