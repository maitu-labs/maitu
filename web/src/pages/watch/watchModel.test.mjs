import assert from 'node:assert/strict'
import test from 'node:test'
import {
  ageText, bookStats, closeTab, elapsedTradingMinutes, flashDir, headerMetrics, initialPeriod, lotsText, openTab, parsePeriod, statCells, statLabels,
  parseTabs, periodsFor, quickQty, quoteAgeMs, rangePosition, statusView, stepIndex, summaryPct, summaryScope, togglePeriod, volumeRatio, watchSummary, yuanText,
} from './watchModel.ts'

const q = (over = {}) => ({
  recvAt: 10_000, arrivedAt: 10_300, time: '2026-12-10 10:42:15', date: '2026-12-10', trading: true, feed: 'live', source: 'tdx', ...over,
})

test('age uses the server receive time, falling back to arrival time when clocks disagree', () => {
  assert.equal(quoteAgeMs({ recvAt: 10_000, arrivedAt: 10_300 }, 11_200), 1200)
  // 浏览器时钟比服务器慢 5 秒：推送“早到”，改用浏览器收到的时间
  assert.equal(quoteAgeMs({ recvAt: 10_000, arrivedAt: 5_000 }, 5_800), 800)
  // 浏览器时钟快 2 分钟
  assert.equal(quoteAgeMs({ recvAt: 10_000, arrivedAt: 130_000 }, 131_000), 1000)
  assert.equal(quoteAgeMs({ recvAt: 0, arrivedAt: 4_000 }, 4_500), 500)
  assert.equal(quoteAgeMs({ recvAt: 10_000, arrivedAt: 10_000 }, 9_000), 0, 'never negative')
  assert.equal(ageText(1234), '1.2 秒前')
  assert.equal(ageText(400), '0.4 秒前')
  assert.equal(ageText(125_000), '2 分钟前')
  assert.equal(ageText(7_300_000), '2 小时前')
})

test('status line while trading: clock, age and source; warns past 5 seconds', () => {
  const live = statusView(q(), 'connected', 11_500, '2026-12-10')
  assert.equal(live.tone, 'live')
  assert.equal(live.text, '交易中 · 10:42:15 · 1.5 秒前 · 通达信')
  const late = statusView(q(), 'connected', 18_200, '2026-12-10')
  assert.equal(late.tone, 'warn')
  assert.equal(late.text, '延迟 8 秒')
  const backup = statusView(q({ feed: 'backup', source: 'tencent' }), 'connected', 11_000, '2026-12-10')
  assert.equal(backup.tone, 'live')
  assert.match(backup.text, /腾讯/)
  assert.match(backup.detail, /备用源/)
  assert.match(statusView(q({ feed: 'slow' }), 'connected', 21_000, '2026-12-10').text, /^行情源异常 · 延迟 11 秒$/)
})

test('status line when the push stream is down: polling is called out', () => {
  const down = statusView(q(), 'reconnecting', 11_000, '2026-12-10')
  assert.equal(down.tone, 'warn')
  assert.equal(down.text, '推送中断 · 轮询中')
  assert.match(down.detail, /10:42:15/)
  assert.equal(statusView(undefined, 'offline', 0, '2026-12-10').text, '推送中断 · 轮询中')
  assert.equal(statusView(undefined, 'connecting', 0, '2026-12-10').tone, 'pending')
  assert.equal(statusView(undefined, 'connected', 0, '2026-12-10', null, '2026-12-09').text, '12-09 收盘 · 正在取实时快照…', '先显示的是昨天的收盘和涨跌')
  assert.match(statusView(undefined, 'offline', 0, '2026-12-10', null, '2026-12-09').detail, /价格是 12-09 收盘/)
})

test('status line outside trading hours: closed, lunch break, before open, previous day', () => {
  const closed = statusView(q({ trading: false, feed: 'closed', time: '2026-12-10 15:00:03', source: 'tencent' }), 'connected', 0, '2026-12-10')
  assert.equal(closed.tone, 'closed')
  assert.equal(closed.text, '已收盘 · 最后快照 15:00:03')
  assert.equal(closed.detail, '腾讯')
  assert.equal(statusView(q({ trading: false, feed: 'closed', time: '2026-12-10 11:30:01' }), 'connected', 0, '2026-12-10').text, '午间休市 · 最后快照 11:30:01')
  assert.equal(statusView(q({ trading: false, feed: 'closed', time: '2026-12-10 09:25:03' }), 'connected', 0, '2026-12-10').text, '即将开盘 · 最后快照 09:25:03')
  assert.equal(statusView(q({ trading: false, feed: 'closed', date: '2026-12-10', time: '2026-12-10 15:00:03' }), 'connected', 0, '2026-12-11').text, '已收盘 · 最后快照 12-10 15:00:03')
  // 旧链路没有 feed 字段，只看 trading
  assert.equal(statusView(q({ trading: false, feed: '', time: '2026-12-10 15:00:03' }), 'connected', 0, '2026-12-10').tone, 'closed')
})

test('before the open the header uses the top bar wording, never 已收盘 or 未开盘', () => {
  const pre = { phase: 'pre', label: '盘前' }
  const old = q({ trading: false, feed: 'closed', date: '2026-12-21', time: '2026-12-21 16:14:41' })
  assert.equal(statusView(old, 'connected', 0, '2026-12-22', pre).text, '盘前 · 最后快照 12-21 16:14:41')
  const fresh = q({ trading: false, feed: 'closed', date: '2026-12-22', time: '2026-12-22 09:10:18' })
  assert.equal(statusView(fresh, 'connected', 0, '2026-12-22', pre).text, '盘前 · 最后快照 09:10:18')
  assert.equal(statusView(fresh, 'connected', 0, '2026-12-22').text, '盘前 · 最后快照 09:10:18', 'same word before the market status arrives')
  assert.equal(statusView(old, 'connected', 0, '2026-12-22', { phase: 'preopen', label: '即将开盘' }).text, '即将开盘 · 最后快照 12-21 16:14:41')
  // 其余时段照旧
  const at = (time, phase, label) => statusView(q({ trading: false, feed: 'closed', date: '2026-12-22', time: `2026-12-22 ${time}` }), 'connected', 0, '2026-12-22', { phase, label }).text
  assert.equal(at('11:30:01', 'lunch', '午间休市'), '午间休市 · 最后快照 11:30:01')
  assert.equal(at('15:00:03', 'closed', '已收盘'), '已收盘 · 最后快照 15:00:03')
  assert.equal(statusView(old, 'connected', 0, '2026-12-26', { phase: 'holiday', label: '休市' }).text, '已收盘 · 最后快照 12-21 16:14:41')
})

test('volume, money and trading-minute formatting', () => {
  assert.equal(lotsText(2_840_000), '2.84 万手')
  assert.equal(lotsText(12_300), '123 手')
  assert.equal(lotsText(0), '0 手')
  assert.equal(yuanText(4.41e9), '44.1 亿')
  assert.equal(yuanText(1.97e12), '1.97 万亿')
  assert.equal(yuanText(5.32e7), '5,320 万')
  assert.equal(yuanText(3.2e10), '320 亿')
  assert.equal(elapsedTradingMinutes('09:20'), 0)
  assert.equal(elapsedTradingMinutes('10:00'), 30)
  assert.equal(elapsedTradingMinutes('12:10'), 120)
  assert.equal(elapsedTradingMinutes('13:30'), 150)
  assert.equal(elapsedTradingMinutes('15:03'), 240)
  assert.equal(elapsedTradingMinutes('bad'), 0)
})

test('volume ratio needs five past sessions', () => {
  // 过去 5 日平均 2400 万股/天 = 10 万股/分钟；开盘 30 分钟成交 600 万股 = 20 万股/分钟 → 量比 2
  assert.equal(volumeRatio(6e6, [2.4e7, 2.4e7, 2.4e7, 2.4e7, 2.4e7], 30), 2)
  assert.equal(volumeRatio(6e6, [2.4e7, 2.4e7, null, 2.4e7], 30), null)
  assert.equal(volumeRatio(6e6, [2.4e7, 2.4e7, 2.4e7, 2.4e7, 2.4e7], 0), null)
})

test('header metrics: hide what is missing instead of printing dashes', () => {
  const quote = { price: 1566.14, preClose: 1525.4, open: 1530, high: 1571.88, low: 1526.1, volume: 2_840_000, amount: 4.41e9, time: '2026-12-10 10:00:00', date: '2026-12-10' }
  const full = headerMetrics(quote, 'stock', { pastVols: [2.4e6, 2.4e6, 2.4e6, 2.4e6, 2.4e6], peTtm: 22.6, totalMv: 19700, floatMv: 19700 })
  const byLabel = Object.fromEntries(full.metrics.map((m) => [m.label, m.value]))
  assert.deepEqual(full.missing, [])
  assert.equal(byLabel['今开'], '1530.00')
  assert.equal(byLabel['昨收'], '1525.40')
  assert.equal(byLabel['成交量'], '2.84 万手')
  assert.equal(byLabel['成交额'], '44.1 亿')
  assert.equal(byLabel['振幅'], '3.00%')
  assert.equal(byLabel['市盈率 TTM'], '22.6')
  assert.equal(byLabel['总市值'], '1.97 万亿')
  assert.equal(byLabel['换手'], '0.22%')
  assert.equal(full.metrics.find((m) => m.label === '最高').tone, 'up')
  const bare = headerMetrics(quote, 'stock', {})
  assert.deepEqual(bare.missing, ['量比', '换手', '市盈率', '总市值'])
  assert.ok(bare.metrics.every((m) => m.value !== '—' && m.value !== ''))
  assert.equal(headerMetrics(quote, 'stock', { peTtm: -5 }).metrics.find((m) => m.label === '市盈率 TTM').value, '亏损')
  const fund = headerMetrics({ ...quote, open: 4.1, high: 4.2, low: 4.0, preClose: 4.1 }, 'fund', {})
  assert.equal(fund.metrics.find((m) => m.label === '今开').value, '4.100')
  assert.deepEqual(fund.missing, ['量比'])
  assert.deepEqual(headerMetrics(quote, 'index', {}).missing, [])
})

test('52-week range position and order book stats', () => {
  assert.equal(rangePosition(15, 10, 20), 50)
  assert.equal(rangePosition(25, 10, 20), 100)
  assert.equal(rangePosition(15, 20, 20), null)
  assert.deepEqual(bookStats([{ vol: 30 }, { vol: 10 }], [{ vol: 10 }]), { ratio: 0.6, diff: 30 })
  assert.equal(bookStats([], []), null)
})

test('flash direction, list stepping and quick order quantity', () => {
  assert.equal(flashDir(undefined, 10), '')
  assert.equal(flashDir(10, 10.1), 'up')
  assert.equal(flashDir(10, 9.9), 'down')
  assert.equal(flashDir(10, 10), '')
  assert.equal(stepIndex(5, 4, 1), 0)
  assert.equal(stepIndex(5, 0, -1), 4)
  assert.equal(stepIndex(5, -1, 1), 0)
  assert.equal(stepIndex(0, 0, 1), -1)
  assert.equal(quickQty({ side: 'buy', fraction: 0.5, cash: 100_000, price: 15.3, position: 0, lot: 100 }), 3200)
  assert.equal(quickQty({ side: 'buy', fraction: 1, cash: 1000, price: 15.3, position: 0, lot: 100 }), 0)
  assert.equal(quickQty({ side: 'sell', fraction: 0.25, cash: 0, price: 15, sellable: 1050, lot: 100 }), 200)
  assert.equal(quickQty({ side: 'sell', fraction: 1, cash: 0, price: 15, sellable: 1050, lot: 100 }), 1050, 'selling all may include odd lots')
  assert.equal(quickQty({ side: 'sell', fraction: 0.5, cash: 0, price: 15, position: 0, lot: 100 }), 0)
})

test('tabs: open keeps order and caps, close picks a neighbour', () => {
  const a = { kind: 'stock', code: '600519', name: '贵州茅台' }
  const b = { kind: 'stock', code: '300750', name: '宁德时代' }
  const c = { kind: 'index', code: '000300', name: '沪深300' }
  let tabs = openTab(openTab(openTab([], a), b), c)
  assert.deepEqual(tabs.map((t) => t.code), ['600519', '300750', '000300'])
  assert.equal(openTab(tabs, b), tabs, 'reopening an open tab is a no-op')
  assert.equal(openTab(tabs, { ...b, name: '宁德' })[1].name, '宁德')
  assert.deepEqual(openTab(tabs, { kind: 'stock', code: '000001', name: '平安银行' }, 3).map((t) => t.code), ['300750', '000300', '000001'])
  let closed = closeTab(tabs, 'stock:300750', 'stock:300750')
  assert.deepEqual(closed.tabs.map((t) => t.code), ['600519', '000300'])
  assert.equal(closed.next.code, '000300')
  closed = closeTab(tabs, 'index:000300', 'index:000300')
  assert.equal(closed.next.code, '300750')
  closed = closeTab(tabs, 'stock:600519', 'index:000300')
  assert.equal(closed.next.code, '000300')
  assert.equal(closeTab([a], 'stock:600519', 'stock:600519').next, null)
  assert.deepEqual(parseTabs([a, { kind: 1 }, null, b]), [a, b])
  assert.deepEqual(parseTabs('x'), [])
})

test('periods by kind, remembered period fallback and F5 toggle', () => {
  assert.deepEqual(periodsFor('ofund', false), ['1d', '1w', '1M'])
  assert.deepEqual(periodsFor('index', true), ['ts', '1d', '1w', '1M'])
  assert.equal(periodsFor('stock', true).length, 10)
  assert.equal(parsePeriod('5m'), '5m')
  assert.equal(parsePeriod('nope'), 'ts')
  assert.equal(initialPeriod('index', true, '5m'), 'ts')
  assert.equal(initialPeriod('ofund', false, 'ts'), '1d')
  assert.equal(initialPeriod('stock', true, '15m'), '15m')
  assert.equal(initialPeriod('stock', true, '15m', true), '1d')
  assert.equal(togglePeriod('ts', '15m', periodsFor('stock', true)), '15m')
  assert.equal(togglePeriod('ts', 'ts', periodsFor('stock', true)), '1d')
  assert.equal(togglePeriod('1w', '1w', periodsFor('stock', true)), 'ts')
  assert.equal(togglePeriod('1d', '1d', periodsFor('ofund', false)), '1d')
})

test('header metrics carry glossary terms for the jargon labels (v4 P9)', () => {
  const quote = { price: 1550, preClose: 1525.4, open: 1530, high: 1560, low: 1514.24, volume: 2.84e6, amount: 4.41e9, time: '2026-12-10 10:42:15', date: '2026-12-10' }
  const { metrics } = headerMetrics(quote, 'stock', { pastVols: [2.4e6, 2.4e6, 2.4e6, 2.4e6, 2.4e6], peTtm: 22.6, totalMv: 19700, floatMv: 19700 })
  const terms = Object.fromEntries(metrics.filter((m) => m.term).map((m) => [m.label, m.term]))
  assert.deepEqual(terms, { 昨收: 'prevClose', 成交额: 'turnoverValue', 振幅: 'amplitude', 量比: 'volumeRatio', 换手: 'turnoverRate', '市盈率 TTM': 'peTTM' })
})

test('watch list summary: equal weight for watchlist, market-value weight for holdings, top 3 contributors', () => {
  const items = [
    { kind: 'stock', code: '600519', name: '贵州茅台', pct: -0.06 },
    { kind: 'stock', code: '000001', name: '平安银行', pct: 0.01 },
    { kind: 'stock', code: '300750', name: '宁德时代', pct: 0.03 },
    { kind: 'fund', code: '510300', name: '沪深300ETF', pct: 0.002 },
    { kind: 'stock', code: '688981', name: '中芯国际', pct: null }, // 没有行情：不参与
  ]
  const eq = watchSummary(items, false)
  assert.equal(eq.total, 5)
  assert.equal(eq.quoted, 4)
  assert.equal(eq.weighted, false)
  assert.ok(Math.abs(eq.pct - (-0.06 + 0.01 + 0.03 + 0.002) / 4) < 1e-12)
  assert.deepEqual(eq.top.map((t) => t.code), ['600519', '300750', '000001'])
  assert.ok(Math.abs(eq.top.reduce((a, t) => a + t.contrib, 0) + 0.002 / 4 - eq.pct) < 1e-12) // 贡献相加等于汇总
  const held = watchSummary([
    { kind: 'stock', code: '600519', name: '贵州茅台', pct: -0.06, weight: 100_000 },
    { kind: 'stock', code: '000001', name: '平安银行', pct: 0.01, weight: 300_000 },
  ], true)
  assert.equal(held.weighted, true)
  assert.ok(Math.abs(held.pct - (-0.06 * 0.25 + 0.01 * 0.75)) < 1e-12)
  assert.equal(held.top[0].code, '600519')
  // 持仓缺权重时退回等权；全部没有行情时汇总为 null
  assert.equal(watchSummary([{ kind: 'stock', code: '600519', name: '', pct: 0.01, weight: null }], true).weighted, false)
  assert.deepEqual(watchSummary([{ kind: 'stock', code: '600519', name: '', pct: null }], false), { total: 1, quoted: 0, pct: null, weighted: false, top: [] })
})

test('v7-W7 watch list sort is stable and puts unquoted rows last', async () => {
  const { sortWatchItems, parseWatchSort, LIST_TOPIC_CAP } = await import('./watchModel.ts')
  const items = [{ c: 'a', p: 0.01 }, { c: 'b', p: null }, { c: 'c', p: -0.03 }, { c: 'd', p: 0.05 }, { c: 'e', p: 0.01 }, { c: 'f', p: undefined }]
  const pct = (it) => it.p
  assert.equal(sortWatchItems(items, pct, 'default'), items)
  assert.deepEqual(sortWatchItems(items, pct, 'up').map((x) => x.c), ['d', 'a', 'e', 'c', 'b', 'f'])
  assert.deepEqual(sortWatchItems(items, pct, 'down').map((x) => x.c), ['c', 'a', 'e', 'd', 'b', 'f'])
  assert.equal(parseWatchSort('up'), 'up')
  assert.equal(parseWatchSort('bogus'), 'default')
  assert.equal(parseWatchSort(null), 'default')
  assert.ok(LIST_TOPIC_CAP <= 80 - 6 - 1 - 1)
})

test('v7-W7 outer/inner volume uses a compact form that does not wrap', async () => {
  const { compactLots } = await import('./watchModel.ts')
  assert.equal(compactLots(8520), '8,520手')
  assert.equal(compactLots(12345), '1.23万手')
  assert.equal(compactLots(356000), '35.6万手')
  assert.equal(compactLots(3560000), '356万手')
  assert.ok(!/\s/.test(compactLots(3560000)))
})

test('v7-W7 52-week range uses one forward-adjusted series; stock/51xxxx opens as a fund', async () => {
  const { qfqCloses, range52, rangePosition, isExchangeFundCode } = await import('./watchModel.ts')
  // 除息：不复权 1555 → 1500（派 55），复权序列连续。前复权后 52 周最高按今天的价位折算，不再出现“100% 位置”而最高是 1555。
  const close = [1400, 1555, 1500, 1510]
  const adjusted = [1455, 1610, 1610, 1620] // 复权：除息日没有跳空
  const q = qfqCloses(close, adjusted)
  assert.equal(q.length, 4)
  assert.equal(q[3], 1510)
  const r = range52(q)
  assert.ok(Math.abs(r.hi - 1510) < 1e-9 && r.hi !== 1555)
  assert.ok(Math.abs(r.lo - 1455 * 1510 / 1620) < 1e-9)
  assert.equal(Math.round(rangePosition(1510, r.lo, r.hi)), 100)
  // 复权序列缺失：退回不复权。
  assert.deepEqual(qfqCloses([1, 2], null), [1, 2])
  assert.deepEqual(qfqCloses([1, 2], [1]), [1, 2])
  assert.equal(range52([]), null)
  assert.ok(isExchangeFundCode('510300') && isExchangeFundCode('159915') && isExchangeFundCode('588000') && isExchangeFundCode('161725'))
  assert.ok(!isExchangeFundCode('600519') && !isExchangeFundCode('000300') && !isExchangeFundCode('300750') && !isExchangeFundCode('51030'))
})

test('v7-W7 follow-up: hovering the list freezes the sort order; new rows go last', async () => {
  const { keepOrder, isExchangeFundCode } = await import('./watchModel.ts')
  const row = (c) => ({ c })
  const id = (r) => r.c
  const now = [row('d'), row('a'), row('e'), row('b')] // 最新的涨幅排序
  assert.deepEqual(keepOrder(now, ['a', 'b', 'c', 'd'], id).map(id), ['a', 'b', 'd', 'e'])
  assert.deepEqual(keepOrder(now, [], id).map(id), ['d', 'a', 'e', 'b'])
  // 前缀表合成一份之后，手输地址纠正与资讯里的类别判断一致（52、18 开头是基金）。
  const { newsCodeKind } = await import('../../newsLogic.ts')
  const { codeKind } = await import('../../notifyRules.ts')
  for (const code of ['510300', '520830', '159915', '161725', '184801', '588000']) {
    assert.ok(isExchangeFundCode(code), code)
    assert.equal(newsCodeKind(code), 'fund', code)
    assert.equal(codeKind(code), 'fund', code)
  }
  for (const code of ['600519', '688981', '000333', '300750', '830799', '920001']) {
    assert.ok(!isExchangeFundCode(code), code)
    assert.equal(newsCodeKind(code), 'stock', code)
  }
  assert.ok(!isExchangeFundCode('51030'))
})

// H4 P1-3 复现：选了“涨幅”后点 ETF 分类，焦点留在分类标签上；以前整个左栏的焦点都算“暂停重排”，
// 冻结的是行情还没到时的顺序，40 秒以上不排序。现在只认列表行上的悬停和焦点；行情到齐时也重新拍一次。
test('H4 P1-3: only list rows pause re-sorting; switching category or quotes arriving re-sorts at once', async () => {
  const { isWatchRowTarget, keepOrder, nextSortFreeze, sortFreezeApplies, sortWatchItems } = await import('./watchModel.ts')
  const el = (inRows) => ({ closest: (sel) => (sel === '.mlist-rows' && inRows ? {} : null) })
  assert.equal(isWatchRowTarget(el(false)), false, 'category tab / sort button does not pause')
  assert.equal(isWatchRowTarget(el(true)), true, 'a row pauses')
  assert.equal(isWatchRowTarget(null), false)

  const etf = [{ code: 'a' }, { code: 'b' }, { code: 'c' }]
  const id = (it) => it.code
  const pct = new Map() // 刚切到 ETF：行情还没到
  const order = () => sortWatchItems(etf, (it) => pct.get(it.code) ?? null, 'up')
  const ready = () => etf.filter((it) => pct.has(it.code)).length
  const key = () => ({ sort: 'up', cat: 'etf', ready: ready() })
  const shown = (f) => (sortFreezeApplies(f, key()) ? keepOrder(order(), f.ids, id) : order()).map(id)

  // 焦点在分类标签上：不暂停，行情一到就按涨幅排
  let f = nextSortFreeze(null, isWatchRowTarget(el(false)), key(), () => order().map(id))
  assert.equal(f, null)
  pct.set('a', -0.01); pct.set('b', 0.02); pct.set('c', 0.05)
  assert.deepEqual(shown(nextSortFreeze(f, false, key(), () => order().map(id))), ['c', 'b', 'a'])

  // 鼠标停在行上、行情还没到齐时冻结；之后行情到齐，立即按新行情重排一次
  pct.clear(); pct.set('a', 0.01)
  f = nextSortFreeze(null, true, key(), () => order().map(id))
  const before = shown(f)
  pct.set('b', 0.02); pct.set('c', 0.05)
  f = nextSortFreeze(f, true, key(), () => order().map(id))
  assert.notDeepEqual(shown(f), before)
  assert.deepEqual(shown(f), ['c', 'b', 'a'])
  // 行情只数不变时保持冻结：价格再变也不跳
  pct.set('a', 0.09)
  const kept = nextSortFreeze(f, true, key(), () => order().map(id))
  assert.equal(kept, f)
  assert.deepEqual(shown(kept), ['c', 'b', 'a'])
  // 换分类立即重排
  assert.notEqual(nextSortFreeze(f, true, { ...key(), cat: 'watch' }, () => ['x']), f)
})

test('基金公告仅链接同码同日的巨潮原文', async () => {
  const { fundNoticeURL } = await import('./watchModel.ts')
  const item = { code: '159655', date: '2026-12-25', url: 'https://static.cninfo.com.cn/finalpage/2026-12-25/1225742881.PDF' }
  assert.equal(fundNoticeURL('159655', item), item.url)
  assert.equal(fundNoticeURL('161226', item), '')
  assert.equal(fundNoticeURL('513100', { ...item, code: '513100' }), '')
  assert.equal(fundNoticeURL('159655', { ...item, date: '2026-12-24' }), '')
  for (const url of [item.url.replace('https:', 'http:'), item.url.replace('.cn/', '.cn.example.invalid/'), item.url + '?jump=1']) {
    assert.equal(fundNoticeURL('159655', { ...item, url }), '')
  }
})

test('打开收盘差只在缓存过期后补查一次，当日净值已到或当天已补查就跳过', async () => {
  const { needsFundGapCheck } = await import('./watchModel.ts')
  const today = '2026-12-28', old = '2026-12-25'
  const expired = Date.parse('2026-12-28T18:00:00+08:00')
  const item = { code: '159655', date: old, recheckAt: expired }
  assert.equal(needsFundGapCheck(today, item, '', expired - 1), false)
  assert.equal(needsFundGapCheck(today, item, '', expired), true)
  assert.equal(needsFundGapCheck(today, { ...item, date: today }, '', expired), false)
  assert.equal(needsFundGapCheck(today, item, today, expired), false)
  assert.equal(needsFundGapCheck(today, undefined, '', expired), false, '首查未完成不再发一次')
  assert.equal(needsFundGapCheck(today, { code: '159655', date: old }, '', expired), false, '休市时已有最新净值')
  assert.equal(needsFundGapCheck(today, { ...item, date: undefined }, old, expired), true, '上次没有净值也可补查')
})

test('基金收盘差固定在最后一格，缺报、停牌和切代码都不借用上一只的值', async () => {
  for (const quote of [undefined, q({ price: 1.994, time: '2026-12-25 15:00:00' }), q({ halted: true, volume: 0, amount: 0 })]) {
    assert.equal(statCells('fund', quote, {}, null, true).at(-1).label, '收盘差')
  }
  assert.equal(statLabels('stock').at(-1), '52 周')
  const { fundGapText, fundGapKey } = await import('./watchModel.ts')
  const loads = [undefined, '2026-12-25', '2026-12-25'].map(last => fundGapKey('159655', '2026-12-26', last))
  assert.equal(loads[0], null, '日线还未到时不抢先查询')
  assert.equal(new Set(loads.filter(Boolean)).size, 1)
  assert.ok(fundGapKey('159655', '2026-12-26', ''), '没有日线仍可看净值日期')
  const gap = { code: '159655', date: '2026-12-24', gap: 1.987 / 1.8087 - 1 }
  assert.equal(fundGapText('159655', gap), '12/24 收盘差 +9.86%')
  assert.equal(fundGapText('161226', gap), '基金净值')
  assert.equal(fundGapText('159655', { ...gap, gap: undefined }), '净值截至 12/24')
  assert.equal(fundGapText('511010', { ...gap, code: '511010', gap: 140.7 / 140.675 - 1 }), '12/24 收盘差 +0.018%')
  assert.equal(fundGapText('518880', { ...gap, code: '518880', gap: 7.407 / 7.427 - 1 }), '12/24 收盘差 −0.27%')
})

test('stat row keeps one cell count per kind, so a late quote never changes its height', () => {
  const quote = { price: 1566.14, preClose: 1525.4, open: 1530, high: 1571.88, low: 1526.1, volume: 2_840_000, amount: 4.41e9, time: '2026-12-10 10:00:00', date: '2026-12-10' }
  const extra = { pastVols: [2.4e6, 2.4e6, 2.4e6, 2.4e6, 2.4e6], peTtm: 22.6, totalMv: 19700, floatMv: 19700 }
  const halted = { ...quote, open: 0, high: 0, low: 0, volume: 0, amount: 0 }
  for (const [kind, n] of [['stock', 12], ['fund', 9], ['index', 8]]) {
    assert.equal(statLabels(kind).length, n)
    const all = [statCells(kind, undefined, {}, null, true), statCells(kind, quote, {}, null, true), statCells(kind, quote, extra, 40, false), statCells(kind, quote, {}, null, false), statCells(kind, halted, extra, 40, false)]
    for (const cells of all) assert.equal(cells.length, n, kind)
    assert.deepEqual(all[2].map((c) => c.label), statLabels(kind), 'full data fills the same cells in the same order')
    assert.ok(all[2].every((c) => c.state === 'value' || c.state === 'range'))
  }
})

test('stat row: waiting cells carry no value, a dash only means the data is really missing', () => {
  const quote = { price: 10, preClose: 10, open: 10, high: 10.2, low: 9.9, volume: 1e6, amount: 1e7, time: '2026-12-10 10:00:00', date: '2026-12-10' }
  assert.ok(statCells('stock', undefined, {}, null, true).every((c) => c.state === 'waiting' && !c.metric))
  const state = (cells) => Object.fromEntries(cells.map((c) => [c.label, c.state]))
  const loading = state(statCells('stock', quote, {}, null, true))
  assert.equal(loading['今开'], 'value')
  assert.equal(loading['市盈率 TTM'], 'waiting')
  assert.equal(loading['52 周'], 'waiting')
  const loaded = state(statCells('stock', quote, {}, null, false))
  assert.equal(loaded['市盈率 TTM'], 'missing')
  assert.equal(loaded['52 周'], undefined, 'no 52-week range: the cell is an invisible pad, not a dash')
  assert.equal(statCells('fund', { ...quote, open: 0, high: 0, low: 0 }, {}, 50, false).filter((c) => c.state === 'pad').length, 4)
})

test('stat row: a halted stock misses volume ratio and turnover because nothing traded, not because data is missing', () => {
  const quote = { price: 14.75, preClose: 14.75, open: 0, high: 0, low: 0, volume: 0, amount: 0, time: '2026-12-23 10:19:00', date: '2026-12-23', halted: true }
  const reason = (q, label) => statCells('stock', q, {}, null, false).find((c) => c.label === label)?.reason
  assert.equal(reason(quote, '量比'), '停牌没有成交，算不出量比')
  assert.equal(reason(quote, '换手'), '停牌没有成交，算不出换手')
  assert.equal(reason({ ...quote, halted: false }, '量比'), '当天没有成交，算不出量比')
  assert.equal(statCells('stock', { ...quote, halted: false, time: '2026-12-23 09:11:00' }, {}, null, false).find((c) => c.label === '量比').state, 'waiting', 'before the open the cell stays blank')
  assert.match(reason(quote, '总市值'), /数据健康页可补/)
  assert.match(reason({ ...quote, open: 14.8, high: 15, low: 14.7, volume: 1e6, amount: 1.5e7, halted: false }, '换手'), /数据健康页可补/)
})

test('the watch list summary names the day when a counted quote is not from today', () => {
  const day = (times, today, extra = {}) => summaryScope(times.map((t) => t && { time: t, date: t.slice(0, 10), price: 11, preClose: 10, open: 10, volume: 100, ...extra }), today).day
  assert.equal(day(['2026-12-22 16:14:48', '2026-12-22 16:14:49', undefined], '2026-12-23'), '12-22', 'before the open')
  assert.equal(day(['2026-12-18 15:00:00', '2026-12-23 10:00:00'], '2026-12-23', { trading: true }), '今日', 'trading: an older quote is left out')
  assert.equal(day(['2026-12-25 16:14:21'], '2026-12-26'), '12-25', 'Saturday')
  assert.equal(day([undefined], '2026-12-23'), '今日', 'waiting for quotes')
})

// 9:10–9:15：A 在 9:10 前取过报价（还是 12-22 的），B 刚订阅、已经是今天的空报价。写“今日”，就不能算进 A 昨天的涨跌。
test('the summary never mixes an older day into 今日', () => {
  const snap = (time, price, preClose) => ({ time, date: time.slice(0, 10), price, preClose })
  const old = snap('2026-12-22 16:14:48', 1530, 1500.93)
  const empty = snap('2026-12-23 09:11:26', 4.032, 4.032)
  const real = { ...snap('2026-12-23 09:31:00', 4.05, 4.032), trading: true }
  const sum = (snaps) => {
    const { blank, day } = summaryScope(snaps, '2026-12-23')
    const s = watchSummary(snaps.map((q, i) => ({ kind: 'stock', code: String(i), name: '', pct: summaryPct(q, blank) })), false)
    return [day, s.pct === null ? null : Number(s.pct.toFixed(4)), s.quoted]
  }
  assert.deepEqual(sum([old, empty]), ['今日', null, 0], 'waits for quotes instead of showing +1.94%')
  assert.deepEqual(sum([old, real]), ['今日', 0.0045, 1], 'only today’s quote counts')
  assert.deepEqual(sum([old, old]), ['12-22', 0.0194, 2])
  assert.equal(summaryPct({ ...real, halted: true }, '2026-12-23'), null)
  assert.equal(summaryPct(undefined, ''), null)
})

test('pending sell is excluded from every sell shortcut', () => {
  const req = { side: 'sell', fraction: 0.5, cash: 0, price: 15, position: 1000, lot: 100 }
  assert.equal(quickQty({ ...req, sellable: 600 }), 300)
  assert.equal(quickQty({ ...req, sellable: 600, fraction: 1 }), 600)
  assert.equal(quickQty(req), 0)
})
