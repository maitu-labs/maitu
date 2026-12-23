// v4 P1：压平首屏分块层级。原来冷加载要串行四层：index.html → 入口分块 → 入口执行、登录确认后才请求页面分块 → 接口。
// 构建时为每个一级页算出它的页面分块与静态依赖（去掉入口已带的），写成一张小表注入 index.html；
// index.html 的 boot 脚本按当前 hash 立即插入 <link rel="modulepreload">，页面分块与入口分块同一层并行下载。
// 只加预加载提示，不改分块切分（ECharts 仍是单分块，见 viteConfig.test.mjs）。
// 本文件同时被 vite.config.ts（构建期）与 node --test（routePreload.test.mjs）加载：不依赖 DOM，只用可擦除的类型语法。

import { LEGACY_ROUTES, MERGED_ROUTES, PAGE_META, SUB_ROUTE_ALIASES, WORKSPACES, resolveHash } from './navigationModel.ts'

/**
 * 一级页 → 页面模块（相对 src，不带扩展名），与 App.tsx 里 lazy(() => import('./…')) 一致（routePreload.test.mjs 校验）。
 * 新增页面时在这里加一行即可获得首屏预加载；漏加只是没有预加载，不影响功能。
 */
export const ROUTE_MODULES: Record<string, string> = {
  overview: 'pages/today/TodayPage',
  cloud: 'pages/cloud/CloudPage', // v4 P16：云图页原来没有首屏预加载
  quote: 'pages/watch/WatchPage',
  us: 'pages/us/USPage', // v5 W2
  news: 'pages/news/NewsPage',
  screener: 'pages/screener/Screener',
  library: 'pages/strategy/library/LibraryPage', // v6-W7：旧“策略回测”页删掉，策略默认落在策略库
  'strategy-edit': 'pages/strategy/edit/EditPage',
  'strategy-new': 'pages/strategy/draft/DraftPage',
  signals: 'pages/strategy/StrategyHome',
  sim: 'pages/portfolio/Sim',
  portfolio: 'pages/portfolio/Portfolio',
  valuation: 'pages/research/ValuationPage',
  factors: 'pages/research/FactorsPage',
  notes: 'pages/notes/NotesPage',
  crypto: 'pages/crypto/Crypto',
  predict: 'pages/predict/Predict',
  data: 'pages/data/DataPage',
  plugins: 'pages/plugins/Plugins',
  settings: 'settings/Settings',
}

/** 注入页面的预加载表：f 为去重后的文件列表（站点绝对路径），p 为页面 → 文件下标，r 为 hash 前缀 → 页面。 */
export type RoutePreloadManifest = { f: string[]; p: Record<string, number[]>; r: Record<string, string> }

/**
 * hash 前缀（不含 #/，最多两段）→ 页面键。每个前缀都用 navigationModel.resolveHash 解析，
 * 新旧路由、子路由别名、只写一级的地址与空 hash 的解析结果与运行时一致。
 */
export function routePrefixes(): Record<string, string> {
  const prefixes = new Set<string>([''])
  for (const page of PAGE_META) {
    const segments = page.route.split('/')
    prefixes.add(segments[0])
    prefixes.add(segments.slice(0, 2).join('/'))
  }
  for (const key of Object.keys(LEGACY_ROUTES)) prefixes.add(key)
  for (const key of Object.keys(SUB_ROUTE_ALIASES)) prefixes.add(key)
  for (const key of Object.keys(MERGED_ROUTES)) prefixes.add(key) // v5 W11：已合并页面的旧地址预加载新页面
  for (const workspace of WORKSPACES) prefixes.add(workspace.key)
  prefixes.add('watch/us') // v5 W2：旧美股书签 #/watch/us/QQQ 解析到 #/us
  const out: Record<string, string> = {}
  for (const prefix of [...prefixes].sort()) out[prefix] = resolveHash(prefix ? `#/${prefix}` : '').page
  return out
}

/** boot 脚本用的查找：先试前两段，再试第一段，最后空 hash（今日）。与 index.html 中 mt-boot 的实现一致。 */
export function lookupRoute(routes: Record<string, string>, hash: string): string | undefined {
  const segments = hash.replace(/^#\/?/, '').split('?')[0].split('/')
  const two = segments.slice(0, 2).join('/')
  return routes[two] ?? routes[segments[0]] ?? routes['']
}

/** 构建产物里与预加载有关的分块字段（Rollup / Rolldown 的 OutputChunk 子集）。 */
export type BundleChunk = {
  type: 'chunk' | 'asset'
  fileName: string
  isEntry?: boolean
  isDynamicEntry?: boolean
  facadeModuleId?: string | null
  imports?: string[]
  viteMetadata?: { importedCss?: Set<string> }
}

function staticClosure(bundle: Record<string, BundleChunk>, fileName: string, out: Set<string>) {
  if (out.has(fileName)) return
  const chunk = bundle[fileName]
  if (!chunk || chunk.type !== 'chunk') return
  out.add(fileName)
  for (const css of chunk.viteMetadata?.importedCss ?? []) out.add(css)
  for (const dep of chunk.imports ?? []) staticClosure(bundle, dep, out)
}

const normalizeId = (id: string) => id.replace(/\\/g, '/').replace(/\?.*$/, '')

/** 由构建产物生成预加载表；base 为站点基础路径（默认 /）。 */
export function buildRoutePreloadManifest(bundle: Record<string, BundleChunk>, modules: Record<string, string> = ROUTE_MODULES, base = '/'): RoutePreloadManifest {
  const chunks = Object.values(bundle).filter((chunk) => chunk.type === 'chunk')
  const entryFiles = new Set<string>()
  for (const chunk of chunks) if (chunk.isEntry) staticClosure(bundle, chunk.fileName, entryFiles)
  const files: string[] = []
  const index = new Map<string, number>()
  const pages: Record<string, number[]> = {}
  for (const [page, module] of Object.entries(modules)) {
    const suffix = `/src/${module}.`
    const chunk = chunks.find((c) => c.isDynamicEntry && c.facadeModuleId && normalizeId(c.facadeModuleId).includes(suffix))
    if (!chunk) continue
    const deps = new Set<string>()
    staticClosure(bundle, chunk.fileName, deps)
    const list: number[] = []
    for (const file of deps) {
      if (entryFiles.has(file)) continue
      let at = index.get(file)
      if (at === undefined) {
        at = files.length
        index.set(file, at)
        files.push(base + file)
      }
      list.push(at)
    }
    if (list.length) pages[page] = list
  }
  return { f: files, p: pages, r: routePrefixes() }
}

/** 注入 index.html 的脚本正文：把表挂到 window.__MT_PRELOAD_TABLE__，紧随其后的 boot 脚本（mt-boot）据此插入预加载。 */
export function routePreloadScript(manifest: RoutePreloadManifest): string {
  // JSON 里的 < 转义，防止文件名或路由里出现 </script> 截断脚本。
  return `window.__MT_PRELOAD_TABLE__=${JSON.stringify(manifest).replace(/</g, '\\u003c')}`
}

const BOOT_MARKER = '<script id="mt-boot">'

/**
 * 把预加载表插在 mt-boot 之前。必须在任何样式表之前执行：样式表之后的经典内联脚本要等样式表下载完才执行，
 * 预加载就晚了一个往返。
 */
export function injectRoutePreload(html: string, manifest: RoutePreloadManifest): string {
  const tag = `<script id="mt-route-preload">${routePreloadScript(manifest)}</script>\n    `
  return html.includes(BOOT_MARKER) ? html.replace(BOOT_MARKER, () => tag + BOOT_MARKER) : html
}

/** Vite 插件：只在构建时生效（开发服务器按需编译，没有固定分块）。 */
export function routePreloadPlugin() {
  return {
    name: 'mt-route-preload',
    apply: 'build' as const,
    transformIndexHtml: {
      order: 'post' as const,
      handler(html: string, ctx: { bundle?: Record<string, unknown> }) {
        if (!ctx.bundle) return html
        return injectRoutePreload(html, buildRoutePreloadManifest(ctx.bundle as Record<string, BundleChunk>))
      },
    },
  }
}
