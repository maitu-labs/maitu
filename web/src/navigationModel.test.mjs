import assert from 'node:assert/strict'
import test from 'node:test'
import {
  LEGACY_ROUTES, PAGE_META, SUB_ROUTE_ALIASES, WORKSPACES, activeWorkspaceKey, breadcrumbGroup, breadcrumbLabel, clicksToReach, disabledModuleOf,
  NAV_US_KEY, isPageEnabled, isPageHash, navModules, pageHref, resolveHash, subnavPages, topNavItems, topNavSections, visibleSubpages,
} from './navigationModel.ts'
import { MODULE_DEFS, defaultModules, minimalModules, withModuleDefaults } from './moduleCatalog.ts'

const allOn = { backtest: true, portfolio: true, sim: true, notes: true, crypto: true, predict: true, [NAV_US_KEY]: true }
const allOff = { backtest: false, portfolio: false, sim: false, notes: false, crypto: false, predict: false }

test('every page belongs to exactly one workspace and all 26 routes are declared once', () => {
  assert.equal(PAGE_META.length, 26)
  const declared = WORKSPACES.flatMap((ws) => ws.pages)
  assert.equal(new Set(declared).size, declared.length, 'no page listed twice')
  assert.deepEqual([...declared].sort(), PAGE_META.map((page) => page.path).sort())
  for (const page of PAGE_META) {
    const owner = WORKSPACES.find((ws) => ws.pages.includes(page.path))
    assert.equal(owner?.key, page.workspace, `${page.path} workspace mismatch`)
  }
  const routes = PAGE_META.map((page) => page.route)
  assert.equal(new Set(routes).size, routes.length, 'routes are unique')
})

test('top navigation follows v5 plan section 5.1: today | [A股 美股 加密] | 云图 选股 资讯 策略 持仓 研究', () => {
  assert.deepEqual(WORKSPACES.map((ws) => ws.label), ['今日', 'A股', '美股', '加密', '云图', '选股', '资讯', '策略', '持仓', '研究', '系统'])
  assert.deepEqual(WORKSPACES.filter((ws) => ws.display === 'primary').map((ws) => ws.key), ['today', 'watch', 'us', 'markets', 'cloud', 'screener', 'news', 'strategy', 'portfolio'])
  assert.deepEqual(WORKSPACES.filter((ws) => ws.optional).map((ws) => ws.key), ['us', 'markets'], 'only the optional US and crypto entries may disappear')
  assert.deepEqual(WORKSPACES.filter((ws) => ws.group === 'market').map((ws) => ws.key), ['watch', 'us', 'markets'], 'the market group holds A股, 美股, 加密')
  // 顶栏文字项（不含系统图标）一共 20 个字（方案 5.1：比 v4 的 31 个字窄）。
  assert.equal(WORKSPACES.filter((ws) => ws.display !== 'icon').map((ws) => ws.label).join('').length, 20)
  assert.equal(WORKSPACES.find((ws) => ws.key === 'research').display, 'menu')
  assert.equal(WORKSPACES.find((ws) => ws.key === 'system').display, 'icon')
  const routeOf = Object.fromEntries(PAGE_META.map((page) => [page.path, page.route]))
  assert.equal(routeOf.overview, 'today')
  assert.equal(routeOf.cloud, 'cloud', 'v4 P6: the market cloud is a first-level page right after today')
  assert.equal(routeOf.quote, 'watch')
  assert.equal(routeOf.news, 'news')
  assert.equal(routeOf.screener, 'screener')
  assert.ok(routeOf.backtest.startsWith('strategy') && routeOf.signals.startsWith('strategy'))
  assert.ok(['portfolio', 'sim', 'calendar'].every((path) => routeOf[path].startsWith('portfolio')))
  assert.equal(routeOf.research, 'research')
  assert.ok(['history', 'temperature-lab', 'factors', 'combo', 'ai', 'notes'].every((path) => routeOf[path].startsWith('research/')))
  assert.deepEqual([routeOf.crypto, routeOf.perp, routeOf.predict], ['markets/crypto', 'markets/perp', 'markets/predict'])
  assert.equal(routeOf.us, 'us', 'v5 W2: the US market has its own route')
  assert.ok(['data', 'plugins', 'settings'].every((path) => routeOf[path].startsWith('system/')))
})

test('every canonical route resolves to its own page and stays canonical', () => {
  for (const page of PAGE_META) {
    const hash = `#/${page.route}${page.defaultQuery ? `?${new URLSearchParams(page.defaultQuery)}` : ''}`
    const resolved = resolveHash(hash)
    assert.equal(resolved.page, page.path, hash)
    assert.equal(resolved.canonical, hash, `${hash} is already canonical`)
    assert.deepEqual(resolved.rest, [])
    assert.equal(pageHref(page.path), hash)
    assert.ok(isPageHash(hash, page.path))
  }
})

test('every legacy hash opens the matching new page (old bookmarks keep working)', () => {
  const cases = {
    '': ['overview', '#/today'],
    '#': ['overview', '#/today'],
    '#/': ['overview', '#/today'],
    '#/overview': ['overview', '#/today'],
    '#/market': ['overview', '#/today'],
    '#/quote': ['quote', '#/watch'],
    '#/funds': ['funds', '#/watch/funds'],
    '#/watch': ['quote', '#/watch'],
    '#/screener': ['screener', '#/screener'],
    '#/backtest': ['backtest', '#/strategy/backtest'],
    '#/signals': ['signals', '#/strategy/signals'],
    '#/strategy': ['signals', '#/strategy/signals'],
    '#/history': ['history', '#/research/history'],
    '#/temperature-lab': ['temperature-lab', '#/research/temperature-lab'],
    '#/ai': ['ai', '#/research/ai'],
    '#/notes': ['notes', '#/research/notes'],
    '#/crypto': ['crypto', '#/markets/crypto'],
    '#/perp': ['perp', '#/markets/perp?market=perp'],
    '#/predict': ['predict', '#/markets/predict'],
    '#/global': ['crypto', '#/markets/crypto'],
    '#/research/crypto': ['crypto', '#/markets/crypto'],
    '#/research/predict': ['predict', '#/markets/predict'],
    '#/research/global': ['crypto', '#/markets/crypto'],
    '#/markets': ['crypto', '#/markets/crypto'],
    '#/markets/perp': ['perp', '#/markets/perp?market=perp'],
    '#/research': ['research', '#/research'],
    '#/factors': ['factors', '#/research/factors'],
    '#/combo': ['combo', '#/research/combo'],
    '#/portfolio': ['sim', '#/portfolio'],
    '#/portfolio/sim': ['sim', '#/portfolio'],
    '#/portfolio/plans': ['portfolio', '#/portfolio/plans'],
    '#/sim': ['sim', '#/portfolio'],
    '#/calendar': ['calendar', '#/portfolio/calendar'],
    '#/data': ['data', '#/system/data'],
    '#/quality': ['data', '#/system/data'],
    '#/system/quality': ['data', '#/system/data'],
    '#/plugins': ['plugins', '#/system/plugins'],
    '#/settings': ['settings', '#/system/settings'],
    '#/system': ['data', '#/system/data'],
    '#/us': ['us', '#/us'],
  }
  for (const [hash, [page, canonical]] of Object.entries(cases)) {
    const resolved = resolveHash(hash)
    assert.equal(resolved.page, page, `${hash} page`)
    assert.equal(resolved.canonical, canonical, `${hash} canonical`)
  }
  // 别名表里的每个旧首段都指向一个真实页面路由。
  for (const [old, next] of Object.entries({ ...LEGACY_ROUTES, ...SUB_ROUTE_ALIASES })) {
    assert.ok(PAGE_META.some((page) => page.route === next), `${old} → ${next} is a real route (aliases are not chained)`)
  }
  // 页面键都可以作为 hash 打开（原来的页面键，加上研究首页、因子研究、多策略母组合）；
  // #/portfolio 例外：V15 起它就是合并后的“组合与模拟盘”落地页，目标组合带 ?id= 时仍直达。
  for (const page of PAGE_META.filter((item) => item.path !== 'news' && item.path !== 'portfolio')) {
    assert.equal(resolveHash(`#/${page.path}`).page, page.path, `#/${page.path}`)
  }
})

test('legacy hashes keep their parameters and sub paths', () => {
  const cases = {
    '#/quote?code=600519': ['quote', '#/watch?code=600519', []],
    '#/quote?kind=fund&code=510300&date=2026-01-05': ['quote', '#/watch?kind=fund&code=510300&date=2026-01-05', []],
    '#/quote/stock/600519': ['quote', '#/watch/stock/600519', ['stock', '600519']],
    '#/quote/fund/510300': ['quote', '#/watch/fund/510300', ['fund', '510300']],
    '#/overview?tab=brief&date=2026-01-02': ['overview', '#/today?tab=brief&date=2026-01-02', []],
    '#/overview?sync=12': ['overview', '#/today?sync=12', []],
    '#/backtest?workbench=custom&strategy=7': ['backtest', '#/strategy/backtest?workbench=custom&strategy=7', []],
    '#/strategy?workbench=custom&strategy=7': ['backtest', '#/strategy/backtest?workbench=custom&strategy=7', []],
    '#/strategy?workbench=rotation': ['backtest', '#/strategy/backtest?workbench=rotation', []],
    // v5 W8：母组合是回测页的第 6 个工作台，?workbench=combo 留在回测页。
    '#/backtest?workbench=combo': ['backtest', '#/strategy/backtest?workbench=combo', []],
    '#/strategy/backtest?workbench=combo': ['backtest', '#/strategy/backtest?workbench=combo', []],
    '#/strategy?workbench=combo': ['backtest', '#/strategy/backtest?workbench=combo', []],
    '#/strategy/backtest?workbench=lab': ['backtest', '#/strategy/backtest?workbench=lab', []],
    '#/settings?tab=ai': ['settings', '#/system/settings?tab=ai', []],
    '#/crypto?symbol=BTCUSDT&venue=okx': ['crypto', '#/markets/crypto?symbol=BTCUSDT&venue=okx', []],
    '#/predict/some-event-slug': ['predict', '#/markets/predict/some-event-slug', ['some-event-slug']],
    '#/predict/acct/3': ['predict', '#/markets/predict/acct/3', ['acct', '3']],
    '#/research/crypto?x=1': ['crypto', '#/markets/crypto?x=1', []],
    '#/research/crypto?symbol=ETHUSDT&venue=binance&market=perp': ['crypto', '#/markets/crypto?symbol=ETHUSDT&venue=binance&market=perp', []],
    '#/research/predict/some-event-slug?tab=book': ['predict', '#/markets/predict/some-event-slug?tab=book', ['some-event-slug']],
    '#/research/predict/acct/3': ['predict', '#/markets/predict/acct/3', ['acct', '3']],
    '#/research/global?symbol=BTCUSDT': ['crypto', '#/markets/crypto?symbol=BTCUSDT', []],
    '#/global?symbol=BTCUSDT': ['crypto', '#/markets/crypto?symbol=BTCUSDT', []],
    '#/markets/perp?symbol=BTCUSDT': ['perp', '#/markets/perp?symbol=BTCUSDT&market=perp', []],
    '#/markets/perp?symbol=BTCUSDT&market=spot': ['perp', '#/markets/perp?symbol=BTCUSDT&market=spot', []],
    '#/portfolio?id=3': ['portfolio', '#/portfolio/plans?id=3', []],
    '#/portfolio/sim?action=rebalance': ['sim', '#/portfolio?action=rebalance', []],
    '#/sim?action=rebalance': ['sim', '#/portfolio?action=rebalance', []],
    '#/sim?code=600519&name=%E8%8C%85%E5%8F%B0&action=buy': ['sim', '#/portfolio?code=600519&name=%E8%8C%85%E5%8F%B0&action=buy', []],
    '#/ai?session=5': ['ai', '#/research/ai?session=5', []],
    '#/market?tab=trend': ['overview', '#/today?tab=trend', []],
    // v5 W2：美股书签改去 #/us（kind=us 去掉，代码放最前，其余参数保留）。
    '#/watch?kind=us&code=QQQ': ['us', '#/us?code=QQQ', []],
    '#/watch?code=AAPL&kind=us&period=1d': ['us', '#/us?code=AAPL&period=1d', []],
    '#/watch?kind=us': ['us', '#/us', []],
    '#/watch/us/QQQ': ['us', '#/us?code=QQQ', []],
    '#/watch/us/BRK.B?period=5m': ['us', '#/us?code=BRK.B&period=5m', []],
    '#/watch/us': ['us', '#/us', []],
    '#/quote?kind=us&code=NVDA': ['us', '#/us?code=NVDA', []],
    '#/quote/us/NVDA': ['us', '#/us?code=NVDA', []],
    '#/us?code=QQQ': ['us', '#/us?code=QQQ', []],
    // A 股的 kind 不受影响。
    '#/watch?kind=stock&code=600519': ['quote', '#/watch?kind=stock&code=600519', []],
  }
  for (const [hash, [page, canonical, rest]] of Object.entries(cases)) {
    const resolved = resolveHash(hash)
    assert.equal(resolved.page, page, `${hash} page`)
    assert.equal(resolved.canonical, canonical, `${hash} canonical`)
    assert.deepEqual(resolved.rest, rest, `${hash} rest`)
  }
})

test('new watch routes accept kind/code and a bare code; funds wins over the code slot', () => {
  assert.deepEqual(resolveHash('#/watch/stock/600519').rest, ['stock', '600519'])
  assert.deepEqual(resolveHash('#/watch/600519').rest, ['600519'])
  assert.equal(resolveHash('#/watch/funds').page, 'funds')
  assert.equal(resolveHash('#/watch/funds?code=000001').canonical, '#/watch/funds?code=000001')
  assert.equal(resolveHash('#/news/42').page, 'news')
  assert.deepEqual(resolveHash('#/news/42').rest, ['42'])
})

test('unknown routes fall back to Today, unknown sub routes to the workspace default page', () => {
  assert.equal(resolveHash('#/nope').page, 'overview')
  assert.equal(resolveHash('#/nope').canonical, '#/today')
  assert.equal(resolveHash('#/research/valuation').page, 'valuation', 'V8: the old home valuation radar, thermometer and brief live on their own research page')
  assert.equal(resolveHash('#/research/valuation?tab=brief').canonical, '#/research/valuation?tab=brief')
  assert.equal(resolveHash('#/research/global').canonical, '#/markets/crypto')
  assert.equal(resolveHash('#/markets/nope?x=1').canonical, '#/markets/crypto?x=1', 'unknown markets sub routes fall back to crypto')
  assert.equal(resolveHash('#/research').page, 'research', 'V16: the research workspace has its own home page')
  assert.ok(!resolveHash('#/research').bare)
  assert.ok(!resolveHash('#/research/ai').bare)
  assert.equal(resolveHash('#/research/nope').page, 'research', 'unknown research sub routes fall back to the research home')
  assert.equal(resolveHash('#/research/nope?x=1').canonical, '#/research?x=1')
  assert.deepEqual(resolveHash('#/research/nope').rest, [], 'the exact research home route never swallows trailing segments')
  assert.equal(resolveHash('#/system/unknown?x=1').canonical, '#/system/data?x=1')
})

test('pageHref builds canonical links with optional queries', () => {
  assert.equal(pageHref('backtest', 'workbench=custom'), '#/strategy/backtest?workbench=custom')
  assert.equal(pageHref('settings', { tab: 'ai' }), '#/system/settings?tab=ai')
  assert.equal(pageHref('quote', new URLSearchParams({ kind: 'stock', code: '600519' })), '#/watch?kind=stock&code=600519')
  assert.equal(pageHref('overview', ''), '#/today')
  assert.equal(pageHref('nope'), '#/today')
  assert.equal(pageHref('perp'), '#/markets/perp?market=perp', 'v4 P5: the perp page reuses the crypto perp view for now')
  assert.equal(pageHref('perp', { symbol: 'BTCUSDT' }), '#/markets/perp?symbol=BTCUSDT&market=perp')
  assert.equal(pageHref('perp', 'market=spot'), '#/markets/perp?market=spot', 'an explicit market wins over the default')
  assert.equal(pageHref('crypto', { symbol: 'BTCUSDT' }), '#/markets/crypto?symbol=BTCUSDT')
})

test('breadcrumbs, highlight and subnav share one source', () => {
  const cases = {
    portfolio: ['持仓', 'portfolio'],
    sim: ['持仓', 'portfolio'],
    calendar: ['持仓', 'portfolio'],
    backtest: ['策略', 'strategy'],
    signals: ['策略', 'strategy'],
    'temperature-lab': ['研究', 'research'],
    notes: ['研究', 'research'],
    ai: ['研究', 'research'],
    history: ['研究', 'research'],
    research: ['研究', 'research'],
    factors: ['研究', 'research'],
    combo: ['研究', 'research'],
    funds: ['A股', 'watch'],
    quote: ['A股', 'watch'],
    us: ['美股', 'us'],
    crypto: ['加密', 'markets'],
    perp: ['加密', 'markets'],
    predict: ['加密', 'markets'],
    plugins: ['系统', 'system'],
    settings: ['系统', 'system'],
  }
  for (const [path, [group, key]] of Object.entries(cases)) {
    assert.equal(breadcrumbGroup(path), group, `${path} breadcrumb`)
    assert.equal(activeWorkspaceKey(path), key, `${path} highlight`)
    assert.ok(visibleSubpages(key, allOn).some((page) => page.path === path), `${path} reachable from its workspace`)
  }
  assert.equal(breadcrumbLabel('quote'), '看盘')
  assert.equal(breadcrumbLabel('perp'), '永续')
  assert.equal(breadcrumbLabel('us'), '美股')
})

test('sub pages filter by module switches', () => {
  const paths = (key, modules = allOn) => visibleSubpages(key, modules).map((page) => page.path)
  assert.deepEqual(paths('watch'), ['quote', 'funds'])
  assert.deepEqual(paths('strategy'), ['signals', 'backtest'], 'V14: track record overview first')
  assert.deepEqual(paths('strategy', allOff), ['signals'])
  assert.deepEqual(paths('portfolio'), ['sim', 'portfolio', 'calendar'])
  assert.deepEqual(paths('portfolio', { ...allOn, portfolio: false }), ['sim'], 'sim stays reachable when portfolio is off')
  assert.deepEqual(paths('portfolio', allOff), [])
  assert.deepEqual(paths('research'), ['research', 'valuation', 'history', 'temperature-lab', 'factors', 'combo', 'ai', 'notes'], 'v4 P5: crypto and Polymarket left the research menu')
  assert.deepEqual(paths('research', allOff), ['research', 'valuation', 'history', 'factors', 'ai'], 'research home, valuation, valuation history, factors and AI stay with every module off')
  assert.deepEqual(paths('markets'), ['crypto', 'perp', 'predict'])
  assert.deepEqual(paths('markets', { ...allOn, predict: false }), ['crypto', 'perp'])
  assert.deepEqual(paths('markets', { ...allOn, crypto: false }), ['predict'], 'perp follows the crypto module')
  assert.deepEqual(paths('markets', defaultModules()), [], 'crypto and Polymarket are off by default')
  assert.deepEqual(paths('system', allOff), ['data', 'plugins', 'settings'])
  assert.deepEqual(paths('us'), ['us'])
  assert.deepEqual(paths('us', { ...allOn, [NAV_US_KEY]: false }), [], 'no US plugin: no US page in the navigation')
})

test('v5 W2: single-page workspaces render no sub navigation (plan 7.2 item 8)', () => {
  const subnav = (path, modules = allOn) => subnavPages(path, modules).map((page) => page.path)
  for (const path of ['overview', 'cloud', 'news', 'screener', 'us']) assert.deepEqual(subnav(path), [], `${path} has a single page`)
  assert.deepEqual(subnav('quote'), ['quote', 'funds'], 'pages waiting for the W11 merge keep their entries')
  assert.deepEqual(subnav('backtest'), ['signals', 'backtest'])
  assert.deepEqual(subnav('signals', allOff), [], 'backtest off: the strategy workspace has one page left')
  assert.deepEqual(subnav('crypto', { ...allOn, predict: false }), ['crypto', 'perp'])
  assert.deepEqual(subnav('nope'), [])
})

test('v5 W2: the market group capsule holds A股, 美股 and 加密 and never collapses', () => {
  const shape = (modules) => topNavSections(topNavItems(modules).filter((item) => item.display !== 'icon'))
    .map((section) => (section.kind === 'market' ? `[${section.items.map((item) => item.label).join(' ')}]` : section.item.label))
  assert.deepEqual(shape(allOn), ['今日', '[A股 美股 加密]', '云图', '选股', '资讯', '策略', '持仓', '研究'])
  assert.deepEqual(shape({ ...allOn, [NAV_US_KEY]: false }), ['今日', '[A股 加密]', '云图', '选股', '资讯', '策略', '持仓', '研究'])
  assert.deepEqual(shape(allOff), ['今日', '[A股]', '云图', '选股', '资讯', '策略', '持仓', '研究'], 'only A股 left: still a market group')
  assert.deepEqual(shape(defaultModules()), ['今日', '[A股]', '云图', '选股', '资讯', '策略', '持仓', '研究'])
})

test('v5 W2: the US entry follows the US plugin, like the watch page tab', () => {
  assert.equal(navModules(allOff, undefined, true)[NAV_US_KEY], true)
  assert.equal(navModules(allOff, undefined, false)[NAV_US_KEY], undefined)
  assert.equal(navModules(allOff, undefined)[NAV_US_KEY], undefined, 'unknown yet: hidden')
  const keys = (modules) => topNavItems(modules).map((item) => item.key)
  assert.ok(keys(navModules(allOff, undefined, true)).includes('us'))
  assert.ok(!keys(navModules(allOff, undefined, false)).includes('us'))
  assert.equal(clicksToReach('us', navModules(allOff, undefined, true)), 1, 'U4: one click on the top bar')
  assert.equal(clicksToReach('us', allOff), Infinity)
  // 深链不受影响：没装插件也能打开 #/us，由页面说明缺什么（不是“模块未启用”）。
  assert.equal(disabledModuleOf('us', allOff), null)
  assert.equal(resolveHash('#/us?code=QQQ').page, 'us')
  const both = navModules({ ...allOn, [NAV_US_KEY]: undefined }, false, true)
  assert.equal(both.predict, false, 'Polymarket gating still applies')
  assert.equal(both[NAV_US_KEY], true)
})

test('the nine core first-level entries stay visible even when their modules are off; markets only when it has pages', () => {
  for (const modules of [allOn, allOff, defaultModules()]) {
    const items = topNavItems(modules)
    assert.deepEqual(items.filter((item) => item.key !== 'markets' && item.key !== 'us').map((item) => item.key), ['today', 'watch', 'cloud', 'screener', 'news', 'strategy', 'portfolio', 'research', 'system'])
    for (const item of items) assert.equal(item.href, pageHref(item.entry))
  }
  const keys = (modules) => topNavItems(modules).map((item) => item.key)
  assert.ok(keys(allOn).includes('markets'))
  assert.equal(topNavItems(allOn).length, 11)
  assert.ok(!keys(allOff).includes('markets'), 'crypto and predict both off: the markets entry is hidden')
  assert.ok(!keys(defaultModules()).includes('markets'), 'default modules: hidden until switched on in settings')
  assert.ok(keys({ ...allOff, predict: true }).includes('markets'), 'Polymarket alone keeps the entry')
  const markets = (modules) => topNavItems(modules).find((item) => item.key === 'markets')
  assert.equal(markets(allOn).entry, 'crypto')
  assert.equal(markets(allOn).href, '#/markets/crypto')
  assert.equal(markets({ ...allOff, predict: true }).entry, 'predict')
  assert.deepEqual(keys(allOn).slice(0, 4), ['today', 'watch', 'us', 'markets'], 'v5: crypto sits in the market group after A股 and 美股')
  const off = Object.fromEntries(topNavItems(allOff).map((item) => [item.key, item]))
  assert.equal(off.portfolio.entry, 'sim', 'all modules off: entry shows the enable notice')
  assert.deepEqual(off.portfolio.items, [])
  assert.equal(off.strategy.entry, 'signals', 'backtest off: strategy still lands on the track record overview')
  const on = Object.fromEntries(topNavItems(allOn).map((item) => [item.key, item]))
  assert.equal(on.strategy.entry, 'signals')
  assert.equal(on.portfolio.entry, 'sim', 'V15: #/portfolio lands on holdings and the paper account')
  assert.equal(topNavItems({ ...allOn, sim: false }).find((item) => item.key === 'portfolio').entry, 'portfolio')
  assert.equal(topNavItems({ ...allOn, portfolio: false }).find((item) => item.key === 'portfolio').entry, 'sim')
})

test('every first-level page is one click away; menus and sub pages two', () => {
  for (const modules of [allOn, allOff]) {
    for (const item of topNavItems(modules).filter((nav) => nav.display === 'primary' && nav.items.length)) {
      assert.equal(clicksToReach(item.entry, modules), 1, `${item.key} entry`)
    }
  }
  for (const page of PAGE_META) assert.ok(clicksToReach(page.path, allOn) <= 2, `${page.path} needs ${clicksToReach(page.path, allOn)} clicks`)
  for (const page of PAGE_META.filter((item) => !item.moduleKey && !item.navGate)) assert.ok(clicksToReach(page.path, allOff) <= 2, `${page.path} always reachable`)
  for (const path of ['overview', 'cloud', 'quote', 'news', 'screener', 'signals', 'sim']) assert.equal(clicksToReach(path, allOn), 1, path)
  assert.equal(clicksToReach('portfolio', allOn), 2)
  assert.equal(clicksToReach('backtest', allOn), 2)
  assert.equal(clicksToReach('signals', allOff), 1)
  assert.equal(clicksToReach('ai', allOn), 2)
  assert.equal(clicksToReach('research', allOn), 2, 'research home is the first item of the research menu')
  assert.equal(clicksToReach('factors', allOff), 2)
  assert.equal(clicksToReach('settings', allOn), 2)
  assert.equal(clicksToReach('sim', allOff), Infinity)
  // v4 P5（S17）→ v5：加密在市场组里，1 次点击可达（1280 宽度下也不再折叠）。
  assert.equal(clicksToReach('crypto', allOn), 1)
  assert.equal(clicksToReach('us', allOn), 1)
  assert.equal(clicksToReach('perp', allOn), 2)
  assert.equal(clicksToReach('predict', allOn), 2)
  assert.equal(clicksToReach('predict', { ...allOff, predict: true }), 1, 'Polymarket alone: the markets entry lands on it')
  assert.equal(clicksToReach('crypto', allOff), Infinity)
  assert.equal(clicksToReach('predict', navModules(allOn, false)), Infinity, 'Polymarket without a data source is not in the navigation')
})

test('v4 P5: Polymarket without a configured data source is hidden from navigation only', () => {
  assert.deepEqual(navModules(allOn, true), allOn)
  assert.equal(navModules(allOn, true).predict, true)
  assert.equal(navModules(allOn, false).predict, false)
  assert.equal(navModules(allOn, undefined).predict, false, 'unknown yet: hidden, so the entry never pops in and out')
  assert.equal(navModules(allOn, false).crypto, true, 'other modules untouched')
  assert.deepEqual(navModules(allOff, false), allOff)
  assert.deepEqual(navModules(allOff, undefined), allOff)
  assert.equal(allOn.predict, true, 'the input is not mutated')
  // 只隐藏 Polymarket 子页：加密还开着时入口仍在；Polymarket 是唯一子页时整个入口隐藏。
  assert.deepEqual(visibleSubpages('markets', navModules(allOn, false)).map((page) => page.path), ['crypto', 'perp'])
  assert.ok(!topNavItems(navModules({ ...allOn, crypto: false }, false)).some((item) => item.key === 'markets'))
  assert.ok(!topNavItems(navModules({ ...allOn, crypto: false }, undefined)).some((item) => item.key === 'markets'))
  assert.ok(topNavItems(navModules({ ...allOn, crypto: false }, true)).some((item) => item.key === 'markets'))
  // 深链不受影响：页面按真实模块开关判断，模块开着就照常打开。
  assert.equal(disabledModuleOf('predict', allOn), null)
  assert.ok(isPageEnabled('predict', allOn))
  assert.equal(resolveHash('#/predict/some-event-slug').page, 'predict')
})

test('v5 W2: nothing folds into "more" any more; research stays its own menu', () => {
  assert.ok(WORKSPACES.every((ws) => !('foldable' in ws)))
  assert.equal(topNavItems(allOn).find((item) => item.key === 'research').display, 'menu')
})

test('deep links to a disabled module report the module instead of redirecting', () => {
  assert.equal(disabledModuleOf('sim', { ...allOn, sim: false }), 'sim')
  assert.equal(disabledModuleOf('sim', allOn), null)
  assert.equal(disabledModuleOf('calendar', { portfolio: false }), 'portfolio')
  assert.equal(disabledModuleOf('temperature-lab', { backtest: false }), 'backtest')
  assert.equal(disabledModuleOf('combo', { backtest: false }), 'backtest')
  assert.equal(disabledModuleOf('research', {}), null)
  assert.equal(disabledModuleOf('crypto', defaultModules()), 'crypto', 'crypto deep links show the enable notice by default')
  assert.equal(disabledModuleOf('perp', defaultModules()), 'crypto', 'the perp page follows the crypto module')
  assert.equal(disabledModuleOf('predict', defaultModules()), 'predict')
  assert.equal(resolveHash('#/research/crypto').page, 'crypto', 'old research bookmarks still reach the page (and its enable notice)')
  assert.equal(disabledModuleOf('overview', {}), null, 'always-on pages are never disabled')
  assert.equal(disabledModuleOf('news', {}), null)
  assert.equal(disabledModuleOf('nope', {}), null)
})

test('module catalog is shared and includes TDX home cards', () => {
  const keys = MODULE_DEFS.map((def) => def.key)
  for (const key of ['backtest', 'portfolio', 'sim', 'notes', 'crypto', 'predict', 'tdxUnusual', 'tdxTopBoard']) assert.ok(keys.includes(key), key)
  for (const page of PAGE_META.filter((item) => item.moduleKey)) assert.ok(keys.includes(page.moduleKey), `${page.path} module defined`)
  assert.equal(defaultModules().tdxUnusual, true)
  assert.deepEqual(withModuleDefaults({ tdxUnusual: false, futureModule: true }).futureModule, true)
  assert.equal(withModuleDefaults({ tdxUnusual: false }).tdxUnusual, false)
})

test('minimal mode turns off every known module but keeps unknown future keys', () => {
  const next = minimalModules({ backtest: true, tdxTopBoard: true, futureModule: true })
  for (const def of MODULE_DEFS) assert.equal(next[def.key], false, def.key)
  assert.equal(next.futureModule, true)
})

test('V3: modules default off like the backend, so their deep links show the enable notice', () => {
  assert.equal(disabledModuleOf('sim', defaultModules()), 'sim', 'simulated trading is off by default, matching the backend')
  assert.equal(disabledModuleOf('sim', { ...defaultModules(), sim: true }), null)
  assert.equal(disabledModuleOf('calendar', { portfolio: false }), 'portfolio')
  assert.equal(disabledModuleOf('overview', {}), null, 'always-on pages are never disabled')
  assert.equal(disabledModuleOf('nope', {}), null)
})
