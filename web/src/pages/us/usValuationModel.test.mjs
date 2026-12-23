import assert from 'node:assert/strict'
import test from 'node:test'
import { fmtUSMarketCap, usValuationStats } from './usValuationModel.ts'

// v8-G2（方案 4.5、Y1）：报价头估值几格。没有的项不出现；四项都没有整条不出现；股息率不再乘 100；亏损写“亏损”。
test('v8-G2: market cap is written in Chinese magnitudes', () => {
  assert.equal(fmtUSMarketCap(3.9e12), '3.9 万亿美元')
  assert.equal(fmtUSMarketCap(2e12), '2 万亿美元')
  assert.equal(fmtUSMarketCap(1.25e13), '12.5 万亿美元')
  assert.equal(fmtUSMarketCap(1.38e11), '1,380 亿美元')
  assert.equal(fmtUSMarketCap(5.62e9), '56.2 亿美元')
  assert.equal(fmtUSMarketCap(4e9), '40 亿美元')
  assert.equal(fmtUSMarketCap(8.5e7), '8,500 万美元')
  // 单位按数据的币种，不写死美元
  assert.equal(fmtUSMarketCap(3.9e12, 'USD'), '3.9 万亿美元')
  assert.equal(fmtUSMarketCap(1.38e11, 'HKD'), '1,380 亿港元')
  assert.equal(fmtUSMarketCap(5.62e9, 'cny'), '56.2 亿元')
  assert.equal(fmtUSMarketCap(5.62e9, 'PEN'), '56.2 亿 PEN')
})

test('v8-G2: AAPL shows all four with the Tencent caliber on hover; dividend yield is already a percentage', () => {
  const stats = usValuationStats({ code: 'AAPL', available: true, marketCap: 3.9e12, currency: 'USD', peTtm: 37.6, pb: 52.1, dividendYieldPct: 0.33, asOf: '2026-12-17', source: 'tencent', fetchedAt: 1 })
  assert.deepEqual(stats.map((s) => `${s.label} ${s.value}`), ['市值 3.9 万亿美元', 'PE(TTM) 37.6', 'PB 52.1', '股息率 0.33%'])
  assert.ok(stats.every((s) => s.title.startsWith('腾讯口径，非官方 · 美东 12-17')))
})

test('v8-G2: partial data shows only what is there; nothing for indices or when the plugin is off', () => {
  assert.deepEqual(usValuationStats({ code: 'QQQ', available: true, marketCap: 3.1e11, peTtm: null, pb: null, dividendYieldPct: null }).map((s) => s.key), ['mcap'])
  assert.deepEqual(usValuationStats({ code: 'SPX', available: false }), [])
  assert.deepEqual(usValuationStats(null), [])
  const loss = usValuationStats({ code: 'LOSS', available: true, peTtm: null, loss: true, pb: 1.2 })
  assert.deepEqual(loss.map((s) => s.value), ['亏损', '1.2'])
  assert.ok(!usValuationStats({ code: 'X', available: true, marketCap: 1e9, peTtm: 0, pb: 0, dividendYieldPct: 0 }).some((s) => /^0/.test(s.value)), 'never a 0 cell')
})

test('v8-G2: a stale value says when it was fetched', () => {
  const [s] = usValuationStats({ code: 'AAPL', available: true, marketCap: 3.9e12, stale: true, fetchedAt: 5 }, (ms) => `T${ms}`)
  assert.match(s.title, /插件这次没取到，显示的是 T5 取到的/)
})

test('v8-G2: the valuation row reserves its height for stocks (no layout shift when it arrives), not for indices or ETFs', async () => {
  const { usValuationRowReserved } = await import('./usValuationModel.ts')
  assert.equal(usValuationRowReserved('stock'), true)
  assert.equal(usValuationRowReserved('adr'), true)
  assert.equal(usValuationRowReserved(undefined), true, 'type not synced yet → treat as a stock')
  assert.equal(usValuationRowReserved('index'), false)
  assert.equal(usValuationRowReserved('etf'), false)
})
