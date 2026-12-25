// v4 P16：路由预取的纯逻辑（方案 10.3 第 8 项），不依赖 DOM 与 React，便于 node --test（prefetchCore.test.mjs）。
//
// - 分块：构建时注入的预加载表（window.__MT_PRELOAD_TABLE__，见 ../routePreload.ts）里每一页的分块与样式；
// - 首个接口：每页打开后最先发、而且和页面里的请求逐字一致的 GET（不一致只是用不上，不出错）。
//   只列响应小、每次打开都要的那一个两个；像 /api/scores 全量（几百 KB）这种不预取。

import { resolveHash } from '../navigationModel.ts'
import { newsQuery } from '../newsLogic.ts'

/** 一级页 → 首个接口。地址必须与页面实际请求一致（参数顺序可以不同），见各页面的 api.xxx() 调用。 */
export const PAGE_FIRST_API: Record<string, string[]> = {
  overview: ['/api/home/bundle'],
  cloud: ['/api/market/cloud?scope=all&size=mv'],
  news: ['/api/news/today-top', '/api/news/ai'],
  signals: ['/api/signals', '/api/track-record/overview?horizon=20'],
  sim: ['/api/sim/accounts'],
  crypto: ['/api/crypto'],
  data: ['/api/data/health'],
}

/**
 * v4 P18（复评 P2-3）：资讯页第一屏的列表地址（与 NewsPage 第一次请求逐字一致：按簇合并、每页 50 条、没有其他筛选）。
 * 分类要等计数才知道（有与我相关的资讯就默认“与我相关”），所以不放进静态表，由 firstApiFor 按当时的计数补上。
 */
export function newsListPath(category: string): string {
  return `/api/news?${newsQuery({ category, collapse: 'cluster', limit: 50 })}`
}

/** 一页的首个接口：静态表 + 要看当时状态才知道的地址（资讯页的列表）。 */
export function firstApiFor(page: string, ctx: { newsCategory?: string } = {}): string[] {
  const list = PAGE_FIRST_API[page] ?? []
  return page === 'news' && ctx.newsCategory ? [...list, newsListPath(ctx.newsCategory)] : list
}

export type PreloadTable = { f: string[]; p: Record<string, number[]>; r: Record<string, string> }

/** 预加载表里某一页的分块与样式（站点绝对路径）。表缺失或形状不对时返回空（开发服务器没有这张表）。 */
export function pageFiles(table: unknown, page: string): string[] {
  const t = table as Partial<PreloadTable> | null | undefined
  if (!t || !Array.isArray(t.f) || !t.p || typeof t.p !== 'object') return []
  const list = (t.p as Record<string, unknown>)[page]
  if (!Array.isArray(list)) return []
  return list.map((i) => (typeof i === 'number' ? t.f![i] : undefined)).filter((href): href is string => typeof href === 'string' && href.startsWith('/'))
}

/** 站内链接（#/…）对应的页面；不是站内页面链接时返回 null。 */
export function pageFromHref(href: string | null | undefined): string | null {
  if (!href || !href.startsWith('#/')) return null
  return resolveHash(href).page
}

export type LinkRel = 'modulepreload' | 'prefetch'

/**
 * 记录已经插过的 <link>，同一个文件同一种 rel 只插一次（去重）。悬停用 modulepreload（高优先级、预先解析），
 * 空闲用 prefetch（低优先级，只进 HTTP 缓存）；空闲预取过的文件悬停时仍可升级为 modulepreload。
 */
export function createLinkPlanner() {
  const done = new Set<string>()
  return {
    /** 返回这次需要新插的 link（已插过的跳过）。 */
    plan(files: string[], rel: LinkRel): { href: string; rel: LinkRel | 'preload'; as?: 'style' | 'script' }[] {
      const out: { href: string; rel: LinkRel | 'preload'; as?: 'style' | 'script' }[] = []
      for (const href of files) {
        const css = /\.css(?:$|\?)/.test(href)
        // 样式：悬停时 preload as=style，空闲时 prefetch；脚本：modulepreload / prefetch。
        const key = `${rel}|${href}`
        if (done.has(key)) continue
        done.add(key)
        if (css) out.push(rel === 'prefetch' ? { href, rel: 'prefetch', as: 'style' } : { href, rel: 'preload', as: 'style' })
        else out.push(rel === 'prefetch' ? { href, rel: 'prefetch', as: 'script' } : { href, rel: 'modulepreload' })
      }
      return out
    },
    size: () => done.size,
  }
}

/** 空闲预取的候选：顶栏各一级入口页，去掉当前页与重复，最多 limit 个（按顶栏顺序）。 */
export function idleCandidates(entries: string[], current: string, limit = 8): string[] {
  const out: string[] = []
  for (const page of entries) {
    if (page === current || out.includes(page)) continue
    out.push(page)
    if (out.length >= limit) break
  }
  return out
}
