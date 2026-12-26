import { fmtNumber, signedPct } from '../../fmt'
import { useEffect, useState } from 'react'
import { api, type SimJournalGroup, type SimJournalStats, type SimOrder } from '../../api'
import EChart from '../../EChart'
import { cssVar } from '../../cssVar'
import { useTheme } from '../../theme'
import { ErrorState } from '../../ui/StateViews'

const quickTags = ['按计划执行', '信号触发', '追高', '恐慌止损', '过早止盈']
const splitTags = (value: string) => [...new Set(value.split(/[,，]/).map(tag => tag.trim()).filter(Boolean))]
const amount = (value: number) => value.toLocaleString('zh-CN', { minimumFractionDigits: 2, maximumFractionDigits: 2 })

export function SimReview({ accountId, order, onClose, onSaved }: { accountId: number; order: SimOrder; onClose: () => void; onSaved: () => void }) {
  const [tags, setTags] = useState(order.reviewTags?.replaceAll(',', '，') ?? '')
  const [note, setNote] = useState(order.reviewNote ?? '')
  const [error, setError] = useState('')
  const [saving, setSaving] = useState(false)
  const selected = splitTags(tags)
  const save = async () => {
    setSaving(true)
    setError('')
    try {
      await api.updateSimReview(accountId, order.id, { tags: selected, note })
      onSaved()
      onClose()
    } catch (err) {
      setError((err as Error).message)
      setSaving(false)
    }
  }

  return <div className="grid gap-2 min-w-56 max-w-80">
    <div className="flex flex-wrap gap-1">
      {quickTags.map(tag => <button key={tag} type="button" className={`btn ${selected.includes(tag) ? 'btn-primary' : 'btn-ghost'}`}
        disabled={saving} aria-pressed={selected.includes(tag)} onClick={() => setTags((selected.includes(tag) ? selected.filter(item => item !== tag) : [...selected, tag]).join('，'))}>{tag}</button>)}
    </div>
    <label className="field"><span>复盘标签（逗号分隔，最多 8 个）</span><input value={tags} disabled={saving} onChange={e => setTags(e.target.value)} /></label>
    <label className="field"><span>复盘心得</span><textarea rows={3} value={note} disabled={saving} onChange={e => setNote(e.target.value)} /></label>
    {error && <ErrorState error={error} />}
    <div className="actions"><button className="btn btn-primary" disabled={saving} onClick={save}>保存</button><button className="btn btn-ghost" disabled={saving} onClick={onClose}>取消</button></div>
  </div>
}

export function SimJournalPanel({ accountId, orders }: { accountId: number; orders: SimOrder[] }) {
  const [data, setData] = useState<SimJournalStats>()
  const [error, setError] = useState('')
  useTheme()
  useEffect(() => {
    if (!orders.some(o => o.status === 'filled')) {
      setData(undefined)
      setError('')
      return
    }
    let active = true
    api.simJournal(accountId).then(result => {
      if (active) { setData(result); setError('') }
    }, (err: Error) => { if (active) setError(err.message) })
    return () => { active = false }
  }, [accountId, orders])

  // v6 W5（方案 6.5）：“复盘”分段里行为统计只在有卖出成交后出现；没有卖出时整块不画（不留空卡片）。
  if (error) return <section className="panel" aria-label="行为复盘统计" data-ux-block="review-journal"><div className="panel-head"><strong>行为复盘统计</strong></div><ErrorState error={error} /></section>
  if (!data || !hasSales(data)) return null
  return <section className="panel" aria-label="行为复盘统计" data-ux-block="review-journal">
    <div className="panel-head"><strong>行为复盘统计</strong><span className="muted small">盈亏以卖出成交的已实现净额计算</span></div>
    <div className="grid gap-4 px-4 pb-4">
      <div><h3>复盘标签</h3>{data.tags.length ? <JournalTable rows={data.tags} label="标签" /> : <div className="muted">在成交行添加复盘标签后查看统计。</div>}</div>
      <div><h3>持有交易日</h3><JournalTable rows={data.holds} label="交易日" /></div>
      {data.months.length > 0 && <div><h3>月度已实现盈亏（元）</h3><EChart height={210} option={{
        grid: { left: 16, right: 16, top: 12, bottom: 12, containLabel: true },
        tooltip: { trigger: 'axis' }, xAxis: { type: 'category', data: data.months.map(row => row.label) }, yAxis: { type: 'value' },
        series: [{ name: '已实现盈亏', type: 'bar', barMaxWidth: 38, data: data.months.map(row => ({ value: +fmtNumber(row.pnl,2), itemStyle: { color: cssVar(row.pnl >= 0 ? '--cn-up' : '--cn-down') } })) }],
      }} /></div>}
    </div>
  </section>
}

function JournalTable({ rows, label }: { rows: SimJournalGroup[]; label: string }) {
  return <div className="overflow-x-auto"><table className="table static">
    <thead><tr><th>{label}</th><th className="num">成交</th><th className="num">卖出样本</th><th className="num">盈亏</th><th className="num">平均盈亏</th><th className="num">胜率</th></tr></thead>
    <tbody>{rows.map(row => <tr key={row.label}><td>{row.label}</td><td className="num">{row.fills}</td><td className="num">{row.sales}</td>
      <td className="num">{row.sales ? amount(row.pnl) : '—'}</td><td className="num">{row.avgPnl == null ? '—' : amount(row.avgPnl)}</td>
      <td className="num">{signedPct(row.winRate)}</td></tr>)}</tbody>
  </table></div>
}

// 复盘统计按卖出的已实现盈亏计算：一笔卖出都没有时，各分组全是 0，不画空表。
function hasSales(data: SimJournalStats): boolean {
  return [...data.tags, ...data.holds, ...data.months].some((row) => row.sales > 0)
}
