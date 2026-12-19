import { useState } from 'react'
import { AlertTriangle, Wrench } from 'lucide-react'
import { api, ApiError } from '../api'
import type { DataHealth, DataHealthDomain } from '../api/types'
import { QUERY_KEYS, queryCache, useQuery } from '../hooks/useQuery'
import { pageHref } from '../navigationModel'
import { settingHref } from '../settings/settingsIndex'
import { bannerProblems, bannerText, failedFixes, fixQueue, fixSummary, runFixQueue, type BannerWhen, type FixError, type FixNext, type FixResult } from './dataBannerModel'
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
  /** 上一次“修复全部”的逐项结果：没有启动的项逐行写“名称：原因”加下一步按钮（复评 P2-5）。 */
  results?: FixResult[] | null
  /** 正在重试的数据域（按钮显示“重试中…”）。 */
  retrying?: string
  onFixAll?: () => void
  onRetry?: (domain: string) => void
  detailsHref?: string
  className?: string
}

/**
 * 横幅的纯展示部分（单测直接渲染）：34px 琥珀色横幅“N 项数据待修复：…” + “修复全部” + “详情”。
 * 没有问题时不渲染（不占位）。
 */
export function DataBannerView({ health, when = 'any', progress, summary, results, retrying, onFixAll, onRetry, detailsHref = pageHref('data'), className }: DataBannerViewProps) {
  const problems = bannerProblems(health, when)
  if (problems.length === 0) return null
  const fixable = fixQueue(problems).length
  const running = !!progress && progress.done < progress.total
  const first = problems[0]
  const why = first.lastError?.plain || first.detail || ''
  // 只列仍在问题清单里的项：重试成功、或后台已经修好的项不再显示“没有启动”。
  const open = new Set(problems.map((d) => d.domain))
  const fails = running ? [] : failedFixes(results).filter((f) => open.has(f.result.domain))
  return (
    <div className={cx('mt-data-banner', fails.length > 0 && 'has-fails', className)} role="status" data-ux-block="data-banner" data-problems={problems.length}>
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
      {fails.length > 0 && (
        <ul className="mt-data-banner-fails" data-ux-block="data-banner-fails" aria-label="没有启动的修复">
          {fails.map(({ result, next }) => (
            <li key={result.domain}>
              <b>{result.label}</b>
              <span className="mt-data-banner-why">{result.text}</span>
              <NextStep next={next} domain={result.domain} retrying={retrying === result.domain} onRetry={onRetry} detailsHref={detailsHref} />
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}

/** 没有启动的那一项的下一步按钮：重试 / 去设置 / 去插件页 / 看详情。 */
function NextStep({ next, domain, retrying, onRetry, detailsHref }: { next: FixNext; domain: string; retrying: boolean; onRetry?: (domain: string) => void; detailsHref: string }) {
  const cls = 'btn btn-ghost h-6 shrink-0 px-2 text-xs'
  switch (next.kind) {
    case 'retry':
      return onRetry ? <button type="button" className={cls} disabled={retrying} onClick={() => onRetry(domain)}>{retrying ? '重试中…' : '重试'}</button> : null
    case 'setting':
      return <a className={cls} href={hashHref(next.key ? settingHref(next.key) : pageHref('settings'))}>去设置开启</a>
    case 'plugins':
      return <a className={cls} href={hashHref(pageHref('plugins'))}>去插件页启用</a>
    default:
      return <a className={cls} href={hashHref(detailsHref)}>看详情</a>
  }
}

async function fixOne(domain: DataHealthDomain): Promise<string> {
  try {
    return (await api.fixDataHealth(domain.domain)).message
  } catch (e) {
    // 带上状态码：横幅按它决定下一步按钮（409 后台忙 → 重试；400/503 没开或没配置 → 去设置）。
    const err: FixError = new Error(e instanceof ApiError ? e.message : `${domain.fix?.label ?? '修复'}没有启动：网络没有连上，请稍后重试`)
    if (e instanceof ApiError) err.status = e.status
    throw err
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
  const [retrying, setRetrying] = useState('')

  const changed = () => {
    window.dispatchEvent(new Event(DATA_HEALTH_EVENT))
    queryCache.invalidate(QUERY_KEYS.dataHealth)
  }

  // 只重试没有启动的那一项（例如上一项修复占着后台任务时返回的“等它结束后再点一次”）。
  const retry = async (key: string) => {
    const domain = bannerProblems(query.data, when).find((d) => d.domain === key)
    if (!domain || retrying) return
    setRetrying(key)
    const [result] = await runFixQueue([domain], fixOne)
    setResults((prev) => (prev ?? []).map((r) => (r.domain === key ? result : r)))
    setRetrying('')
    changed()
  }

  const fixAll = async () => {
    const queue = fixQueue(bannerProblems(query.data, when))
    setResults(null)
    setProgress({ done: 0, total: queue.length })
    const out = await runFixQueue(queue, fixOne, (done) => setProgress({ done, total: queue.length }))
    setResults(out)
    setProgress(null)
    changed()
  }

  return <DataBannerView health={query.data} when={when} progress={progress} summary={results ? fixSummary(results) : undefined}
    results={results} retrying={retrying} onFixAll={() => void fixAll()} onRetry={(key) => void retry(key)} className={className} />
}

export default DataBanner
