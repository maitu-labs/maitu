import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import vm from 'node:vm'
import { canonicalPath } from './api/bootstrap.ts'
import { STATIC_REQUESTS } from './earlyRequests.ts'
import { newsListPath } from './hooks/prefetchCore.ts'
import { SCOPE_ORDER, SIZE_ORDER } from './pages/cloud/cloudModel.ts'
import { watchTarget } from './pages/watch/watchTarget.ts'
import { routePrefixes } from './routePreload.ts'
import { SHELL_SNAPSHOT_KEY, SHELL_SNAPSHOT_MAX_AGE_MS, readShellSnapshot } from './shellSnapshot.ts'

const boot = /<script id="mt-boot">([\s\S]*?)<\/script>/.exec(readFileSync(new URL('../index.html', import.meta.url), 'utf8'))[1]
const manifest = { f: ['/assets/page.js'], p: Object.fromEntries(Object.values(routePrefixes()).map((page) => [page, [0]])), r: routePrefixes(), a: STATIC_REQUESTS, e: [] }
const signedIn = { [SHELL_SNAPSHOT_KEY]: JSON.stringify({ v: 1, at: Date.now(), authenticated: true }) }

/** 在假浏览器里跑 boot 脚本；events 按先后记下请求与预加载。respond 决定各地址的回应。 */
function run(hash, { local = signedIn, session = {}, respond = () => ({}) } = {}) {
  const events = []
  const window = { addEventListener() {}, __MT_PRELOAD_TABLE__: manifest }
  vm.runInNewContext(boot, {
    window, Date, URLSearchParams,
    location: { hash, search: '', pathname: '/' },
    history: { replaceState() {} },
    localStorage: { getItem: (key) => local[key] ?? null },
    sessionStorage: { getItem: (key) => session[key] ?? null, setItem() {} },
    document: { head: { appendChild: (el) => events.push(el.href) }, createElement: () => ({}) },
    fetch: (url, init) => {
      events.push(url)
      assert.equal(init.credentials, 'same-origin')
      const body = respond(url)
      return Promise.resolve({ ok: body !== undefined, json: () => Promise.resolve(body), text: () => Promise.resolve('') })
    },
  })
  return { events, early: window.__MT_EARLY__, api: () => events.filter((url) => url.startsWith('/api/') && !url.startsWith('/api/bootstrap')) }
}
const settle = () => new Promise((resolve) => setTimeout(resolve, 5))

test('data requests go out before any script preload', () => {
  const { events } = run('#/watch/stock/600519')
  assert.match(events[0], /^\/api\/bootstrap\?since=/)
  assert.deepEqual(events.slice(1), ['/api/securities/stock/600519/series?local=1', '/api/securities/stock/600519/quote', '/assets/page.js'])
})

test('the watch page target follows the same rules as watchTarget', () => {
  const hashes = ['#/watch/stock/600519', '#/watch/600519', '#/watch/stock/510300', '#/watch/fund/159915', '#/watch/index/000300', '#/watch/ofund/110011',
    '#/watch?kind=stock&code=000001', '#/watch?kind=stock&code=510300', '#/quote?kind=fund&code=510300', '#/watch?kind=index&code=000001',
    '#/watch?code=600519', '#/watch?cat=fund', '#/watch/stock/60051', '#/watch/stock/600519/extra', '#/watch/funds', '#/watch/us/QQQ', '#/watch?kind=us&code=QQQ', '#/today']
  for (const hash of hashes) {
    const target = watchTarget(hash)
    const got = run(hash).api().filter((url) => url.startsWith('/api/securities/'))
    const want = target ? [`/api/securities/${target.kind}/${target.code}/series?local=1`] : []
    if (target && ['stock', 'fund'].includes(target.kind)) want.push(`/api/securities/${target.kind}/${target.code}/quote`)
    assert.deepEqual(got, want, hash)
  }
  assert.deepEqual(run('#/watch?kind=stock&code=600519&date=2024-01-02').api(), [], '带日期的要从那天取起，交给页面')
})

test('a bare watch link opens the last tab, then the most recent security', () => {
  const tabs = JSON.stringify([{ kind: 'stock', code: '000001', name: '' }, { kind: 'fund', code: '510300', name: '' }])
  const recent = JSON.stringify([{ kind: 'stock', code: '600000', name: '' }, { kind: 'stock', code: '600036', name: '' }])
  const first = (local) => run('#/watch', { local: { ...signedIn, ...local } }).api()[0]
  assert.equal(first({ 'mt-watch-tabs': tabs, 'mt-recent-securities': recent }), '/api/securities/fund/510300/series?local=1')
  assert.equal(first({ 'mt-watch-tabs': '[]', 'mt-recent-securities': recent }), '/api/securities/stock/600000/series?local=1')
  assert.equal(first({ 'mt-watch-tabs': '{bad' }), undefined)
})

test('cloud, screener and news addresses match what the pages ask for', async () => {
  assert.deepEqual(run('#/cloud').api(), ['/api/market/cloud?scope=all&size=mv'])
  assert.deepEqual(run('#/cloud', { local: { ...signedIn, 'mt-cloud-scope': 'hs300', 'mt-cloud-size': 'amount' } }).api(), ['/api/market/cloud?scope=hs300&size=amount'])
  assert.ok(SCOPE_ORDER.includes('hs300') && SIZE_ORDER.includes('amount'))

  assert.deepEqual(run('#/screener').api(), ['/api/screener?kind=stock&sort=mv&desc=1&limit=200&mvMin=50'])
  assert.deepEqual(run('#/screener?priceMin=3').api(), [], '地址带条件')
  assert.deepEqual(run('#/screener', { session: { 'mt-screener-session-v1': '{}' } }).api(), [], '本标签页改过条件')

  const list = (urls) => urls.filter((url) => url.startsWith('/api/news?')).map(canonicalPath)
  assert.deepEqual(list(run('#/news', { local: { ...signedIn, 'mt-news-category': 'flash' } }).api()), [canonicalPath(newsListPath('flash'))])
  for (const [total, category] of [[3, 'mine'], [0, 'all']]) {
    const page = run('#/news', { respond: (url) => (url.startsWith('/api/bootstrap') ? { auth: { authenticated: true }, items: { newsCounts: { data: { mine: { total } } } } } : []) })
    await settle()
    assert.deepEqual(list(page.api()), [canonicalPath(newsListPath(category))])
  }
})

test('without a signed-in snapshot nothing is asked until the bootstrap confirms the session', async () => {
  assert.equal(SHELL_SNAPSHOT_MAX_AGE_MS, 1209600000, 'boot 脚本里写的是同一个有效期')
  const day = 86400_000
  for (const snapshot of [{ v: 1, at: Date.now(), authenticated: true }, { v: 1, at: Date.now() - 15 * day, authenticated: true }, { v: 2, at: Date.now(), authenticated: true }, { v: 1, at: Date.now() + day, authenticated: true }, {}]) {
    const raw = JSON.stringify(snapshot)
    const trusted = readShellSnapshot(Date.now(), { getItem: () => raw, setItem() {}, removeItem() {} }) !== null
    assert.equal(run('#/cloud', { local: { [SHELL_SNAPSHOT_KEY]: raw } }).api().length, trusted ? 1 : 0, raw)
  }
  const auth = (authenticated) => run('#/cloud', { local: {}, respond: (url) => (url.startsWith('/api/bootstrap') ? { auth: { authenticated }, items: {} } : { groups: [] }) })
  const yes = auth(true)
  const no = auth(false)
  await settle()
  assert.equal(yes.api().length, 1)
  assert.deepEqual(no.api(), [], '登录页不产生 401')
  assert.deepEqual(JSON.parse(JSON.stringify(await yes.early['/api/market/cloud?scope=all&size=mv'])), { data: { groups: [] } })
  assert.equal(await no.early['/api/market/cloud?scope=all&size=mv'], undefined)
})

test('a failed early request counts as no result', async () => {
  const page = run('#/cloud', { respond: () => undefined })
  assert.equal(await page.early['/api/market/cloud?scope=all&size=mv'], undefined)
})
