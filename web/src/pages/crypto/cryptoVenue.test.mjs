import assert from 'node:assert/strict'
import test from 'node:test'
import {
  acceptChartTick, applyVenueMarket, BACKFILL_DAYS, backfillDays, backfillVenue, chartQuote, cryptoTopic, effectiveVenue, fallbackNotice,
  hashVenueMarketChange, matchesChartSource, parseVenueParams, perpSupported, readStoredVenueMarket, resolveVenueMarket,
  venueOptions, venueRecovered, writeStoredVenueMarket,
} from './cryptoVenue.ts'

const memStorage = () => {
  const m = new Map()
  return { getItem: k => (m.has(k) ? m.get(k) : null), setItem: (k, v) => m.set(k, String(v)) }
}

test('parseVenueParams 只接受合法 venue/market，非法与缺失返回 null', () => {
  assert.deepEqual(parseVenueParams('#/crypto?symbol=BTCUSDT&venue=binance&market=perp'), { venue: 'binance', market: 'perp' })
  assert.deepEqual(parseVenueParams('#/crypto?venue=bybit&market=swap'), { venue: null, market: null })
  assert.deepEqual(parseVenueParams('#/crypto?symbol=BTCUSDT'), { venue: null, market: null })
  assert.deepEqual(parseVenueParams(''), { venue: null, market: null })
  assert.deepEqual(parseVenueParams(null), { venue: null, market: null })
})

test('本地设置读写与非法值防御', () => {
  const s = memStorage()
  assert.deepEqual(readStoredVenueMarket(s), { venue: null, market: null })
  writeStoredVenueMarket(s, 'okx', 'perp')
  assert.deepEqual(readStoredVenueMarket(s), { venue: 'okx', market: 'perp' })
  s.setItem('mt.cryptoVenueMarket', '{bad json')
  assert.deepEqual(readStoredVenueMarket(s), { venue: null, market: null })
  s.setItem('mt.cryptoVenueMarket', JSON.stringify({ venue: 'bybit', market: 'swap' }))
  assert.deepEqual(readStoredVenueMarket(s), { venue: null, market: null })
})

test('resolveVenueMarket：URL 优先于本地设置，缺省 auto/spot', () => {
  const stored = { venue: 'okx', market: 'spot' }
  assert.deepEqual(resolveVenueMarket({ hash: '#/crypto?venue=binance&market=spot', stored }), { venue: 'binance', market: 'spot', notice: '' })
  assert.deepEqual(resolveVenueMarket({ hash: '#/crypto?symbol=BTCUSDT', stored }), { venue: 'okx', market: 'spot', notice: '' })
  assert.deepEqual(resolveVenueMarket({ hash: '', stored: null }), { venue: 'auto', market: 'spot', notice: '' })
  // URL 只给 venue 时 market 仍取本地设置。
  assert.deepEqual(resolveVenueMarket({ hash: '#/crypto?venue=binance', stored: { venue: null, market: 'perp' }, symbol: 'BTCUSDT', perpEnabled: true, perpSymbols: ['BTCUSDT'] }), { venue: 'binance', market: 'perp', notice: '' })
})

test('resolveVenueMarket：URL 永续不支持时退回现货并提示；本地设置永续不支持静默退回', () => {
  const urlPerp = resolveVenueMarket({ hash: '#/crypto?market=perp', symbol: 'ETHUSDT', perpEnabled: true, perpSymbols: ['BTCUSDT'] })
  assert.equal(urlPerp.market, 'spot')
  assert.ok(urlPerp.notice.includes('交易所与代理'))
  const disabled = resolveVenueMarket({ hash: '#/crypto?market=perp', symbol: 'BTCUSDT', perpEnabled: false, perpSymbols: ['BTCUSDT'] })
  assert.equal(disabled.market, 'spot')
  assert.ok(disabled.notice.length > 0)
  const storedPerp = resolveVenueMarket({ hash: '', stored: { venue: null, market: 'perp' }, symbol: 'ETHUSDT', perpEnabled: true, perpSymbols: ['BTCUSDT'] })
  assert.equal(storedPerp.market, 'spot')
  assert.equal(storedPerp.notice, '')
  const ok = resolveVenueMarket({ hash: '#/crypto?market=perp', symbol: 'BTCUSDT', perpEnabled: true, perpSymbols: ['BTCUSDT'] })
  assert.equal(ok.market, 'perp')
  assert.equal(ok.notice, '')
})

test('perpSupported 与 venueOptions', () => {
  assert.equal(perpSupported('BTCUSDT', true, ['BTCUSDT']), true)
  assert.equal(perpSupported('ETHUSDT', true, ['BTCUSDT']), false)
  assert.equal(perpSupported('BTCUSDT', false, ['BTCUSDT']), false)
  assert.equal(perpSupported('', true, ['BTCUSDT']), false)
  assert.deepEqual(venueOptions(['okx', 'binance']), ['auto', 'okx', 'binance'])
  assert.deepEqual(venueOptions(['binance']), ['auto', 'binance'])
  assert.deepEqual(venueOptions(null), ['auto'])
})

test('主图订阅跟随实际交易所，等待新周期时不猜来源，恢复、切币和切现货都换主题', () => {
  const fallback = { requestedVenue: 'binance', venue: 'okx', fallback: true }
  assert.equal(cryptoTopic(fallback, 'perp', 'BTCUSDT'), 'crypto:okx:perp:BTCUSDT')
  assert.equal(cryptoTopic(fallback, 'perp', 'ETHUSDT'), 'crypto:okx:perp:ETHUSDT')
  assert.equal(cryptoTopic(null, 'perp', 'ETHUSDT'), '')
  assert.equal(cryptoTopic({ venue: 'binance' }, 'perp', 'ETHUSDT'), 'crypto:binance:perp:ETHUSDT')
  assert.equal(cryptoTopic({ venue: 'auto', source: 'okx' }, 'spot', 'BTCUSDT'), 'crypto:okx:spot:BTCUSDT')
  assert.equal(cryptoTopic({ venue: 'auto' }, 'spot', 'BTCUSDT'), '')
})

test('恢复只看原选交易所的同市场、币种和周期', () => {
  const row = { venue: 'binance', market: 'perp', symbol: 'BTCUSDT', interval: '1h', count: 1 }
  const recovered = (...rows) => venueRecovered(rows, 'binance', 'perp', 'BTCUSDT', '1h')
  assert.equal(recovered({ ...row, venue: 'okx' }, { ...row, market: 'spot' }, { ...row, symbol: 'ETHUSDT' },
    { ...row, interval: '1d' }, { ...row, count: 0 }), false)
  assert.equal(recovered(row), true)
  assert.equal(venueRecovered([row], 'auto', 'perp', 'BTCUSDT', '1h'), true)
  assert.equal(venueRecovered([row], 'auto', 'perp', 'BTCUSDT', '1d'), false)
})

test('effectiveVenue：auto 取实际 source，单一 venue 取 venue', () => {
  assert.equal(effectiveVenue({ venue: 'binance', source: 'binance' }), 'binance')
  assert.equal(effectiveVenue({ venue: 'auto', source: 'okx' }), 'okx')
  assert.equal(effectiveVenue({ venue: 'auto', source: '' }), '')
  assert.equal(effectiveVenue(null), '')
})

test('fallbackNotice 文案', () => {
  assert.equal(fallbackNotice('binance', { venue: 'okx' }), '所选交易所（币安）暂无该周期数据，已回退至 OKX')
  assert.equal(fallbackNotice('binance', { venue: 'auto', source: 'okx' }), '所选交易所（币安）暂无该周期数据，已回退至 OKX')
  assert.equal(fallbackNotice('okx', { venue: 'auto', source: '' }), '所选交易所（OKX）暂无该周期数据，已回退至 自动（多源合并）')
})

test('matchesChartSource：crypto_unavailable 只在 venue 等于当前显示来源时提示', () => {
  const meta = { venue: 'okx', source: 'okx' }
  assert.equal(matchesChartSource({ venue: 'binance', market: 'spot', symbol: 'BTCUSDT' }, meta, 'spot', 'BTCUSDT'), false)
  assert.equal(matchesChartSource({ venue: 'okx', market: 'spot', symbol: 'BTCUSDT' }, meta, 'spot', 'BTCUSDT'), true)
  assert.equal(matchesChartSource({ venue: 'okx', market: 'perp', symbol: 'BTCUSDT' }, meta, 'spot', 'BTCUSDT'), false)
  assert.equal(matchesChartSource({ venue: 'okx', market: 'spot', symbol: 'ETHUSDT' }, meta, 'spot', 'BTCUSDT'), false)
  // 回退后显示来源是 auto 里的实际 source（okx），binance 的不可用事件不提示（RO6）。
  const fallbackMeta = { venue: 'auto', source: 'okx', fallback: true }
  assert.equal(matchesChartSource({ venue: 'binance', market: 'spot', symbol: 'BTCUSDT' }, fallbackMeta, 'spot', 'BTCUSDT'), false)
  assert.equal(matchesChartSource({ venue: 'okx', market: 'spot', symbol: 'BTCUSDT' }, fallbackMeta, 'spot', 'BTCUSDT'), true)
  assert.equal(matchesChartSource(null, meta, 'spot', 'BTCUSDT'), false)
  assert.equal(matchesChartSource({ venue: 'okx', market: 'spot', symbol: 'BTCUSDT' }, null, 'spot', 'BTCUSDT'), false)
})

test('matchesChartSource：实时 bar/tick 按 venue、market 过滤，不混两家交易所', () => {
  const meta = { venue: 'binance', source: 'binance' }
  const bar = { venue: 'binance', market: 'spot', symbol: 'BTCUSDT' }
  const tick = { venue: 'binance', market: 'spot', symbol: 'BTCUSDT' }
  assert.equal(matchesChartSource(bar, meta, 'spot', 'BTCUSDT'), true)
  assert.equal(matchesChartSource(tick, meta, 'spot', 'BTCUSDT'), true)
  assert.equal(matchesChartSource({ ...bar, venue: 'okx' }, meta, 'spot', 'BTCUSDT'), false)
  assert.equal(matchesChartSource({ ...bar, market: 'perp' }, meta, 'spot', 'BTCUSDT'), false)
  // venue=auto 时按实际 source 过滤。
  const autoMeta = { venue: 'auto', source: 'okx' }
  assert.equal(matchesChartSource({ ...bar, venue: 'okx' }, autoMeta, 'spot', 'BTCUSDT'), true)
  assert.equal(matchesChartSource(bar, autoMeta, 'spot', 'BTCUSDT'), false)
})

test('backfillDays 默认天数与不支持周期', () => {
  assert.deepEqual(BACKFILL_DAYS, { '1m': 3, '5m': 14, '15m': 30, '1h': 90, '1d': 365 })
  assert.equal(backfillDays('1m'), 3)
  assert.equal(backfillDays('5m'), 14)
  assert.equal(backfillDays('15m'), 30)
  assert.equal(backfillDays('1h'), 90)
  assert.equal(backfillDays('1d'), 365)
  assert.equal(backfillDays('4h'), null)
})

test('backfillVenue：auto 时取实际 venue，空则隐藏入口，绝不返回 auto', () => {
  assert.equal(backfillVenue({ venue: 'auto', source: 'okx' }), 'okx')
  assert.equal(backfillVenue({ venue: 'binance', source: 'binance' }), 'binance')
  assert.equal(backfillVenue({ venue: 'auto', source: '' }), '')
  assert.equal(backfillVenue(null), '')
})

test('applyVenueMarket：同一事件循环连续两次变更都生效（RP2）', () => {
  // 先点「币安」再点「永续」：两次修改都保留，第一次选择不丢失。
  let sel = { venue: 'auto', market: 'spot' }
  sel = applyVenueMarket(sel, { venue: 'binance' })
  sel = applyVenueMarket(sel, { market: 'perp' })
  assert.deepEqual(sel, { venue: 'binance', market: 'perp' })
  // 反序同样保留两次修改。
  let s2 = { venue: 'auto', market: 'spot' }
  s2 = applyVenueMarket(s2, { market: 'perp' })
  s2 = applyVenueMarket(s2, { venue: 'okx' })
  assert.deepEqual(s2, { venue: 'okx', market: 'perp' })
  // 未提供的字段保持当前值；纯函数不改输入。
  const base = { venue: 'okx', market: 'perp' }
  assert.deepEqual(applyVenueMarket(base, {}), { venue: 'okx', market: 'perp' })
  assert.deepEqual(applyVenueMarket(base, { venue: 'auto' }), { venue: 'auto', market: 'perp' })
  assert.deepEqual(base, { venue: 'okx', market: 'perp' })
})

test('hashVenueMarketChange：同品种 URL 只改 venue / 只改 market / 两者都改（RQ3）', () => {
  const cfg = { symbol: 'BTCUSDT', perpEnabled: true, perpSymbols: ['BTCUSDT'] }
  const cur = { venue: 'okx', market: 'spot' }
  // 只改 venue
  let r = hashVenueMarketChange(cur, { ...cfg, hash: '#/crypto?symbol=BTCUSDT&venue=binance&market=spot' })
  assert.equal(r.venue, 'binance'); assert.equal(r.market, 'spot'); assert.equal(r.changed, true)
  // 只改 market
  r = hashVenueMarketChange(cur, { ...cfg, hash: '#/crypto?symbol=BTCUSDT&venue=okx&market=perp' })
  assert.equal(r.venue, 'okx'); assert.equal(r.market, 'perp'); assert.equal(r.changed, true)
  // 两者都改
  r = hashVenueMarketChange(cur, { ...cfg, hash: '#/crypto?symbol=BTCUSDT&venue=binance&market=perp' })
  assert.equal(r.venue, 'binance'); assert.equal(r.market, 'perp'); assert.equal(r.changed, true)
  // 与当前相同：changed=false
  r = hashVenueMarketChange(cur, { ...cfg, hash: '#/crypto?symbol=BTCUSDT&venue=okx&market=spot' })
  assert.equal(r.changed, false)
  // URL 缺 venue/market：保留当前选择
  r = hashVenueMarketChange({ venue: 'binance', market: 'perp' }, { ...cfg, hash: '#/crypto?symbol=BTCUSDT' })
  assert.equal(r.venue, 'binance'); assert.equal(r.market, 'perp'); assert.equal(r.changed, false)
})

test('hashVenueMarketChange：URL 永续不支持退回现货并提示；切到不支持品种静默退回（RQ3）', () => {
  // URL 指定 perp 但品种未配置 → 退回现货并提示；当前已是现货时选择不变（changed=false）但仍有提示
  let r = hashVenueMarketChange({ venue: 'okx', market: 'spot' }, { hash: '#/crypto?symbol=ETHUSDT&venue=okx&market=perp', symbol: 'ETHUSDT', perpEnabled: true, perpSymbols: ['BTCUSDT'] })
  assert.equal(r.market, 'spot'); assert.equal(r.changed, false); assert.ok(r.notice.includes('已退回现货'))
  // 当前 perp，URL 只改 symbol 到不支持品种（未显式 perp）→ 静默退回
  r = hashVenueMarketChange({ venue: 'okx', market: 'perp' }, { hash: '#/crypto?symbol=ETHUSDT', symbol: 'ETHUSDT', perpEnabled: true, perpSymbols: ['BTCUSDT'] })
  assert.equal(r.market, 'spot'); assert.equal(r.changed, true); assert.equal(r.notice, '')
  // 永续未启用
  r = hashVenueMarketChange({ venue: 'okx', market: 'spot' }, { hash: '#/crypto?symbol=BTCUSDT&market=perp', symbol: 'BTCUSDT', perpEnabled: false, perpSymbols: [] })
  assert.equal(r.market, 'spot'); assert.ok(r.notice.includes('已退回现货'))
})
test('reconnect waits for the latest closed bucket and retries old local tails from the original anchor', async () => {
  const { recoverClosedTail } = await import('../../kline/recoverTail.ts')
  const calls = [], waits = []
  const bars = (...times) => times.map(t => ({ t }))
  const page = async cursor => {
    calls.push(cursor)
    if (calls.length === 1) return { bars: bars(100, 200), more: true, next: 100 }
    return cursor ? { bars: bars(100, 200, 300), more: false, next: 100 } : { bars: bars(400, 500), more: true, next: 400 }
  }
  const result = await recoverClosedTail(200, 100, page, { now: () => 620, wait: async ms => waits.push(ms) })
  assert.deepEqual(calls, [0, 0, 400])
  assert.equal(waits.length, 1)
  assert.equal(result.gap, false)
  assert.deepEqual(result.bars.map(b => b.t), [100, 200, 300, 400, 500])
})

test('stale local crypto tail eventually reports a gap even if the anchor is present', async () => {
  const { recoverClosedTail } = await import('../../kline/recoverTail.ts')
  let attempts = 0
  const page = async () => { attempts++; return { bars: [{ t: 100 }, { t: 200 }], more: false, next: 100 } }
  const result = await recoverClosedTail(200, 100, page, { now: () => 620, wait: async () => {} })
  assert.ok(attempts > 1 && attempts <= 5)
  assert.equal(result.gap, true)
})

test('eight-page cap and interior holes advance the live anchor instead of repeatedly scanning history', async () => {
  const { recoverClosedTail } = await import('../../kline/recoverTail.ts')
  for (const hole of [false, true]) {
    let calls = 0
    const result = await recoverClosedTail(100, 100, async cursor => {
      calls++
      const t = cursor || 1000
      return { bars: hole ? [{ t: 100 }, { t: 900 }, { t }] : [{ t }], more: true, next: t - 100 }
    }, { now: () => 1150 })
    assert.equal(calls, hole ? 1 : 8)
    assert.equal(result.historyGap, true)
    assert.equal(result.nextAnchor, 1000)
    const next = await recoverClosedTail(result.nextAnchor, 100, async () => {
      calls++
      return { bars: [{ t: 1000 }, { t: 1100 }], more: true, next: 900 }
    }, { now: () => 1250 })
    assert.equal(calls, hole ? 2 : 9)
    assert.equal(next.gap, false)
  }
})

test('a merely delayed exchange keeps the old live anchor without reporting a permanent hole', async () => {
  const { recoverClosedTail } = await import('../../kline/recoverTail.ts')
  const result = await recoverClosedTail(100, 100, async () => ({ bars: [{ t: 100 }, { t: 200 }], more: false, next: 100 }),
    { now: () => 420, wait: async () => {} })
  assert.equal(result.historyGap, false)
  assert.equal(result.nextAnchor, 100)
})

test('永续报价头整笔选取，不能混用现货、其他交易所或过期推流', () => {
  const now = Date.UTC(2026, 11, 25, 9)
  const data = { symbol: 'BTCUSDT', market: 'perp', meta: { venue: 'okx' }, now, bar: { c: 222, t: now - 60_000 } }
  const tick = { symbol: data.symbol, time: new Date(now).toISOString(), price: 223, market: 'perp', venue: 'okx' }
  for (const other of [null, { ...tick, market: 'spot' }, { ...tick, venue: 'binance' }, { ...tick, symbol: 'ETHUSDT' }]) {
    const q = chartQuote({ ...data, tick: other })
    assert.equal(q.price, 222)
    assert.equal(q.lastT, data.bar.t)
    assert.equal(q.pct24h, undefined)
    assert.equal(q.tickTime, undefined)
  }
  assert.equal(chartQuote({ ...data, meta: null, tick }).price, null)
  const live = chartQuote({ ...data, tick })
  assert.equal(live.price, 223)
  assert.equal(live.pct24h, undefined)
  assert.equal(live.tickTime, tick.time)
  assert.equal(chartQuote({ ...data, tick, now: now + 60_000 }).stale, true)
})

test('同一 5 分钟桶的旧 tick 不能更新报价、可用状态或本根收盘价', () => {
  const meta = { venue: 'okx' }
  const tick = { venue: 'okx', market: 'perp', symbol: 'BTCUSDT', time: '2026-12-25T02:02:00Z', price: 101 }
  const older = { ...tick, time: '2026-12-25T02:01:00Z', price: 99 }
  assert.ok(acceptChartTick(tick, null, meta, 'perp', tick.symbol))
  assert.equal(acceptChartTick(older, tick, meta, 'perp', tick.symbol), false)
  assert.equal(acceptChartTick(tick, null, meta, 'spot', tick.symbol), false)
  assert.ok(acceptChartTick(older, { ...tick, venue: 'binance' }, meta, 'perp', tick.symbol))
})

test('只有同所同合约新报价才能亮绿点，过期或未收到时只显示收盘价及该根涨跌', () => {
  const now = Date.UTC(2026, 11, 31, 16)
  const data = { symbol: 'BTCUSDT', market: 'perp', meta: { venue: 'okx' }, now, bar: { o: 100, c: 101, t: now - 3600000 } }
  const tick = { symbol: data.symbol, time: new Date(now).toISOString(), price: 99, market: 'perp', venue: 'okx' }
  for (const other of [null, { ...tick, market: 'spot' }, { ...tick, venue: 'binance' }, { ...tick, time: new Date(now - 30000).toISOString() }]) {
    const q = chartQuote({ ...data, tick: other })
    assert.equal(q.price, 101)
    assert.equal(q.tickTime, undefined)
    assert.equal(q.status, '仅有收盘价')
    assert.ok(q.change > 0)
  }
  const live = chartQuote({ ...data, tick, current: { o: 100, c: 99 } })
  assert.equal(live.price, 99)
  assert.equal(live.tickTime, tick.time)
  assert.ok(live.change < 0)
  assert.equal(chartQuote({ ...data, tick: null, bar: undefined }).status, '等待报价')
})
