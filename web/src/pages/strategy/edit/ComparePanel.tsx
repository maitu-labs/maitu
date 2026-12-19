import { useEffect, useMemo, useState } from 'react'
import { Plus, X } from 'lucide-react'
import { api } from '../../../api'
import { strategyApi } from '../../../api/endpoints'
import type { StrategyCompareResp, StrategyIndex, StrategyItem } from '../../../api/types'
import EChart, { type EChartsOption } from '../../../EChart'
import { useChartTheme } from '../../../hooks/useChartTheme'
import { useLatest } from '../../../hooks/useLatest'
import { Modal } from '../../../ui/Modal'
import { Term } from '../../../ui/Term'
import { pctText, SOURCE_LABEL, toneOf } from '../library/libraryModel'
import {
  COMPARE_MAX, COMPARE_STORE_PREFIX, compareCandidates, defaultCompareKeys, pruneCompareKeys, readStoredCompare,
} from './editModel'

const COLOR_VARS = ['--accent', '--t-cold-2', '--t-hot-1', '--dim-2', '--warn', '--ok']

function storedKeys(selfKey: string): string[] | null {
  try { return readStoredCompare(localStorage.getItem(COMPARE_STORE_PREFIX + selfKey)) } catch { return null }
}
function storeKeys(selfKey: string, keys: string[]) {
  try { localStorage.setItem(COMPARE_STORE_PREFIX + selfKey, JSON.stringify(keys)) } catch { /* 本机存不了就只在这一次生效 */ }
}

/**
 * v6-W6（方案 6.2，D3）：编辑页的对比栏。每条线用自己的引擎跑（POST /api/strategies/compare），按共同区间对齐、起点归一，
 * 数字全部来自接口。基准是灰色虚线，不在对比表里占一行；“+ 加对比”只从策略库里选（已隐藏的不出现）；选择记在本机。
 * compare 只认已保存的版本：当前有未保存的改动时写明“未保存的改动不在这里”。
 */
export function ComparePanel({ self, dirty, enabled = true }: { self: StrategyItem; dirty: boolean; enabled?: boolean }) {
  const [items, setItems] = useState<StrategyItem[]>([])
  const [loaded, setLoaded] = useState(false)
  const [keys, setKeys] = useState<string[]>([])
  const [benchmark, setBenchmark] = useState('')
  const [indices, setIndices] = useState<StrategyIndex[]>([])
  const [picking, setPicking] = useState(false)
  const [res, setRes] = useState<StrategyCompareResp | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const chart = useChartTheme()
  const request = useLatest()

  useEffect(() => {
    let alive = true
    strategyApi.list(false).then((r) => {
      if (!alive) return
      setItems(r.items)
      const stored = storedKeys(self.key)
      setKeys(stored ? pruneCompareKeys(stored, r.items, self.key) : defaultCompareKeys(self, r.items))
      setLoaded(true)
    }, (e: Error) => { if (alive) { setError(e.message); setLoaded(true) } })
    api.customStrategies().then((r) => { if (alive) setIndices((r.indices ?? []).filter((x) => !x.code.startsWith('global:'))) }, () => {})
    return () => { alive = false }
  }, [self])

  const setAndStore = (next: string[]) => { setKeys(next); storeKeys(self.key, next) }
  const byKey = useMemo(() => new Map(items.map((it) => [it.key, it])), [items])
  const candidates = useMemo(() => compareCandidates(self, items), [self, items])

  useEffect(() => {
    if (!loaded || !keys.length) { setRes(null); return }
    if (!enabled) return // 等工作台回测回来再算
    const task = request.start()
    setBusy(true)
    setError('')
    strategyApi.compare({ keys: [self.key, ...keys], benchmark: benchmark || undefined }, task.signal).then(
      (r) => { if (task.current()) setRes(r) },
      (e: Error) => { if (task.current()) setError(e.message) },
    ).finally(() => { if (task.current()) setBusy(false) })
    return () => request.cancel()
  }, [loaded, keys, benchmark, self.key, request, enabled])

  // 基准的名字取接口给的那条线的名字（如“沪深300 买入持有”“标的池等权买入持有”），没有时退回接口的说明。
  const benchName = res?.benchmark?.name || res?.benchmarkLabel || ''
  const option = useMemo<EChartsOption | null>(() => {
    if (!res || res.dates.length < 2) return null
    const series = res.series.filter((s) => !s.error && s.equity.length === res.dates.length)
    return {
      animation: false,
      tooltip: { trigger: 'axis', valueFormatter: (v: unknown) => (typeof v === 'number' ? v.toFixed(3) : String(v ?? '')) },
      legend: { type: 'scroll', top: 0, left: 0, textStyle: { color: chart.ink2, fontSize: 12 } },
      grid: { left: 48, right: 16, top: 30, bottom: 28 },
      xAxis: { type: 'category', data: res.dates, boundaryGap: false, axisLabel: { color: chart.ink3, fontSize: 11 }, axisLine: { lineStyle: { color: chart.line } } },
      yAxis: { type: 'value', scale: true, splitLine: { lineStyle: { color: chart.grid, type: 'dashed' } }, axisLabel: { color: chart.ink3, fontSize: 11 } },
      series: [
        ...series.map((s, i) => {
          const color = chart.css(COLOR_VARS[i % COLOR_VARS.length])
          return { name: s.name, type: 'line' as const, data: s.equity, showSymbol: false, lineStyle: { width: i === 0 ? 2.2 : 1.5, color }, itemStyle: { color } }
        }),
        ...(res.benchmark && res.benchmark.equity.length === res.dates.length
          ? [{ name: `基准：${benchName}`, type: 'line' as const, data: res.benchmark.equity, showSymbol: false, lineStyle: { width: 1.2, color: chart.ink3, type: 'dashed' as const }, itemStyle: { color: chart.ink3 } }]
          : []),
      ],
    }
  }, [res, chart, benchName])

  return (
    <section className="panel strat-compare" aria-label="对比">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="strat-compare-bar" data-ux-block="compare-bar">
          <strong className="text-sm">对比</strong>
          {keys.map((key, i) => (
            <span key={key} className="strat-compare-chip">
              <span className="strat-compare-dot" style={{ background: `var(${COLOR_VARS[(i + 1) % COLOR_VARS.length]})` }} aria-hidden />
              {byKey.get(key)?.name ?? key}
              <button type="button" aria-label={`不再对比：${byKey.get(key)?.name ?? key}`} title="从对比里去掉（不想再看到它，去策略库隐藏）"
                onClick={() => setAndStore(keys.filter((k) => k !== key))}><X className="h-3 w-3" /></button>
            </span>
          ))}
          {keys.length < COMPARE_MAX - 1 && (
            <button type="button" className="btn btn-ghost h-7 px-2 text-xs" data-compare-add onClick={() => setPicking(true)} disabled={!loaded}>
              <Plus className="h-3.5 w-3.5" />加对比
            </button>
          )}
        </div>
        <label className="strat-compare-bench">
          基准
          <select value={benchmark} onChange={(e) => setBenchmark(e.target.value)} aria-label="对比的基准">
            <option value="">{self.target?.name ? `${self.target.name} 买入持有` : '策略标的买入持有'}</option>
            {indices.map((x) => <option key={x.code} value={x.code}>{x.name}</option>)}
          </select>
        </label>
      </div>
      {!keys.length && loaded && <p className="m-0 text-xs text-[var(--ink-3)]">点“加对比”从策略库里选几条和它放在一张图上比。</p>}
      {dirty && keys.length > 0 && <p className="strat-edit-note">对比按已保存的版本算，未保存的改动不在这里。</p>}
      {error && <p className="error m-0" role="alert">{error}</p>}
      {busy && <p className="m-0 text-xs text-[var(--ink-3)]" aria-live="polite">正在用各自的引擎回测并对齐…</p>}
      {res && keys.length > 0 && (
        <>
          {option && <EChart option={option} height={260} />}
          <div className="table-scroll">
            <table className="table static">
              <thead>
                <tr>
                  <th rowSpan={2}>策略</th>
                  <th colSpan={3} className="text-center">回测（{res.from} – {res.to}，起点对齐）</th>
                </tr>
                <tr>
                  <th className="num"><Term k="cagr">年化</Term></th>
                  <th className="num"><Term k="maxDD">最大回撤</Term></th>
                  <th className="num">相对基准年化</th>
                </tr>
              </thead>
              <tbody>
                {res.series.map((s) => (
                  <tr key={s.key ?? s.name}>
                    <th scope="row" className="font-medium">
                      {s.name}
                      {s.key && byKey.get(s.key) && <span className="ml-1.5 text-xs text-[var(--ink-3)]">{byKey.get(s.key)!.kindLabel} · {SOURCE_LABEL[byKey.get(s.key)!.source]}</span>}
                    </th>
                    {s.error
                      ? <td colSpan={3} className="text-xs text-[var(--warn)]">{s.error}</td>
                      : <>
                        <td className={`num mono ${toneOf(s.cagr)}`} data-evidence="backtest">{pctText(s.cagr) || '算不出'}</td>
                        <td className="num mono down" data-evidence="backtest">{pctText(s.maxDD) || '算不出'}</td>
                        <td className={`num mono ${toneOf(s.excess)}`} data-evidence="backtest">{pctText(s.excess) || '—'}</td>
                      </>}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          <p className="m-0 text-xs text-[var(--ink-3)]">基准：{benchName}（灰色虚线）{res.note ? ` · ${res.note}` : ''}</p>
        </>
      )}
      {picking && (
        <Modal title="加一条策略来对比" onClose={() => setPicking(false)} size="md">
          {candidates.length === 0
            ? <p className="m-0 text-sm text-[var(--ink-2)]">策略库里没有别的可选策略。</p>
            : (
              <ul className="strat-pick" role="listbox" aria-label="可对比的策略">
                {candidates.map((it) => {
                  const on = keys.includes(it.key)
                  return (
                    <li key={it.key}>
                      <button type="button" role="option" aria-selected={on} disabled={on}
                        onClick={() => { setAndStore([...keys, it.key].slice(0, COMPARE_MAX - 1)); setPicking(false) }}>
                        <span>{it.name}</span>
                        <span className="text-xs text-[var(--ink-3)]">{it.kindLabel} · {SOURCE_LABEL[it.source]}{it.target?.name ? ` · ${it.target.name}` : ''}</span>
                      </button>
                    </li>
                  )
                })}
              </ul>
            )}
        </Modal>
      )}
    </section>
  )
}
