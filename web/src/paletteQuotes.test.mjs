import assert from 'node:assert/strict'
import test from 'node:test'
import { paletteFeedItems, paletteFeedKey, paletteQuoteStale, paletteQuoteText, parsePaletteFeedKey } from './paletteQuotes.ts'

const sec = (kind, code) => ({ section: '证券', sec: { kind, code } })

test('v7-W2：只给证券组前 6 只 A 股、ETF、指数订阅；指数用引擎代码，美股、加密、场外基金不订', () => {
  const entries = [
    { section: '页面' },
    sec('stock', '600519'), sec('index', '000001'), sec('fund', '510300'), sec('ofund', '110011'), sec('us', 'BABA'), sec('crypto', 'BTCUSDT'),
    sec('index', '399006'), sec('stock', '000001'), sec('stock', '600000'), sec('stock', '600036'), sec('stock', '601318'),
  ]
  assert.deepEqual(paletteFeedItems(entries), [
    { kind: 'stock', code: '600519' }, { kind: 'index', code: 'sh000001' }, { kind: 'fund', code: '510300' },
    { kind: 'index', code: 'sz399006' }, { kind: 'stock', code: '000001' }, { kind: 'stock', code: '600000' },
  ])
  // 上证指数和平安银行是两只，不串
  assert.equal(paletteFeedItems(entries).filter((x) => x.code.endsWith('000001')).length, 2)
  // 没有 sec 的证券行（“加入关注并打开”）跳过；同一只只订一次
  assert.deepEqual(paletteFeedItems([{ section: '证券' }, sec('stock', '600519'), sec('stock', '600519')]), [{ kind: 'stock', code: '600519' }])
  assert.deepEqual(paletteFeedItems([]), [])
})

test('v7-W2：订阅键——同一组证券同一个键，换词才换订阅；空键是不订阅', () => {
  const a = paletteFeedItems([sec('stock', '600519'), sec('index', '000300')])
  const b = paletteFeedItems([sec('stock', '600519'), sec('us', 'AAPL'), sec('index', '000300')])
  assert.equal(paletteFeedKey(a), 'stock:600519,index:sh000300')
  assert.equal(paletteFeedKey(a), paletteFeedKey(b))
  assert.deepEqual(parsePaletteFeedKey(paletteFeedKey(a)), a)
  assert.deepEqual(parsePaletteFeedKey(''), [])
})

test('v7-W2：行内文字——ETF 3 位、股票 2 位，写法同全站 fmt（不加千分位），涨跌按现价 / 昨收；没价不显示', () => {
  assert.deepEqual(paletteQuoteText('stock', { price: 1519, preClose: 1516.42 }), { price: '1519.00', pct: '+0.17%', dir: 'up' })
  assert.deepEqual(paletteQuoteText('fund', { price: 4.076, preClose: 4.1 }), { price: '4.076', pct: '-0.59%', dir: 'down' })
  assert.deepEqual(paletteQuoteText('index', { price: 3950.123, preClose: 3950.12 }), { price: '3950.12', pct: '0.00%', dir: 'flat' })
  assert.deepEqual(paletteQuoteText('stock', { price: 9.9999, preClose: 10 }), { price: '10.00', pct: '0.00%', dir: 'flat' })
  assert.deepEqual(paletteQuoteText('stock', { price: 10, preClose: 0 }), { price: '10.00', pct: '', dir: 'flat' })
  assert.equal(paletteQuoteText('stock', { price: 0, preClose: 10 }), null)
  assert.equal(paletteQuoteText('stock', undefined), null)
  // 报价待核（H1 的价格护栏）：不显示价格
  assert.equal(paletteQuoteText('fund', { price: 40.76, preClose: 4.07, suspect: true }), null)
})

test('v7：推流断开时价格标“推送中断，价格停在 时:分:秒”，正常时不标', () => {
  const snap = { time: '2026-12-21 10:41:16', arrivedAt: Date.UTC(2026, 11, 21, 2, 41, 20) }
  assert.equal(paletteQuoteStale('connected', snap), '')
  assert.equal(paletteQuoteStale('idle', snap), '')
  assert.equal(paletteQuoteStale('connecting', snap), '')
  assert.equal(paletteQuoteStale('reconnecting', snap), '推送中断，价格停在 10:41:16')
  assert.equal(paletteQuoteStale('offline', snap), '推送中断，价格停在 10:41:16')
  // 没有行情时间时用浏览器收到的时间（北京时间）
  assert.equal(paletteQuoteStale('offline', { time: '', arrivedAt: Date.UTC(2026, 11, 21, 2, 41, 20) }), '推送中断，价格停在 10:41:20')
  assert.equal(paletteQuoteStale('offline', { time: '' }), '推送中断')
  assert.equal(paletteQuoteStale('offline', undefined), '')
})

test('⌘K shows the price without 0.00% before the call auction starts', () => {
  assert.deepEqual(paletteQuoteText('stock', { price: 1530, preClose: 1530, time: '2026-12-23 09:11:26' }), { price: '1530.00', pct: '', dir: 'flat' })
  assert.equal(paletteQuoteText('stock', { price: 1530, preClose: 1530, time: '2026-12-23 09:31:00' }).pct, '0.00%')
})
