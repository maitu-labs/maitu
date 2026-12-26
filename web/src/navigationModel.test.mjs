import assert from 'node:assert/strict'
import test from 'node:test'
import {
  HOME_STRATEGY_KEY, LEGACY_ROUTES, MERGED_ROUTES, PAGE_META, STRATEGY_COMPAT_ROUTES, SUB_ROUTE_ALIASES, WORKSPACES, activeWorkspaceKey, breadcrumbGroup, breadcrumbLabel, clicksToReach, disabledModuleOf,
  NAV_US_KEY, isPageEnabled, isPageHash, navModules, pageHref, resolveHash, segmentPages, subnavPages, topNavItems, topNavSections, visibleSubpages,
} from './navigationModel.ts'
import { MODULE_DEFS, defaultModules, minimalModules, withModuleDefaults } from './moduleCatalog.ts'

const allOn = { backtest: true, portfolio: true, sim: true, notes: true, crypto: true, predict: true, [NAV_US_KEY]: true }
const allOff = { backtest: false, portfolio: false, sim: false, notes: false, crypto: false, predict: false }

test('every page belongs to exactly one workspace and all 21 routes are declared once', () => {
  assert.equal(PAGE_META.length, 21, 'v6-W7: the old strategy backtest page is gone')
  const declared = WORKSPACES.flatMap((ws) => ws.pages)
  assert.equal(new Set(declared).size, declared.length, 'no page listed twice')
  // v6-W3：策略页的占位路由（standalone）不进工作区分段，只从链接进入；v6-W6 起策略库进分段并成为默认落点。
  const standalone = PAGE_META.filter((page) => page.standalone).map((page) => page.path)
  assert.deepEqual(standalone, ['strategy-edit', 'strategy-new', 'strategy-tools'])
  assert.deepEqual([...declared].sort(), PAGE_META.filter((page) => !page.standalone).map((page) => page.path).sort())
  for (const page of PAGE_META) {
    if (page.standalone) {
      assert.ok(!declared.includes(page.path), `${page.path} is standalone`)
      continue
    }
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
  assert.ok(routeOf.library.startsWith('strategy') && routeOf.signals.startsWith('strategy'))
  assert.equal(routeOf.backtest, undefined, 'v6-W7: the old strategy backtest page is gone')
  assert.ok(['portfolio', 'sim'].every((path) => routeOf[path].startsWith('portfolio')))
  assert.ok(['valuation', 'factors', 'notes'].every((path) => routeOf[path].startsWith('research/')))
  assert.deepEqual([routeOf.crypto, routeOf.predict], ['markets/crypto', 'markets/predict'])
  // v5 W11（方案 5.3）：被合并的 8 页不再是路由页。
  for (const gone of ['funds', 'calendar', 'research', 'history', 'temperature-lab', 'combo', 'ai', 'perp']) assert.equal(routeOf[gone], undefined, gone)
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
    '#/funds': ['quote', '#/watch?cat=fund&sub=otc'],
    '#/watch': ['quote', '#/watch'],
    '#/screener': ['screener', '#/screener'],
    '#/backtest': ['library', '#/strategy/library'],
    '#/signals': ['signals', '#/strategy/signals'],
    '#/strategy': ['library', '#/strategy/library'],
    '#/library': ['library', '#/strategy/library'],
    '#/history': ['valuation', '#/research/valuation?tab=history'],
    '#/temperature-lab': ['strategy-tools', '#/strategy/tools?tool=lab'],
    '#/notes': ['notes', '#/research/notes'],
    '#/crypto': ['crypto', '#/markets/crypto'],
    '#/perp': ['crypto', '#/markets/crypto'],
    '#/predict': ['predict', '#/markets/predict'],
    '#/global': ['crypto', '#/markets/crypto'],
    '#/research/crypto': ['crypto', '#/markets/crypto'],
    '#/research/predict': ['predict', '#/markets/predict'],
    '#/research/global': ['crypto', '#/markets/crypto'],
    '#/markets': ['crypto', '#/markets/crypto'],
    '#/markets/perp': ['crypto', '#/markets/crypto'],
    '#/research': ['valuation', '#/research/valuation'],
    '#/factors': ['factors', '#/research/factors'],
    '#/combo': ['strategy-tools', '#/strategy/tools?tool=combo'],
    '#/portfolio': ['sim', '#/portfolio'],
    '#/portfolio/sim': ['sim', '#/portfolio'],
    '#/portfolio/plans': ['portfolio', '#/portfolio/plans'],
    '#/sim': ['sim', '#/portfolio'],
    '#/calendar': ['news', '#/news?tab=calendar'],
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
  // 别名表里的每个旧首段都指向一个真实页面路由，或 v5 W11 的合并跳转源（跳转表只查一次，不链式）。
  for (const [old, next] of Object.entries({ ...LEGACY_ROUTES, ...SUB_ROUTE_ALIASES })) {
    assert.ok(PAGE_META.some((page) => page.route === next) || next in MERGED_ROUTES || STRATEGY_COMPAT_ROUTES.includes(next), `${old} → ${next} is a real route or a merged route`)
  }
  // 页面键都可以作为 hash 打开；#/portfolio 例外：V15 起它就是合并后的“组合与模拟盘”落地页，目标组合带 ?id= 时仍直达。
  // v6-W3：策略页的占位路由（standalone）只认规范地址 #/strategy/…，页面键不当短地址。
  for (const page of PAGE_META.filter((item) => item.path !== 'news' && item.path !== 'portfolio' && !item.standalone)) {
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
    // v6-W7（方案 5.2）：旧“策略回测”页的地址跳到策略编辑页、一句话建策略或高级工具。
    '#/backtest?workbench=custom&strategy=7': ['strategy-edit', '#/strategy/edit?key=cs%3A7', []],
    '#/strategy?workbench=custom&strategy=7': ['strategy-edit', '#/strategy/edit?key=cs%3A7', []],
    '#/strategy?workbench=rotation': ['strategy-new', '#/strategy/new?kind=rotation', []],
    '#/backtest?workbench=combo': ['strategy-tools', '#/strategy/tools?tool=combo', []],
    '#/strategy/backtest?workbench=combo': ['strategy-tools', '#/strategy/tools?tool=combo', []],
    '#/strategy?workbench=combo': ['strategy-tools', '#/strategy/tools?tool=combo', []],
    '#/strategy/backtest?workbench=lab': ['strategy-tools', '#/strategy/tools?tool=lab', []],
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
    '#/markets/perp?symbol=BTCUSDT': ['crypto', '#/markets/crypto?symbol=BTCUSDT', []],
    '#/markets/perp?symbol=BTCUSDT&market=spot': ['crypto', '#/markets/crypto?symbol=BTCUSDT&market=spot', []],
    '#/portfolio?id=3': ['portfolio', '#/portfolio/plans?id=3', []],
    '#/portfolio/sim?action=rebalance': ['sim', '#/portfolio?action=rebalance', []],
    '#/sim?action=rebalance': ['sim', '#/portfolio?action=rebalance', []],
    '#/sim?code=600519&name=%E8%8C%85%E5%8F%B0&action=buy': ['sim', '#/portfolio?code=600519&name=%E8%8C%85%E5%8F%B0&action=buy', []],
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

test('new watch routes accept kind/code and a bare code; the old funds route wins over the code slot', () => {
  assert.deepEqual(resolveHash('#/watch/stock/600519').rest, ['stock', '600519'])
  assert.deepEqual(resolveHash('#/watch/600519').rest, ['600519'])
  assert.equal(resolveHash('#/watch/funds').page, 'quote')
  assert.equal(resolveHash('#/watch/funds').canonical, '#/watch?cat=fund&sub=otc')
  // 场外基金旧页没读过 code：带 code 的旧链接按场外基金打开那一只，不会当成同代码的 A 股（000001 平安银行）。
  assert.equal(resolveHash('#/watch/funds?code=000001').canonical, '#/watch?cat=fund&sub=otc&kind=ofund&code=000001')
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
  // v5 W11：研究首页删除，#/research 与未知研究子路由都回落到估值与温度计。
  assert.equal(resolveHash('#/research').page, 'valuation')
  assert.ok(resolveHash('#/research').bare)
  assert.equal(resolveHash('#/research/nope').page, 'valuation')
  assert.equal(resolveHash('#/research/nope?x=1').canonical, '#/research/valuation?x=1')
  assert.deepEqual(resolveHash('#/research/nope').rest, [])
  assert.equal(resolveHash('#/system/unknown?x=1').canonical, '#/system/data?x=1')
})

test('pageHref builds canonical links with optional queries', () => {
  assert.equal(pageHref('strategy-tools', 'tool=lab'), '#/strategy/tools?tool=lab')
  assert.equal(pageHref('settings', { tab: 'ai' }), '#/system/settings?tab=ai')
  assert.equal(pageHref('quote', new URLSearchParams({ kind: 'stock', code: '600519' })), '#/watch?kind=stock&code=600519')
  assert.equal(pageHref('overview', ''), '#/today')
  assert.equal(pageHref('nope'), '#/today')
  assert.equal(pageHref('perp'), '#/today', 'v5 W11: merged pages have no page key any more')
  assert.equal(pageHref('crypto', { symbol: 'BTCUSDT' }), '#/markets/crypto?symbol=BTCUSDT')
})

test('breadcrumbs, highlight and subnav share one source', () => {
  const cases = {
    portfolio: ['持仓', 'portfolio'],
    sim: ['持仓', 'portfolio'],
    library: ['策略', 'strategy'],
    signals: ['策略', 'strategy'],
    notes: ['研究', 'research'],
    valuation: ['研究', 'research'],
    factors: ['研究', 'research'],
    quote: ['A股', 'watch'],
    us: ['美股', 'us'],
    crypto: ['加密', 'markets'],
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
  assert.equal(breadcrumbLabel('us'), '美股')
})

test('sub pages filter by module switches', () => {
  const paths = (key, modules = allOn) => visibleSubpages(key, modules).map((page) => page.path)
  assert.deepEqual(paths('watch'), ['quote'], 'v5 W11: OTC funds live in the watch list, A股 has a single page')
  assert.deepEqual(paths('strategy'), ['library', 'signals'], 'v6-W7: strategy library and signal performance only')
  assert.deepEqual(paths('strategy', allOff), ['signals'])
  assert.deepEqual(paths('portfolio'), ['sim', 'portfolio'])
  assert.deepEqual(paths('portfolio', { ...allOn, portfolio: false }), ['sim'], 'sim stays reachable when portfolio is off')
  assert.deepEqual(paths('portfolio', allOff), [])
  assert.deepEqual(paths('research'), ['valuation', 'factors', 'notes'], 'v5 W11 (D4): the research menu has 3 items')
  assert.deepEqual(paths('research', allOff), ['valuation', 'factors'], 'valuation and factors stay with every module off')
  assert.deepEqual(paths('markets'), ['crypto', 'predict'], 'v5 W11: perp lives inside the crypto page')
  assert.deepEqual(paths('markets', { ...allOn, predict: false }), ['crypto'])
  assert.deepEqual(paths('markets', { ...allOn, crypto: false }), ['predict'])
  assert.deepEqual(paths('markets', defaultModules()), [], 'crypto and Polymarket are off by default')
  assert.deepEqual(paths('system', allOff), ['data', 'plugins', 'settings'])
  assert.deepEqual(paths('us'), ['us'])
  assert.deepEqual(paths('us', { ...allOn, [NAV_US_KEY]: false }), [], 'no US plugin: no US page in the navigation')
})

test('v5 W2: single-page workspaces render no sub navigation (plan 7.2 item 8)', () => {
  const subnav = (path, modules = allOn) => subnavPages(path, modules).map((page) => page.path)
  for (const path of ['overview', 'cloud', 'news', 'screener', 'us']) assert.deepEqual(subnav(path), [], `${path} has a single page`)
  assert.deepEqual(subnav('quote'), [], 'v5 W11: OTC funds merged, the A股 page starts right under the top bar')
  assert.deepEqual(subnav('library'), ['library', 'signals'])
  assert.deepEqual(subnav('signals', allOff), [], 'backtest off: the strategy workspace has one page left')
  // v5 W11b：“加密行情 ｜ Polymarket”画在页内（加密页左栏顶部、Polymarket 页头），外壳不再给加密工作区画二级导航。
  assert.deepEqual(subnav('crypto'), [])
  assert.deepEqual(subnav('predict'), [])
  assert.deepEqual(segmentPages('crypto', allOn).map((page) => page.path), ['crypto', 'predict'])
  assert.deepEqual(segmentPages('predict', allOn).map((page) => page.path), ['crypto', 'predict'])
  assert.deepEqual(segmentPages('crypto', { ...allOn, predict: false }), [], 'only one page left: no segment')
  assert.deepEqual(segmentPages('crypto', navModules(allOn, false)).map((page) => page.path), [], 'Polymarket without a data source is not listed')
  assert.deepEqual(segmentPages('sim', allOn).map((page) => page.path), ['sim', 'portfolio'])
  assert.deepEqual(segmentPages('library', allOn).map((page) => page.path), subnav('library'), 'other workspaces: same pages as the shell sub navigation')
  assert.deepEqual(segmentPages('nope', allOn), [])
  // v5 W11：持仓页自己画“模拟盘 ｜ 目标组合”分段（W10 的 PortfolioSegment），外壳不再叠一条二级导航。
  assert.deepEqual(subnav('sim'), [])
  assert.deepEqual(subnav('portfolio'), [])
  assert.deepEqual(WORKSPACES.filter((ws) => ws.ownSegments).map((ws) => ws.key), ['markets', 'portfolio'])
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
  assert.equal(on.strategy.entry, 'library', 'v6-W6: strategy lands on the library')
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
  for (const path of ['overview', 'cloud', 'quote', 'news', 'screener', 'library', 'sim']) assert.equal(clicksToReach(path, allOn), 1, path)
  assert.equal(clicksToReach('signals', allOn), 2)
  assert.equal(clicksToReach('portfolio', allOn), 2)
  assert.equal(clicksToReach('strategy-edit', allOn), 2)
  assert.equal(clicksToReach('signals', allOff), 1)
  assert.equal(clicksToReach('valuation', allOn), 2, 'valuation is the first item of the research menu')
  assert.equal(clicksToReach('notes', allOn), 2)
  assert.equal(clicksToReach('factors', allOff), 2)
  assert.equal(clicksToReach('settings', allOn), 2)
  assert.equal(clicksToReach('sim', allOff), Infinity)
  // v4 P5（S17）→ v5：加密在市场组里，1 次点击可达（1280 宽度下也不再折叠）。
  assert.equal(clicksToReach('crypto', allOn), 1)
  assert.equal(clicksToReach('us', allOn), 1)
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
  assert.deepEqual(visibleSubpages('markets', navModules(allOn, false)).map((page) => page.path), ['crypto'])
  assert.ok(!topNavItems(navModules({ ...allOn, crypto: false }, false)).some((item) => item.key === 'markets'))
  assert.ok(!topNavItems(navModules({ ...allOn, crypto: false }, undefined)).some((item) => item.key === 'markets'))
  assert.ok(topNavItems(navModules({ ...allOn, crypto: false }, true)).some((item) => item.key === 'markets'))
  // 深链不受影响：页面按真实模块开关判断，模块开着就照常打开。
  assert.equal(disabledModuleOf('predict', allOn), null)
  assert.ok(isPageEnabled('predict', allOn))
  assert.equal(resolveHash('#/predict/some-event-slug').page, 'predict')
})

test('v11 P5：研究只剩两页时顶栏直接点进去、页头两个分段；开着研究笔记的实例下拉三项不变', () => {
  const research = (modules) => topNavItems(modules).find((item) => item.key === 'research')
  for (const modules of [defaultModules(), allOff]) {
    assert.equal(research(modules).display, 'primary')
    assert.equal(research(modules).href, '#/research/valuation')
    assert.deepEqual(subnavPages('valuation', modules).map((page) => page.label), ['估值与温度计', '因子研究'])
    assert.equal(clicksToReach('valuation', modules), 1)
    assert.equal(clicksToReach('factors', modules), 2)
  }
  assert.equal(research({ ...defaultModules(), notes: true }).display, 'menu')
  assert.deepEqual(research({ ...defaultModules(), notes: true }).items.map((page) => page.path), ['valuation', 'factors', 'notes'])
})

test('v11 P5：出厂默认的顶栏不超过 9 项、没有下拉；目标组合本来就默认关，存过的开关一律不动', () => {
  const bar = topNavItems(defaultModules()).filter((item) => item.display !== 'icon')
  assert.ok(bar.length <= 9)
  assert.ok(bar.every((item) => item.display === 'primary'))
  for (const label of ['云图', '资讯', '选股', '持仓']) assert.ok(bar.some((item) => item.label === label), label)
  assert.equal(defaultModules().portfolio, false)
  // 老用户升级：库里存过的开关原样生效，入口一个不少。
  const upgraded = withModuleDefaults({ portfolio: true, notes: true, sim: true, crypto: true, predict: true })
  assert.deepEqual(visibleSubpages('portfolio', upgraded).map((page) => page.path), ['sim', 'portfolio'])
  assert.deepEqual(visibleSubpages('research', upgraded).map((page) => page.path), ['valuation', 'factors', 'notes'])
  assert.deepEqual(visibleSubpages('markets', upgraded).map((page) => page.path), ['crypto', 'predict'])
})

test('v5 W2: nothing folds into "more" any more; research with notes on stays its own menu', () => {
  assert.ok(WORKSPACES.every((ws) => !('foldable' in ws)))
  assert.equal(topNavItems(allOn).find((item) => item.key === 'research').display, 'menu')
})

test('deep links to a disabled module report the module instead of redirecting', () => {
  assert.equal(disabledModuleOf('sim', { ...allOn, sim: false }), 'sim')
  assert.equal(disabledModuleOf('sim', allOn), null)
  assert.equal(disabledModuleOf('portfolio', { portfolio: false }), 'portfolio')
  assert.equal(disabledModuleOf('library', { backtest: false }), 'backtest')
  assert.equal(disabledModuleOf('strategy-edit', { backtest: false }), 'backtest')
  assert.equal(disabledModuleOf('valuation', {}), null)
  assert.equal(disabledModuleOf('crypto', defaultModules()), 'crypto', 'crypto deep links show the enable notice by default')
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
  assert.equal(disabledModuleOf('portfolio', { portfolio: false }), 'portfolio')
  assert.equal(disabledModuleOf('overview', {}), null, 'always-on pages are never disabled')
  assert.equal(disabledModuleOf('nope', {}), null)
})

// ---- v5 W11（方案 5.3，D4）：已合并页面的旧地址全部跳转 ----

test('v5 W11: every merged page’s old address lands on the right new page and parameters', () => {
  const cases = {
    // 场外基金 → A 股看盘左栏“基金”分类的“场外”分组
    '#/watch/funds': ['quote', '#/watch?cat=fund&sub=otc'],
    '#/funds': ['quote', '#/watch?cat=fund&sub=otc'],
    '#/quote/funds': ['quote', '#/watch?cat=fund&sub=otc'],
    '#/watch/funds?code=110011': ['quote', '#/watch?cat=fund&sub=otc&kind=ofund&code=110011'],
    // 事件日历 → 资讯页“日历”标签
    '#/portfolio/calendar': ['news', '#/news?tab=calendar'],
    '#/calendar': ['news', '#/news?tab=calendar'],
    '#/portfolio/calendar?type=unlock': ['news', '#/news?tab=calendar&type=unlock'],
    // 温度计实验室、母组合 → 策略库“高级工具”（v6-W7，方案 5.2 改写 v5 的跳转目标）
    '#/research/temperature-lab': ['strategy-tools', '#/strategy/tools?tool=lab'],
    '#/temperature-lab': ['strategy-tools', '#/strategy/tools?tool=lab'],
    '#/research/combo': ['strategy-tools', '#/strategy/tools?tool=combo'],
    '#/combo': ['strategy-tools', '#/strategy/tools?tool=combo'],
    '#/research/combo?workbench=custom': ['strategy-tools', '#/strategy/tools?tool=combo'],
    // 估值与历史 → 估值页“历史”标签（旧地址里别的 tab 被覆盖）
    '#/research/history': ['valuation', '#/research/valuation?tab=history'],
    '#/history': ['valuation', '#/research/valuation?tab=history'],
    '#/research/history?tab=brief&range=5y': ['valuation', '#/research/valuation?tab=history&range=5y'],
    // 研究首页 → 估值与温度计
    '#/research': ['valuation', '#/research/valuation'],
    '#/research/': ['valuation', '#/research/valuation'],
    // 永续与资金费率 → 加密行情（交易对、交易所、现货 / 永续都保留）
    '#/markets/perp': ['crypto', '#/markets/crypto'],
    '#/perp': ['crypto', '#/markets/crypto'],
    '#/markets/perp?market=perp&symbol=ETHUSDT': ['crypto', '#/markets/crypto?market=perp&symbol=ETHUSDT'],
    '#/perp?symbol=BTCUSDT&venue=okx': ['crypto', '#/markets/crypto?symbol=BTCUSDT&venue=okx'],
    // 目标组合与定投：路由保留（持仓页的“目标组合”分段）
    '#/portfolio/plans': ['portfolio', '#/portfolio/plans'],
    '#/portfolio?id=3': ['portfolio', '#/portfolio/plans?id=3'],
  }
  for (const [hash, [page, canonical]] of Object.entries(cases)) {
    const resolved = resolveHash(hash)
    assert.equal(resolved.page, page, `${hash} page`)
    assert.equal(resolved.canonical, canonical, `${hash} canonical`)
    assert.equal(resolved.effect, undefined, `${hash} has no side effect`)
    assert.deepEqual(resolved.rest, [], `${hash} drops trailing segments`)
    // 跳转结果本身已是规范地址：再解析一次不变。
    assert.equal(resolveHash(canonical).canonical, canonical, `${canonical} is stable`)
    assert.equal(resolveHash(canonical).page, page)
  }
  // 跳转目标都是真实页面；跳转源都不再是路由页。
  for (const [from, merged] of Object.entries(MERGED_ROUTES)) {
    assert.ok(PAGE_META.some((meta) => meta.path === merged.page), `${from} → ${merged.page}`)
    assert.ok(!PAGE_META.some((meta) => meta.route === from), `${from} is no longer a route`)
  }
})

test('v5 W11: the old AI workbench address opens the “ask AI” drawer full screen instead of a page', () => {
  for (const [hash, session] of [['#/research/ai', 0], ['#/ai', 0], ['#/research/ai?session=5', 5], ['#/ai?session=12', 12], ['#/research/ai?session=x', 0], ['#/research/ai?session=-3', 0]]) {
    const resolved = resolveHash(hash)
    assert.deepEqual(resolved.effect, { type: 'ai-fullscreen', session }, hash)
    // 纯函数不知道“当前页”：落今日，App 改为留在上一页。
    assert.equal(resolved.page, 'overview', hash)
    assert.equal(resolved.canonical, '#/today', hash)
  }
  assert.equal(resolveHash('#/research/valuation').effect, undefined)
})

test('v5 W11: navigation is at most two levels and the research menu has 3 items', () => {
  const research = topNavItems(allOn).find((item) => item.key === 'research')
  assert.deepEqual(research.items.map((page) => page.label), ['估值与温度计', '因子研究', '研究笔记'])
  for (const page of PAGE_META) assert.ok(clicksToReach(page.path, allOn) <= 2, page.path)
  // 研究页的二级导航就是菜单里这 3 项（同一层，不再往下分）。
  assert.deepEqual(subnavPages('factors', allOn).map((page) => page.path), ['valuation', 'factors', 'notes'])
})

test('v6-W3/W6：策略页的 4 个新路由能打开、带查询参数；策略库进分段并是默认落点，其余三个不进分段', () => {
  const cases = {
    '#/strategy/library': ['library', '#/strategy/library'],
    '#/strategy/edit?key=cs:7': ['strategy-edit', '#/strategy/edit?key=cs:7'],
    '#/strategy/new?kind=rule': ['strategy-new', '#/strategy/new?kind=rule'],
    '#/strategy/tools?tool=lab': ['strategy-tools', '#/strategy/tools?tool=lab'],
  }
  for (const [hash, [page, canonical]] of Object.entries(cases)) {
    const resolved = resolveHash(hash)
    assert.equal(resolved.page, page, hash)
    assert.equal(resolved.canonical, canonical, hash)
    assert.equal(activeWorkspaceKey(page), 'strategy')
    assert.equal(breadcrumbGroup(page), '策略')
    // v6-W7：页头分段只剩“策略库 ｜ 信号表现”（旧的“策略回测”删掉）
    assert.deepEqual(subnavPages(page, allOn).map((p) => p.path), ['library', 'signals'])
  }
  // v6-W6：默认落点改成策略库；回测模块关掉时仍落在信号表现
  assert.equal(resolveHash('#/strategy').page, 'library')
  assert.equal(topNavItems(allOn).find((item) => item.key === 'strategy').entry, 'library')
  assert.equal(topNavItems(allOff).find((item) => item.key === 'strategy').entry, 'signals')
  assert.equal(PAGE_META.find((p) => p.path === 'signals').label, '信号表现')
  assert.equal(pageHref('library'), '#/strategy/library')
})

test('v6-W7（方案 5.2）：旧“策略回测”书签全部跳到新位置，跳转结果本身是规范地址', () => {
  const cases = {
    '#/strategy': ['library', '#/strategy/library'],
    '#/strategy/signals': ['signals', '#/strategy/signals'],
    '#/strategy/backtest': ['library', '#/strategy/library'],
    '#/backtest': ['library', '#/strategy/library'],
    '#/strategy/backtest?workbench=thermo': ['strategy-edit', `#/strategy/edit?key=${HOME_STRATEGY_KEY}`],
    '#/strategy/backtest?workbench=custom': ['strategy-new', '#/strategy/new?kind=rule'],
    '#/strategy/backtest?workbench=custom&strategy=12': ['strategy-edit', '#/strategy/edit?key=cs%3A12'],
    '#/strategy/backtest?workbench=rotation&strategy=5': ['strategy-edit', '#/strategy/edit?key=cs%3A5'],
    '#/strategy/backtest?workbench=rotation': ['strategy-new', '#/strategy/new?kind=rotation'],
    '#/strategy/backtest?workbench=multifactor': ['strategy-edit', '#/strategy/edit?kind=multifactor'],
    '#/strategy/backtest?workbench=lab': ['strategy-tools', '#/strategy/tools?tool=lab'],
    '#/strategy/backtest?workbench=combo': ['strategy-tools', '#/strategy/tools?tool=combo'],
    '#/strategy/backtest?workbench=nope': ['library', '#/strategy/library'],
    '#/strategy/backtest?workbench=custom&strategy=-1': ['strategy-new', '#/strategy/new?kind=rule'],
    '#/research/temperature-lab': ['strategy-tools', '#/strategy/tools?tool=lab'],
    '#/research/combo': ['strategy-tools', '#/strategy/tools?tool=combo'],
    '#/portfolio': ['sim', '#/portfolio'],
    '#/portfolio/sim': ['sim', '#/portfolio'],
    '#/portfolio/plans': ['portfolio', '#/portfolio/plans'],
    '#/portfolio?id=3': ['portfolio', '#/portfolio/plans?id=3'],
    // 带预填的旧链接（⌘K“回测这只”、风格罗盘的轮动池、选股“存为多因子策略”）去编辑页新建，预填照带
    '#/strategy/backtest?workbench=custom&target=stock:600519': ['strategy-edit', '#/strategy/edit?kind=rule&target=stock%3A600519'],
    '#/backtest?target=fund:510300': ['strategy-edit', '#/strategy/edit?kind=rule&target=fund%3A510300'],
    '#/backtest?workbench=rotation&universe=510300,159915': ['strategy-edit', '#/strategy/edit?kind=rotation&universe=510300%2C159915'],
    '#/backtest?workbench=multifactor&mf=%7B%22topN%22%3A20%7D': ['strategy-edit', '#/strategy/edit?kind=multifactor&mf=%7B%22topN%22%3A20%7D'],
    // 旧回测参数换掉，别的参数原样保留
    '#/strategy/backtest?workbench=lab&from=2018-01-01': ['strategy-tools', '#/strategy/tools?tool=lab&from=2018-01-01'],
  }
  for (const [hash, [page, canonical]] of Object.entries(cases)) {
    const resolved = resolveHash(hash)
    assert.equal(resolved.page, page, `${hash} page`)
    assert.equal(resolved.canonical, canonical, `${hash} canonical`)
    assert.equal(resolveHash(canonical).canonical, canonical, `${canonical} is stable`)
    assert.equal(resolveHash(canonical).page, page)
  }
  // 跳转源都不再是路由页
  for (const route of STRATEGY_COMPAT_ROUTES) assert.ok(!PAGE_META.some((meta) => meta.route === route), route)
  assert.ok(!PAGE_META.some((meta) => meta.path === 'backtest'), 'no page key backtest')
})
