import { refreshCurrentJob, useJobFinishedTransition, useSharedJob } from './hooks/jobStatus'
import { bjClock, bjDateTime, fmtNumber } from './fmt'
import { JOB_TEXT, jobETA, jobLogView, jobPhaseLabel } from './jobLabels'
import { useCallback, useEffect, useMemo, useState } from 'react'
import { ArrowRight, Check, Database, Download, RefreshCw, Settings2 } from 'lucide-react'
import { api, ApiError, type DataHealth, type DataHealthDomain, type JobStatus, type Metric, type Series, type SourceHealth } from './api'
import EChart from './EChart'
import { metricLine } from './charts'
import { useChartTheme } from './hooks/useChartTheme'
import { useConfirm, useToast } from './ui/Feedback'
import { Modal } from './ui/Modal'
import { ErrorState, LoadingState, EmptyState } from './ui/StateViews'
import { DATA_HEALTH_EVENT, notifyDataHealthChanged, startHealthFix } from './ui/HealthDot'
import { HEALTH_STATUS_TEXT, coverageText, domainReason, groupDomains, healthSummary, healthTone } from './dataHealthModel'
import { DataMaintenance } from './DataMaintenance'
import { QualityDetails } from './QualityDetails'
import { HelpTip } from './ui/HelpTip'

function formatter(unit: string): (v: number) => string {
  if (unit === '元') return (v) => `${(v / 1e8).toLocaleString('zh-CN', { maximumFractionDigits: 0 })} 亿`
  if (unit === '%') return (v) => `${fmtNumber(v, 2)}%`
  return (v) => v.toLocaleString('zh-CN', { maximumFractionDigits: 2 })
}

function HealthBadge({ m }: { m: Metric }) {
  if (m.derived) {
    return m.days > 0 ? <span className="tag tag-ok">自动更新正常</span> : <span className="tag tag-muted">待回填个股日线</span>
  }
  if ((m.route ?? []).length === 0) {
    return (
      <a href="#/plugins" onClick={(e) => e.stopPropagation()} className="tag tag-warn no-underline">
        去启用数据源插件 →
      </a>
    )
  }
  if (!m.days) return <span className="tag tag-muted">待首次同步</span>
  const behind = m.behindTradingDays ?? 0
  if (behind > 3) return <span className="tag tag-warn">落后 {behind} 个交易日</span>
  return <span className="tag tag-ok">最新</span>
}

/** 一个有问题的数据域：缺什么、为什么、影响什么、一键修复（原始错误折叠）。 */
function DomainCard({ domain, fixing, note, onFix }: {
  domain: DataHealthDomain; fixing: boolean; note?: { ok: boolean; text: string }; onFix: (domain: DataHealthDomain) => void
}) {
  const reason = domainReason(domain)
  const coverage = coverageText(domain.coverage)
  const facts: [string, string][] = [
    ['最新数据', domain.latest ?? ''], ['应有日期', domain.expected ?? ''], ['覆盖率', coverage], ['来源', domain.source ?? ''],
  ]
  return (
    <article className="grid content-start gap-2 border-r border-b border-[var(--line)] bg-[var(--panel)] p-4" aria-label={domain.label}>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h3 className="m-0 text-base font-semibold">{domain.label}</h3>
        <span className={`tag tag-${domain.syncing ? 'muted' : healthTone(domain.status)}`}>{domain.syncing ? '补齐中' : HEALTH_STATUS_TEXT[domain.status]}</span>
      </div>
      {reason && <p className="m-0 text-xs text-[var(--ink-2)]">{reason}</p>}
      <dl className="m-0 grid grid-cols-2 gap-2 text-xs">
        {facts.filter(([, value]) => value).map(([label, value]) => (
          <div key={label}><dt className="muted">{label}</dt><dd className="m-0 mono">{value}</dd></div>
        ))}
      </dl>
      {domain.affects.length > 0 && <p className="muted m-0 text-xs">影响：{domain.affects.join('、')}</p>}
      {domain.lastError?.raw && (
        <details className="text-xs">
          <summary className="muted cursor-pointer">原始错误</summary>
          <code className="mono mt-1 block break-all text-[11px]">{domain.lastError.raw}</code>
          {domain.lastError.at && <span className="muted">{bjDateTime(domain.lastError.at)}</span>}
        </details>
      )}
      {domain.fix && (
        <div className="mt-1 flex flex-wrap items-center gap-2">
          <button type="button" className="btn btn-primary" disabled={fixing} onClick={() => onFix(domain)}>{fixing ? '启动中…' : domain.fix.label}</button>
          {domain.fix.estimate && <span className="muted text-xs">预计{domain.fix.estimate}</span>}
        </div>
      )}
      {note && <p className={`m-0 text-xs ${note.ok ? 'text-[var(--ok)]' : 'text-[var(--warn)]'}`} role="status">{note.text}</p>}
    </article>
  )
}

/** v4 P16（方案 2.7）：任务日志白话在前；识别到英文原始错误时，原文折叠在“原始日志”里（和数据域卡片的“原始错误”一致）。 */
function JobLog({ lines }: { lines: string[] }) {
  const view = useMemo(() => jobLogView(lines), [lines])
  return (
    <>
      <pre className="log">{view.lines.join('\n')}</pre>
      {view.raw && (
        <details className="text-xs">
          <summary className="muted cursor-pointer">原始日志（排查问题时用）</summary>
          <pre className="log mono mt-1 break-all whitespace-pre-wrap">{view.raw}</pre>
        </details>
      )}
    </>
  )
}

const STATE_TEXT: Record<JobStatus['state'], string> = {
  running: '运行中',
  done: '已完成',
  partial: '部分完成',
  failed: '失败',
  canceled: '已取消',
}

/**
 * 数据健康（V4，方案 11.3）：原“数据同步”与“健康诊断”两页合并。问题在上（每项一个一键修复），
 * 全部正常的数据域折叠；同步工具、指标来源、请求统计与日线缺口明细收在下方折叠区。
 */
export default function DataPage() {
  const [health, setHealth] = useState<DataHealth | null>(null)
  const [healthError, setHealthError] = useState('')
  const [fixing, setFixing] = useState('')
  const [fixNotes, setFixNotes] = useState<Record<string, { ok: boolean; text: string }>>({})
  const [qualityOpen, setQualityOpen] = useState(false)
  const [metricsOpen, setMetricsOpen] = useState(false)
  const [metrics, setMetrics] = useState<Metric[]>([])
  const [selected, setSelected] = useState<string>('')
  const [series, setSeries] = useState<Series | null>(null)
  // v4 P18（复评 P2-6）：任务状态读共享缓存（外壳经推送更新），本页不再每 1.2–2.5 秒请求 /api/jobs/current。
  const [job, setJob, rawJob] = useSharedJob()
  const [canceling, setCanceling] = useState(false)
  const [editingMetric, setEditingMetric] = useState<Metric | null>(null)
  const [primarySrc, setPrimarySrc] = useState('')
  const [backupSrc, setBackupSrc] = useState('')
  const [savingRoute, setSavingRoute] = useState(false)
  const [routeError, setRouteError] = useState('')
  const [error, setError] = useState('')
  const [stocks, setStocks] = useState<Awaited<ReturnType<typeof api.stockStats>> | null>(null)
  const [sourceHealth, setSourceHealth] = useState<SourceHealth[]>([])
  const confirm = useConfirm()
  const toast = useToast()

  const loadStocks = useCallback(() => api.stockStats().then(setStocks, () => {}), [])
  const loadHealth = useCallback(() => api.dataHealth().then((next) => { setHealth(next); setHealthError('') },
    (e) => setHealthError(e instanceof Error ? e.message : String(e))), [])

  useEffect(() => {
    void loadHealth()
    const onChange = () => void loadHealth()
    window.addEventListener(DATA_HEALTH_EVENT, onChange)
    return () => window.removeEventListener(DATA_HEALTH_EVENT, onChange)
  }, [loadHealth])

  const loadMetrics = useCallback(() => {
    api.metrics().then(
      (ms) => {
        setMetrics(ms)
        setSelected((cur) => cur || ms.find((m) => m.days > 0)?.id || ms[0]?.id || '')
      },
      (e) => setError(e.message),
    )
  }, [])

  useEffect(() => {
    loadMetrics()
    loadStocks()
    api.sourceHealth().then((report) => setSourceHealth(report.items), () => {})
  }, [loadMetrics, loadStocks])

  useEffect(() => {
    if (!selected) return
    let stale = false
    api.series(selected).then(
      (s) => !stale && setSeries(s),
      (e) => setError(e.message),
    )
    return () => {
      stale = true
    }
  }, [selected])

  const running = job?.state === 'running'
  // 任务结束：刷新指标、个股统计、数据健康与当前选中的序列。
  useJobFinishedTransition(rawJob, () => {
    loadMetrics()
    loadStocks()
    notifyDataHealthChanged()
    setSelected((cur) => {
      if (cur) api.series(cur).then(setSeries, () => {})
      return cur
    })
  })

  async function fixDomain(domain: DataHealthDomain) {
    setFixing(domain.domain)
    try {
      const text = await startHealthFix(domain)
      setFixNotes((current) => ({ ...current, [domain.domain]: { ok: true, text } }))
      toast.success(text)
      refreshCurrentJob()
    } catch (e) {
      const text = (e as Error).message
      setFixNotes((current) => ({ ...current, [domain.domain]: { ok: false, text } }))
      toast.warn(text)
    } finally {
      setFixing('')
    }
  }

  async function cancelCurrentJob(id: number) {
    setCanceling(true)
    setError('')
    try {
      await api.cancelJob(id)
      setJob(current => current?.id === id && current.state === 'running' ? { ...current, cancelRequested: true, cancelable: false } : current)
    } catch (e) { setError((e as Error).message) }
    finally { setCanceling(false) }
  }

  const openRouteEditor = (m: Metric, e: React.MouseEvent) => {
    e.stopPropagation()
    const avail = m.availableSources ?? []
    setPrimarySrc(m.route[0] ?? avail[0]?.name ?? '')
    setBackupSrc(m.route[1] ?? '')
    setRouteError('')
    setEditingMetric(m)
  }

  const saveRoute = async () => {
    if (!editingMetric) return
    setSavingRoute(true)
    setRouteError('')
    try {
      const nextRoute = [primarySrc, backupSrc].filter((x, idx, arr) => x && arr.indexOf(x) === idx)
      await api.saveMetricRoute(editingMetric.id, nextRoute)
      toast.success(`已更新「${editingMetric.name}」的数据来源`)
      setEditingMetric(null)
      loadMetrics()
      if (selected === editingMetric.id) {
        api.series(editingMetric.id).then(setSeries, () => {})
      }
    } catch (e) {
      setRouteError(e instanceof ApiError ? e.message : String(e))
    } finally {
      setSavingRoute(false)
    }
  }

  async function startBreadth() {
    const ok = await confirm({
      title: '回填全市场日线与市场广度',
      message: '将从已启用的个股数据源插件拉取全部 A 股历史日线并计算每日站上 200 日均线的股票占比。期间可以离开本页面，确定开始？',
      confirmText: '开始回填',
    })
    if (!ok) return
    setError('')
    try {
      setJob(await api.startBreadth(true))
      toast.info('已启动市场广度回填任务')
    } catch (e) {
      setError(e instanceof ApiError ? e.message : String(e))
    }
  }

  async function startExt() {
    const ok = await confirm({
      title: '回填个股 K 线与估值扩展字段',
      message: '将从已启用且能提供 PE / PB 的个股数据源（如本地 StockDB 插件；通达信不含估值，不参与回填）补齐 2015 年以来 A 股的开高低收、成交量与 PE / PB 估值数据，供选股器与个股估值分位使用。已有估值的股票会跳过。确定开始？',
      confirmText: '开始回填',
    })
    if (!ok) return
    setError('')
    try {
      setJob(await api.startExtBackfill())
      toast.info('已启动扩展字段回填任务')
    } catch (e) {
      setError(e instanceof ApiError ? e.message : String(e))
    }
  }

  async function startSync(full = false) {
    if (full) {
      const ok = await confirm({
        title: '全量重新回填历史数据',
        message: '将从回填起始日期重新拉取全部市场指标，确定继续？',
        confirmText: '开始全量回填',
      })
      if (!ok) return
    }
    setError('')
    try {
      setJob(await (full ? api.startSync(true) : api.startSyncFast()))
      toast.info(full ? '已启动全量回填任务' : '正在同步今日数据（首页与自选）…')
    } catch (e) {
      setError(e instanceof ApiError ? e.message : String(e))
    }
  }

  async function syncStocksIncremental() {
    setError('')
    try {
      setJob(await api.startBreadth(false))
      toast.info('已启动全市场个股日线与广度增量同步（当日已更新标的自动跳过）')
    } catch (e) {
      setError(e instanceof ApiError ? e.message : String(e))
    }
  }

  const current = metrics.find((m) => m.id === selected)
  const format = useMemo(() => formatter(current?.unit ?? ''), [current?.unit])
  const chartTheme = useChartTheme()
  const currentName = current?.name
  const chartOption = useMemo(
    () => (series && currentName ? metricLine(series.points, currentName, format, chartTheme.theme) : null),
    [series, currentName, format, chartTheme],
  )
  const groups = groupDomains(health?.domains)
  const attention = [...groups.problems, ...groups.syncing]

  const currentJobLabel = useMemo(() => {
    if (!job?.current) return ''
    if (job.current === 'score') return '正在重算市场温度与信号'
    if (job.current === 'stocks') return job.phase === 'watchlist' ? '正在更新自选、持仓与核心 ETF' : '正在同步全市场日线'
    return metrics.find((x) => x.id === job.current)?.name ?? job.current
  }, [job, metrics])

  return (
    <div className="page">
      <div className="flex flex-wrap items-end justify-between gap-3">
        <div>
          <div className="flex flex-wrap items-center gap-2.5">
            <h1 className="m-0">数据健康</h1>
            {health && (
              <span className={`tag ${groups.problems.length ? 'tag-warn' : 'tag-ok'}`}>
                {groups.problems.length ? `${groups.problems.length} 项需要处理` : health.initializing ? '初始化中' : '全部正常'}
              </span>
            )}
          </div>
          <p className="sub mt-1">{health ? healthSummary(health) : '正在检查各项数据…'}</p>
        </div>
        <button type="button" className="btn" onClick={() => void loadHealth()}>
          <RefreshCw className="h-3.5 w-3.5" />
          重新检查
        </button>
      </div>

      {!health && !healthError && <LoadingState rows={2} label="正在检查各项数据…" />}
      {healthError && !health && <ErrorState error={healthError} onRetry={() => void loadHealth()} />}

      {attention.length > 0 && (
        <section className="panel overflow-hidden" aria-label="需要处理的数据" data-ux-block="data-problems">
          <div className="panel-head border-b border-[var(--line)]">
            <strong>需要处理</strong>
            <HelpTip helpKey="data-problems" label="需要处理的数据" />
            <span className="muted text-xs">核心指标在前，其余按严重程度排列；修复在后台进行，可以离开本页</span>
          </div>
          {/* 卡片自带右、下分隔线，外缘由面板 overflow-hidden 裁掉；不足一行时空格不再露出一块灰底 */}
          <div className="-mr-px -mb-px grid sm:grid-cols-2 xl:grid-cols-3">
            {attention.map((domain) => (
              <DomainCard key={domain.domain} domain={domain} fixing={fixing === domain.domain} note={fixNotes[domain.domain]} onFix={(d) => void fixDomain(d)} />
            ))}
          </div>
        </section>
      )}

      {groups.healthy.length > 0 && (
        <details className="panel overflow-hidden" open={attention.length === 0}>
          <summary className="panel-head cursor-pointer">
            <strong>{attention.length ? `其余 ${groups.healthy.length} 项正常` : `全部 ${groups.healthy.length} 项正常`}</strong>
            {health && <span className="muted text-xs">检查日期 {health.expected}</span>}
          </summary>
          <div className="table-scroll">
            <table className="table static">
              <thead><tr><th>数据</th><th>状态</th><th>最新数据</th><th className="num">覆盖率</th><th>说明</th></tr></thead>
              <tbody>
                {groups.healthy.map((domain) => (
                  <tr key={domain.domain}>
                    <td className="font-medium text-[var(--ink)]">{domain.label}</td>
                    <td><span className={`tag tag-${healthTone(domain.status)}`}>{HEALTH_STATUS_TEXT[domain.status]}</span></td>
                    <td className="mono text-xs">{domain.latest ?? ''}</td>
                    <td className="num mono">{coverageText(domain.coverage)}</td>
                    <td className="muted text-xs">{domain.detail ?? ''}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </details>
      )}

      {error && (
        <div className="error" role="alert">
          {error}
        </div>
      )}

      {job && (
        <section className="panel job" aria-label="当前同步任务" data-ux-block="job-log">
          <div className="job-head">
            <strong>
              {JOB_TEXT[job.kind] ?? job.kind} #{job.id}
            </strong>
            <HelpTip helpKey="job-log" label="当前同步任务" />
            <span className={`tag tag-${job.state === 'done' ? 'ok' : job.state === 'running' ? 'muted' : job.state === 'partial' ? 'warn' : 'bad'}`}>
              {job.cancelRequested ? '正在取消' : STATE_TEXT[job.state]}
            </span>
            <span className="muted">
              {jobPhaseLabel(job)} · {job.done}/{job.total}
              {currentJobLabel && ` · ${currentJobLabel}`}
              {jobETA(job) && ` · 本阶段剩余 ${jobETA(job)}`}
            </span>
            {job.startedAt && <time className="muted small" dateTime={job.startedAt}>开始于 {bjClock(job.startedAt)}</time>}
            {job.cancelable && job.state === 'running' && <button type="button" className="btn" disabled={canceling} onClick={() => void cancelCurrentJob(job.id)}>{canceling ? '正在取消…' : '取消任务'}</button>}
          </div>
          <div className="progress" role="progressbar" aria-valuemin={0} aria-valuemax={job.total} aria-valuenow={job.done}>
            <div style={{ width: `${job.total ? (job.done / job.total) * 100 : 0}%` }} />
          </div>
          {job.log && job.log.length > 0 && <JobLog lines={job.log} />}
        </section>
      )}

      <details className="panel overflow-hidden">
        <summary className="panel-head cursor-pointer">
          <strong>同步与回填工具</strong>
          <span className="muted text-xs">日常同步由系统自动完成；这里只在需要时手动触发</span>
        </summary>
        <div className="grid gap-3 px-4 pb-4">
          <div className="flex flex-wrap items-center gap-2">
            <button type="button" className="btn" disabled={running} onClick={() => startSync()} title="同步今日核心指标、自选、持仓与核心 ETF">
              <RefreshCw className={`h-3.5 w-3.5 ${running ? 'animate-spin' : ''}`} />
              同步今日数据
            </button>
            <button type="button" className="btn" disabled={running} onClick={syncStocksIncremental} title="增量更新全市场个股与 ETF 日线并重算 200 日均线广度（已更新至今日的自动跳过）">
              <Database className="h-3.5 w-3.5" />
              后台同步全市场个股
            </button>
            <button type="button" className="btn" disabled={running} onClick={startBreadth}>
              <Database className="h-3.5 w-3.5" />
              回填全市场广度
            </button>
            <button type="button" className="btn" disabled={running} onClick={startExt}>
              <Download className="h-3.5 w-3.5" />
              回填个股 K 线与估值
            </button>
            <button type="button" className="btn" disabled={running} onClick={() => startSync(true)}>
              全量重拉历史指标
            </button>
          </div>
          {stocks && (
            <p className="m-0 text-xs text-[var(--ink-2)]">
              本地行情库：个股数据源 {stocks.source || '尚未启用个股插件'}
              {stocks.stats.withBars > 0 && <span className="mono">{` · 股票 ${stocks.stats.withBars.toLocaleString('zh-CN')} 只（含退市 ${stocks.stats.delisted.toLocaleString('zh-CN')} 只） · 场内基金 ${stocks.stats.funds.toLocaleString('zh-CN')} 只 · 覆盖 ${stocks.stats.first} ~ ${stocks.stats.last}`}</span>}
            </p>
          )}
          <DataMaintenance />
        </div>
      </details>

      <details className="panel overflow-hidden" onToggle={(e) => setMetricsOpen(e.currentTarget.open)}>
        <summary className="panel-head cursor-pointer">
          <strong>核心指标来源与历史</strong>
          <span className="muted text-xs">查看每项指标的数据来源、覆盖区间，切换主备来源</span>
        </summary>
      {/* 核心指标列表（隐藏一切内部英文代码标识，支持可视化修改数据来源） */}
      <section className="overflow-hidden border-t border-[var(--line)]">
        <div className="table-scroll">
          <table className="table">
            <thead>
              <tr>
                <th>市场指标</th>
                <th>数据来源</th>
                <th>合并覆盖时间段</th>
                <th className="num">已存天数</th>
                <th>健康状态</th>
                <th className="num">来源设置</th>
              </tr>
            </thead>
            <tbody>
              {metrics.map((m) => {
                const primary = m.sources.find((source) => source.source === m.route[0])
                const shortPrimary = !m.derived && !!m.route[0] && m.days > 0 && (primary?.days ?? 0) / m.days < 0.05
                const labels = m.routeLabels ?? m.route ?? []
                return (
                  <tr
                    key={m.id}
                    className={m.id === selected ? 'selected' : ''}
                    onClick={() => setSelected(m.id)}
                    tabIndex={0}
                    onKeyDown={(e) => e.key === 'Enter' && setSelected(m.id)}
                  >
                    <td>
                      <div className="font-medium text-[var(--ink)]">{m.name}</div>
                      {m.note && <div className="mt-0.5 text-xs text-[var(--ink-3)]">{m.note}</div>}
                    </td>
                    <td>
                      {m.derived ? (
                        <span className="chip chip-on" title="由本地个股日线自动计算生成，无需外部插件">
                          本地自动计算
                        </span>
                      ) : labels.length === 0 ? (
                        <span className="text-xs text-[var(--ink-3)]">暂无可用插件</span>
                      ) : (
                        <div className="flex flex-wrap items-center gap-1">
                          {labels.map((lbl, idx) => (
                            <span key={`${m.id}-${idx}`} className=" inline-flex items-center gap-1">
                              {idx > 0 && <ArrowRight className="h-3 w-3 text-[var(--ink-3)]" />}
                              <span className={`chip ${idx === 0 ? 'chip-on' : ''}`} title={idx === 0 ? '优先主数据源' : '自动回退备用源'}>
                                {lbl}
                              </span>
                            </span>
                          ))}
                        </div>
                      )}
                      {shortPrimary && <p className="m-0 mt-1 text-xs muted">主源覆盖过短，建议切换来源</p>}
                      {m.sources.length > 0 && <details className="mt-1 text-xs" onClick={(e) => e.stopPropagation()} onKeyDown={(e) => e.stopPropagation()}>
                        <summary className="cursor-pointer muted">来源覆盖明细</summary>
                        <ul className="m-0 list-none p-0">
                          {m.sources.map((source) => <li key={source.source} className="mt-1">
                            {source.label} · {source.first} ~ {source.last} · {source.days.toLocaleString('zh-CN')} 天
                            {source.priority ? ` · 优先级 ${source.priority}` : ' · 仅供估算展示'}
                          </li>)}
                        </ul>
                      </details>}
                    </td>
                    <td className="mono text-xs">{m.days ? `${m.first} ~ ${m.last}` : '—'}</td>
                    <td className="num mono">{m.days ? m.days.toLocaleString('zh-CN') : '—'}</td>
                    <td>
                      <HealthBadge m={m} />
                    </td>
                    <td className="num">
                      {!m.derived && (m.availableSources?.length ?? 0) > 0 ? (
                        <button
                          type="button"
                          className="btn btn-ghost h-7 px-2.5 text-xs"
                          onClick={(e) => openRouteEditor(m, e)}
                        >
                          <Settings2 className="h-3.5 w-3.5" />
                          切换来源
                        </button>
                      ) : (
                        <span className="text-xs text-[var(--ink-3)]">—</span>
                      )}
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      </section>

      {metricsOpen && current && (
        <section className="panel m-3">
          <div className="chart-head">
            <strong>{current.name} · 历史数据预览</strong>
            <span className="muted">
              {series?.source
                ? `数据来源：${series.sourceLabel || series.source} · 共 ${series.points.length.toLocaleString('zh-CN')} 个交易日`
                : '暂无本地数据'}
            </span>
          </div>
          {chartOption && series && series.points.length > 0 ? (
            <EChart option={chartOption} height={380} />
          ) : (
            <EmptyState title="该指标尚未同步数据" hint="同步今日核心指标后这里会出现历史曲线。" action={{ label: '同步今日数据', onClick: () => void startSync(), disabled: running }} />
          )}
        </section>
      )}

      </details>

      <details className="panel overflow-hidden">
        <summary className="panel-head cursor-pointer">
          <strong>数据源请求统计</strong>
          <span className="muted text-xs">各数据源累计请求的成功率与最近延迟</span>
        </summary>
        <div className="flex justify-end px-4"><button type="button" className="btn btn-ghost text-xs" onClick={() => api.sourceHealth().then((report) => setSourceHealth(report.items), () => {})}>刷新</button></div>
        {sourceHealth.length === 0 ? <p className="muted m-0 px-4 pb-4 text-xs">还没有请求样本</p> : <div className="table-scroll"><table className="table static"><thead><tr><th>主机</th><th className="num">请求</th><th className="num">成功率</th><th className="num">403 / 501</th><th className="num">最近延迟</th><th>最近状态</th></tr></thead><tbody>{sourceHealth.map((item) => <tr key={item.host}><td className="mono text-xs">{item.host}</td><td className="num mono">{item.requests}</td><td className="num mono">{item.requests ? `${fmtNumber(item.successes / item.requests * 100, 1)}%` : ''}</td><td className="num mono">{item.forbidden} / {item.notImplemented}</td><td className="num mono">{item.lastMs} ms</td><td><span className={`tag ${item.lastStatus >= 200 && item.lastStatus < 300 ? 'tag-ok' : 'tag-warn'}`}>{item.lastStatus || '网络错误'}</span></td></tr>)}</tbody></table></div>}
      </details>

      <details className="panel overflow-hidden" onToggle={(e) => setQualityOpen(e.currentTarget.open)}>
        <summary className="panel-head cursor-pointer">
          <strong>日线缺口与多源核对</strong>
          <span className="muted text-xs">停牌缺口、按日覆盖、与其他数据源交叉核对（展开时扫描，约 1–3 秒）</span>
        </summary>
        {qualityOpen && <div className="px-4 pb-4"><QualityDetails job={job} onJob={setJob} /></div>}
      </details>

      {/* 可视化切换指标数据来源弹窗 */}
      {editingMetric && (
        <Modal
          title={`设置「${editingMetric.name}」的数据来源`}
          description="同步时优先请求主数据源；若主源网络超时或限流，系统会自动无缝切换到备用数据源。"
          closeLabel="关闭数据来源设置"
          onClose={() => setEditingMetric(null)}
          footer={<>
            <button type="button" className="btn" onClick={() => setEditingMetric(null)}>
              取消
            </button>
            <button type="button" className="btn btn-primary" disabled={savingRoute || !primarySrc} onClick={saveRoute}>
              <Check className="h-3.5 w-3.5" />
              {savingRoute ? '保存中…' : '保存并立即生效'}
            </button>
          </>}
        >
          <div className="space-y-3">
            <label className="field">
              <span>优先主数据源</span>
              <select value={primarySrc} onChange={(e) => setPrimarySrc(e.target.value)}>
                {(editingMetric.availableSources ?? []).map((opt) => (
                  <option key={opt.name} value={opt.name}>
                    {opt.label}
                  </option>
                ))}
              </select>
            </label>

            <label className="field">
              <span>自动回退备用源（可选）</span>
              <select value={backupSrc} onChange={(e) => setBackupSrc(e.target.value)}>
                <option value="">不设置备用源</option>
                {(editingMetric.availableSources ?? [])
                  .filter((opt) => opt.name !== primarySrc)
                  .map((opt) => (
                    <option key={opt.name} value={opt.name}>
                      {opt.label}
                    </option>
                  ))}
              </select>
            </label>
            {routeError && <ErrorState error={routeError} />}
          </div>
        </Modal>
      )}
    </div>
  )
}
