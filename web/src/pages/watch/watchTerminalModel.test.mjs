import assert from 'node:assert/strict'
import test from 'node:test'
import {
  activeBottom, bottomTabsFor, catFromQuery, firstToOpen, maxDrawdown, memberBoard, myDayFlags, parseBottomKey, parseWatchCat, rowId, scopeForIndex,
} from './watchTerminalModel.ts'

test('left categories: parse, deep link and auto-open the first item', () => {
  assert.equal(parseWatchCat('fund'), 'fund')
  assert.equal(parseWatchCat('etf'), 'etf')
  assert.equal(parseWatchCat('us'), null)
  assert.equal(parseWatchCat(null), null)
  assert.deepEqual(catFromQuery('cat=fund&sub=otc'), { cat: 'fund', sub: 'otc' })
  assert.deepEqual(catFromQuery('cat=index'), { cat: 'index', sub: '' })
  assert.equal(catFromQuery('kind=stock&code=600519'), null)
  const items = [{ kind: 'index', code: '000001' }, { kind: 'index', code: '399001' }]
  assert.deepEqual(firstToOpen(items, { kind: 'stock', code: '600519' }), items[0], 'current not in the category: open the first')
  assert.equal(firstToOpen(items, { kind: 'index', code: '399001' }), null, 'current already in the category: stay')
  assert.equal(firstToOpen([], { kind: 'stock', code: '600519' }), null, 'empty category: stay')
  assert.equal(rowId({ kind: 'index', code: '000001' }) === rowId({ kind: 'stock', code: '000001' }), false)
})

test('● flags come straight from my-day reasons, strongest first', () => {
  const day = {
    rows: [
      { kind: 'stock', code: '600519', flagged: true, reasons: [
        { kind: 'news', tone: 'info', text: '有公告', sev: 1 }, { kind: 'volume', tone: 'warn', text: '放量 2.4 倍', sev: 3 },
        { kind: 'move', tone: 'up', text: '涨 3.2%', sev: 2 }, { kind: 'ma', tone: '', text: '站上 20 日线', sev: 0 },
      ] },
      { kind: 'stock', code: '000001', flagged: false, reasons: [{ kind: 'news', tone: 'info', text: '零星大单', sev: 1 }] },
      { kind: 'fund', code: '510300', reasons: [{ kind: 'news', tone: 'info', text: '有资讯', sev: 1 }] },
      { kind: 'stock', code: '300750', reasons: [] },
    ],
  }
  const flags = myDayFlags(day)
  assert.deepEqual(flags.get('stock:600519'), { reason: '放量 2.4 倍 · 涨 3.2% · 有公告', tone: 'warn' })
  assert.equal(flags.has('stock:000001'), false, 'flagged=false wins over having reasons')
  assert.deepEqual(flags.get('fund:510300'), { reason: '有资讯', tone: 'accent' }, 'old API without flagged: any reason counts')
  assert.equal(flags.has('stock:300750'), false)
  assert.equal(myDayFlags(null).size, 0)
})

test('bottom panel: 8 merged tabs, fewer for index and funds, legacy keys map over', () => {
  assert.deepEqual(bottomTabsFor('stock').map((t) => t.label), ['概况', 'K 线读盘', '财务估值', '资金筹码', '资讯事件', '研报互动', '笔记', '战绩'])
  assert.deepEqual(bottomTabsFor('index').map((t) => t.label), ['概况', '估值', '资讯事件', '笔记', '战绩'])
  assert.deepEqual(bottomTabsFor('fund').map((t) => t.key), ['overview', 'readbar', 'finval', 'newsev', 'notes', 'track'])
  assert.equal(parseBottomKey('finance'), 'finval')
  assert.equal(parseBottomKey('valuation'), 'finval')
  assert.equal(parseBottomKey('news'), 'newsev')
  assert.equal(parseBottomKey('chips'), 'flowchips')
  assert.equal(parseBottomKey('track'), 'track')
  assert.equal(parseBottomKey('nope'), null)
  assert.equal(activeBottom('index', 'flowchips'), 'overview')
  assert.equal(activeBottom('stock', 'flowchips'), 'flowchips')
})

const cloud = (over = {}) => ({
  available: true, size: 'mv', fields: ['code', 'name', 'pct', 'price', 'amount', 'mv', 'floatMv', 'amp'],
  summary: { count: 7, up: 4, flat: 1, down: 1, halted: 1, amount: 0, pct: 0, noSize: 0 },
  groups: [{ code: 'g1', name: '一级', pct: 0, est: false, amount: 0, size: 0, count: 0, up: 0, flat: 0, down: 0, halted: 0, children: [
    { code: 's1', name: '二级', pct: 0, est: false, amount: 0, size: 0, count: 0, up: 0, flat: 0, down: 0, halted: 0, stocks: [
      ['600001', '甲', 0.05, 10, 1, 1, 1, 0], ['600002', 'XD乙', 0.03, 10, 1, 1, 1, 0], ['600003', '丙', 0.01, 10, 1, 1, 1, 0],
      ['600004', '丁', 0, 10, 1, 1, 1, 0], ['600005', '戊', -0.02, 10, 1, 1, 1, 0], ['600006', '己', 0.02, 10, 1, 1, 1, 0],
      ['600007', '停', null, null, 0, 1, 1, null],
    ] },
  ] }],
  ...over,
})

test('index member board ranks the cloud scope by change, hides when the API has nothing', () => {
  const board = memberBoard(cloud(), 2)
  assert.deepEqual(board.top.map((r) => r.code), ['600001', '600002'])
  assert.deepEqual(board.bottom.map((r) => r.code), ['600005', '600004'], 'losers start from the worst')
  assert.equal(board.top[1].name, '乙')
  assert.equal(board.top[1].prefix, 'XD')
  assert.equal(board.ranked, 6, 'halted stocks without a change are not ranked')
  assert.deepEqual(board.breadth, { up: 4, flat: 1, down: 1, halted: 1, count: 7 })
  const small = memberBoard(cloud(), 5)
  const codes = [...small.top, ...small.bottom].map((r) => r.code)
  assert.equal(new Set(codes).size, codes.length, 'top and bottom never repeat a stock')
  assert.equal(memberBoard(cloud({ available: false })), null)
  assert.equal(memberBoard(cloud({ groups: [] })), null)
  assert.equal(memberBoard(null), null)
})

test('index → cloud scope is confirmed by the API', () => {
  const scopes = [
    { key: 'sh', name: '上证A股', indexCode: '000001', available: true, count: 1, pct: 0 },
    { key: 'hs300', name: '沪深300', indexCode: '000300', available: false, count: 0, pct: 0, reason: '成分未同步' },
  ]
  assert.equal(scopeForIndex('000001', scopes)?.key, 'sh')
  assert.equal(scopeForIndex('000300', scopes), null, 'scope not available: hide the card')
  assert.equal(scopeForIndex('000905', scopes), null, 'no scope for CSI 500: hide the card')
  assert.equal(scopeForIndex('000001', undefined), null)
})

test('OTC fund max drawdown matches the Funds page', () => {
  assert.equal(maxDrawdown([1]), null)
  assert.equal(maxDrawdown([1, 1.2, 0.9, 1.3]), 0.9 / 1.2 - 1)
  assert.equal(maxDrawdown([1, 1.1, 1.2]), 0)
})
