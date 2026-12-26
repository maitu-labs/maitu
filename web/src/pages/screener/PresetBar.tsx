import { useState } from 'react'
import { useVisibilityPoll } from '../../hooks/useVisibilityPoll'
import { ChevronDown } from 'lucide-react'
import { api, type PresetTrack } from '../../api'
import { pageHref } from '../../navigationModel'
import { multiFactorHref } from '../../multiFactor'
import type { ScreenerFilter } from '../../screenerFilters'
import { TIE } from '../../strategyVerdict'
import { HelpTip } from '../../ui/HelpTip'
import { factorNames, rankPresets } from './presetRanking'

type Props = { active: string; onBenchmark: (message: string) => void; apply: (id: string, patch: Partial<ScreenerFilter>) => void }

export function PresetBar({ active, apply, onBenchmark }: Props) {
  const [records, setRecords] = useState<Record<string, PresetTrack>>()
  const [open, setOpen] = useState<boolean>()
  const { winners, more, empty, refresh } = rankPresets(records ?? {})
  useVisibilityPoll(async ({ active: visible }) => {
    try {
      const data = await api.presetTracks()
      if (!visible()) return
      setRecords(data)
      onBenchmark(Object.values(data).find((r) => r.benchmark)?.benchmark ?? '')
    } catch {
      if (visible()) setRecords((old) => old ?? {})
    }
  }, !records || refresh ? 10_000 : null, { immediate: true })
  const expanded = open ?? (!!records && more.some(({ p }) => p.id === active))
  const entry = ({ p, period, result, label, factors, tip, excess, replay }: typeof winners[number]) => (
    <div key={p.id} data-ux-block="preset" data-preset={p.id} data-on={active === p.id ? '' : undefined} className="screener-preset">
      <button type="button" aria-pressed={active === p.id} className="screener-preset-name" title={tip} onClick={() => apply(p.id, p.patch)}>
        <span>{p.name}</span>
        <span data-ux-block="track-record" data-compact="" className={excess != null && excess < -TIE ? 'text-[var(--warn)]' : 'text-[var(--ink-2)]'}>
          {label} · {result}
        </span>
      </button>
      <div className="flex flex-wrap items-center gap-x-2 text-xs text-[var(--ink-3)]">
        {active === p.id && replay && <a className="font-medium text-[var(--accent)] hover:underline" href={multiFactorHref(replay)}
          title="沿用这次回测的条件、排序、区间和费用，查看逐期名单，也可以保存后跟踪">按原方案复算 →</a>}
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
