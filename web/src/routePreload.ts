// v4 P1：压平首屏分块层级。原来冷加载要串行四层：index.html → 入口分块 → 入口执行、登录确认后才请求页面分块 → 接口。
// 构建时为每个一级页算出它的页面分块与静态依赖（去掉入口已带的），写成一张小表注入 index.html；
// index.html 的 boot 脚本按当前 hash 立即插入 <link rel="modulepreload">，页面分块与入口分块同一层并行下载。
// 分块怎么切见 chunkGroups.ts。Vite 自己写进 index.html 的入口依赖预加载也挪进这张表：写在 HTML 里的会被浏览器
// 提前扫到，抢在 boot 脚本发的首屏数据请求前面。
// 本文件同时被 vite.config.ts（构建期）与 node --test（routePreload.test.mjs）加载：不依赖 DOM，只用可擦除的类型语法。

import { STATIC_REQUESTS } from './earlyRequests.ts'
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

/** 首屏就有图表的页面：图表库（EChart.tsx 按需加载）用低优先级预加载，页面代码不等它。 */
export const CHART_PAGES = ['signals', 'valuation', 'portfolio']

/**
 * 注入页面的预加载表：f 为去重后的文件列表（站点绝对路径），p 为页面 → 文件下标，r 为 hash 前缀 → 页面，
 * e 为入口依赖的文件下标，l 为页面 → 最后才下载的文件下标，a 为页面 → 首个数据请求（earlyRequests.ts）。
 */
export type RoutePreloadManifest = {
  f: string[]
  p: Record<string, number[]>
  r: Record<string, string>
  e?: number[]
  l?: Record<string, number[]>
  a?: Record<string, string[]>
}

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
  name?: string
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
  const add = (file: string) => {
    let at = index.get(file)
    if (at === undefined) {
      at = files.length
      index.set(file, at)
      files.push(base + file)
    }
    return at
  }
  const chunkOf = (module: string) => chunks.find((c) => c.isDynamicEntry && c.facadeModuleId && normalizeId(c.facadeModuleId).includes(`/src/${module}.`))
  const pages: Record<string, number[]> = {}
  for (const [page, module] of Object.entries(modules)) {
    const chunk = chunkOf(module)
    if (!chunk) continue
    const deps = new Set<string>()
    staticClosure(bundle, chunk.fileName, deps)
    const list = [...deps].filter((file) => !entryFiles.has(file)).map(add)
    if (list.length) pages[page] = list
  }
  const manifest: RoutePreloadManifest = { f: files, p: pages, r: routePrefixes(), a: STATIC_REQUESTS }
  // 入口自己和入口的样式已经写在 HTML 里，只补它的依赖脚本。
  manifest.e = [...entryFiles].filter((file) => file.endsWith('.js') && !bundle[file]?.isEntry).map(add)
  const charts = chunks.find((c) => c.name === 'echarts')
  if (charts) manifest.l = Object.fromEntries(CHART_PAGES.filter((page) => pages[page] && !pages[page].includes(index.get(charts.fileName) ?? -1)).map((page) => [page, [add(charts.fileName)]]))
  return manifest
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
  if (!html.includes(BOOT_MARKER)) return html
  return html.replace(/^[ \t]*<link rel="modulepreload"[^>]*>\r?\n?/gm, '').replace(BOOT_MARKER, () => tag + BOOT_MARKER)
}

/** 首屏脚本数上限。超过说明分块规则没覆盖到新代码（chunkGroups.ts），HTTP/1.1 下会明显变慢。 */
export const MAX_PAGE_SCRIPTS = 20

/** 构建时检查：每一页都要能在表里找到，脚本数不能超。返回问题列表。 */
export function manifestProblems(manifest: RoutePreloadManifest, modules: Record<string, string> = ROUTE_MODULES): string[] {
  const problems: string[] = []
  const scripts = (list: number[] = []) => list.filter((i) => manifest.f[i].endsWith('.js')).length
  for (const page of Object.keys(modules)) {
    if (!manifest.p[page]) problems.push(`${page} 页没有预加载清单：分块规则把页面入口并进了别的块`)
    else if (manifest.p[page].some((i) => /\/echarts-[^/]*\.js$/.test(manifest.f[i]))) problems.push(`${page} 页首屏静态引用了图表库（约 220 kB）：画图用 EChart 组件，不要直接 import './echarts' 的值`)
    else if (1 + scripts(manifest.e) + scripts(manifest.p[page]) > MAX_PAGE_SCRIPTS) problems.push(`${page} 页首屏要下载 ${1 + scripts(manifest.e) + scripts(manifest.p[page])} 个脚本，上限 ${MAX_PAGE_SCRIPTS} 个`)
  }
  return problems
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
        const manifest = buildRoutePreloadManifest(ctx.bundle as Record<string, BundleChunk>)
        const problems = manifestProblems(manifest)
        if (problems.length) throw new Error(problems.join('\n'))
        return injectRoutePreload(html, manifest)
      },
    },
  }
}
