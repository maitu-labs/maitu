import assert from 'node:assert/strict'
import test from 'node:test'
import { mergeConfigSection, parseList, readPerpForm, saveResultMessage, validatePerpForm, withCryptoPerp, withNetworkDraft } from './settingsConfig.ts'

const baseConfig = () => ({
  listen: '127.0.0.1:8080', allowedHosts: [], httpProxy: '', backfillStart: '2005-01-01',
  crypto: { primary: 'auto', symbols: ['BTCUSDT'], perp: { enabled: false, venues: [], symbols: [], history: { '1h': 180 }, fundingDays: 90, oiPeriod: '1H', oiDays: 30 } },
  news: { enabled: true, sources: ['sina_724'] },
})

test('cross-card saves merge onto the latest snapshot instead of overwriting each other', () => {
  // 网络分组打开时的草稿
  const draft = { httpProxy: 'http://127.0.0.1:7890', disableUpdateCheck: true, listen: '127.0.0.1:8080', allowedHosts: 'a.local, b.local' }
  // 期间另一张卡片保存了新闻源与默认交易所，共享状态已更新
  let latest = mergeConfigSection(baseConfig(), { news: { enabled: true, sources: ['sina_724', 'ths_724'] } })
  latest = mergeConfigSection(latest, { crypto: { ...latest.crypto, primary: 'okx' } })
  // 回填起点已在“数据与同步”即时改过，网络保存不能把它写回旧值
  latest = mergeConfigSection(latest, { backfillStart: '2010-01-01' })
  const body = withNetworkDraft(latest, draft)
  assert.deepEqual(body.news.sources, ['sina_724', 'ths_724'], 'news change survives the network save')
  assert.equal(body.crypto.primary, 'okx')
  assert.equal(body.httpProxy, 'http://127.0.0.1:7890')
  assert.equal(body.disableUpdateCheck, true)
  assert.equal(withNetworkDraft(body, { ...draft, disableUpdateCheck: false }).disableUpdateCheck, false)
  assert.deepEqual(body.allowedHosts, ['a.local', 'b.local'])
  assert.equal(body.backfillStart, '2010-01-01')
})

test('parseList trims, splits on commas/whitespace, dedupes and upper-cases', () => {
  assert.deepEqual(parseList(' btcusdt,ethusdt，btcusdt  sol-usdt '), ['BTCUSDT', 'ETHUSDT', 'SOL-USDT'])
  assert.deepEqual(parseList('Host.Local a', false), ['Host.Local', 'a'])
  assert.deepEqual(parseList(null), [])
})

test('perp form reads defaults, validates input and keeps advanced fields when saving', () => {
  const cfg = baseConfig()
  const form = readPerpForm(cfg)
  assert.deepEqual(form, { enabled: false, venues: ['okx'], symbolsText: 'BTCUSDT, ETHUSDT, SOLUSDT' })
  assert.equal(validatePerpForm(form), '', 'disabled form is always valid')
  assert.match(validatePerpForm({ enabled: true, venues: [], symbolsText: 'BTCUSDT' }), /交易所/)
  assert.match(validatePerpForm({ enabled: true, venues: ['okx'], symbolsText: ' ' }), /品种/)
  assert.match(validatePerpForm({ enabled: true, venues: ['okx'], symbolsText: 'BTC-USD' }), /格式/)
  const saved = withCryptoPerp(cfg, { enabled: true, venues: ['binance', 'okx', 'bybit'], symbolsText: 'btcusdt, ethusdt' })
  assert.deepEqual(saved.crypto.perp.venues, ['okx', 'binance'], 'known venues only, canonical order')
  assert.deepEqual(saved.crypto.perp.symbols, ['BTCUSDT', 'ETHUSDT'])
  assert.equal(saved.crypto.perp.enabled, true)
  assert.equal(saved.crypto.perp.fundingDays, 90)
  assert.deepEqual(saved.crypto.perp.history, { '1h': 180 })
  assert.deepEqual(saved.crypto.symbols, ['BTCUSDT'], 'spot config untouched')
  assert.deepEqual(saved.news, cfg.news)
  assert.deepEqual(readPerpForm(saved), { enabled: true, venues: ['okx', 'binance'], symbolsText: 'BTCUSDT, ETHUSDT' })
})

test('save result message surfaces reload warnings before restart hints', () => {
  assert.equal(saveResultMessage({ warnings: ['热重载失败'] }, '已保存').level, 'error')
  assert.deepEqual(saveResultMessage({ restartRequired: true, restartKeys: ['polymarket.book'] }, '已保存'), { level: 'info', text: '已保存；polymarket.book将在重启后生效' })
  assert.deepEqual(saveResultMessage({ warnings: null }, '已保存'), { level: 'success', text: '已保存' })
})
