import { api } from '../../api'
import type { NewsAIResp, NewsItemWithAI, NewsTodayTop } from '../../api/types'
import { useQuery } from '../../hooks/useQuery'
import { importanceLabel } from '../../notifyRules'
import { pageHref } from '../../navigationModel'
import { HelpTip } from '../../ui/HelpTip'
import { SecName } from '../../ui/SecName'
import { hashHref } from '../../ui/stateViewsModel'
import { publishedAt, topWindow } from './newsPageModel'
import { aiStatusTag, isDirectional, todayTopLine, trackShort } from './newsAIModel'

/**
 * v4 P10“与你有关的要闻”：规则排序（重要度 → 未读 → 有方向判断 → 时间）取前 3 条与自选、持仓有关的资讯，
 * 每条一句话（有 AI 摘要用摘要，没有用标题）。v5 W7：头部只留件数；AI 没生效的原因改成头部小标签（悬停看原因），排序口径进 ⓘ。排序不调用模型；方向旁紧跟战绩或“尚无战绩”，不配色。
 */
export function TodayTopStrip({ ai, onOpen }: { ai: NewsAIResp | null; onOpen: (item: NewsItemWithAI) => void }) {
  const query = useQuery<NewsTodayTop>('news-today-top', () => api.newsTodayTop(), { intervalMs: 120_000, staleMs: 30_000 })
  const data = query.data ?? null
  const failed = !data && !!query.error

  const period = data ? topWindow(data.since, query.updatedAt) : ''
  const title = period + '与你有关的要闻'
  const status = ai ?? data?.ai ?? null
  const tag = aiStatusTag(status)
  return (
    <section className="panel news-top" data-ux-block="news-today-top" data-help-key="news-today-top" aria-label={title}>
      <header className="news-top-head">
        <strong>{title}</strong>
        {data && <span className="muted mono text-[11px]">共 {data.total} 件</span>}
        {tag && data && data.items.length > 0 && (tag.href ? <a className="tag tag-muted no-underline" href={hashHref(tag.href)} title={tag.title}>{tag.label}</a> : <span className="tag tag-muted" title={tag.title}>{tag.label}</span>)}
        <HelpTip helpKey="news-today-top" label={title} className="ml-auto" />
      </header>
      {!data ? (
        <p className="muted m-0 px-3 pb-2.5 text-xs">{failed ? '暂时读不到，稍后自动重试。' : '正在挑选…'}</p>
      ) : data.watching === 0 ? (
        <p className="muted m-0 px-3 pb-2.5 text-xs">还没有自选和持仓。<a href={hashHref(pageHref('quote'))}>去添加自选 →</a></p>
      ) : data.items.length === 0 ? (
        <p className="muted m-0 px-3 pb-2.5 text-xs">{period}没有与你有关的资讯。</p>
      ) : (
        <ol className="news-top-list">
          {data.items.map(item => {
            const line = todayTopLine(item, status)
            const codes = item.codes.filter(code => /^\d{6}$/.test(code)).slice(0, 2)
            const dir = line.mode === 'ai' && item.ai && isDirectional(item.ai.direction) ? item.ai.direction : ''
            return (
              <li key={item.id}>
                <button type="button" className="news-top-main" onClick={() => onOpen(item)}>
                  <time className="mono muted mr-1.5 whitespace-nowrap text-xs">{publishedAt(item, true)}</time>
                  {item.importance > 0 && <span className={`tag mr-1.5 ${item.importance >= 3 ? 'tag-bad' : 'tag-warn'}`}>{importanceLabel(item.importance)}</span>}
                  <span className={item.read ? 'text-[var(--ink-2)]' : 'font-medium'}>{line.text}</span>
                </button>
                <span className="news-top-meta">
                  {codes.map(code => <SecName key={code} code={code} name={item.names?.[code]} />)}
                  {dir && <span className="tag tag-muted" title={ai?.track.basis}>AI 判断：{dir} · {trackShort(ai?.track)}</span>}
                  <span className="muted">{line.mode === 'ai' ? 'AI 摘要' : '规则摘要'}</span>
                </span>
              </li>
            )
          })}
        </ol>
      )}
    </section>
  )
}
