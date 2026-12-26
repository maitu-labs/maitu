// 构建分块：把几十个一两 kB 的共用小块合并成少数几块。经 SSH 隧道或 HTTP/1.1 打开时浏览器同时只有 6 个连接，
// 每个小文件都要排一次队，看盘页原来要下载 90 个脚本，首屏数据请求排在它们后面。
//
// 规则（vite.config.ts 使用）：
// - 第三方库各自一块：react、图表库 echarts、K 线库 lwc，只有升级依赖时才变；
// - shell：外壳静态引用的模块。入口（main.tsx、App.tsx）另成一小块：里面写着每个页面分块的文件名，改任何页面它都会变，
//   所以别的分块不能引用它；
// - 几页共用的模块按 planShared 归堆，页面自己的代码留在自己的分块里；
// - 样式跟着模块走，不单独合并。
// ECharts 整个留在一块里：历史上拆开内部模块打乱过构造顺序（viteConfig.test.mjs 校验）。
// 本文件同时被 vite.config.ts 与 node --test（chunkGroups.test.mjs）加载：只用可擦除的类型语法。

import { ROUTE_MODULES } from './routePreload.ts'

export type ModuleInfo = { importedIds: readonly string[]; dynamicallyImportedIds: readonly string[]; code?: string | null }
export type ModuleGraph = { getModuleInfo(id: string): ModuleInfo | null }
export type ChunkGroup = { name: string | ((id: string, graph: ModuleGraph) => string | null); test: (id: string) => boolean; priority: number; debugName?: string; tags?: '$initial'[] }

/** 被这么多个页面用到，就算公共代码。 */
export const COMMON_PAGES = 5
/** 两三页共用、源码不到这么多字节的模块也放进公共块：别的页面多下载几百字节，换来少发一个请求。 */
export const SMALL_SOURCE = 4000

const normalize = (id: string) => id.replace(/\\/g, '/').replace(/\?.*$/, '')
const fromPackage = (id: string, ...names: string[]) => names.some((name) => normalize(id).includes(`/node_modules/${name}/`))

/** 相对 web/src 的路径；不是本项目的脚本（第三方、样式）返回空串。 */
export function sourcePath(id: string): string {
  const path = normalize(id)
  const at = path.lastIndexOf('/web/src/')
  return at < 0 || path.includes('/node_modules/') || path.endsWith('.css') ? '' : path.slice(at + '/web/src/'.length)
}

const ENTRY = ['main.tsx', 'App.tsx']
const isEcharts = (id: string) => fromPackage(id, 'echarts', 'zrender', 'tslib') || sourcePath(id) === 'echarts.ts'
const isLwc = (id: string) => fromPackage(id, 'lightweight-charts', 'fancy-canvas')
const isReact = (id: string) => fromPackage(id, 'react', 'react-dom', 'scheduler') || /vite\/preload-helper/.test(id)
const isIcon = (id: string) => fromPackage(id, 'lucide-react')
/** 可以合并的脚本：本项目源码（入口除外）和图标。 */
const isShareable = (id: string) => isIcon(id) || (sourcePath(id) !== '' && !ENTRY.includes(sourcePath(id)))

/** 同一类页面之间共用的代码放一块，别的页面不下载。 */
const AREAS: Record<string, RegExp> = {
  terminal: /^(pages\/(watch|us|crypto)|kline|charts)\//,
  strategy: /^(pages\/(strategy|portfolio)\/|ProposalPreview\.|ui\/VerdictDialog\.)/,
}
const PAGE_MODULES = new Set(Object.values(ROUTE_MODULES))
const isPage = (id: string) => PAGE_MODULES.has(sourcePath(id).replace(/\.tsx?$/, ''))
const pageName = (id: string) => sourcePath(id).replace(/^.*\/|\.tsx?$/g, '')

/**
 * 每个共用模块归哪一块；不在表里的留给打包器：只有一个懒加载入口用到的、外壳用到的（shell）。
 *
 * - 依赖 K 线库的单独一块 kline：混进别的块，不画 K 线的页面也得下载它；
 * - 被 COMMON_PAGES 个以上页面用到，或者很小：common；
 * - 只在同一类页面之间共用：terminal、strategy，其中点开才加载的工作台部分另放 -tools；
 * - 其余按“正好被哪几页用到”分：shared-页面-页面。
 *
 * 一个模块被用到的页面总是包含引用它的模块被用到的页面，所以依赖只会落在同一块或用得更广的块里，分块之间不成环。
 */
export function planShared(graph: ModuleGraph, root: string): Map<string, string> {
  const users = new Map<string, Set<string>>() // 模块 → 静态用到它的入口（root 与各个懒加载入口）
  const importers = new Map<string, Set<string>>()
  const entries = new Set([root])
  for (const entry of entries) {
    const reached = new Set([entry])
    for (const id of reached) {
      if (!users.has(id)) users.set(id, new Set())
      users.get(id)!.add(entry)
      const info = graph.getModuleInfo(id)
      for (const dep of info?.dynamicallyImportedIds ?? []) entries.add(dep)
      for (const dep of info?.importedIds ?? []) {
        if (!importers.has(dep)) importers.set(dep, new Set())
        importers.get(dep)!.add(id)
        reached.add(dep)
      }
    }
  }
  const charts = new Set([...users.keys()].filter(isLwc))
  for (const id of charts) for (const importer of importers.get(id) ?? []) charts.add(importer)

  const plan = new Map<string, string>()
  const visiting = new Set<string>()
  const chunkOf = (id: string): string => {
    const known = plan.get(id)
    if (known !== undefined) return known
    if (isIcon(id)) return 'common' // 图标入口文件引用了全部图标，看不出谁在用哪个；整站用到的加起来几 kB
    if (entries.has(id)) return '' // 页面入口留在自己的分块里，预加载表按入口找分块
    const by = users.get(id)
    if (!isShareable(id) || !by || by.size < 2 || by.has(root) || visiting.has(id)) return ''
    visiting.add(id)
    const info = graph.getModuleInfo(id)
    const chunk = place(id, [...by], info?.code?.length ?? 0, () => (info?.importedIds ?? []).map(chunkOf))
    visiting.delete(id)
    plan.set(id, chunk)
    return chunk
  }
  const place = (id: string, by: string[], size: number, dependencies: () => string[]): string => {
    if (charts.has(id)) return 'kline'
    const pages = by.filter(isPage)
    if (pages.length >= COMMON_PAGES) return 'common'
    const area = Object.keys(AREAS).find((name) => (pages.length ? pages : by).every((user) => AREAS[name].test(sourcePath(user))))
    if (area) return pages.length ? area : `${area}-tools`
    if (!pages.length) return ''
    // 公共块每页都要下载，不能再带上只有几页要的依赖。
    if (size < SMALL_SOURCE && dependencies().every((chunk) => chunk === '' || chunk === 'common')) return 'common'
    return `shared-${pages.map(pageName).sort().join('-')}`
  }
  for (const id of users.keys()) plan.set(id, chunkOf(id))
  return plan
}

// 打包器的模块编号是绝对路径，Windows 上没有开头的斜杠。
const ROOT = decodeURIComponent(new URL('./main.tsx', import.meta.url).pathname).replace(/^\/([A-Za-z]:)/, '$1')

export function chunkGroups(root = ROOT): ChunkGroup[] {
  let plan: Map<string, string> | null = null
  const shared = (debugName: string, match: (chunk: string) => boolean, priority: number): ChunkGroup => ({
    debugName,
    name: (id, graph) => {
      plan ??= planShared(graph, root)
      const chunk = plan.get(id)
      return chunk && match(chunk) ? chunk : null
    },
    test: isShareable,
    priority,
  })
  return [
    { name: 'echarts', test: isEcharts, priority: 100 },
    { name: 'lwc', test: isLwc, priority: 90 },
    { name: 'react', test: isReact, priority: 80 },
    { name: 'shell', test: isShareable, tags: ['$initial'], priority: 70 },
    // 打包器收一个模块时会连同依赖一起收，用得广的先归位，才不会被某一类页面的块带走。
    shared('common', (chunk) => chunk === 'common', 60),
    shared('shared', (chunk) => chunk.startsWith('shared-'), 50),
    shared('area', (chunk) => chunk === 'terminal' || chunk === 'strategy', 40),
    shared('tools', (chunk) => chunk.endsWith('-tools'), 30),
    shared('kline', (chunk) => chunk === 'kline', 20),
  ]
}
