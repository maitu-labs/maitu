import { useState } from 'react'
import { AlertTriangle, Wrench } from 'lucide-react'
import { api, ApiError } from '../api'
import type { DataHealth, DataHealthDomain } from '../api/types'
import { QUERY_KEYS, queryCache, useQuery } from '../hooks/useQuery'
import { pageHref } from '../navigationModel'
import { bannerProblems, bannerText, fixQueue, fixSummary, runFixQueue, type BannerWhen, type FixResult } from './dataBannerModel'
import { cx, hashHref } from './stateViewsModel'

/** 与顶栏状态点相同的事件名：修复后广播，顶栏与横幅一起进入快速刷新。 */
const DATA_HEALTH_EVENT = 'mt:data-health-changed'

export type DataBannerViewProps = {
  health: DataHealth | null | undefined
  when?: BannerWhen
  /** 正在“修复全部”：已完成 / 总数。 */
  progress?: { done: number; total: number } | null
  /** 修复结束后的一句总结。 */
  summary?: string
  onFixAll?: () => void
  detailsHref?: string
  className?: string
}

/**
 * 横幅的纯展示部分（单测直接渲染）：34px 琥珀色横幅“N 项数据待修复：…” + “修复全部” + “详情”。
 * 没有问题时不渲染（不占位）。
 */
export function DataBannerView({ health, when = 'any', progress, summary, onFixAll, detailsHref = pageHref('data'), className }: DataBannerViewProps) {
  const problems = bannerProblems(health, when)
  if (problems.length === 0) return null
  const fixable = fixQueue(problems).length
  const running = !!progress && progress.done < progress.total
  const first = problems[0]
  const why = first.lastError?.plain || first.detail || ''
  return (
    <div className={cx('mt-data-banner', className)} role="status" data-ux-block="data-banner" data-problems={problems.length}>
      <AlertTriangle className="h-3.5 w-3.5 shrink-0" aria-hidden />
      <span className="mt-data-banner-text" title={why ? `${first.label}：${why}` : undefined}>{bannerText(problems)}</span>
      {summary && !running && <span className="mt-data-banner-note">{summary}</span>}
      <span className="ml-auto flex shrink-0 items-center gap-1.5">
        {fixable > 0 && (
          <button type="button" className="btn h-6 gap-1 px-2 text-xs" disabled={running} onClick={onFixAll}>
            <Wrench className="h-3.5 w-3.5" aria-hidden />{running ? `修复中 ${progress!.done}/${progress!.total}` : '修复全部'}
          </button>
        )}
        <a className="btn btn-ghost h-6 px-2 text-xs" href={hashHref(detailsHref)}>详情</a>
      </span>
    </div>
  )
}

async function fixOne(domain: DataHealthDomain): Promise<string> {
  try {
    return (await api.fixDataHealth(domain.domain)).message
  } catch (e) {
    throw new Error(e instanceof ApiError ? e.message : `${domain.fix?.label ?? '修复'}没有启动，请稍后再试`)
  }
}

/**
 * v5 数据异常横幅（方案 4.6）：读和顶栏状态胶囊同一份共享缓存（QUERY_KEYS.dataHealth）；
 * “修复全部”按顺序逐个调用现有的单项修复接口（POST /api/data/health/fix），等上一个返回再发下一个。
 */
export function DataBanner({ when = 'any', className }: { when?: BannerWhen; className?: string }) {
  const query = useQuery<DataHealth>(QUERY_KEYS.dataHealth, () => api.dataHealth(), { staleMs: 5_000 })
  const [progress, setProgress] = useState<{ done: number; total: number } | null>(null)
  const [results, setResults] = useState<FixResult[] | null>(null)

  const fixAll = async () => {
    const queue = fixQueue(bannerProblems(query.data, when))
    setResults(null)
    setProgress({ done: 0, total: queue.length })
    const out = await runFixQueue(queue, fixOne, (done) => setProgress({ done, total: queue.length }))
    setResults(out)
    setProgress(null)
    window.dispatchEvent(new Event(DATA_HEALTH_EVENT))
    queryCache.invalidate(QUERY_KEYS.dataHealth)
  }

  return <DataBannerView health={query.data} when={when} progress={progress} summary={results ? fixSummary(results) : undefined}
    onFixAll={() => void fixAll()} className={className} />
}

export default DataBanner
