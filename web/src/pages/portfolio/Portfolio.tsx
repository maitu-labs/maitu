import { useJobFinishedTransition, useSharedJob } from '../../hooks/jobStatus'
import { fmtNumber, dir, pct, SECURITY_KIND_TEXT, signedPct } from '../../fmt'
import { escapeHtml } from '../../ui/escapeHtml'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { api, ApiError, type IndustryAttribution, type PortfolioAnalysis, type PortfolioData, type PortfolioItem, type SecurityHit } from '../../api'
import EChart, { type EChartsOption } from '../../EChart'
import { useChartTheme } from '../../hooks/useChartTheme'
import { NotesBox } from '../../NotesBox'
import { useConfirm, useToast } from '../../ui/Feedback'
import PortfolioAdvanced, { METHOD_NAMES } from './PortfolioAdvanced'
import ResearchReportActions from '../../ResearchReport'
import { portfolioReport } from '../../researchReports'
import { benchmarkGapNote, contributionNote, portfolioBenchmark } from './portfolioView'
import HoldingsNews from './HoldingsNews'
import { benchmarkSourceLabel, industrySourceLabel } from '../../tdxView'
import { AIDiagnosePortfolioButton } from '../../ui/AIWorkflowButtons'
import { EmptyState, ErrorState } from '../../ui/StateViews'
import { Panel } from '../../ui/Panel'
import { HelpTip } from '../../ui/HelpTip'
import { KpiStrip } from '../../ui/KpiStrip'
import { replaceHashQuery } from '../../hashRoute'
import { SecName } from '../../ui/SecName'
import { isPageHash } from '../../navigationModel'
import { PageHeader } from '../../ui/PageHeader'
import { PortfolioSegment } from './PortfolioSegment'

const KIND_TEXT = SECURITY_KIND_TEXT

const blank = (): PortfolioData => ({ id: 0, name: '', note: '', start: '', items: [], updatedAt: '' })

function readSelectedPortfolio() {
  const id = Number(new URLSearchParams(location.hash.split('?')[1]).get('id'))
  return Number.isSafeInteger(id) && id > 0 ? id : 0
}

export default function Portfolio() {
  const [list, setList] = useState<PortfolioData[]>([])
  // 首次列表返回前不显示“还没有组合”的空状态，避免加载中闪现。
  const [loaded, setLoaded] = useState(false)
  const [selected, setSelected] = useState(readSelectedPortfolio)
  const [draft, setDraft] = useState<PortfolioData | null>(null)
  const [analysis, setAnalysis] = useState<PortfolioAnalysis | null>(null)
  const [trial, setTrial] = useState<{ id: number; label: string; weights: Record<string, number> } | null>(null)
  const analysisRequest = useRef(0)
  const [rebalance, setRebalance] = useState<'none' | 'monthly' | 'quarterly' | 'yearly' | 'threshold'>('none')
  const [dca, setDca] = useState(0)
  const [costBps, setCostBps] = useState(0)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const confirm = useConfirm()
  const toast = useToast()

  const load = useCallback(() => api.portfolios().then((l) => {
    setList(l)
    setLoaded(true)
    setSelected((cur) => (l.some((p) => p.id === cur) ? cur : l[0]?.id ?? 0))
  }, (e) => setError(e.message)), [])
  useEffect(() => { load() }, [load])
  // WP-8 U9：选中的组合写回 #/portfolio?id=…，刷新后仍停在该组合；站内跳到另一个 id 时跟随切换。
  useEffect(() => { if (selected > 0) replaceHashQuery('portfolio', { id: String(selected) }) }, [selected])
  useEffect(() => {
    const onHash = () => {
      if (!isPageHash(location.hash, 'portfolio')) return
      const id = readSelectedPortfolio()
      // 导航重新点进 #/portfolio 时没有 id：把当前选中的组合写回去，刷新后不丢。
      if (id > 0) setSelected(id)
      else if (selected > 0) replaceHashQuery('portfolio', { id: String(selected) })
    }
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [selected])

  const analyze = useCallback((id: number, rb = rebalance, monthly = dca, cost = costBps) => {
    const request = ++analysisRequest.current
    if (!id) return
    setBusy(true)
    setError('')
    const pending = trial?.id === id ? api.tryPortfolioWeights(id, trial.weights, rb, monthly, cost) : api.analyzePortfolio(id, rb, monthly, cost)
    pending.then((value) => {
      if (request === analysisRequest.current) setAnalysis(value)
    }, (e: Error) => {
      if (request === analysisRequest.current) { setAnalysis(null); setError(e.message) }
    }).finally(() => { if (request === analysisRequest.current) setBusy(false) })
  }, [rebalance, dca, costBps, trial])
  useEffect(() => { setAnalysis(null); analyze(selected, rebalance, dca, costBps) }, [selected, rebalance, dca, costBps, analyze])

  const current = list.find((p) => p.id === selected)

  const save = async () => {
    if (!draft) return
    setError('')
    try {
      const saved = await api.savePortfolio(draft)
      setDraft(null)
      await load()
      setSelected(saved.id)
      analyze(saved.id)
    } catch (e) {
      setError(e instanceof ApiError ? e.message : String(e))
    }
  }
  const remove = async () => {
    if (!current) return
    const ok = await confirm({
      title: '删除组合',
      message: `确认删除组合「${current.name}」？`,
      confirmText: '删除',
      danger: true,
    })
    if (!ok) return
    try {
      await api.deletePortfolio(current.id)
      toast.success(`已删除组合「${current.name}」`)
      setAnalysis(null)
      await load()
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    }
  }

  return (
    <div className="page">
      {/* v5 W10（方案 5.1、D4）：目标组合是持仓页的一个分段；口径说明进标题旁 ⓘ。 */}
      <PageHeader title="目标组合" page="portfolio" badge={loaded && <PortfolioSegment current="portfolio" portfolios={list.length} />}
        actions={<button className="btn btn-primary" onClick={() => setDraft(blank())} disabled={!!draft}>新建组合</button>} />
      {error && <ErrorState error={error} />}

      {/* 还没有组合时右侧已有带“新建组合”的空状态，左侧列表不再重复一块“还没有组合” */}
      <div className={list.length > 0 || draft ? 'pf-layout' : 'grid'}>
        {(list.length > 0 || draft) && <aside className="panel pf-list">
          {list.length === 0 && <p className="muted m-0 px-3 py-2 text-xs">新组合保存后出现在这里。</p>}
          {list.map((p) => (
            <button key={p.id} className={`pf-item ${p.id === selected ? 'on' : ''}`} onClick={() => { setDraft(null); setSelected(p.id) }}>
              <strong>{p.name}</strong>
              <span className="muted small">{p.items.length} 个持仓{p.start && ` · ${p.start} 起`}</span>
            </button>
          ))}
        </aside>}

        <div className="pf-main">
          {draft ? (
            <Editor draft={draft} setDraft={setDraft} onSave={save} onCancel={() => setDraft(null)} />
          ) : current ? (
            <>
              <section className="panel" data-ux-block="plan-settings">
                <div className="panel-head">
                  <strong>{current.name}</strong>
                  <HelpTip helpKey="plan-settings" label="组合设置" />
                  <span className="muted">{current.note}</span>
                  <span style={{ flex: 1 }} />
                  <label className="flex items-center gap-1.5 text-xs text-[var(--ink-2)]">
                    <span>再平衡</span>
                    <select
                      className="h-8 rounded-lg border border-[var(--line-strong)] bg-[var(--bg-subtle)] px-2 text-xs text-[var(--ink)]"
                      value={rebalance}
                      onChange={(e) => setRebalance(e.target.value as typeof rebalance)}
                    >
                      <option value="none">不平衡（买入持有）</option>
                      <option value="monthly">按月再平衡</option>
                      <option value="quarterly">按季再平衡</option>
                      <option value="yearly">按年再平衡</option>
                      <option value="threshold">阈值再平衡（偏离≥5%）</option>
                    </select>
                  </label>
                  <label className="flex items-center gap-1.5 text-xs text-[var(--ink-2)]" title="再平衡时按买卖双边成交额收取的佣金与滑点，买入持有不收取">
                    <span>交易成本</span>
                    <input
                      type="number"
                      min={0}
                      max={200}
                      step={1}
                      placeholder="0"
                      aria-label="再平衡交易成本（基点）"
                      className="mono h-8 w-16 rounded-lg border border-[var(--line-strong)] bg-[var(--bg-subtle)] px-2 text-xs text-[var(--ink)]"
                      value={costBps || ''}
                      onChange={(e) => setCostBps(Math.min(200, Math.max(0, e.target.valueAsNumber || 0)))}
                    />
                    <span>bp</span>
                  </label>
                  <label className="flex items-center gap-1.5 text-xs text-[var(--ink-2)]">
                    <span>月定投</span>
                    <input
                      type="number"
                      min={0}
                      step={500}
                      placeholder="0"
                      className="mono h-8 w-24 rounded-lg border border-[var(--line-strong)] bg-[var(--bg-subtle)] px-2 text-xs text-[var(--ink)]"
                      value={dca || ''}
                      onChange={(e) => setDca(Math.max(0, e.target.valueAsNumber || 0))}
                    />
                  </label>
                  <AIDiagnosePortfolioButton portfolioId={current.id} className="btn-ghost" />
                  <button className="btn btn-ghost" onClick={() => { setTrial(null); setDraft(structuredClone(current)) }}>编辑</button>
                  <button className="btn btn-ghost" onClick={remove}>删除</button>
                </div>
              </section>
              {trial?.id === current.id && <div className="notice flex flex-wrap items-center justify-between gap-2" role="status">
                <span>{trial.label}权重试算</span><button type="button" className="btn btn-ghost" onClick={() => setTrial(null)}>恢复组合权重</button>
              </div>}
              {busy && <div className="panel empty">计算中…</div>}
              {analysis && <Analysis a={analysis} trialName={trial?.id === current.id ? trial.label : undefined} />}
              <PortfolioAdvanced key={current.id} id={current.id} onTrial={solution => setTrial({ id: current.id, label: METHOD_NAMES[solution.method], weights: solution.weights })} />
              <IndustryAttributionPanel id={current.id} />
              <HoldingsNews codes={current.items.filter((it) => it.kind !== 'ofund').map((it) => it.code)} names={Object.fromEntries(current.items.map((it) => [it.code, it.name ?? '']))} />
              <NotesBox target={`portfolio:${current.id}`} label={current.name} />
            </>
          ) : loaded && list.length === 0 ? (
            <EmptyState
              className="panel"
              title="还没有组合"
              hint="新建一个组合，填入股票、ETF 或场外基金及目标权重，即可用本地数据分析收益、回撤、贡献与相关性。"
              action={{ label: '新建组合', onClick: () => setDraft(blank()) }}
            />
          ) : null}
        </div>
      </div>
    </div>
  )
}

function IndustryAttributionPanel({ id }: { id: number }) {
  const [data, setData] = useState<IndustryAttribution>()
  const [error, setError] = useState('')
  const load = useCallback(() => {
    setError('')
    api.industryAttribution(id).then(setData, (e: Error) => setError(e.message))
  }, [id])
  useEffect(() => { load() }, [load])
  // T1：行业来源按 holdings[].industrySource（同类别取首个持仓）；基准收益来源按 items[].benchmarkReturnSource。
  const sourceByCategory: Record<string, string> = {}
  for (const h of data?.holdings ?? []) {
    if (h.industry && !(h.industry in sourceByCategory)) sourceByCategory[h.industry] = h.industrySource
  }
  return (
    <Panel
      title="行业 Brinson 归因"
      subtitle={`${data?.benchmarkLabel ?? '行业 ETF 等权基准'} · 近 20 日 · 配置 + 选股 + 交互`}
      asOf={data?.asOf}
      loading={!data}
      loadingLabel="正在计算行业归因…"
      error={error}
      onRetry={load}
    >
      {data && <>
      {data.warning && <p className="m-0 border-b border-[var(--line)] px-4 py-3 text-xs text-[var(--ink-2)]" role="status">{data.warning}</p>}
      <div className="table-scroll">
        <table className="table static">
          <thead><tr><th>行业</th><th>行业来源</th><th className="num">组合权重</th><th className="num">基准权重</th><th>基准收益来源</th><th className="num">配置效应</th><th className="num">选股效应</th><th className="num">交互效应</th><th className="num">主动贡献</th></tr></thead>
          <tbody>
            {data.items.map((item) => (
              <tr key={item.category}>
                <th>{item.category}</th>
                <td className="whitespace-nowrap">{industrySourceLabel(sourceByCategory[item.category])}</td>
                <td className="num mono">{fmtNumber(item.portfolioWeight * 100, 1)}%</td>
                <td className="num mono">{fmtNumber(item.benchmarkWeight * 100, 1)}%</td>
                <td className="whitespace-nowrap">{benchmarkSourceLabel(item.benchmarkReturnSource)}</td>
                <td className="num mono">{signedPct(item.allocationEffect, 2)}</td>
                <td className="num mono">{signedPct(item.selectionEffect, 2)}</td>
                <td className="num mono">{signedPct(item.interactionEffect, 2)}</td>
                <td className={`num mono ${dir(item.activeContribution)}`}>{signedPct(item.activeContribution, 2)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      </>}
    </Panel>
  )
}

function Editor({ draft, setDraft, onSave, onCancel }: { draft: PortfolioData; setDraft: (p: PortfolioData) => void; onSave: () => void; onCancel: () => void }) {
  const [q, setQ] = useState('')
  const [hits, setHits] = useState<SecurityHit[]>([])
  const [names, setNames] = useState(-1)
  // v4 P18（复评 P2-6）：任务状态读共享缓存（外壳经推送更新）。
  const [job, setJob, rawJob] = useSharedJob()

  useEffect(() => {
    if (!q.trim()) { setHits([]); return }
    const t = setTimeout(() => api.searchSecurities(q).then((r) => { setHits(r.items); setNames(r.names) }, () => {}), 250)
    return () => clearTimeout(t)
  }, [q])
  useEffect(() => { api.searchSecurities('0').then((r) => setNames(r.names), () => {}) }, [])
  useJobFinishedTransition(rawJob, () => { api.searchSecurities('0').then((r) => setNames(r.names), () => {}) })

  const total = draft.items.reduce((s, it) => s + (it.weight || 0), 0)
  const add = (h: SecurityHit) => {
    if (draft.items.some((it) => it.kind === h.kind && it.code === h.code)) return
    setDraft({ ...draft, items: [...draft.items, { kind: h.kind, code: h.code, name: h.name, weight: 1 }] })
    setQ('')
    setHits([])
  }
  const setItem = (i: number, patch: Partial<PortfolioItem>) =>
    setDraft({ ...draft, items: draft.items.map((it, k) => (k === i ? { ...it, ...patch } : it)) })

  return (
    <section className="panel pf-editor">
      <div className="panel-head"><strong>{draft.id ? '编辑组合' : '新建组合'}</strong><span className="muted">权重填任意正数，按占比归一化</span></div>
      <div className="form-grid">
        <label className="field"><span>名称</span><input value={draft.name} maxLength={40} onChange={(e) => setDraft({ ...draft, name: e.target.value })} /></label>
        <label className="field"><span>起始日（可空）</span><input type="date" value={draft.start} onChange={(e) => setDraft({ ...draft, start: e.target.value })} /><small className="muted">空为所有持仓都有数据的最早日</small></label>
        <label className="field span-2"><span>备注</span><input value={draft.note} maxLength={500} onChange={(e) => setDraft({ ...draft, note: e.target.value })} /></label>
      </div>
      {names === 0 && (
        <div className="notice">
          还没有股票 / 场内基金名称，只能按代码搜索。
          <button className="btn btn-ghost" disabled={job?.state === 'running'} onClick={() => api.startNames().then(setJob, () => {})}>
            {job?.state === 'running' ? '下载中…' : '下载证券名称'}
          </button>
        </div>
      )}
      <div className="fund-search">
        <input placeholder="输入代码或名称搜索股票、场内基金、场外基金" value={q} onChange={(e) => setQ(e.target.value)} />
        {hits.length > 0 && (
          <ul className="fund-hits">
            {hits.map((h) => (
              <li key={h.kind + h.code}>
                <SecName code={h.code} name={h.name} kind={h.kind} />
                <span className="tag tag-muted">{KIND_TEXT[h.kind]}</span>
                {h.type && <span className="muted small">{h.type}</span>}
                {!h.hasData && <span className="tag tag-warn">本地无数据</span>}
                {h.delisted && <span className="tag tag-muted">已退市</span>}
                <button className="btn btn-ghost" onClick={() => add(h)}>添加</button>
              </li>
            ))}
          </ul>
        )}
      </div>
      {draft.items.length > 0 && (
        <div className="table-scroll"><table className="table static">
          <thead><tr><th>证券</th><th>类别</th><th className="num">权重</th><th className="num">占比</th><th /></tr></thead>
          <tbody>
            {draft.items.map((it, i) => (
              <tr key={it.kind + it.code}>
                <td><SecName code={it.code} name={it.name} kind={it.kind} /></td>
                <td className="muted">{KIND_TEXT[it.kind]}</td>
                <td className="num"><input className="pf-weight" type="number" min={0} step="any" value={it.weight} onChange={(e) => setItem(i, { weight: e.target.valueAsNumber || 0 })} /></td>
                <td className="num mono">{total > 0 ? `${fmtNumber((it.weight / total) * 100,1)}%` : '—'}</td>
                <td className="num"><button className="btn btn-ghost" onClick={() => setDraft({ ...draft, items: draft.items.filter((_, k) => k !== i) })}>移除</button></td>
              </tr>
            ))}
          </tbody>
        </table></div>
      )}
      <div className="form-foot" style={{ padding: '0 16px 16px' }}>
        <span className="muted small">场外基金会自动加入“基金”页的自选，每日同步净值；新加入的需先同步一次净值才有数据。</span>
        <span style={{ flex: 1 }} />
        <button className="btn" onClick={onCancel}>取消</button>
        <button className="btn btn-primary" disabled={!draft.name.trim() || draft.items.length === 0} onClick={onSave}>保存并分析</button>
      </div>
    </section>
  )
}

function Analysis({ a, trialName }: { a: PortfolioAnalysis; trialName?: string }) {
  const r = a.result
  const chartTheme = useChartTheme()
  const labels = useMemo(() => Object.fromEntries(r.assets.map((x) => [x.key, x.label])), [r.assets])
  const navOption = useMemo<EChartsOption | null>(() => {
    if (!r.dates.length) return null
    const ink = chartTheme.css('--ink-2'), inkMain = chartTheme.css('--ink'), line = chartTheme.css('--chart-grid') || chartTheme.css('--line'), accent = chartTheme.css('--accent'), bad = chartTheme.css('--bad')
    return {
      animation: false,
      tooltip: {
        trigger: 'axis',
        backgroundColor: chartTheme.css('--tooltip-bg') || chartTheme.css('--panel'),
        borderColor: chartTheme.css('--tooltip-border') || chartTheme.css('--line-strong'),
        borderWidth: 1,
        textStyle: { color: inkMain, fontSize: 12 },
        valueFormatter: (v: unknown) => (typeof v === 'number' ? fmtNumber(v,4) : String(v)),
      },
      legend: { top: 0, left: 0, textStyle: { color: ink, fontSize: 12 }, itemWidth: 14, itemHeight: 3 },
      axisPointer: { link: [{ xAxisIndex: 'all' }] },
      grid: [{ left: 54, right: 24, top: 34, height: '58%' }, { left: 54, right: 24, top: '74%', bottom: 48 }],
      xAxis: [
        { type: 'category', data: r.dates, boundaryGap: false, axisLine: { lineStyle: { color: line } }, axisLabel: { show: false }, axisTick: { show: false } },
        { type: 'category', gridIndex: 1, data: r.dates, boundaryGap: false, axisLine: { lineStyle: { color: line } }, axisTick: { show: false }, axisLabel: { color: ink, fontSize: 11 } },
      ],
      yAxis: [
        { type: 'value', scale: true, splitLine: { lineStyle: { color: line, type: 'dashed' } }, axisLabel: { color: ink, fontSize: 11 } },
        { type: 'value', gridIndex: 1, max: 0, splitLine: { lineStyle: { color: line, type: 'dashed' } }, axisLabel: { color: ink, fontSize: 11, formatter: (v: number) => `${Math.round(v * 100)}%` } },
      ],
      dataZoom: [{ type: 'inside', xAxisIndex: [0, 1] }, { type: 'slider', xAxisIndex: [0, 1], height: 18, bottom: 8, borderColor: chartTheme.css('--line'), textStyle: { color: ink } }],
      series: [
        { name: '组合净值', type: 'line', data: r.nav, showSymbol: false, lineStyle: { width: 2, color: accent }, itemStyle: { color: accent } },
        ...(r.benchNav.length ? [{ name: portfolioBenchmark, type: 'line' as const, data: r.benchNav, showSymbol: false, lineStyle: { width: 1.3, color: ink }, itemStyle: { color: ink } }] : []),
        { name: '回撤', type: 'line', xAxisIndex: 1, yAxisIndex: 1, data: r.drawdown, showSymbol: false, lineStyle: { width: 1.2, color: bad }, itemStyle: { color: bad }, areaStyle: { color: bad, opacity: 0.16 } },
      ],
    }
  }, [r, chartTheme])
  const corrOption = useMemo<EChartsOption | null>(() => {
    if (r.corrKeys.length < 2) return null
    const ink = chartTheme.css('--ink-2'), inkMain = chartTheme.css('--ink')
    const names = r.corrKeys.map((k) => labels[k] || k)
    const data: [number, number, number | null][] = []
    r.corr.forEach((row, i) => row.forEach((v, j) => data.push([j, i, v === null ? null : Math.round(v * 100) / 100])))
    return {
      animation: false,
      tooltip: {
        backgroundColor: chartTheme.css('--tooltip-bg') || chartTheme.css('--panel'),
        borderColor: chartTheme.css('--tooltip-border') || chartTheme.css('--line-strong'),
        borderWidth: 1,
        textStyle: { color: inkMain, fontSize: 12 },
        formatter: (p: unknown) => { const d = (p as { data: [number, number, number] }).data; return `${escapeHtml(names[d[1]])} × ${escapeHtml(names[d[0]])}：${escapeHtml(d[2])}` },
      },
      grid: { left: 120, right: 24, top: 8, bottom: 80 },
      xAxis: { type: 'category', data: names, axisLabel: { color: ink, fontSize: 11, rotate: 30 } },
      yAxis: { type: 'category', data: names, axisLabel: { color: ink, fontSize: 11 } },
      visualMap: { min: -1, max: 1, calculable: false, orient: 'horizontal', left: 'center', bottom: 0, itemHeight: 120, textStyle: { color: ink },
        inRange: { color: [chartTheme.css('--t-cold-2'), chartTheme.css('--panel'), chartTheme.css('--t-hot-2')] } },
      series: [{ type: 'heatmap', data, label: { show: names.length <= 10, color: inkMain } }],
    }
  }, [r, labels, chartTheme])

  if (r.note) return <div className="panel empty">{r.note}{r.missing.length > 0 && `（缺数据：${r.missing.join('、')}）`}</div>
  const s = r.stats, b = r.bench
  const tiles: [string, string, string][] = [
    ['总收益', signedPct(s.totalRet), `含分红基准 ${signedPct(b?.totalRet)}`],
    ['年化收益', signedPct(s.cagr), `超额 ${signedPct(b && s.cagr - b.cagr)}`],
    ['年化波动', pct(s.vol), `基准 ${pct(b?.vol)}`],
    ['最大回撤', signedPct(s.maxDD), `基准 ${signedPct(b?.maxDD)}`],
    ['夏普（无风险利率 0）', s.sharpe === null ? '—' : fmtNumber(s.sharpe,2), `基准 ${b?.sharpe == null ? '—' : fmtNumber(b.sharpe,2)}`],
    ['Beta / 相关系数', `${r.beta === null ? '—' : fmtNumber(r.beta,2)} / ${r.benchCorr === null ? '—' : fmtNumber(r.benchCorr,2)}`, '相对全收益基准'],
  ]
  return (
    <>
      <ResearchReportActions report={portfolioReport(a, trialName)} />
      {r.assets.some((x) => x.stale) && (
        <div className="notice">
          以下持仓的本地数据早于 {r.to} 结束（退市、停更或尚未同步），之后的日子按最后价格计算：
          {r.assets.filter((x) => x.stale).map((x) => `${x.label}（止于 ${x.last}）`).join('、')}
        </div>
      )}
      {r.missing.length > 0 && <div className="notice">以下持仓本地没有数据，未计入（其余持仓按权重重新归一化）：{r.missing.map((k) => k.split(':')[1]).join('、')}</div>}
      {(r.warnings ?? []).length > 0 && <div className="notice" role="alert">
        <strong>数据截断提示</strong>
        <ul className="mt-1 list-disc pl-5">{(r.warnings ?? []).map((w) => <li key={w}>{w}</li>)}</ul>
      </div>}
      {r.benchGap && <div className="notice" role="status">{benchmarkGapNote(r.benchGap)}</div>}
      <KpiStrip aria-label="组合绩效" className="pf-tiles" items={tiles.map(([label, value, sub]) => ({ label, value, sub }))} />
      {r.dca && (
        <section className="panel px-5 py-3.5">
          <div className="flex flex-wrap items-center gap-x-6 gap-y-2 text-xs">
            <strong className="text-sm">定投模拟（每月 ¥{r.dca.monthly.toLocaleString('zh-CN')}）</strong>
            <span className="mono text-[var(--ink-2)]">共 {r.dca.months} 期 · 累计投入 ¥{r.dca.invested.toLocaleString('zh-CN')}</span>
            <span className="mono">
              期末市值 <strong>¥{r.dca.finalValue.toLocaleString('zh-CN')}</strong>（
              <span className={dir(r.dca.totalRet)}>{signedPct(r.dca.totalRet)}</span>）
            </span>
            <span className="mono text-[var(--ink-2)]">
              同期定投{portfolioBenchmark} {r.dca.benchValue == null ? '缺数据' : `¥${r.dca.benchValue.toLocaleString('zh-CN')}（${signedPct(r.dca.benchRet)}）`}
            </span>
          </div>
        </section>
      )}
      <section className="panel chart-panel" data-ux-block="plan-nav">
        <div className="panel-head">
          <strong>净值与回撤</strong>
          <HelpTip helpKey="plan-nav" label="净值与回撤" />
          <span className="muted">
            {r.from} ~ {r.to}，{r.dates.length} 个交易日
            {r.rebalances ? `，再平衡 ${r.rebalances} 次` : ''}
            {r.rebalances && r.costBps ? `，累计交易成本 ${signedPct(-(r.totalCost ?? 0))}（${r.costBps}bp）` : ''}
            ，耗时 {a.elapsedMs} ms
          </span>
        </div>
        {navOption && <EChart option={navOption} height={420} />}
      </section>
      <section className="panel" data-ux-block="plan-holdings">
        <div className="panel-head"><strong>持仓</strong><HelpTip helpKey="plan-holdings" label="组合持仓与贡献" /><span className="muted">{contributionNote(r)}</span></div>
        <div className="table-scroll"><table className="table static">
          <thead><tr><th>证券</th><th className="num">初始权重</th><th className="num">期末权重</th><th className="num">区间收益</th><th className="num">贡献</th><th className="num">年化波动</th><th className="num">最大回撤</th><th>本地数据</th></tr></thead>
          <tbody>
            {r.assets.map((x) => (
              <tr key={x.key}>
                <td><a className="mono" href={`#/quote/${x.key.replace(':', '/')}`}>{x.key.split(':')[1]}</a> {x.label !== x.key.split(':')[1] && x.label} <span className="tag tag-muted">{KIND_TEXT[x.key.split(':')[0]]}</span></td>
                <td className="num mono">{fmtNumber(x.weight * 100,1)}%</td>
                <td className="num mono">{fmtNumber(x.endWeight * 100,1)}%</td>
                <td className={`num mono ${dir(x.totalRet)}`}>{signedPct(x.totalRet)}</td>
                <td className={`num mono ${dir(x.contribution)}`}>{signedPct(x.contribution)}</td>
                <td className="num mono">{signedPct(x.vol)}</td>
                <td className="num mono">{signedPct(x.maxDD)}</td>
                <td className="mono muted nowrap">
                  {x.first} ~ {x.last}
                  {x.stale && <div className="bad-text small">数据止于 {x.last}，之后按最后价格计算</div>}
                </td>
              </tr>
            ))}
          </tbody>
        </table></div>
      </section>
      <div className="pf-two">
        {corrOption && (
          <section className="panel">
            <div className="panel-head"><strong>相关矩阵</strong><span className="muted">日收益 Pearson 相关</span></div>
            <EChart option={corrOption} height={Math.max(260, r.corrKeys.length * 34 + 110)} />
          </section>
        )}
        <section className="panel">
          <div className="panel-head"><strong>分年度</strong></div>
          <div className="table-scroll"><table className="table static">
            <thead><tr><th>年份</th><th className="num">组合</th><th className="num">{portfolioBenchmark}</th><th className="num">超额</th></tr></thead>
            <tbody>
              {r.years.map((y) => (
                <tr key={y.year}>
                  <td>{y.year}</td>
                  <td className={`num mono ${dir(y.ret)}`}>{signedPct(y.ret)}</td>
                  <td className={`num mono ${dir(y.bench)}`}>{signedPct(y.bench)}</td>
                  <td className={`num mono ${dir(y.excess)}`}>{signedPct(y.excess)}</td>
                </tr>
              ))}
            </tbody>
          </table></div>
        </section>
      </div>
      <p className="disclaimer">
        对照为{portfolioBenchmark}。只描述历史表现，不构成投资建议。
      </p>
    </>
  )
}
