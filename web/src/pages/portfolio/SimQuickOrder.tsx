import { useEffect, useRef, useState } from 'react'
import { Search, X } from 'lucide-react'
import { api, ApiError, type SecurityHit } from '../../api'
import { useToast } from '../../ui/Feedback'
import { simOrderPlacedMessage } from '../../simOrderNotice'
import { rebalanceProblem } from '../../simHoldings'
import { SecName } from '../../ui/SecName'
import { HelpTip } from '../../ui/HelpTip'

/** 地址里的预填：#/portfolio?code=600519&name=贵州茅台（看盘页、选股页“模拟下单”跳过来）。 */
export function parseSimQuery() {
  const idx = location.hash.indexOf('?')
  if (idx < 0) return { code: '', name: '', action: '' }
  const sp = new URLSearchParams(location.hash.slice(idx + 1))
  return { code: sp.get('code') ?? '', name: sp.get('name') ?? '', action: sp.get('action') ?? '' }
}

/**
 * v6 W5（方案 6.5）：右栏“快捷模拟下单”，由原来的“手工下单”整块收窄而来。
 * 请求与原来完全一样：placeSimOrders(账户, 'manual', [{ code, side, qty, note }])，后端照常完整走 sim.Checkers。
 */
export default function SimQuickOrder({ accountId, onPlaced }: { accountId: number; onPlaced: () => void }) {
  const [q, setQ] = useState('')
  const [hits, setHits] = useState<SecurityHit[]>([])
  const [open, setOpen] = useState(false)
  const [code, setCode] = useState(() => parseSimQuery().code)
  const [selectedName, setSelectedName] = useState(() => parseSimQuery().name)
  const [qty, setQty] = useState(100)
  const [note, setNote] = useState('')
  const [busy, setBusy] = useState(false)
  const [feedback, setFeedback] = useState<{ ok: boolean; title: string; detail: string } | null>(null)
  const toast = useToast()
  const boxRef = useRef<HTMLDivElement>(null)
  const secRef = useRef<HTMLElement>(null)

  useEffect(() => {
    const syncQuery = () => {
      const parsed = parseSimQuery()
      if (parsed.code) {
        setCode(parsed.code)
        setSelectedName(parsed.name)
        setTimeout(() => secRef.current?.scrollIntoView({ behavior: 'smooth', block: 'center' }), 120)
      }
    }
    syncQuery()
    window.addEventListener('hashchange', syncQuery)
    return () => window.removeEventListener('hashchange', syncQuery)
  }, [])

  useEffect(() => {
    const onClick = (e: MouseEvent) => {
      if (boxRef.current && !boxRef.current.contains(e.target as Node)) setOpen(false)
    }
    document.addEventListener('mousedown', onClick)
    return () => document.removeEventListener('mousedown', onClick)
  }, [])

  useEffect(() => {
    if (!q.trim()) { setHits([]); setOpen(false); return }
    const t = setTimeout(() => api.searchSecurities(q).then((r) => { setHits(r.items.filter((h) => h.kind !== 'ofund')); setOpen(true) }, () => {}), 220)
    return () => clearTimeout(t)
  }, [q])

  const submit = async (side: 'buy' | 'sell') => {
    setBusy(true)
    setFeedback(null)
    try {
      const { ids } = await api.placeSimOrders(accountId, 'manual', [{ code, side, qty, note }])
      setNote('')
      // WP-5 U4：下单成功后明确提示代码、方向、数量与排队状态；V15 起同时在面板内留一条结果，不只靠一闪而过的 toast。
      const message = simOrderPlacedMessage({ ids: ids ?? [], code, name: selectedName, side, qty })
      toast.success(message)
      setFeedback({ ok: true, title: message, detail: '' })
      onPlaced()
    } catch (e) {
      const problem = rebalanceProblem(e instanceof ApiError ? e.message : String(e))
      setFeedback({ ok: false, title: problem.kind === 'risk' ? '被核心风控拦下，委托没有提交' : '委托没有提交', detail: problem.detail })
    } finally {
      setBusy(false)
    }
  }
  const ready = !busy && !!code && qty > 0
  return (
    <section ref={secRef} className="panel" aria-label="快捷模拟下单" data-ux-block="sim-quick-order">
      <div className="panel-head">
        <strong>快捷模拟下单</strong>
        <HelpTip helpKey="sim-quick-order" label="快捷模拟下单" />
        {code && <span className="tag tag-cold mono">{code} {selectedName}</span>}
        <span className="muted ml-auto text-xs">下一交易日收盘成交</span>
      </div>
      <div className="ph-quick">
        <div ref={boxRef} className="relative">
          <Search className="pointer-events-none absolute top-1/2 left-3 h-3.5 w-3.5 -translate-y-1/2 text-[var(--ink-3)]" />
          <input
            aria-label="搜索下单标的"
            placeholder={code ? `已选 ${code}${selectedName ? ' ' + selectedName : ''}，可重新搜索` : '代码 / 名称，如 600519'}
            value={q}
            onFocus={() => hits.length > 0 && setOpen(true)}
            onChange={(e) => setQ(e.target.value)}
            className="h-8.5 w-full rounded-lg border border-[var(--line-strong)] bg-[var(--bg-subtle)] pr-8 pl-9 text-sm text-[var(--ink)] placeholder:text-[var(--ink-3)] focus:border-[var(--accent)] focus:ring-2 focus:ring-[var(--accent-soft)] focus:outline-none"
          />
          {q && (
            <button type="button" aria-label="清空搜索" onClick={() => { setQ(''); setHits([]); setOpen(false) }} className="absolute top-1/2 right-2.5 -translate-y-1/2 text-[var(--ink-3)] hover:text-[var(--ink)]">
              <X className="h-3.5 w-3.5" />
            </button>
          )}
          {open && hits.length > 0 && (
            <ul className="absolute top-full right-0 left-0 z-30 mt-1.5 max-h-64 list-none overflow-y-auto rounded-xl border border-[var(--line-strong)] bg-[var(--panel)] p-1.5 shadow-[var(--shadow-md)]">
              {hits.map((h) => (
                <li key={h.kind + h.code}>
                  <button
                    type="button"
                    onClick={() => { setCode(h.code); setSelectedName(h.name || ''); setQ(''); setHits([]); setOpen(false) }}
                    className="flex w-full items-center justify-between gap-2 rounded-lg px-2.5 py-2 text-left text-sm text-[var(--ink)] hover:bg-[var(--panel-2)]"
                  >
                    <SecName className="min-w-0" code={h.code} name={h.name} kind={h.kind} />
                    {!h.hasData && <span className="tag tag-warn">本地无数据</span>}
                  </button>
                </li>
              ))}
            </ul>
          )}
        </div>
        <div className="ph-quick-row">
          <input className="input mono w-28" type="number" step={100} min={0} value={qty} aria-label="委托股数" title="委托股数（股）" onChange={(e) => setQty(e.target.valueAsNumber || 0)} />
          <input className="input flex-1" placeholder="备注（可空）" aria-label="委托备注" value={note} maxLength={200} onChange={(e) => setNote(e.target.value)} />
        </div>
        <div className="ph-quick-row">
          <button type="button" className="btn btn-primary" disabled={!ready} onClick={() => void submit('buy')}>模拟买入</button>
          <button type="button" className="btn" disabled={!ready} onClick={() => void submit('sell')}>模拟卖出</button>
        </div>
        {feedback && <div className={feedback.ok ? 'rounded-lg border border-[var(--ok)] bg-[var(--panel-2)] px-3 py-2 text-sm text-[var(--ink)]' : 'error'} role={feedback.ok ? 'status' : 'alert'} data-ux-block="order-feedback">
          <strong>{feedback.title}</strong>{feedback.detail && <div className="mt-1 whitespace-pre-line text-xs">{feedback.detail}</div>}
        </div>}
      </div>
    </section>
  )
}
