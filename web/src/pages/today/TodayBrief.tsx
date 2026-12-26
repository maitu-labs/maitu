import { useCallback, useEffect, useRef, useState } from 'react'
import { ChevronDown, CircleHelp, RotateCw, Sparkles } from 'lucide-react'
import { api } from '../../api'
import type { AIInsight, HomeMarket, MyDayHoldings } from '../../api/types'
import { useVisibilityPoll } from '../../hooks/useVisibilityPoll'
import { Basis, CitedText } from '../../ui/AIInsight'
import { factMap, fallbackNote, insightBadge, shouldPoll } from '../../ui/aiInsightModel'
import { HelpDrawer } from '../../ui/HelpDrawer'
import { HelpTip } from '../../ui/HelpTip'
import { TODAY_BRIEF_KIND, briefClock, briefConflicts, briefScanKey } from './todayModel'

/**
 * v5 W6（方案 6.1）：“今日速览”一行（和隔夜美股并排）：时段标签 + 一句结论（数字淡虚线、悬停看出处，正文没有 F 角标）+ “规则摘要 / AI 解读”；
 * 结论最多两行（不截成半句）；时段说明（午休、休市、初始化中）放在时段标签的悬停里，不占正文。
 * v4 P8：首页“今日一句话”（方案 7.2 第 1 条）。
 * 点“展开”看 3 条要点与依据。盘前写昨日回顾与今天要先看的事，盘中写现在市场在做什么，盘后写今天发生了什么、仓位有没有变。
 * 首屏数据来自 /api/home/bundle（initial）；后台还在生成 AI 版时每 4 秒看一次。没配模型时显示规则摘要并给“去配置”。
 * 解读还没准备好或取不到时退回 fallback（市场带的一句话），不留空。外部文本只按纯文本渲染。
 * v9 L13-A（v7 终审 P2-3）：市场带每来一轮新扫描（market.asOf 变）就重取一次，规则摘要因此和旁边的格子是同一份数据；
 * 写明数据时刻；方向和格子相反时（重取还没回来的那一下）先写市场带的一句话，同一屏不出现两个说法。
 */
export function TodayBrief({ initial, phaseTitle, fallback, note, market, holdings, today = '' }: {
  /** bundle 里的解读；undefined 表示 bundle 还没回来，null 表示 bundle 里这一项失败（自己再取一次）。 */
  initial: AIInsight | null | undefined
  phaseTitle: string
  /** 解读不可用时的一句话（市场带的家数与成交额）。 */
  fallback: string
  /** 时段说明（午休、初始化中、休市）：放在时段标签的悬停里。 */
  note?: string
  /** 市场带当前的数据：用来重取和核对方向。 */
  market?: HomeMarket | null
  holdings?: MyDayHoldings
  today?: string
}) {
  const [insight, setInsight] = useState<AIInsight | null>(initial ?? null)
  const [error, setError] = useState<unknown>(null)
  const [open, setOpen] = useState(false)
  const [basis, setBasis] = useState(false)
  const [pageHelp, setPageHelp] = useState(false)
  const [busy, setBusy] = useState(false)
  const [polls, setPolls] = useState(0)
  const seq = useRef(0)

  const load = useCallback(async () => {
    const my = ++seq.current
    try {
      const data = await api.aiInsight(TODAY_BRIEF_KIND, 'auto')
      if (my === seq.current) { setInsight(data); setError(null) }
    } catch (err) {
      if (my === seq.current) setError(err)
    }
  }, [])

  useEffect(() => {
    if (initial === undefined) return
    if (initial) { setInsight(initial); return }
    void load()
  }, [initial, load])

  useVisibilityPoll(() => {
    setPolls((n) => n + 1)
    return load()
  }, shouldPoll(insight, polls) ? 4000 : null)
  // 新一轮扫描到了：重取（只读缓存与规则摘要，不会因此多调模型）。标签页在后台时不取，回来后由下一轮补上。
  const scanKey = briefScanKey(market)
  const seenScan = useRef('')
  useEffect(() => {
    if (!scanKey || !insight || seenScan.current === scanKey) return
    const first = seenScan.current === ''
    if (!first && document.visibilityState === 'hidden') return
    seenScan.current = scanKey
    // 首屏并行取数，摘要可能在扫描开始前就读了状态，市场带回来时却已失败。
    if (!first || scanKey === 'failed') void load()
  }, [scanKey, insight, load])
  // 跨时段（盘前 → 盘中 → 盘后）时重新取：每 10 分钟看一次（命中服务端缓存，不调模型）。
  useVisibilityPoll(() => load(), insight ? 600_000 : null)

  const regenerate = async () => {
    setBusy(true)
    const my = ++seq.current
    try {
      const data = await api.regenerateAIInsight(TODAY_BRIEF_KIND, 'auto')
      if (my === seq.current) { setInsight(data); setError(null) }
    } catch (err) {
      if (my === seq.current) setError(err)
    } finally {
      setBusy(false)
    }
  }

  const facts = factMap(insight?.facts ?? [])
  const ready = !!insight && !insight.empty && !!insight.headline
  // 推送先于下一轮摘要到达时，也不能让旧的持仓金额留在标题或展开内容中。
  const pnl = insight?.facts?.find(f => f.label === '模拟盘持仓今日盈亏' || f.label === '模拟盘持仓上一交易日盈亏')
  const stalePnL = pnl && (!holdings || !!holdings.waiting || holdings.dayPnL == null ||
    (insight?.subject === 'post' && Math.round(Math.abs(holdings.dayPnL)) * Math.sign(holdings.dayPnL) !== pnl.value))
  const conflict = ready && (stalePnL || (fallback !== '' && briefConflicts(insight!.facts, market)))
  const usable = ready && !conflict
  const clock = usable ? briefClock(insight!.asOf, today) : ''
  const why = insight ? fallbackNote(insight) : ''
  return (
    <section className={`today-line today-brief ${open ? 'is-open' : ''}`} data-ux-block="ai-insight" aria-label="今日速览" aria-busy={initial === undefined}>
      <div className="today-brief-row">
        <Sparkles className="h-3.5 w-3.5 shrink-0 text-[var(--accent)]" aria-hidden />
        <span className="today-line-tag" title={note || undefined}>{phaseTitle}</span>
        <p className="today-brief-head" role="status">
          {usable ? <CitedText text={insight!.headline} facts={facts} />
            : insight?.empty ? <>{fallback ? <b>{fallback}。</b> : null}<span className="text-[var(--ink-3)]"> {insight.reason}</span></>
              : fallback ? <b>{fallback}。</b>
                : stalePnL && holdings?.waiting ? <span>{holdings.waiting} 只持仓待报价</span>
                : initial === undefined ? <span className="text-[var(--ink-3)]">正在汇总今天的市场与你的股票…</span>
                  : <span className="text-[var(--ink-3)]">{error ? '今日一句话暂时取不到，稍后自动重试' : '正在扫描全市场行情…'}</span>}
        </p>
        <span className="ml-auto flex shrink-0 items-center gap-1.5">
          {clock && <span className="mono text-[11px] whitespace-nowrap text-[var(--ink-3)]" title="这句话用的数据时刻" data-brief-asof="">{clock}</span>}
          {insight && !insight.empty && !conflict && (
            <span data-insight-mode={insight.mode}
              className={`rounded-full px-2 py-0.5 text-[11px] whitespace-nowrap ${insight.mode === 'ai' ? 'bg-[var(--accent-soft)] text-[var(--accent)]' : 'bg-[var(--panel-2)] text-[var(--ink-3)]'}`}>
              {insightBadge(insight)}
            </span>
          )}
          <HelpTip helpKey="today-brief" label="今日一句话" />
          {usable && (
            <button type="button" className="btn btn-ghost h-7 gap-1 px-2 text-xs" aria-expanded={open} onClick={() => setOpen((v) => !v)}>
              {open ? '收起' : '展开'}<ChevronDown className={`h-3.5 w-3.5 transition-transform ${open ? 'rotate-180' : ''}`} aria-hidden />
            </button>
          )}
          {/* v5 D2d：今日页没有可见标题，“这页怎么用”收成一个图标，点开右侧帮助抽屉（L3）。 */}
          <button type="button" className="btn btn-ghost h-7 w-7 justify-center px-0" data-page-help="overview" aria-haspopup="dialog"
            aria-label="这页怎么用" title="这页怎么用" onClick={() => setPageHelp(true)}>
            <CircleHelp className="h-3.5 w-3.5" aria-hidden />
          </button>
          {pageHelp && <HelpDrawer page="overview" onClose={() => setPageHelp(false)} />}
        </span>
      </div>
      {usable && open && (
        <div className="today-brief-more">
          {insight!.points.length > 0 && (
            <ul className="m-0 list-disc space-y-1 pl-5 text-[13px] leading-relaxed text-[var(--ink-2)]">
              {insight!.points.map((p, i) => <li key={i}><CitedText text={p} facts={facts} /></li>)}
            </ul>
          )}
          {insight!.factsChanged && <p className="m-0 mt-1.5 text-[11px] text-[var(--ink-3)]">这段解读里的数字截至生成时，行情之后有变化；点“重新生成”可按最新数据再写一次。</p>}
          <div className="mt-2 flex flex-wrap items-center gap-x-3 gap-y-1.5 text-xs text-[var(--ink-3)]">
            {why && <span>{why}</span>}
            {insight!.pending && <span role="status">AI 解读生成中…</span>}
            {error != null && <span className="text-[var(--bad)]" role="alert">重新生成失败：{error instanceof Error ? error.message : String(error)}</span>}
            {!insight!.configured && <a href="#/system/settings?tab=ai" className="text-[var(--accent)]">配置 AI 后可得到更完整的解读 →</a>}
            <span className="ml-auto flex items-center gap-1.5">
              <button type="button" className="btn btn-ghost h-7 gap-1 px-2 text-xs" aria-expanded={basis} onClick={() => setBasis((v) => !v)}>
                依据<ChevronDown className={`h-3.5 w-3.5 transition-transform ${basis ? 'rotate-180' : ''}`} aria-hidden />
              </button>
              {insight!.configured && (
                <button type="button" className="btn btn-ghost h-7 gap-1 px-2 text-xs" disabled={busy || insight!.pending} onClick={() => void regenerate()} title="重新生成会计入当日 AI 额度">
                  <RotateCw className={`h-3.5 w-3.5 ${busy ? 'animate-spin' : ''}`} aria-hidden />重新生成
                </button>
              )}
            </span>
          </div>
          {basis && <Basis insight={insight!} />}
        </div>
      )}
    </section>
  )
}
