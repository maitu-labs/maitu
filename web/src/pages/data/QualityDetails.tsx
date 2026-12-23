import { bjDateTime, fmtNumber } from '../../fmt'
import { useCallback, useEffect, useRef, useState } from 'react'
import { RefreshCw, ShieldCheck } from 'lucide-react'
import { api, ApiError, type JobStatus, type QualityReport } from '../../api'
import { useConfirm, useToast } from '../../ui/Feedback'
import { InsufficientState, LoadingState, ErrorState } from '../../ui/StateViews'

const DIFF_TEXT: Record<string, string> = {
  close: '收盘价不一致',
  mult: '除权乘数不一致',
  only_source: '本地缺、来源有',
  only_local: '本地有、来源缺',
}

const SOURCE_NAMES: Record<string, string> = {
  csindex: '中证指数',
  eastmoney: '东方财富',
  tdx: '通达信行情',
  tencent: '腾讯财经',
  stockdb: 'StockDB',
  derived: '本地自动计算',
}

/**
 * 日线缺口、按日覆盖与多源交叉核对明细（原“健康诊断”页，V4 并入数据健康页的折叠区）。
 * 只在展开时挂载并扫描本地日线（约 1–3 秒）；任务状态由数据健康页统一轮询后传入。
 */
export function QualityDetails({ job, onJob }: { job: JobStatus | null; onJob: (job: JobStatus) => void }) {
  const [rep, setRep] = useState<QualityReport | null>(null)
  const [error, setError] = useState('')
  const [needSync, setNeedSync] = useState('')
  const [loading, setLoading] = useState(false)
  const [showAllCov, setShowAllCov] = useState(false)
  const [gapQ, setGapQ] = useState('')
  const confirm = useConfirm()
  const toast = useToast()

  const load = useCallback(() => {
    setLoading(true)
    setError('')
    api.quality().then((report) => { setRep(report); setNeedSync('') }, (e) => {
      // 409：还没有交易日历（核心指标未同步），属于“数据不足”而不是错误。
      if (e instanceof ApiError && e.status === 409) setNeedSync(e.message)
      else setError(e instanceof Error ? e.message : String(e))
    }).finally(() => setLoading(false))
  }, [])
  useEffect(load, [load])

  const running = job?.state === 'running'
  // 任务结束后重新扫描一次（核对、补缺口的结果要体现在明细里）。
  const wasRunning = useRef(running)
  useEffect(() => {
    if (wasRunning.current && !running) load()
    wasRunning.current = running
  }, [running, load])

  const start = (f: () => Promise<JobStatus>) =>
    (async () => {
      setError('')
      try {
        onJob(await f())
      } catch (e) {
        setError(e instanceof ApiError ? e.message : String(e))
      }
    })()

  const check = (codes: string[] = []) => start(() => api.startCrossCheck(codes))
  const fill = async (source: string, codes: string[]) => {
    const label = SOURCE_NAMES[source] ?? source
    const ok = await confirm({
      title: '补齐缺失交易日',
      message: `用「${label}」补齐 ${codes.length} 只股票在本地缺失的交易日？已有数据不会被覆盖，完成后自动重算市场广度。`,
      confirmText: '开始补齐',
    })
    if (ok) {
      toast.info(`已启动 ${label} 补缺口任务（${codes.length} 只）`)
      start(() => api.startGapFill(source, codes))
    }
  }
  const missingCodes = (source: string) => [...new Set((cc?.diffs ?? []).filter((d) => d.src === source && d.kind === 'only_source').map((d) => d.code))]

  const cov = rep?.coverage ?? []
  const lowDays = cov.filter((c) => c.low)
  const covShown = showAllCov ? [...cov].reverse() : lowDays
  const cc = rep?.crossCheck
  const allGaps = rep?.gaps ?? []
  const gaps = allGaps.filter((g) => g.code.includes(gapQ.trim()))

  return (
    <div className="grid gap-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <p className="muted m-0 text-xs">
          检查本地日线的停牌缺口、按日覆盖与多源一致性。
          {rep && <span> 最新交易日 {rep.calendarLast} · 扫描耗时 {rep.elapsedMs} ms</span>}
        </p>
        <div className="flex flex-wrap items-center gap-2">
          <button className="btn" disabled={loading} onClick={load}>
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
            {loading ? '扫描中…' : '重新扫描'}
          </button>
          <button className="btn btn-primary" disabled={running} onClick={() => check()}>
            <ShieldCheck className="h-3.5 w-3.5" />
            {running ? '核对中…' : '多源抽样交叉核对'}
          </button>
        </div>
      </div>

      {error && <ErrorState error={error} />}
      {needSync && <InsufficientState compact missing={needSync} impact="日线缺口与多源核对" remedy="等核心指标同步完成（首次初始化会自动进行）后再扫描" />}
      {!rep && !needSync && !error && loading && <LoadingState rows={3} label="正在扫描本地日线…" />}

      {rep && (
        <>
          {rep.pmTick && rep.pmTick.length > 0 && (
            <section className="panel">
              <div className="panel-head">
                <strong>高频盘口/现货采集连续性（近 24 小时）</strong>
                <span className="muted">存储于本地 DuckDB 时序库（market.duckdb）</span>
              </div>
              <table className="table static">
                <thead>
                  <tr>
                    <th>品种</th>
                    <th className="num">样本数</th>
                    <th className="num">P50 间隔</th>
                    <th className="num">P95 间隔</th>
                    <th className="num">P99 间隔</th>
                    <th className="num">最大空档</th>
                    <th className="num">&gt;10s 空档次数</th>
                    <th className="num">连续率</th>
                  </tr>
                </thead>
                <tbody>
                  {rep.pmTick.map((t) => (
                    <tr key={t.symbol}>
                      <td className="mono font-medium">{t.symbol}</td>
                      <td className="num mono">{t.samples.toLocaleString('zh-CN')}</td>
                      <td className="num mono">{fmtNumber(t.p50Ms / 1000,2)}s</td>
                      <td className="num mono">{fmtNumber(t.p95Ms / 1000,2)}s</td>
                      <td className="num mono">{fmtNumber(t.p99Ms / 1000,2)}s</td>
                      <td className={`num mono ${t.maxGapMs > 60000 ? 'bad-text' : ''}`}>{fmtNumber(t.maxGapMs / 1000,1)}s</td>
                      <td className={`num mono ${t.gapsOver10s > 0 ? 'warn-text' : ''}`}>{t.gapsOver10s}</td>
                      <td className="num mono">
                        <span className={`tag ${t.uptimeRatio >= 0.99 ? 'tag-ok' : t.uptimeRatio >= 0.95 ? 'tag-warn' : 'tag-bad'}`}>
                          {fmtNumber(t.uptimeRatio * 100,2)}%
                        </span>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </section>
          )}

          <section className="panel">
            <div className="panel-head">
              <strong>全市场按日覆盖度</strong>
              <span className="muted">
                最近 {cov.length} 个交易日每日有日线的 A 股数量
                {lowDays.length === 0 ? '（全部正常，无异常缺失日）' : `（发现 ${lowDays.length} 个偏少交易日）`}
              </span>
              <button className="btn btn-ghost" style={{ marginLeft: 'auto' }} onClick={() => setShowAllCov(!showAllCov)}>
                {showAllCov ? '只看异常日' : '查看各日明细'}
              </button>
            </div>
            {covShown.length > 0 && (
              <div className="cov-grid">
                {covShown.map((c) => (
                  <div key={c.date} className={`cov-cell ${c.low ? 'bad' : ''}`}>
                    <span className="mono">{c.date}</span>
                    <strong className="mono">{c.count.toLocaleString('zh-CN')}</strong>
                  </div>
                ))}
              </div>
            )}
          </section>

          <section className="panel">
            <div className="panel-head">
              <strong>个股停牌 / 缺口记录</strong>
              <span className="muted">
                {rep.windowFrom} 以来共 {rep.gapStocks} 只股票存在交易日间隔（多数为正常停牌，可点「核对」向其他源验证）
              </span>
              <input className="gap-filter" placeholder="输入股票代码筛选" value={gapQ} onChange={(e) => setGapQ(e.target.value)} />
            </div>
            {gaps.length === 0 ? (
              <div className="empty">{allGaps.length === 0 ? '没有缺失记录。' : '没有匹配的股票代码。'}</div>
            ) : (
              <div className="table-scroll scroll-y">
                <table className="table static">
                  <thead>
                    <tr>
                      <th>股票代码</th>
                      <th className="num">间隔天数</th>
                      <th>日期段</th>
                      <th></th>
                    </tr>
                  </thead>
                  <tbody>
                    {gaps.map((g) => (
                      <tr key={g.code}>
                        <td className="mono">{g.code}</td>
                        <td className="num mono">{g.missing}</td>
                        <td className="mono small">
                          {(g.runs ?? [])
                            .slice(0, 4)
                            .map((r) => (r.from === r.to ? r.from : `${r.from} ~ ${r.to}`) + `（${r.days}）`)
                            .join('，')}
                          {(g.runs ?? []).length > 4 && ` 等 ${g.runs.length} 段`}
                        </td>
                        <td className="num">
                          <button className="btn btn-ghost" disabled={running} onClick={() => check([g.code])}>
                            核对
                          </button>
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </section>

          <section className="panel">
            <div className="panel-head">
              <strong>多数据源交叉核对</strong>
              <span className="muted">
                {cc
                  ? `${bjDateTime(cc.at)} 抽样 ${cc.codes.length} 只股票对比结果`
                  : '尚未运行抽样核对，点击右上角「多源抽样交叉核对」可验证多个数据源一致性。'}
              </span>
            </div>
            {cc && (
              <>
                <div className="table-scroll">
                  <table className="table static">
                    <thead>
                      <tr>
                        <th>对比数据源</th>
                        <th className="num">核对股票数</th>
                        <th className="num">对比日线数</th>
                        <th className="num">收盘价差异</th>
                        <th className="num">复权因子差异</th>
                        <th className="num">本地缺失</th>
                        <th className="num">对方缺失</th>
                        <th>修复操作</th>
                      </tr>
                    </thead>
                    <tbody>
                      {(cc.sources ?? []).map((s) => (
                        <tr key={s.source}>
                          <td>{SOURCE_NAMES[s.source] ?? s.source}{s.reference && <span className="tag tag-muted ml-1" title="插件附带的日线，只用来核对与补缺：补缺只插入本地缺的交易日，数值不一致只提示、不覆盖">参考源</span>}</td>
                          <td className="num mono">{s.codes}</td>
                          <td className="num mono">{s.compared.toLocaleString('zh-CN')}</td>
                          <td className={`num mono ${s.close ? 'bad-text' : ''}`}>{s.close}</td>
                          <td className={`num mono ${s.mult ? 'bad-text' : ''}`}>{s.mult}</td>
                          <td className={`num mono ${s.onlySource ? 'bad-text' : ''}`}>{s.onlySource}</td>
                          <td className="num mono">{s.onlyLocal}</td>
                          <td className="muted small">
                            {missingCodes(s.source).length > 0 ? (
                              <button className="btn btn-ghost" disabled={running} onClick={() => fill(s.source, missingCodes(s.source))}>
                                一键补齐缺失（{missingCodes(s.source).length} 只）
                              </button>
                            ) : (
                              s.skipped || '一致'
                            )}
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
                {cc.diffs && cc.diffs.length > 0 && (
                  <div className="scroll-y">
                    <table className="table static">
                      <thead>
                        <tr>
                          <th>代码</th>
                          <th>来源</th>
                          <th>日期</th>
                          <th>差异类型</th>
                          <th className="num">本地值</th>
                          <th className="num">来源值</th>
                        </tr>
                      </thead>
                      <tbody>
                        {cc.diffs.map((d, i) => (
                          <tr key={i} className={d.recent ? 'muted' : ''}>
                            <td className="mono">{d.code}</td>
                            <td>{SOURCE_NAMES[d.src] ?? d.src}</td>
                            <td className="mono">{d.date}</td>
                            <td>{DIFF_TEXT[d.kind] ?? d.kind}</td>
                            <td className="num mono">{d.kind === 'only_source' ? '—' : fmtNumber(d.local,4)}</td>
                            <td className="num mono">{d.kind === 'only_local' ? '—' : fmtNumber(d.source,4)}</td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                )}
              </>
            )}
          </section>
        </>
      )}
    </div>
  )
}
