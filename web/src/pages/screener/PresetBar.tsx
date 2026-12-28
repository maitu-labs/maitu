import { useState } from 'react'
import { useVisibilityPoll } from '../../hooks/useVisibilityPoll'
import { ChevronDown, Info } from 'lucide-react'
import { api, type PresetTrack, type ScreenerResp } from '../../api'
import { pageHref } from '../../navigationModel'
import { multiFactorHref } from '../../multiFactor'
import type { ScreenerFilter } from '../../screenerFilters'
import { TIE } from '../../strategyVerdict'
import { HoverTip } from '../../ui/Term'
import { HelpTip } from '../../ui/HelpTip'
import { factorNames, presetVersion, rankPresets } from './presetRanking'

type Props = { result: ScreenerResp | null; active: string; apply: (id: string, patch: Partial<ScreenerFilter>) => void }

export function PresetBar({ result, active, apply }: Props) {
  // 用上一次列表响应的版本，切换条件时不重拉。同日补数也要立刻撤掉旧卡片的复算入口。
  const version = presetVersion(result)
  const [snapshot, setSnapshot] = useState<{ version: string; records: Record<string, PresetTrack>; historyPolls: number }>()
  const records = snapshot?.version === version ? snapshot.records : undefined
  const [open, setOpen] = useState<boolean>()
  const { winners, more, empty, interval } = rankPresets(records ?? {}, new Date(), snapshot?.historyPolls)
  const historyPolls = records && interval === 30_000 ? (snapshot?.historyPolls ?? 0) + 1 : 0
  useVisibilityPoll(async ({ active: visible }) => {
    try {
      const data = await api.presetTracks()
      if (!visible()) return
      setSnapshot({ version, records: data, historyPolls })
    } catch {
      if (visible()) setSnapshot({ version, records: records ?? {}, historyPolls })
    }
  }, records ? interval : 10_000, { immediate: !records, key: version })
  const expanded = open ?? (!!records && more.some(({ p }) => p.id === active))
  const entry = ({ p, period, result, label, factors, tip, detail, excess, replay, history, update }: typeof winners[number]) => (
    <div key={p.id} data-ux-block="preset" data-preset={p.id} data-on={active === p.id ? '' : undefined} className="screener-preset">
      <div className="flex items-center gap-1">
        <button type="button" aria-pressed={active === p.id} className="screener-preset-name" onClick={() => apply(p.id, p.patch)}>
          <span>{p.name}</span>
        </button>
        <HoverTip tip={<span className="whitespace-pre-line">{tip}</span>} className="inline-flex p-1 text-[var(--ink-3)]">
          <Info size={14} role="img" aria-label={`${p.name}回测口径`} />
        </HoverTip>
      </div>
      <div data-ux-block="track-record" data-compact="" className="screener-preset-detail text-[var(--ink-2)]">
        {detail ? <details>
          <summary className={excess != null && excess < -TIE ? 'text-[var(--warn)]' : undefined}>{label} · {result}</summary>
          <div className="mt-1 whitespace-pre-line">{detail}</div>
        </details> : <span>{label} · {result}</span>}
      </div>
      {history && <HoverTip tip={<span className="whitespace-pre-line">{history.tip}</span>} className="cursor-help text-xs text-[var(--ink-2)]">
        {history.line}
      </HoverTip>}
      <div className="flex flex-wrap items-center gap-x-2 text-xs text-[var(--ink-3)]">
        {update && <span className="whitespace-nowrap">{update}</span>}
        {active === p.id && replay && <a className="font-medium text-[var(--accent)] hover:underline" href={multiFactorHref(replay)}
          title="沿用这次回测的条件、排序、区间和费用，查看逐期名单，也可以保存后跟踪">按原方案复算 →</a>}
        <span className="screener-preset-period">{period ? `${period} · 沪深300 全收益（含分红）` : '因子研究'}</span>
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
