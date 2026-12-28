import test from 'node:test'
import assert from 'node:assert/strict'
import { orderEstimate } from './orderEstimate.ts'

const now = Date.parse('2026-12-26T11:00:00+08:00')
const date = '2026-12-25'
const dates = Array.from({ length: 25 }, (_, i) => '2026-12-' + String(i + 1).padStart(2, '0'))
  .filter(d => ![0, 6].includes(new Date(d).getUTCDay()))
dates.unshift('2026-11-27', '2026-11-30')

function sample(kind = 'fund', code = '160416', price = 2.14) {
  return {
    kind, price, now, stalled: false,
    order: { code, side: 'buy', qty: 23300 },
    snap: { kind, code, price, date, time: date + ' 15:00:00', trading: false, feed: 'closed', volume: 900000 },
    daily: { kind, code, dates, close: dates.map(() => price), amount: dates.map((_, i) => i ? 3060600 : 1e10),
      sessionWindow: { asOf: '2026-12-26', tradingDay: false, lastComplete: date, dates: dates.slice(-20) } },
    view: { account: { id: 1 }, replayVersion: 'one', state: { cash: 300000, equity: 300000, positions: null, asOf: date },
      riskUsage: { maxPositionPct: 0, positions: [{ code, pct: 20 }] }, orders: [{ code, side: 'buy', qty: 5000, status: 'pending' }] },
    valuation: { replayVersion: 'one', phase: 'holiday', rows: [] },
  }
}

test('160416 收盘按元显示，待买和不限额都不改变已成交持仓，510300 不舍成零', () => {
  const p = sample()
  assert.deepEqual(orderEstimate(p), { estimate: '预计 49,862 元 · 占20日均额 1.63%', position: '若本单成交 0 → 16.62%' })
  const etf = sample('fund', '510300', 5)
  etf.order.qty = 10000
  etf.daily.amount.fill(7_040_000_000)
  assert.equal(orderEstimate(etf).estimate, '预计 50,000 元 · 占20日均额 0.00071%')
  etf.order.qty = 0
  assert.equal(orderEstimate(etf), null)
})

test('160416 缺 12 月 10 日整根日线时不把 11 月 27 日巨额成交补进均额，仍可核对当日仓位', () => {
  const p = sample()
  const i = dates.indexOf('2026-12-10')
  p.daily.dates = dates.filter((_, j) => j !== i)
  p.daily.amount.splice(i, 1)
  assert.equal(p.daily.dates.length, 20)
  const withoutAverage = { estimate: '预计 49,862 元', position: '若本单成交 0 → 16.62%' }
  assert.deepEqual(orderEstimate(p), withoutAverage)
  delete p.daily.sessionWindow.dates
  assert.deepEqual(orderEstimate(p), withoutAverage)
})

test('12 月 26 日新空仓无回放日，11 月 26 日旧收盘价或未经当日日历核对的价格只算金额', () => {
  const p = sample()
  p.view.state.asOf = ''
  p.snap.date = '2026-11-26'
  p.snap.time = '2026-11-26 15:00:00'
  const amountOnly = { estimate: '预计 49,862 元', position: '' }
  assert.deepEqual(orderEstimate({ ...p, daily: null }), amountOnly)
  const fallback = { ...p, snap: undefined }
  assert.equal(orderEstimate(fallback).position, '若本单成交 0 → 16.62%')
  assert.deepEqual(orderEstimate({ ...fallback, daily: { ...p.daily, dates: ['2026-11-26'], close: [2.14] } }), amountOnly)
  assert.deepEqual(orderEstimate({ ...fallback, daily: { ...p.daily, close: [2.15] } }), amountOnly)
  p.daily.dates = []
  assert.deepEqual(orderEstimate(p), amountOnly)
  p.snap = sample().snap
  assert.deepEqual(orderEstimate({ ...p, daily: { ...p.daily, sessionWindow: undefined } }), amountOnly)
  p.daily.sessionWindow.asOf = '2026-12-25'
  assert.deepEqual(orderEstimate(p), amountOnly)
})

test('普通股票从已持有数量推算，待卖只扣可卖，卖出不足不推算，换账户后不沿用旧估值', () => {
  const p = sample('stock', '600000', 10)
  const row = { code: '600000', kind: 'stock', qty: 3000, priceDate: date, sellable: 2000 }
  p.view.state.positions = [row]
  p.view.orders.push({ code: row.code, side: 'sell', qty: 1000, status: 'pending' })
  p.valuation.rows = [row]
  p.order.qty = 2000
  assert.equal(orderEstimate(p).position, '若本单成交 10.00% → 16.67%')
  p.order.side = 'sell'
  assert.equal(orderEstimate(p).position, '若本单成交 10.00% → 3.33%')
  p.order.qty = 2001
  assert.deepEqual(orderEstimate(p), { estimate: '预计 20,010 元', position: '' })
  p.order.qty = 2000
  p.view = { ...p.view, account: { id: 2 }, replayVersion: 'two', state: { ...p.view.state, equity: 600000 } }
  assert.deepEqual(orderEstimate(p), { estimate: '预计 20,000 元', position: '' })
  p.valuation.replayVersion = 'two'
  assert.equal(orderEstimate(p).position, '若本单成交 5.00% → 1.67%')
  p.view.state.equity = 0
  assert.equal(orderEstimate(p).position, '')
})

function trading() {
  const p = sample('stock', '300001', 10)
  p.now = Date.parse(date + 'T10:30:00+08:00')
  p.daily.sessionWindow = { asOf: date, tradingDay: true, lastComplete: '2026-12-24', dates: dates.slice(0, -1) }
  Object.assign(p.snap, { trading: true, time: date + ' 10:30:00', feed: 'live', arrivedAt: p.now, recvAt: p.now, source: 'tdx' })
  Object.assign(p.valuation, { phase: 'open', day: date, basis: 'live', equity: 299000, suspect: [] })
  const row = { kind: p.kind, code: p.order.code, qty: 3000, sellable: 2000, value: 29000 }
  p.view.state.positions = [row]
  p.valuation.rows = [row]
  p.order.qty = 2000
  return p
}

test('盘中重估分母中的当前持仓，今日未完成再大也排除。日线缺口、错位、跨日不凑满 20 天', () => {
  const p = trading()
  p.daily.amount.fill(1e6)
  p.daily.amount[20] = 1e10
  assert.deepEqual(orderEstimate(p), { estimate: '预计 20,000 元 · 占20日均额 2.00%', position: '若本单成交 10.00% → 16.67%' })
  p.daily = { ...p.daily, dates: dates.slice(0, -1), amount: p.daily.amount.slice(0, -1), nextSession: date }
  assert.match(orderEstimate(p).estimate, /2.00%/)
  for (const diff of [{ nextSession: undefined }, { amount: p.daily.amount.slice(1) }, { code: '600000' },
    { dates: dates.slice(1, -1), amount: p.daily.amount.slice(1) }, { needsRefresh: true }]) {
    assert.equal(orderEstimate({ ...p, daily: { ...p.daily, ...diff } }).estimate, '预计 20,000 元')
  }
  for (const missing of [null, 0, NaN, Infinity]) {
    p.daily.amount[8] = missing
    assert.equal(orderEstimate(p).estimate, '预计 20,000 元')
  }
  const closed = sample()
  closed.daily.amount[8] = null
  assert.equal(orderEstimate(closed).estimate, '预计 49,862 元')
})

test('只要数量和参考价有效，报价过期、停牌、待核、断流或账户未对上仍保留金额，省去两项推算', () => {
  const p = trading()
  const amountOnly = { estimate: '预计 20,000 元', position: '' }
  for (const price of [0, -1, NaN, Infinity]) assert.equal(orderEstimate({ ...p, price }), null)
  for (const diff of [{ halted: true }, { suspect: true }, { feed: 'slow' }, { date: '2026-12-24' },
    { volume: 0, open: 0 }, { code: '000001' }, { recvAt: p.now - 7000, arrivedAt: p.now - 7000 }]) {
    assert.deepEqual(orderEstimate({ ...p, snap: { ...p.snap, ...diff } }), amountOnly)
  }
  assert.deepEqual(orderEstimate({ ...p, stalled: true }), amountOnly)
  assert.deepEqual(orderEstimate({ ...p, valuation: null }), amountOnly)
  assert.deepEqual(orderEstimate({ ...p, valuation: { ...p.valuation, replayVersion: 'old' } }), amountOnly)
  for (const diff of [{ day: '2026-12-24' }, { waiting: 1 }, { equity: null }, { atClose: 1 }]) {
    assert.equal(orderEstimate({ ...p, valuation: { ...p.valuation, ...diff } }).position, '')
  }
  const closed = sample()
  closed.view.state.asOf = '2026-12-24'
  assert.deepEqual(orderEstimate(closed), { estimate: '预计 49,862 元', position: '' })
})

test('收盘后只认当天已收完的数据，休市新空仓账户仅用已核对的现金，卖光归零', () => {
  const p = sample()
  p.view.state.asOf = ''
  assert.equal(orderEstimate(p).position, '若本单成交 0 → 16.62%')
  p.now = Date.parse(date + 'T15:45:00+08:00')
  Object.assign(p.daily.sessionWindow, { asOf: date, tradingDay: true })
  p.valuation = { ...p.valuation, phase: 'closed', basis: 'close', equity: 300000, day: date }
  assert.match(orderEstimate(p).estimate, /1.63%/)
  p.snap.time = date + ' 14:57:00'
  assert.deepEqual(orderEstimate(p), { estimate: '预计 49,862 元', position: '' })
  const stock = trading()
  stock.order = { ...stock.order, side: 'sell', qty: 3000 }
  stock.valuation.rows[0].sellable = 3000
  assert.equal(orderEstimate(stock).position, '若本单成交 10.00% → 0')
  stock.snap.time = date + ' 09:25:00'
  assert.deepEqual(orderEstimate(stock), { estimate: '预计 30,000 元', position: '' })
})
