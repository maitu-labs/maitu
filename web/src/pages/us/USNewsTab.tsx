// v8-G3b（方案 4.3、C3）：美股下方“资讯”页签。
//   - 选中一只并停留 800 毫秒后才问宿主（↑↓ 快速扫自选时不发请求，免得每按一次键就有一个 news.list 排在报价前面）；
//   - 宿主按名称过滤（见 internal/web/us_news_filter.go），返回至少 1 条才把页签加上；
//   - 插件上游慢（-32003）时按 retryAfterSec 再问，最多 2 次；换了股票就不再问上一只；
//   - 标题是第三方文本：按纯文本渲染，外链只放行 http/https；不进资讯流、分级、推送、铃铛和“与我相关”。
import { useEffect, useState } from 'react'
import type { USNewsResp } from '../../api/types'
import { usResearchApi } from '../../api/endpoints'
import { safeHref } from '../../researchExtView'
import { bjShortTime, newsFootnote } from './usResearchModel'

const DWELL_MS = 800
const MAX_RETRIES = 2

/** 取资讯：undefined 表示还没取到（含停留中），null 表示没有（页签不出现），否则是数据（available=true）。 */
export function useUSNews(code: string, skip = false): USNewsResp | null | undefined {
  const [state, setState] = useState<{ code: string; data: USNewsResp | null } | null>(null)
  useEffect(() => {
    if (skip) return
    const ctrl = new AbortController()
    let timer = 0
    let tries = 0
    const ask = () => {
      usResearchApi.news(code, ctrl.signal).then((r) => {
        if (ctrl.signal.aborted) return
        if (!r.available && r.retryAfterSec && tries < MAX_RETRIES) {
          tries++
          timer = window.setTimeout(ask, Math.min(r.retryAfterSec, 30) * 1000)
          return
        }
        setState({ code, data: r.available && r.items.length > 0 ? r : null })
      }, () => { if (!ctrl.signal.aborted) setState({ code, data: null }) })
    }
    timer = window.setTimeout(ask, DWELL_MS)
    return () => { window.clearTimeout(timer); ctrl.abort() }
  }, [code, skip])
  if (skip) return null
  return state && state.code === code ? state.data : undefined
}

/** 资讯页签旁的常驻小字（按名称匹配，可能含顺带提及 · 来源腾讯）。 */
export function USNewsNote({ data }: { data: USNewsResp | null | undefined }) {
  const text = newsFootnote(data)
  if (!text) return null
  return <span className="ml-2 min-w-0 truncate text-xs text-[var(--ink-3)]" data-ux-block="us-news-note">{text}</span>
}

/** 资讯列表：时间（北京）、标题（链接）、来源。 */
export function USNewsPanel({ data }: { data: USNewsResp }) {
  return (
    <section className="text-sm" data-ux-block="us-news" data-asof={data.fetchedAt} aria-label="个股资讯">
      <ul className="m-0 list-none divide-y divide-[var(--line)] p-0">
        {data.items.map((it) => {
          const href = safeHref(it.url)
          return (
            <li key={it.id} className="flex items-baseline gap-3 px-3 py-1.5">
              <time className="mono shrink-0 text-xs text-[var(--ink-3)]" dateTime={new Date(it.publishedAt).toISOString()}>{bjShortTime(it.publishedAt)}</time>
              {href
                ? <a className="min-w-0 flex-1 text-[var(--ink)] hover:underline" href={href} target="_blank" rel="noopener noreferrer">{it.title}</a>
                : <span className="min-w-0 flex-1 text-[var(--ink)]">{it.title}</span>}
              {it.source && <span className="shrink-0 text-xs text-[var(--ink-3)]">{it.source}</span>}
            </li>
          )
        })}
      </ul>
      {data.fetchedAt != null && <p className="m-0 px-3 py-1.5 text-xs text-[var(--ink-3)]">北京时间 · {bjShortTime(data.fetchedAt)} 取</p>}
    </section>
  )
}
