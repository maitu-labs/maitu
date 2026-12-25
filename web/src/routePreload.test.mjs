import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import vm from 'node:vm'
import { PAGE_META, resolveHash } from './navigationModel.ts'
import { MAX_PAGE_SCRIPTS, ROUTE_MODULES, buildRoutePreloadManifest, injectRoutePreload, lookupRoute, manifestProblems, routePrefixes, routePreloadScript } from './routePreload.ts'

const appSource = readFileSync(new URL('./App.tsx', import.meta.url), 'utf8')
const html = readFileSync(new URL('../index.html', import.meta.url), 'utf8')
const bootScript = /<script id="mt-boot">([\s\S]*?)<\/script>/.exec(html)?.[1]

test('every ROUTE_MODULES entry is a page lazily imported by App.tsx', () => {
  const pages = new Set(PAGE_META.map((page) => page.path))
  for (const [page, module] of Object.entries(ROUTE_MODULES)) {
    assert.ok(pages.has(page), `${page} is a known page`)
    assert.ok(appSource.includes(`import('./${module}')`), `App.tsx lazily imports ./${module}`)
  }
})

test('route prefixes resolve exactly like navigationModel.resolveHash', () => {
  const routes = routePrefixes()
  for (const page of PAGE_META) assert.equal(lookupRoute(routes, `#/${page.route}`), page.path, page.route)
  const samples = ['', '#/', '#/today', '#/watch/stock/600519?tab=news', '#/quote?code=600519', '#/strategy', '#/portfolio', '#/research/global',
    '#/predict/some-slug', '#/system/quality', '#/research', '#/unknown', '#/news?category=mine', '#/watch/funds',
    '#/us?code=QQQ', '#/watch/us/QQQ']
  for (const hash of samples) assert.equal(lookupRoute(routes, hash), resolveHash(hash).page, hash)
})

test('the manifest lists each page chunk with its static deps but not what the entry already loads', () => {
  const bundle = {
    'assets/index-a.js': { type: 'chunk', fileName: 'assets/index-a.js', isEntry: true, imports: ['assets/react-b.js'], viteMetadata: { importedCss: new Set(['assets/index-a.css']) } },
    'assets/react-b.js': { type: 'chunk', fileName: 'assets/react-b.js', imports: [] },
    'assets/TodayPage-c.js': { type: 'chunk', fileName: 'assets/TodayPage-c.js', isDynamicEntry: true, facadeModuleId: 'D:\\repo\\web\\src\\pages\\today\\TodayPage.tsx', imports: ['assets/react-b.js', 'assets/echarts-d.js', 'assets/fmt-e.js'], viteMetadata: { importedCss: new Set(['assets/TodayPage-c.css']) } },
    'assets/echarts-d.js': { type: 'chunk', fileName: 'assets/echarts-d.js', imports: ['assets/fmt-e.js'] },
    'assets/fmt-e.js': { type: 'chunk', fileName: 'assets/fmt-e.js', imports: [] },
    'assets/Sim-f.js': { type: 'chunk', fileName: 'assets/Sim-f.js', isDynamicEntry: true, facadeModuleId: '/repo/web/src/pages/portfolio/Sim.tsx', imports: ['assets/fmt-e.js'] },
    'assets/SimFollow-g.js': { type: 'chunk', fileName: 'assets/SimFollow-g.js', isDynamicEntry: true, facadeModuleId: '/repo/web/src/pages/portfolio/SimFollow.tsx', imports: [] },
    'assets/logo.svg': { type: 'asset', fileName: 'assets/logo.svg' },
  }
  const manifest = buildRoutePreloadManifest(bundle)
  const files = (page) => manifest.p[page].map((i) => manifest.f[i]).sort()
  assert.deepEqual(files('overview'), ['/assets/TodayPage-c.css', '/assets/TodayPage-c.js', '/assets/echarts-d.js', '/assets/fmt-e.js'])
  assert.deepEqual(files('sim'), ['/assets/Sim-f.js', '/assets/fmt-e.js'], 'Sim must not match SimFollow')
  assert.equal(manifest.p.settings, undefined, 'pages without a chunk are skipped')
  assert.equal(new Set(manifest.f).size, manifest.f.length, 'files are listed once')
  assert.ok(!files('overview').some((file) => file.includes('react-b')), 'entry deps are not listed again for each page')
  assert.deepEqual(manifest.e.map((i) => manifest.f[i]), ['/assets/react-b.js'], '入口的依赖单列；入口自己和它的样式已经写在 HTML 里')
  assert.ok(!routePreloadScript({ f: ['</script>'], p: {}, r: {} }).includes('</script>'), 'script body cannot close the tag')
})

test('the build fails when a page is missing from the table or needs too many scripts', () => {
  const page = { overview: 'pages/today/TodayPage' }
  assert.deepEqual(manifestProblems({ f: ['/a.js'], p: { overview: [0] }, r: {}, e: [] }, page), [])
  assert.match(manifestProblems({ f: [], p: {}, r: {}, e: [] }, page)[0], /overview 页没有预加载清单/)
  const f = Array.from({ length: MAX_PAGE_SCRIPTS }, (_, i) => `/${i}.js`)
  assert.match(manifestProblems({ f, p: { overview: f.map((_, i) => i) }, r: {}, e: [] }, page)[0], /首屏要下载 21 个脚本/)
  assert.match(manifestProblems({ f: ['/assets/echarts-B_x1.js'], p: { overview: [0] }, r: {}, e: [] }, page)[0], /静态引用了图表库/)
})

test('chart pages preload the chart library last and at low priority', () => {
  const bundle = {
    'assets/StrategyHome-a.js': { type: 'chunk', fileName: 'assets/StrategyHome-a.js', isDynamicEntry: true, facadeModuleId: '/repo/web/src/pages/strategy/StrategyHome.tsx', imports: [] },
    'assets/echarts-b.js': { type: 'chunk', name: 'echarts', fileName: 'assets/echarts-b.js', imports: [] },
  }
  const boot = runBoot({ hash: '#/strategy/signals', manifest: buildRoutePreloadManifest(bundle) })
  assert.deepEqual(boot.head.map((el) => [el.href, el.fetchPriority]), [['/assets/StrategyHome-a.js', undefined], ['/assets/echarts-b.js', 'low']])
})

function runBoot({ hash = '', stored = null, manifest, search = '' } = {}) {
  const head = []
  const listeners = {}
  const fetches = []
  const replaced = []
  const session = new Map()
  const window = {
    addEventListener: (type, fn) => { listeners[type] = fn },
    __MT_PRELOAD_TABLE__: manifest,
  }
  const context = {
    window,
    location: { hash, search, pathname: '/', replace: (url) => replaced.push(url) },
    history: { state: null, replaceState: (_s, _t, url) => replaced.push(`history:${url}`) },
    localStorage: { getItem: (key) => (key === 'mt-news-bell-seen-at' ? stored : null) },
    sessionStorage: { getItem: (key) => session.get(key) ?? null, setItem: (key, value) => session.set(key, value) },
    fetch: (url, init) => { fetches.push({ url, init }); return Promise.resolve({ ok: true, json: () => Promise.resolve({}) }) },
    document: { head: { appendChild: (el) => head.push(el) }, createElement: () => ({}) },
    Date, Number, Math, String, RegExp,
  }
  vm.runInNewContext(bootScript, context)
  return { window, head, listeners, fetches, replaced }
}

test('the boot script fetches bootstrap with the same since rule as src/api/bootstrap.ts', () => {
  assert.ok(bootScript, 'index.html keeps a <script id="mt-boot"> block')
  const stored = runBoot({ stored: '1700000000000' })
  assert.equal(stored.fetches[0].url, '/api/bootstrap?since=1700000000000')
  assert.equal(stored.fetches[0].init.credentials, 'same-origin')
  assert.equal(stored.window.__MT_BOOTSTRAP__.since, 1700000000000)
  const fresh = runBoot()
  const since = fresh.window.__MT_BOOTSTRAP__.since
  assert.ok(Math.abs(Date.now() - 2 * 3600_000 - since) < 65_000, 'no stored bell time: the last two hours')
  assert.equal(since % 60_000, 0, 'v4 P16：默认 since 取整到分钟，与 src/api/bootstrap.ts bellSince 一致')
})

test('the boot script preloads the current page chunks', () => {
  const manifest = { f: ['/assets/WatchPage-a.js', '/assets/WatchPage-a.css', '/assets/TodayPage-b.js'], p: { quote: [0, 1], overview: [2] }, r: routePrefixes() }
  const watch = runBoot({ hash: '#/watch/stock/600519', manifest })
  assert.deepEqual(watch.head.map((el) => [el.rel, el.href]), [['modulepreload', '/assets/WatchPage-a.js'], ['preload', '/assets/WatchPage-a.css']])
  assert.ok(watch.head.every((el) => el.crossOrigin === ''), '样式表预加载也带 crossorigin，否则与 Vite 插入的样式表对不上，控制台报“预加载没用上”（P2-13）')
  assert.equal(watch.head[1].as, 'style')
  const today = runBoot({ hash: '', manifest })
  assert.deepEqual(today.head.map((el) => el.href), ['/assets/TodayPage-b.js'])
  const legacy = runBoot({ hash: '#/quote?code=600519', manifest })
  assert.deepEqual(legacy.head.map((el) => el.href), ['/assets/WatchPage-a.js', '/assets/WatchPage-a.css'])
})

test('a missing chunk reloads once with a cache-busting query, then gives up', () => {
  const boot = runBoot({ hash: '#/watch' })
  let prevented = false
  boot.listeners['vite:preloadError']({ preventDefault: () => { prevented = true } })
  assert.equal(prevented, true)
  assert.match(boot.replaced[0], /^\/\?r=[0-9a-z]+#\/watch$/)
  // 30 秒内再失败：不再刷新，让错误照常抛出（页面错误边界显示）。
  prevented = false
  boot.listeners['vite:preloadError']({ preventDefault: () => { prevented = true } })
  assert.equal(prevented, false)
  assert.equal(boot.replaced.length, 1)
  // 入口分块 404（脚本元素的 error 事件，捕获阶段）同样触发刷新。
  const entry = runBoot()
  entry.listeners.error({ target: { tagName: 'SCRIPT', src: 'https://mt.example/assets/index-old.js' } })
  assert.equal(entry.replaced.length, 1)
  entry.listeners.error({ target: { tagName: 'IMG', src: 'https://mt.example/assets/x.png' } })
  assert.equal(entry.replaced.length, 1, 'images do not trigger a reload')
})

test('the cache-busting query is removed from the address bar after reload', () => {
  const boot = runBoot({ hash: '#/watch', search: '?r=abc' })
  assert.deepEqual(boot.replaced, ['history:/#/watch'])
})

test('the preload table is injected right before the boot script (ahead of every stylesheet)', () => {
  const vite = '    <link rel="modulepreload" crossorigin href="/assets/react.js">\n    <link rel="stylesheet" href="/assets/index.css">\n  </head>'
  const built = injectRoutePreload(html.replace('</head>', vite), { f: [], p: {}, r: { '': 'overview' } })
  const table = built.indexOf('<script id="mt-route-preload">')
  assert.ok(table > 0 && table < built.indexOf('<script id="mt-boot">'))
  assert.ok(table < built.indexOf('rel="stylesheet"'))
  assert.ok(!built.includes('<link rel="modulepreload"'), '写在 HTML 里的预加载会抢在首屏数据请求前面，改由 boot 脚本插入')
  const context = { window: {} }
  vm.runInNewContext(/<script id="mt-route-preload">([\s\S]*?)<\/script>/.exec(built)[1], context)
  assert.equal(JSON.stringify(context.window.__MT_PRELOAD_TABLE__.r), JSON.stringify({ '': 'overview' })) // vm 里的对象原型不同，按 JSON 比
})
