import assert from 'node:assert/strict'
import test from 'node:test'
import { api } from '../../api/endpoints.ts'
import { PREFETCH_TTL_MS } from '../../api/prefetch.ts'
import { createQueryCache } from '../../hooks/queryCacheCore.ts'
import { usInstalled, usPreviewPrice, openUSSymbol, quoteWaitText, startUSLoad } from './usInitial.ts'

test('quote, preferred minutes and daily start together and the chart reuses its first request', async (t) => {
  const ctrl = new AbortController()
  const quote = Promise.withResolvers()
  const minutes = Promise.withResolvers()
  const daily = Promise.withResolvers()
  t.mock.method(api, 'securityUS', () => quote.promise)
  t.mock.method(api, 'usIntraday', () => minutes.promise)
  t.mock.method(api, 'usDaily', () => daily.promise)

  const load = startUSLoad('QQQ', '5m', ctrl.signal)
  assert.deepEqual(api.securityUS.mock.calls[0].arguments, ['QQQ', ctrl.signal])
  assert.deepEqual(api.usIntraday.mock.calls[0]?.arguments, ['QQQ', '5m', ctrl.signal])
  assert.deepEqual(api.usDaily.mock.calls[0]?.arguments, ['QQQ', ctrl.signal])
  daily.reject(new Error('daily failed'))
  quote.resolve({ code: 'QQQ' })
  assert.equal((await load.status).code, 'QQQ')
  await assert.rejects(load.daily(), /daily failed/)
  minutes.resolve({ code: 'QQQ', period: '5m' })
  assert.equal((await load.intraday('5m')).period, '5m')
  assert.equal(api.usIntraday.mock.callCount(), 1)
  assert.equal(api.usDaily.mock.callCount(), 1)
  await load.intraday('1m')
  assert.equal(api.usIntraday.mock.calls[1].arguments[1], '1m')
})

test('a daily chart also starts the one-minute request and switching symbols cancels all three', (t) => {
  const ctrl = new AbortController()
  const signals = []
  for (const method of ['securityUS', 'usIntraday', 'usDaily']) {
    t.mock.method(api, method, (...args) => {
      signals.push(args.at(-1))
      return Promise.resolve({})
    })
  }
  startUSLoad('AAPL', '1d', ctrl.signal)
  assert.equal(api.usIntraday.mock.calls[0]?.arguments[1], '1m')
  ctrl.abort()
  assert.equal(signals.length, 3)
  assert.ok(signals.every(s => s.aborted))
})

test('mounting a chart after its first result expires or has already been used makes a fresh request', async (t) => {
  t.mock.timers.enable({ apis: ['Date'], now: 100 })
  t.mock.method(api, 'securityUS', async () => ({}))
  t.mock.method(api, 'usIntraday', async () => ({}))
  t.mock.method(api, 'usDaily', async () => ({}))
  const load = startUSLoad('QQQ', null, new AbortController().signal)
  await load.status
  await load.intraday('1m')
  await load.intraday('1m')
  assert.equal(api.usIntraday.mock.callCount(), 2)
  t.mock.timers.tick(PREFETCH_TTL_MS + 1)
  await load.daily()
  assert.equal(api.usDaily.mock.callCount(), 2)
})

test('direct navigation starts the quote before plugin status, without requesting charts for a missing plugin', async t => {
  const security = Promise.withResolvers()
  t.mock.method(api, 'securityUS', () => security.promise)
  t.mock.method(api, 'usIntraday', async () => ({}))
  t.mock.method(api, 'usDaily', async () => ({}))
  const ctrl = new AbortController()
  const missing = startUSLoad('SPY', '1m', ctrl.signal, Promise.resolve(false))
  assert.equal(api.securityUS.mock.callCount(), 1)
  security.resolve({ state: 'plugin_missing' })
  await missing.status
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(api.usIntraday.mock.callCount(), 0)
  assert.equal(api.usDaily.mock.callCount(), 0)
})

test('a delayed plugin check starts charts while the quote is pending, once and only for the active symbol', async t => {
  const plugin = Promise.withResolvers()
  t.mock.method(api, 'securityUS', () => new Promise(() => {}))
  t.mock.method(api, 'usIntraday', async () => ({}))
  t.mock.method(api, 'usDaily', async () => ({}))
  const old = new AbortController()
  startUSLoad('SPY', '1m', old.signal, plugin.promise)
  old.abort()
  const load = startUSLoad('QQQ', '1m', new AbortController().signal, plugin.promise)
  plugin.resolve(true)
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(api.usIntraday.mock.calls[0].arguments[0], 'QQQ')
  await load.intraday('1m')
  await load.daily()
  assert.equal(api.usIntraday.mock.callCount(), 1)
  assert.equal(api.usDaily.mock.callCount(), 1)
})

test('a known missing or disabled plugin only requests the security status', async (t) => {
  t.mock.method(api, 'securityUS', async () => ({ state: 'plugin_disabled' }))
  t.mock.method(api, 'usIntraday', async () => ({}))
  t.mock.method(api, 'usDaily', async () => ({}))
  const load = startUSLoad('QQQ', '1m', new AbortController().signal, false)
  assert.equal((await load.status).state, 'plugin_disabled')
  assert.equal(api.usIntraday.mock.callCount(), 0)
  assert.equal(api.usDaily.mock.callCount(), 0)
})

test('the slow quote message starts after three seconds and uses whole elapsed seconds', () => {
  assert.equal(quoteWaitText(2999), '')
  assert.equal(quoteWaitText(3000), '正在向行情源取，已等 3 秒')
  assert.equal(quoteWaitText(7900), '正在向行情源取，已等 7 秒')
})

test('switching from ready A to B: status failure leaves charts usable and retry refreshes B', async (t) => {
  const bStatus = Promise.withResolvers()
  const bDaily = Promise.withResolvers()
  let first = true
  t.mock.method(api, 'securityUS', async code => {
    if (code === 'B' && first) {
      first = false
      return bStatus.promise
    }
    return { state: 'ready', code }
  })
  t.mock.method(api, 'usIntraday', async (code, period, signal) => {
    signal.throwIfAborted()
    return { code, period }
  })
  t.mock.method(api, 'usDaily', async (code, signal) => {
    if (code === 'B') await bDaily.promise
    signal.throwIfAborted()
    return { code }
  })
  let load, status, failure
  const open = code => openUSSymbol(code, {
    period: () => '1m', prefetchCharts: true,
    onLoad: value => { load = value },
    onStatus: value => { status = value },
    onFailure: value => { failure = value },
  })
  const leaveA = open('A')
  await load.status
  assert.equal(status.code, 'A')
  leaveA()
  const leaveB = open('B')
  const initialB = load
  const dailySignal = api.usDaily.mock.calls[1].arguments[1]
  bStatus.reject(new Error('offline'))
  await assert.rejects(load.status, /offline/)
  assert.equal(failure.code, 'B')
  assert.equal(dailySignal.aborted, false)
  bDaily.resolve()
  assert.equal((await load.daily()).code, 'B')
  assert.equal((await load.intraday('5m')).period, '5m')
  failure.retry()
  await load.status
  assert.notEqual(load, initialB)
  assert.equal(failure, null)
  assert.equal(status.code, 'B')
  assert.equal((await load.daily()).code, 'B')
  assert.equal(dailySignal.aborted, false)
  leaveB()
  assert.equal(dailySignal.aborted, true)
})

test('confirmed missing or disabled plugin stops charts, an unknown status does not', async (t) => {
  t.mock.method(api, 'securityUS', async code => ({ state: code }))
  t.mock.method(api, 'usIntraday', async () => ({}))
  t.mock.method(api, 'usDaily', async () => ({}))
  for (const state of ['plugin_missing', 'plugin_disabled', 'unknown']) {
    let load
    const leave = openUSSymbol(state, {
      period: () => null, prefetchCharts: true,
      onLoad: value => { load = value }, onStatus: () => {}, onFailure: () => {},
    })
    await load.status
    assert.equal(api.usDaily.mock.calls.at(-1).arguments[1].aborted, state !== 'unknown')
    leave()
  }
})

test('an invalidated installation result never prefetches charts after removal', async t => {
  const cache = createQueryCache()
  cache.set('us', { installed: true })
  t.mock.method(api, 'usStatus', async () => ({ installed: false }))
  assert.equal(await usInstalled(cache, 'us'), true)
  cache.invalidate('us')
  assert.equal(await usInstalled(cache, 'us'), false)
  assert.equal(api.usStatus.mock.callCount(), 1)
})

test('index preview uses points while ETFs retain currency', () => {
  assert.equal(usPreviewPrice('OTHER', '7000.00', 'index'), '7000.00')
  assert.equal(usPreviewPrice('SPX', '7000.00'), '7000.00')
  assert.equal(usPreviewPrice('QQQ', '51.00', 'etf'), '$51.00')
})
