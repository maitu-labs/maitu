import test from 'node:test'
import assert from 'node:assert/strict'
import {
  watchSearchEntries,
  ACTION_DEFS, actionEntries, arrangePalette, askAIEntry, askAIQuestion, cryptoAddEntries, cryptoAddEntry, filterByMarket, matchScore, nextPaletteMarket, pageEntryScore,
  PAGE_ALIASES, PAGE_SHORTCUTS, pageShortcutEntries, palettePageEntries, paletteMarkets, SECTION_ORDER, securityMarket, settingEntries, settingEntryHref, strategyDraftEntry, strategyEntries, tryChips,
} from './paletteActions.ts'
import { MERGED_ROUTES, PAGE_META, breadcrumbGroup, isPageEnabled, resolveHash } from './navigationModel.ts'
import { defaultModules } from './moduleCatalog.ts'
import { SETTING_ITEMS } from './settings/settingsIndex.ts'

const allPages = new Set(PAGE_META.map((p) => p.path))
const env = (extra = {}) => ({ pages: allPages, ...extra })
const maotai = { kind: 'stock', code: '600519', name: '贵州茅台' }

test('上手搜索仅对在市股票和场内基金给出加自选确认，同码指数排除，重复结果直达看盘', () => {
  const stock = { kind: 'stock', code: '000001', name: '平安银行' }
  const hits = [
    { kind: 'fund', code: '510300', name: '沪深300ETF', watched: true },
    { ...stock, kind: 'index', name: '上证指数' }, { ...stock, kind: 'ofund' }, stock,
    { ...maotai, delisted: true },
  ]
  const results = watchSearchEntries(hits, '000001')
  assert.deepEqual(results.map(r => r.title), ['平安银行 000001', '沪深300ETF 510300'])
  assert.deepEqual(results[0].effect, { type: 'watch-add', target: stock })
  assert.equal(results[1].effect.type, 'href')
  assert.match(results[1].effect.href, /kind=fund&code=510300/)
})

test('匹配打分：标题开头 < 标题包含 < 搜索词 < 去掉“这只”后命中', () => {
  assert.equal(matchScore('回测', '回测这只', ''), 0)
  assert.equal(matchScore('这只', '回测这只', ''), 1)
  assert.equal(matchScore('通知阈值', '资讯弹出阈值', '通知阈值 弹窗'), 2)
  assert.equal(matchScore('回测这只', '策略回测', 'backtest 回测'), 3)
  assert.equal(matchScore('完全无关', '策略回测', 'backtest'), null)
  assert.equal(matchScore('', '任何标题'), 3)
})

test('动作注册表：有当前股票时标题带代码与名称，写操作是 watch-add（执行前确认）', () => {
  const items = actionEntries('加自选', env(), maotai)
  assert.equal(items[0].title, '加入自选：贵州茅台 600519')
  assert.deepEqual(items[0].effect, { type: 'watch-add', target: maotai })
  const backtest = actionEntries('回测这只', env(), maotai)[0]
  assert.equal(backtest.title, '回测这只：贵州茅台 600519')
  assert.equal(backtest.score, 0)
  assert.deepEqual(backtest.effect, { type: 'href', href: '#/strategy/edit?kind=rule&target=stock%3A600519' })
  const alert = actionEntries('告警', env(), maotai)[0]
  assert.deepEqual(alert.effect, { type: 'alert', target: maotai })
})

test('v7-W2：证券写“名称 代码”，除息日的 XD 前缀拆出来不打头', async () => {
  const { targetLabel, securityTag } = await import('./paletteActions.ts')
  assert.equal(targetLabel({ code: '600519', name: 'XD贵州茅台' }), '贵州茅台 600519')
  assert.equal(securityTag({ code: '600519', name: 'XD贵州茅台' }), 'XD')
  assert.equal(targetLabel({ code: '600519', name: '贵州茅台' }), '贵州茅台 600519')
  assert.equal(securityTag({ code: '600519', name: '贵州茅台' }), '')
  assert.equal(targetLabel({ code: '600519', name: '' }), '600519')
  assert.equal(targetLabel({ code: '000001', name: '*ST 某某' }), '*ST 某某 000001')
  const xd = { kind: 'stock', code: '600519', name: 'XD贵州茅台' }
  const xdOrder = actionEntries('', env(), xd, true).find((item) => item.title === '模拟下单：贵州茅台 600519')
  assert.ok(xdOrder)
  // 预填到快捷下单的名称也不带 XD
  assert.equal(new URLSearchParams(xdOrder.effect.href.split('?')[1]).get('name'), '贵州茅台')
})

test('v7-W2：动作组有“模拟下单：贵州茅台 600519”，只打开持仓页并预填快捷下单，不在面板里下单', () => {
  const order = actionEntries('', env(), maotai, true).find((item) => item.key === 'action:sim-order:stock:600519')
  assert.ok(order)
  assert.equal(order.title, '模拟下单：贵州茅台 600519')
  assert.equal(order.effect.type, 'href')
  const href = order.effect.href
  assert.ok(href.startsWith('#/portfolio?'), href)
  const sp = new URLSearchParams(href.split('?')[1])
  assert.equal(sp.get('code'), '600519')
  assert.equal(sp.get('name'), '贵州茅台')
  assert.ok(actionEntries('模拟买入', env(), maotai).some((item) => item.key === 'action:sim-order:stock:600519'))
  // 指数、加密不能下模拟单；模拟盘没开时不列
  assert.ok(!actionEntries('', env(), { kind: 'index', code: '000300', name: '沪深300' }, true).some((item) => item.key.startsWith('action:sim-order')))
  const noSim = new Set([...allPages].filter((p) => p !== 'sim'))
  assert.ok(!actionEntries('模拟下单', env({ pages: noSim }), maotai).some((item) => item.key.startsWith('action:sim-order')))
})

test('动作注册表：没有对象时用兜底标题，不会对空对象执行写操作', () => {
  const items = actionEntries('', env())
  assert.ok(items.every((item) => item.effect.type !== 'watch-add'))
  assert.ok(items.some((item) => item.title.startsWith('加入自选（先打开')))
  assert.ok(items.some((item) => item.title === '新建盯盘告警' && item.effect.type === 'alert' && item.effect.target === undefined))
})

test('按建议调仓只打开模拟盘调仓预览，不直接下单', () => {
  const rebalance = actionEntries('调仓', env()).find((item) => item.key === 'action:rebalance')
  assert.ok(rebalance)
  assert.deepEqual(rebalance.effect, { type: 'href', href: '#/portfolio?action=rebalance' })
  // 注册表里除了“加自选”（watch-add，执行前确认）之外没有任何写接口类的动作。
  const effects = ACTION_DEFS.map((def) => def.effect(maotai, env()).type)
  assert.deepEqual([...new Set(effects)].sort(), ['alert', 'href', 'watch-add'])
})

test('动作按页面可用性隐藏：模拟盘、回测、云图没开或没上线时不列', () => {
  const pages = new Set([...allPages].filter((p) => p !== 'sim' && p !== 'library'))
  const keys = actionEntries('', env({ pages }), maotai, true).map((item) => item.key)
  assert.ok(!keys.some((k) => k.startsWith('action:rebalance')))
  assert.ok(!keys.some((k) => k.startsWith('action:backtest')))
  // 云图（v4 P6 已上线）：页面表里有 cloud 就列，去向带上代码；页面表里没有时不列。
  assert.ok(allPages.has('cloud'), 'v4 P6: the cloud page is part of the navigation')
  const cloud = actionEntries('云图', env(), maotai)
  assert.ok(cloud.length > 0)
  assert.deepEqual(cloud[0].effect, { type: 'href', href: '#/cloud?code=600519' })
  const noCloud = new Set([...allPages].filter((p) => p !== 'cloud'))
  assert.equal(actionEntries('云图', env({ pages: noCloud }), maotai).length, 0)
})

test('搜索命中的证券：只列适用这只的动作，加密交易对不能加自选', () => {
  const btc = { kind: 'crypto', code: 'BTCUSDT', name: '' }
  const keys = actionEntries('btc', env(), btc, true).map((item) => item.key)
  assert.ok(keys.includes('action:alert:crypto:BTCUSDT'))
  assert.ok(!keys.some((k) => k.startsWith('action:watch-add')))
})

test('设置项用 P7 的设置项注册表：通知阈值直达那一行（?item=），键唯一', () => {
  const [top] = settingEntries('通知阈值')
  assert.equal(top.title, '资讯弹出阈值')
  // “通知”是默认分组，不写 ?tab=；其余分组写 ?tab=。
  assert.deepEqual(top.effect, { type: 'href', href: '#/system/settings?item=news.notify.thresholds' })
  assert.equal(settingEntries('AI 模型')[0].effect.href, '#/system/settings?tab=ai&item=ai.provider')
  assert.equal(settingEntries('资讯源')[0].effect.href, '#/system/settings?tab=data&item=news.sources', 'S14：关资讯源一次搜索直达')
  assert.ok(settingEntries('永续').every((e) => e.key.startsWith('setting:crypto.perp')))
  assert.ok(settingEntries('模拟交易').some((e) => e.key === 'setting:module.sim'), 'module switches come from the registry too')
  assert.equal(new Set(settingEntries('设置', undefined, 999).map((s) => s.key)).size, settingEntries('设置', undefined, 999).length)
  assert.deepEqual(settingEntries(''), [])
  assert.equal(settingEntryHref({ key: 'httpProxy' }), '#/system/settings?tab=network&item=httpProxy')
})

test('问 AI：永远有一项；没配置模型时改成“配置 AI”', () => {
  assert.deepEqual(askAIQuestion('问 AI 这只为什么跌'), { explicit: true, question: '这只为什么跌' })
  assert.deepEqual(askAIQuestion('问ai：今天怎么样'), { explicit: true, question: '今天怎么样' })
  assert.deepEqual(askAIQuestion('AI 模型'), { explicit: false, question: 'AI 模型' })
  assert.deepEqual(askAIEntry('问 AI 这只为什么跌', 'yes').effect, { type: 'ask-ai', question: '这只为什么跌' })
  assert.equal(askAIEntry('为什么跌', 'error').title, '问 AI：为什么跌')
  assert.equal(askAIEntry('', 'loading').title, '问 AI（带上当前页面）')
  const off = askAIEntry('为什么跌', 'no')
  assert.match(off.title, /配置 AI/)
  assert.equal(off.effect.type, 'href')
  assert.match(off.effect.href, /tab=ai/)
})

test('分组排序：最好的组在前，问 AI 默认最后、“问 AI …”开头时最前', () => {
  const entry = (section, score, key = `${section}:${score}`) => ({ key, section, title: key, detail: '', effect: { type: 'href', href: '#/x' }, score })
  const ask = askAIEntry('通知阈值', 'yes')
  const list = arrangePalette({ 页面: [entry('页面', 3)], 设置项: [entry('设置项', 2)], 证券: [], '问 AI': [ask] }, '通知阈值')
  assert.deepEqual(list.map((e) => e.section), ['设置项', '页面', '问 AI'])
  const same = arrangePalette({ 页面: [entry('页面', 1)], 动作: [entry('动作', 1)], '问 AI': [ask] }, 'x')
  assert.deepEqual(same.map((e) => e.section), ['页面', '动作', '问 AI'], 'v5 plan 5.4: pages → securities → actions → settings → ask AI on ties')
  const explicit = arrangePalette({ 页面: [entry('页面', 0)], '问 AI': [askAIEntry('问 AI 为什么跌', 'yes')] }, '问 AI 为什么跌')
  assert.equal(explicit[0].section, '问 AI')
  assert.deepEqual(SECTION_ORDER, ['页面', '证券', '动作', '设置项', '问 AI'])
})

test('S19 三个查询：通知阈值命中设置项，回测这只命中动作，问 AI 排第一', () => {
  const ask = (q) => askAIEntry(q, 'yes')
  const pages = (q) => PAGE_META.flatMap((p) => {
    const score = matchScore(q, p.label, p.path)
    return score === null ? [] : [{ key: `page:${p.path}`, section: '页面', title: p.label, detail: '', effect: { type: 'href', href: '#/' }, score }]
  })
  const run = (q) => arrangePalette({ 动作: actionEntries(q, env(), maotai), 页面: pages(q), 设置项: settingEntries(q), '问 AI': [ask(q)] }, q)
  assert.match(run('通知阈值')[0].title, /通知|阈值/)
  assert.match(run('回测这只')[0].title, /^回测这只：贵州茅台 600519/)
  assert.match(run('问 AI 这只为什么跌')[0].title, /^问 AI：这只为什么跌/)
})

test('术语举例：只在当前页面有 A 股或场内基金、且术语能举例时给 subject', async () => {
  const { termExampleSubject, TERM_EXAMPLE_KEYS } = await import('./ui/termExampleModel.ts')
  assert.equal(termExampleSubject('peTTM', { page: 'quote', kind: 'stock', code: '600519' }), 'peTTM:600519')
  assert.equal(termExampleSubject('dividendYield', { page: 'quote', kind: 'fund', code: '510300' }), 'dividendYield:510300')
  assert.equal(termExampleSubject('sharpe', { page: 'quote', kind: 'stock', code: '600519' }), '')
  assert.equal(termExampleSubject('peTTM', { page: 'quote', kind: 'index', code: '000300' }), '')
  assert.equal(termExampleSubject('peTTM', { page: 'overview' }), '')
  assert.equal(termExampleSubject('peTTM', undefined), '')
  // 能举例的术语都在术语表里（键与服务端 insight_term.go 一致）。
  const { GLOSSARY } = await import('./glossary.ts')
  for (const key of TERM_EXAMPLE_KEYS) assert.ok(key in GLOSSARY, key)
})

// ---- v5 W2（方案 5.4）----

const pageEntries = (q, pages = PAGE_META) => pages.flatMap((p) => {
  const score = pageEntryScore(q, { path: p.path, label: p.label })
  return score === null ? [] : [{ key: `page:${p.path}`, section: '页面', title: p.label, detail: '', effect: { type: 'href', href: `#/${p.route}` }, score }]
})
const usHit = (code, name) => ({ key: `security:us:${code}`, section: '证券', title: `${code} ${name}`, detail: '美股', effect: { type: 'href', href: `#/us?code=${code}` }, score: 0 })

test('U4：输入“美股”时第一条是美股页（页面名称或别名命中时置顶）', () => {
  for (const q of ['美股', 'us', 'US', 'meigu', '美股看盘']) {
    const list = arrangePalette({ 证券: [usHit('USO', 'United States Oil Fund')], 页面: pageEntries(q), 动作: actionEntries(q, env()), '问 AI': [askAIEntry(q, 'yes')] }, q)
    assert.equal(list[0].key, 'page:us', q)
    assert.equal(list[0].effect.href, '#/us')
  }
  // 只认完全相同：前缀不置顶，证券照常在前。
  assert.equal(pageEntryScore('美', { path: 'us', label: '美股看盘' }), 0)
  assert.equal(pageEntryScore('u', { path: 'us', label: '美股看盘' }), 2)
  const prefix = arrangePalette({ 证券: [usHit('UBER', 'Uber')], 页面: pageEntries('ub') }, 'ub')
  assert.equal(prefix[0].section, '证券')
})

test('页面别名：加密、日历、参数网格、持仓都能一步找到页面', () => {
  const first = (q) => arrangePalette({ 页面: [...pageEntries(q), ...pageShortcutEntries(q, allPages)], 动作: actionEntries(q, env()), 设置项: settingEntries(q) }, q)[0]
  assert.equal(first('加密').key, 'page:crypto')
  assert.equal(first('crypto').key, 'page:crypto')
  // v5 W11：日历、参数网格是合并后的去处，直达新位置的标签或工作台。
  assert.equal(first('日历').key, 'shortcut:calendar')
  assert.equal(first('日历').effect.href, '#/news?tab=calendar')
  assert.equal(first('参数网格').key, 'shortcut:lab')
  assert.equal(first('参数网格').effect.href, '#/strategy/tools?tool=lab')
  assert.equal(first('持仓').key, 'page:sim')
  assert.equal(first('A股').key, 'page:quote')
  for (const [path, aliases] of Object.entries(PAGE_ALIASES)) {
    assert.ok(allPages.has(path), `${path} is a page`)
    assert.ok(aliases.length > 0)
  }
  // 页面没启用（不在导航里）时调用方不传它，别名也就不会命中。
  assert.equal(pageEntries('美股', PAGE_META.filter((p) => p.path !== 'us')).some((e) => e.key === 'page:us'), false)
})

test('证券的市场过滤：Tab 往后、Shift+Tab 往前，只在有多个市场时出现', () => {
  assert.deepEqual(paletteMarkets({ us: true, crypto: true }), ['all', 'cn', 'us', 'crypto'])
  assert.deepEqual(paletteMarkets({ us: false, crypto: true }), ['all', 'cn', 'crypto'])
  assert.deepEqual(paletteMarkets({ us: false, crypto: false }), ['all'], 'A 股 only: no filter row')
  const markets = paletteMarkets({ us: true, crypto: true })
  assert.equal(nextPaletteMarket('all', markets), 'cn')
  assert.equal(nextPaletteMarket('crypto', markets), 'all', 'wraps around')
  assert.equal(nextPaletteMarket('all', markets, true), 'crypto', 'Shift+Tab goes back')
  assert.equal(nextPaletteMarket('us', ['all', 'cn']), 'all', 'a market that went away resets to all')
  assert.equal(nextPaletteMarket('all', ['all']), 'all')
  assert.equal(securityMarket('stock'), 'cn')
  assert.equal(securityMarket('fund'), 'cn')
  assert.equal(securityMarket('ofund'), 'cn')
  assert.equal(securityMarket('index'), 'cn')
  assert.equal(securityMarket('us'), 'us')
  assert.equal(securityMarket('crypto'), 'crypto')
  const items = [{ kind: 'stock', code: '600519' }, { kind: 'us', code: 'BABA' }, { kind: 'crypto', code: 'BTCUSDT' }, { kind: 'index', code: '000300' }]
  assert.deepEqual(filterByMarket(items, 'all').map((i) => i.code), ['600519', 'BABA', 'BTCUSDT', '000300'])
  assert.deepEqual(filterByMarket(items, 'cn').map((i) => i.code), ['600519', '000300'])
  assert.deepEqual(filterByMarket(items, 'us').map((i) => i.code), ['BABA'])
  assert.deepEqual(filterByMarket(items, 'crypto').map((i) => i.code), ['BTCUSDT'])
})

test('空输入的试搜芯片按可用市场显示，只是搜索词', () => {
  assert.deepEqual(tryChips({ us: true, crypto: true }), ['美股', 'BABA', '600519', 'BTC'])
  assert.deepEqual(tryChips({ us: false, crypto: true }), ['600519', 'BTC'])
  assert.deepEqual(tryChips({ us: true, crypto: false }), ['美股', 'BABA', '600519'])
  assert.deepEqual(tryChips({ us: false, crypto: false }), ['600519'])
})

test('v5 W11：被合并页面的去处在页面组里一步可达，链接与旧地址的跳转落在同一处', () => {
  const href = (q) => pageShortcutEntries(q, allPages).find((e) => e.score === -1)?.effect.href
  assert.equal(href('事件日历'), '#/news?tab=calendar')
  assert.equal(href('温度计实验室'), '#/strategy/tools?tool=lab')
  assert.equal(href('母组合'), '#/strategy/tools?tool=combo')
  assert.equal(href('策略跟踪'), '#/portfolio?tab=follow')
  assert.equal(href('复盘'), '#/portfolio?tab=review')
  assert.equal(href('估值与历史'), '#/research/valuation?tab=history')
  assert.equal(href('场外基金'), '#/watch?cat=fund&sub=otc')
  assert.equal(href('永续'), '#/markets/crypto')
  // 和 MERGED_ROUTES 的跳转一一对应：快捷项的链接就是旧地址跳转后的规范地址。
  const fromOld = {
    calendar: '#/portfolio/calendar', lab: '#/research/temperature-lab', combo: '#/research/combo', history: '#/research/history', otc: '#/watch/funds', perp: '#/markets/perp',
    follow: '#/portfolio?tab=follow', review: '#/portfolio?tab=review',
  }
  for (const item of PAGE_SHORTCUTS) {
    const entry = pageShortcutEntries(item.title, allPages).find((e) => e.key === `shortcut:${item.key}`)
    assert.ok(entry, item.key)
    assert.equal(entry.effect.href, resolveHash(fromOld[item.key]).canonical, item.key)
    assert.ok(allPages.has(item.page))
  }
  // v5 合并跳转（除了 AI 工作台，它是动作）各有一项；v6-W7 起参数网格、母组合的旧地址走 strategyCompat（不在 MERGED_ROUTES 里），
  // 另加持仓页的“策略跟踪”“复盘”两项。
  const merged = Object.keys(fromOld).filter((k) => !['lab', 'combo', 'follow', 'review'].includes(k))
  assert.equal(merged.length, Object.keys(MERGED_ROUTES).length - 1, 'every merged route except the AI workbench (an action) has a shortcut')
  // 落地页没启用（不在导航里）时不出；空输入不出。
  assert.deepEqual(pageShortcutEntries('日历', new Set(['overview'])), [])
  assert.deepEqual(pageShortcutEntries('', allPages), [])
  // 前缀只是普通命中，不置顶。
  assert.ok(pageShortcutEntries('日', allPages).every((e) => e.score >= 0))
})

test('v5 W11：⌘K 输入 DOGE 出现没关注的交易对“加入关注并打开”，已关注的不重复', () => {
  const items = [
    { symbol: 'DOGEUSDT', base: 'DOGE', followed: false },
    { symbol: 'DOGEFDUSD', base: 'DOGE', followed: false },
    { symbol: 'BTCUSDT', base: 'BTC', followed: true },
    { symbol: 'ETHUSDT', base: 'ETH', followed: false },
    { symbol: 'DOGEUSDT', base: 'DOGE', followed: false },
  ]
  const entries = cryptoAddEntries('doge', items, ['ETHUSDT'], (s) => (s === 'DOGEUSDT' ? '狗狗币' : ''))
  assert.deepEqual(entries.map((e) => e.key), ['crypto-add:DOGEUSDT', 'crypto-add:DOGEFDUSD'], 'followed (flag or local list) and duplicates are skipped')
  assert.equal(entries[0].title, '狗狗币 DOGEUSDT')
  assert.equal(entries[0].score, 0, 'base equals the query: ranks with exact security hits')
  assert.deepEqual(entries[0].effect, { type: 'crypto-add', symbol: 'DOGEUSDT' })
  assert.equal(cryptoAddEntries('dogeusdt', items, [])[0].score, 0)
  assert.equal(cryptoAddEntries('do', items, [])[0].score, 1)
  assert.equal(cryptoAddEntries('doge', items, [], undefined, 1).length, 1, 'limit')
  assert.deepEqual(cryptoAddEntries('', items, []), [])
  assert.deepEqual(cryptoAddEntries('doge', [], []), [], 'exchange list down: no add results')
  const list = arrangePalette({ 证券: entries, 页面: pageEntries('doge') }, 'doge')
  assert.equal(list[0].key, 'crypto-add:DOGEUSDT')
})

test('预留：没关注的加密交易对结果类型是“加入关注并打开”，不是写接口动作注册表的一部分', () => {
  const entry = cryptoAddEntry('DOGEUSDT', '狗狗币')
  assert.equal(entry.section, '证券')
  assert.equal(entry.title, '狗狗币 DOGEUSDT')
  assert.match(entry.detail, /加入关注并打开/)
  assert.deepEqual(entry.effect, { type: 'crypto-add', symbol: 'DOGEUSDT' })
  assert.ok(!ACTION_DEFS.some((def) => def.effect(maotai, env()).type === 'crypto-add'))
})

// ---- v6-W7（方案 5.3）：策略库、信号表现、策略名、一句话建策略 ----

const standalone = new Set(PAGE_META.filter((p) => p.standalone).map((p) => p.path))
// App 只把进导航的页面交给命令面板（编辑页、一句话建策略、高级工具不单列成页面项）。
const navPages = PAGE_META.filter((p) => !standalone.has(p.path))
const navSet = new Set(navPages.map((p) => p.path))
const navEnv = { pages: navSet }
const palettePages = (q) => navPages.flatMap((p) => {
  const score = pageEntryScore(q, { path: p.path, label: p.label })
  return score === null ? [] : [{ key: `page:${p.path}`, section: '页面', title: p.label, detail: '', effect: { type: 'href', href: `#/${p.route}` }, score }]
})
const top = (q, strategies = []) => arrangePalette({
  页面: [...palettePages(q), ...pageShortcutEntries(q, navSet), ...strategyEntries(q, strategies)],
  动作: [...(strategyDraftEntry(q, navEnv) ? [strategyDraftEntry(q, navEnv)] : []), ...actionEntries(q, navEnv)],
  设置项: settingEntries(q),
}, q)[0]

test('v6-W7：⌘K 输入“策略库”“策略”“信号表现”“战绩”“信号战绩”，第一条是对应页面；“策略回测”不再是页面', () => {
  assert.equal(top('策略库').key, 'page:library')
  assert.equal(top('策略').key, 'page:library')
  assert.equal(top('我的策略').key, 'page:library')
  assert.equal(top('回测').key, 'page:library')
  assert.equal(top('信号表现').key, 'page:signals')
  assert.equal(top('战绩').key, 'page:signals')
  assert.equal(top('信号战绩').key, 'page:signals')
  assert.equal(top('参数网格').effect.href, '#/strategy/tools?tool=lab')
  assert.equal(top('母组合').effect.href, '#/strategy/tools?tool=combo')
  assert.equal(top('策略跟踪').effect.href, '#/portfolio?tab=follow')
  assert.equal(top('跟随').effect.href, '#/portfolio?tab=follow')
  assert.equal(top('提案').effect.href, '#/portfolio?tab=follow')
  assert.equal(top('复盘').effect.href, '#/portfolio?tab=review')
  assert.ok(!PAGE_META.some((p) => p.label === '策略回测'))
  assert.equal(PAGE_ALIASES.backtest, undefined)
  // 回测模块关掉时（策略库不在导航里），参数网格、母组合、一句话建策略都不出
  const off = new Set([...navSet].filter((p) => p !== 'library'))
  assert.deepEqual(pageShortcutEntries('参数网格', off), [])
  assert.ok(!actionEntries('一句话建策略', { pages: off }).some((e) => e.key === 'action:strategy-new'))
})

test('v6-W7：⌘K 动作“一句话建策略”打开草稿页；“策略 …”开头时第一条是“用这句话生成策略”', () => {
  const action = actionEntries('一句话建策略', navEnv).find((e) => e.key === 'action:strategy-new')
  assert.ok(action)
  assert.equal(action.score, 0)
  assert.deepEqual(action.effect, { type: 'href', href: '#/strategy/new' })
  const first = top('策略 沪深300 站上 120 日均线买入，跌破卖出')
  assert.equal(first.key, 'action:strategy-draft')
  assert.equal(first.title, '用这句话生成策略：沪深300 站上 120 日均线买入，跌破卖出')
  assert.equal(resolveHash(first.effect.href).page, 'strategy-new')
  assert.equal(new URLSearchParams(first.effect.href.split('?')[1]).get('text'), '沪深300 站上 120 日均线买入，跌破卖出')
  assert.equal(strategyDraftEntry('策略：每月持有涨幅最高的 1 只 ETF', navEnv).title, '用这句话生成策略：每月持有涨幅最高的 1 只 ETF')
  for (const q of ['策略', '策略 ', '策略库', '我的策略 abc', '']) assert.equal(strategyDraftEntry(q, navEnv), null, q)
  assert.equal(strategyDraftEntry('策略 站上 120 日均线买入', { pages: new Set(['overview']) }), null, '策略库没开时不出')
})

test('v6-W7：⌘K 能搜到策略库里的策略名，结果打开策略编辑页；已隐藏的不出', () => {
  const items = [
    { key: 'builtin:ma200', name: '200 日均线择时', kindLabel: '条件择时', source: 'builtin' },
    { key: 'cs:7', name: '我的 120 日均线', kindLabel: '条件择时', source: 'user' },
    { key: 'cs:8', name: '藏起来的均线', kindLabel: '条件择时', source: 'user', hidden: true },
  ]
  const hits = strategyEntries('均线', items)
  assert.deepEqual(hits.map((e) => e.key), ['strategy:builtin:ma200', 'strategy:cs:7'])
  assert.equal(hits[0].section, '页面')
  assert.equal(hits[0].detail, '策略 · 条件择时 · 内置')
  assert.equal(hits[1].effect.href, '#/strategy/edit?key=cs%3A7')
  assert.equal(resolveHash(hits[1].effect.href).page, 'strategy-edit')
  assert.equal(top('120 日均线', items).key, 'strategy:cs:7')
  assert.deepEqual(strategyEntries('', items), [])
  assert.deepEqual(strategyEntries('不存在', items), [])
})

// ---- v11 P5：每个页面、每个设置项都搜得到 ----

test('v11 P5：⌘K 按名称能搜到每个页面；没启用的页面也列出来并写明，空输入时不列', () => {
  const allOn = { ...Object.fromEntries(Object.keys(defaultModules()).map((key) => [key, true])), usMarket: true }
  for (const modules of [defaultModules(), allOn]) {
    const items = PAGE_META.filter((p) => !p.standalone).map((p) => ({ path: p.path, label: p.label, group: breadcrumbGroup(p.path), off: !isPageEnabled(p.path, modules) }))
    const enabled = new Set(items.filter((item) => !item.off).map((item) => item.path))
    for (const page of PAGE_META) {
      const found = [...palettePageEntries(page.label, items), ...pageShortcutEntries(page.label, enabled), ...actionEntries(page.label, { pages: enabled })]
        .some((entry) => entry.effect.type === 'href' && resolveHash(entry.effect.href).page === (page.path === 'strategy-edit' ? 'library' : page.path))
      assert.ok(found, `${page.label} 搜不到`)
    }
    assert.deepEqual(palettePageEntries('', items).map((entry) => entry.key), [...enabled].map((path) => `page:${path}`))
  }
  const [holdings] = palettePageEntries('持仓', [{ path: 'sim', label: '持仓与模拟盘', group: '持仓', off: true }])
  assert.equal(holdings.detail, '持仓 · 未启用')
  assert.equal(holdings.score, -1)
})

test('v11 P5：⌘K 按标题能搜到每个设置项', () => {
  for (const item of SETTING_ITEMS) assert.ok(settingEntries(item.title).some((entry) => entry.key === `setting:${item.key}`), `${item.title}（${item.key}）搜不到`)
})

test('同码按持仓、自选、当前品种排序，全部和 A 股都保留场外入口，其他代码顺序不变', async () => {
  const { rankPaletteSecurities } = await import('./paletteActions.ts')
  const stock = { kind: 'stock', code: '000333', name: '美的集团' }
  const fund = { kind: 'ofund', code: '000333', name: '债券A' }
  const index = { kind: 'index', code: '000333' }
  const other = { kind: 'stock', code: '000001', held: true }
  for (const market of ['all', 'cn']) {
    const rank = (items, kind = 'stock') => rankPaletteSecurities(filterByMarket(items, market), '000333', kind).map(s => s.kind)
    assert.deepEqual(rank([other, fund, stock]), ['stock', 'ofund', 'stock'])
    assert.deepEqual(rank([fund, stock], 'ofund'), ['ofund', 'stock'])
    assert.deepEqual(rank([{ ...fund, watched: true }, stock]), ['ofund', 'stock'])
    assert.deepEqual(rank([index, { ...fund, watched: true }, { ...stock, held: true }]), ['stock', 'ofund', 'index'])
    assert.deepEqual(rank([stock, { ...fund, watched: true }, { ...index, watched: true }], 'index'), ['index', 'ofund', 'stock'])
  }
})
