import { useEffect, useRef, useState } from 'react'
import { ChevronDown } from 'lucide-react'
import { api } from '../../api'
import { queryCache, useQuery } from '../../hooks/useQuery'
import { useNow } from '../../hooks/quoteStore'
import { safeExternalURL } from '../../newsLogic'
import { Modal } from '../../ui/Modal'
import { fundGapKey, fundGapPct, fundGapText, fundNoticeURL, needsFundGapCheck } from './watchModel'

// 仅展开深市基金时加载。公告慢或未命中时保留净值和原文入口，不推断交易状态。
function RecentNotice({ code, day }: { code: string; day: string }) {
  const { data, error } = useQuery(`fund-notice:${code}:${day}`, () => api.fundNotice(code), { staleMs: 600_000 })
  const url = fundNoticeURL(code, data)
  if (error || !data || !url) return null
  return <div className="grid gap-1 border-t border-[var(--line)] pt-3">
    <div className="text-xs muted">巨潮公告 · {data.date}</div>
    <a className="text-[var(--accent)] hover:underline" href={safeExternalURL(url)} target="_blank" rel="noopener noreferrer">{data.title}</a>
  </div>
}

// 随代码重新挂载。连续翻自选时只取停下来的那一只，展开和快捷下单共用报价头。
export function FundGap({ code, range52, lastDate }: { code: string; range52: string; lastDate?: string }) {
  const [open, setOpen] = useState(false)
  const [ready, setReady] = useState(false)
  useEffect(() => {
    const timer = window.setTimeout(() => setReady(true), 600)
    return () => window.clearTimeout(timer)
  }, [])
  const now = useNow(60_000)
  const local = new Date(now + 8 * 3600_000).toISOString()
  const day = local.slice(0, 10) + (local.slice(11, 16) >= '15:30' ? ':close' : '')
  const key = ready || open ? fundGapKey(code, day, lastDate) : null
  const load = () => api.fundCloseGap(code)
  const { data, loading } = useQuery(key, load, { staleMs: 600_000 })
  const item = data?.code === code ? data : undefined
  const checked = useRef('')
  const show = () => {
    setOpen(true)
    // 一直停在报价页时 useQuery 不会重新挂载。只补查过期的旧净值，复用同一笔在途请求。
    const today = local.slice(0, 10)
    if (!key || !needsFundGapCheck(today, item, checked.current, Date.now())) return
    checked.current = today
    void queryCache.fetch(key, load).catch(() => { checked.current = '' })
  }
  const text = fundGapText(code, item)
  return <>
    <button type="button" className="fund-gap" onClick={show} aria-haspopup="dialog" aria-expanded={open}>
      <span>{text}</span><ChevronDown size={12} aria-hidden />
    </button>
    {open && <Modal title="历史收盘差" description={`${item?.name ?? '场内基金'} · ${code}`} onClose={() => setOpen(false)}>
      <div className="grid gap-3 text-sm">
        {item?.gap != null && item.close != null && item.nav != null ? <>
          <div className="flex justify-between"><span>{item.date} 收盘差</span><strong className="mono">{fundGapPct(item.gap)}</strong></div>
          <div className="flex justify-between"><span>不复权收盘价</span><span className="mono">{item.close.toFixed(3)} 元</span></div>
          <div className="flex justify-between"><span>同日单位净值</span><span className="mono">{item.nav.toFixed(4)} 元</span></div>
          <p className="muted text-xs">收盘价 ÷ 单位净值 − 1。净值可能在收盘后才公布，跨境市场收盘时间也不同，不能当作实时溢价。</p>
        </> : <p>{item?.date ? `净值截至 ${item.date}，暂无可核对的近期同日收盘差。` : loading || lastDate === undefined ? '正在核对净值…' : '暂无可核对的场内份额净值。'}</p>}
        <div className="text-xs muted">
          <a href={safeExternalURL(`https://fund.eastmoney.com/${encodeURIComponent(code)}.html`)} target="_blank" rel="noopener noreferrer" className="text-[var(--accent)]">天天基金 · 查看净值 ↗</a>
          {item?.firstSeen && <div className="mt-1">本机首次取得于 {item.firstSeen.slice(0, 16).replace('T', ' ')}（北京时间）</div>}
        </div>
        {code.startsWith('1') && <RecentNotice code={code} day={local.slice(0, 10)} />}
        {range52 && <div className="border-t border-[var(--line)] pt-3 text-xs muted">{range52}</div>}
      </div>
    </Modal>}
  </>
}
