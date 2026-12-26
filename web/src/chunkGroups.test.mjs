import assert from 'node:assert/strict'
import test from 'node:test'
import { COMMON_PAGES, SMALL_SOURCE, chunkGroups, planShared, sourcePath } from './chunkGroups.ts'
import { ROUTE_MODULES } from './routePreload.ts'

const at = (path) => `/repo/web/src/${path}`
const big = 'x'.repeat(SMALL_SOURCE)

/** 假模块图：键为相对 src 的路径，值为 { static, lazy, code }。 */
function graphOf(modules) {
  const id = (path) => (path.startsWith('node_modules/') ? `/repo/web/${path}` : at(path))
  const infos = new Map(Object.entries(modules).map(([path, m]) => [id(path), {
    importedIds: (m.static ?? []).map(id), dynamicallyImportedIds: (m.lazy ?? []).map(id), code: m.code ?? '',
  }]))
  return { getModuleInfo: (key) => infos.get(key) ?? null }
}

const pages = Object.values(ROUTE_MODULES).map((module) => `${module}.tsx`)
const [today, cloud, watch, us, news] = pages
function app(extra, uses) {
  return graphOf({
    'main.tsx': { static: ['App.tsx'] },
    'App.tsx': { static: ['ui/Shell.tsx'], lazy: pages },
    'ui/Shell.tsx': { static: [] },
    ...Object.fromEntries(pages.map((page) => [page, { static: uses[page] ?? [] }])),
    ...extra,
  })
}
const plan = (graph) => planShared(graph, at('main.tsx'))

test('modules are grouped by how many pages use them', () => {
  const shared = ['ui/Everywhere.tsx', 'ui/Shell.tsx']
  const uses = Object.fromEntries(pages.slice(0, COMMON_PAGES).map((page) => [page, [...shared]]))
  uses[today].push('ui/BigPair.tsx', 'ui/SmallPair.tsx', 'pages/today/own.ts')
  uses[cloud].push('ui/BigPair.tsx', 'ui/SmallPair.tsx')
  uses[watch].push('pages/watch/model.ts')
  uses[us].push('pages/watch/model.ts')
  const chunks = plan(app({
    'ui/Everywhere.tsx': { code: big }, 'ui/BigPair.tsx': { code: big }, 'ui/SmallPair.tsx': {}, 'pages/today/own.ts': { code: big }, 'pages/watch/model.ts': { code: big },
  }, uses))
  assert.equal(chunks.get(at('ui/Everywhere.tsx')), 'common')
  assert.equal(chunks.get(at('ui/BigPair.tsx')), 'shared-CloudPage-TodayPage')
  assert.equal(chunks.get(at('ui/SmallPair.tsx')), 'common', '很小的跨页模块不单独占一个请求')
  assert.equal(chunks.get(at('pages/watch/model.ts')), 'terminal')
  assert.equal(chunks.get(at('pages/today/own.ts')), '', '页面自己的代码留在页面分块')
  assert.equal(chunks.get(at('ui/Shell.tsx')), '', '外壳用到的归 shell')
})

test('page entries never move into a shared chunk, even when another entry imports them', () => {
  const chunks = plan(app({ 'pages/watch/Other.tsx': { static: [us] } }, { [watch]: [], [news]: [] }))
  assert.equal(chunks.get(at(us)), '')
  const graph = app({ 'pages/watch/Other.tsx': { static: [us] }, [watch]: { lazy: ['pages/watch/Other.tsx'] } }, {})
  assert.equal(plan(graph).get(at(us)), '')
})

test('a small module does not pull a bigger rarely used one into the common chunk', () => {
  const chunks = plan(app({ 'ui/Small.tsx': { static: ['ui/Big.tsx'] }, 'ui/Big.tsx': { code: big } }, { [today]: ['ui/Small.tsx'], [news]: ['ui/Small.tsx'] }))
  assert.equal(chunks.get(at('ui/Big.tsx')), 'shared-NewsPage-TodayPage')
  assert.equal(chunks.get(at('ui/Small.tsx')), 'shared-NewsPage-TodayPage')
})

test('code that needs the K-line library stays out of chunks loaded by other pages', () => {
  const lwc = 'node_modules/lightweight-charts/index.js'
  const chunks = plan(app({ 'kline/Lwc.tsx': { static: [lwc, 'kline/bars.ts'] }, 'kline/bars.ts': { code: big }, [lwc]: {} },
    { [watch]: ['kline/Lwc.tsx'], [us]: ['kline/Lwc.tsx'], [cloud]: ['kline/bars.ts'] }))
  assert.equal(chunks.get(at('kline/Lwc.tsx')), 'kline')
  assert.notEqual(chunks.get(at('kline/bars.ts')), 'kline')
})

test('the entry stays alone so that editing a page does not rename every chunk', () => {
  const groups = chunkGroups(at('main.tsx'))
  for (const entry of ['main.tsx', 'App.tsx']) {
    assert.ok(groups.every((group) => !group.test(at(entry))), `${entry} 里有每个页面分块的文件名，不能并进别的块`)
  }
  assert.ok(groups.find((group) => group.name === 'shell').test(at('ui/Shell.tsx')))
})

test('sourcePath handles Windows paths and ignores styles and packages', () => {
  assert.equal(sourcePath('D:\\repo\\web\\src\\ui\\Panel.tsx'), 'ui/Panel.tsx')
  assert.equal(sourcePath(at('styles.css')), '')
  assert.equal(sourcePath('/repo/web/node_modules/x/web/src/a.js'), '')
})
