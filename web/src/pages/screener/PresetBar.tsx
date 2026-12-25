import { useEffect, useState } from 'react'
import { ChevronDown } from 'lucide-react'
import { api, type PresetTrack } from '../../api'
import { pageHref } from '../../navigationModel'
import type { ScreenerFilter } from '../../screenerFilters'
import { TIE } from '../../strategyVerdict'
import { HelpTip } from '../../ui/HelpTip'
import { factorNames, rankPresets } from './presetRanking'

type Props = { active: string; apply: (id: string, patch: Partial<ScreenerFilter>) => void }

export function PresetBar({ active, apply }: Props) {
  const [records, setRecords] = useState<Record<string, PresetTrack>>()
  const [open, setOpen] = useState<boolean>()
  useEffect(() => {
    let alive = true
    api.presetTracks().then((data) => { if (alive) setRecords(data) }, () => { if (alive) setRecords({}) })
    return () => { alive = false }
  }, [])
  const { winners, more, empty } = rankPresets(records ?? {})
  const expanded = open ?? (!!records && more.some(({ p }) => p.id === active))
  const entry = ({ p, period, result, label, factors, tip, excess }: typeof winners[number]) => (
    <div key={p.id} data-ux-block="preset" data-preset={p.id} data-on={active === p.id ? '' : undefined} className="screener-preset">
      <button type="button" aria-pressed={active === p.id} className="screener-preset-name" title={tip} onClick={() => apply(p.id, p.patch)}>
        <span>{p.name}</span>
        <span data-ux-block="track-record" data-compact="" className={excess != null && excess < -TIE ? 'text-[var(--warn)]' : 'text-[var(--ink-2)]'}>
          {label} · {result}
        </span>
      </button>
      <div className="flex flex-wrap items-center gap-x-2 text-xs text-[var(--ink-3)]">
        <span title={period ? tip : undefined}>{period ? `${period} · 沪深300 全收益（含分红）` : '因子研究'}</span>
        {factors.map((key) => <a key={key} className="text-[var(--accent)] hover:underline" href={pageHref('factors', { factor: key })}
          title="因子研究比较 A 股前后两组各 20% 的收益，区间和对照与方案回测不同">{factorNames[key]} ↗</a>)}
      </div>
    </div>
  )
  return <>
    <div className="screener-presets">
      <span className="screener-presets-label">方案<HelpTip helpKey="preset" label="选股方案" /></span>
      {winners.map(entry)}
      {!winners.length && <span className="text-xs text-[var(--ink-2)]">{!records ? '正在读取回测…' : !Object.keys(records).length ? '回测读取失败，仍可选择方案' : empty}</span>}
      {!!more.length && <button type="button" className="btn btn-ghost text-xs" aria-expanded={expanded} onClick={() => setOpen(!expanded)}>
        更多方案（{more.length}）<ChevronDown size={14} className={expanded ? 'rotate-180' : ''} />
      </button>}
    </div>
    {expanded && <div className="screener-presets screener-more">{more.map(entry)}</div>}
  </>
}
