import '../../test/registerTsx.mjs'
import test from 'node:test'
import assert from 'node:assert/strict'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { panelVenue } from './cryptoPerp.ts'

const { CryptoRail } = await import('./CryptoRail.tsx')
const { CryptoMarketList } = await import('./CryptoMarketList.tsx')
const { Settlement } = await import('./CryptoPerpPanel.tsx')
const { CryptoPerpView } = await import('./CryptoPerpView.tsx')
const render = (component, props) => renderToStaticMarkup(createElement(component, props))
const symbol = 'BTCUSDT'
const venues = ['binance', 'okx']

test('永续跟随主图实际来源，自动、回退、等待和未配置均不猜第一家', () => {
  assert.equal(panelVenue('auto', venues, 'okx'), 'okx')
  assert.equal(panelVenue('binance', venues, 'okx'), 'okx')
  assert.equal(panelVenue('okx', venues, ''), '')
  assert.equal(panelVenue('okx', ['binance'], 'okx'), '')
  assert.equal(panelVenue('auto', venues), 'binance')
})

test('未配置主图交易所时不展示其他交易所的指标、告警或解读', () => {
  const html = render(CryptoPerpView, {
    symbol, perpEnabled: true, perpSymbols: [symbol], perpVenues: ['binance'],
    pageVenue: 'auto', perpVenue: 'okx', comparison: 'binance', market: 'cn',
  })
  assert.match(html, /暂无 OKX · BTC\/USDT 永续合约数据/)
  assert.doesNotMatch(html, /币安|设为告警|ai-insight|crypto-perp-panel/)
})

test('永续右栏只给跳转，现货共振和关键位一起收起，现货入口保留', () => {
  const rail = { symbol, perpEnabled: true, perpSymbols: [symbol], item: null, market: 'cn' }
  const html = render(CryptoRail, { ...rail, perpVenue: 'okx' })
  assert.match(html, /OKX 永续 · 查看最近结算/)
  assert.doesNotMatch(html, /crypto-funding|年化|%/)
  assert.match(html, /<details(?![^>]*open).*默认现货.*24h 关键位.*<\/details>/s)
  assert.match(render(CryptoRail, rail), /crypto-funding/)
  const list = render(CryptoMarketList, { symbols: [symbol], active: symbol, ticks: {}, snapshots: {}, followedItems: {}, perp: true })
  assert.match(list, /现货参考.*BTC\/USDT/s)
})

test('结算时间用 settled.t，正负、真实零和缺数分开显示，手选对照注明主图', () => {
  const t = Date.UTC(2026, 11, 31, 16)
  const show = (settled, venue = 'okx') => render(Settlement, { symbol, venue, perpVenue: 'okx', settled })
  const html = show({ t, rate: 0.0001 })
  assert.match(html, /OKX.*BTC\/USDT.*已结算.*\+0\.0100%.*北京时间.*01-01 00:00/s)
  assert.match(show({ t, rate: 0 }), /已结算.*0\.0000%/)
  const comparison = show({ t, rate: -0.000017 }, 'binance')
  assert.match(comparison, /当前对照币安，主图 OKX/)
  assert.match(comparison, /-0\.0017%/)
  for (const missing of [null, { t: 0, rate: 0 }, { t, rate: null }]) {
    const empty = show(missing)
    assert.match(empty, /OKX.*BTC\/USDT.*暂无有效结算/)
    assert.doesNotMatch(empty, /%|已结算/)
  }
})
