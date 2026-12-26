import assert from 'node:assert/strict'
import { afterEach, test } from 'node:test'
import { withNetworkDraft } from '../settings/settingsConfig.ts'
import { ApiError, api } from './endpoints.ts'
import { DEFAULT_TIMEOUT_MS } from './timeouts.ts'

const realFetch = globalThis.fetch
afterEach(() => { globalThis.fetch = realFetch })

const respond = (body, status = 200) => {
  const calls = []
  globalThis.fetch = async (url, init) => {
    calls.push({ url, init })
    return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
  }
  return calls
}

test('list endpoints turn a null JSON body into an empty list', async () => {
  respond(null)
  assert.deepEqual(await api.priceAlerts(), [])
  assert.deepEqual(await api.priceAlertLogs(), [])
  assert.deepEqual(await api.compositeAlerts(), [])
})

test('list endpoints pass arrays through and keep their query parameters', async () => {
  const calls = respond([{ id: 3 }])
  assert.deepEqual(await api.priceAlertLogs(10), [{ id: 3 }])
  assert.equal(calls[0].url, '/api/alerts/logs?limit=10')
  assert.equal(calls[0].init.method, 'GET')
})

test('告警日志按证券取最近 11 条，精确定位一笔时也带证券', async () => {
  const calls = respond([{ id: 3 }])
  const { signal } = new AbortController()
  await api.securityAlertLogs('stock', '000333', 11, signal)
  await api.securityAlertLogs('fund', '510300', 1, signal, 3)
  assert.deepEqual(calls.map((c) => c.url), ['/api/alerts/logs?kind=stock&code=000333&limit=11', '/api/alerts/logs?kind=fund&code=510300&limit=1&id=3'])
})

test('HTTP errors surface as ApiError with the server message', async () => {
  respond({ error: 'boom' }, 500)
  await assert.rejects(api.priceAlerts(), (err) => err instanceof ApiError && err.status === 500 && err.message === 'boom')
})

test('a request that outlives its default timeout fails with ApiError 408', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] })
  globalThis.fetch = (_url, init) => new Promise((_resolve, reject) => {
    init.signal.addEventListener('abort', () => reject(new DOMException('aborted', 'AbortError')))
  })
  const pending = api.priceAlerts()
  t.mock.timers.tick(DEFAULT_TIMEOUT_MS)
  await assert.rejects(pending, (err) => err instanceof ApiError && err.status === 408)
})

test('切股时日线、成交、资讯、公司事件与异动请求均可取消', async () => {
  const requests = []
  globalThis.fetch = (url, { signal }) => new Promise((_, reject) => {
    requests.push({ url, signal })
    signal.addEventListener('abort', () => reject(signal.reason))
  })
  const controller = new AbortController()
  const { signal } = controller
  const pending = [
    api.securitySeries('stock', '600519', { local: true, signal }),
    api.securitySeries('stock', '600519', { before: '2020-01-01', signal }),
    api.securityFills('stock', '600519', signal),
    api.securityNews('stock', '600519', 100, signal),
    api.holdingEvents(['600519'], signal),
    api.stockSituations('600519', signal),
  ]
  assert.equal(requests.length, 6)
  const settled = Promise.allSettled(pending)
  controller.abort()
  assert.deepEqual(requests.filter((r) => !r.signal.aborted).map((r) => r.url), [])
  for (const result of await settled) {
    assert.equal(result.status, 'rejected')
    assert.equal(result.reason.name, 'AbortError')
  }
})

test('backtest, robustness and ablation runs can be cancelled by the caller (WP-8 U13)', async () => {
  globalThis.fetch = (_url, init) => new Promise((_resolve, reject) => {
    init.signal.addEventListener('abort', () => reject(new DOMException('aborted', 'AbortError')))
  })
  const config = { from: '2015-01-01', split: '2021-01-01' }
  for (const call of [api.backtest, api.robust, api.ablation]) {
    const ctrl = new AbortController()
    const pending = call(null, config, ctrl.signal)
    ctrl.abort()
    await assert.rejects(pending, (err) => err.name === 'AbortError' && !(err instanceof ApiError))
  }
})

// v6 A1：生效方案是“只看估值仓位”（position.rule = valuation）时，预览“方案C+昂贵卖顶”这类没有 rule 字段的方案，
// 请求体必须显式带上空 rule，否则后端把生效方案的 rule 合并进来，回测跑的仍是生效方案（切不过去）。
test('thermometer backtest bodies spell out the empty position rule and valuation anchor', async () => {
  const legacy = { skipTPct: true, signal: { topOnlyExpensive: true }, weights: [1, 1, 1, 1], position: { baseCheap: 0.8, baseFair: 0.5, baseExpensive: 0.2, step: 0.2 } }
  const config = { from: '2014-01-01', split: '2021-01-01', costBps: 5, execLag: 1, riskFree: 'fixed', cashYield: 'none', cashRate: 0.02, benchmark: 'price' }
  const calls = respond({ paramsVersion: 'x', result: { dates: [], strategies: [] } })
  await api.backtest(legacy, config)
  await api.robust(legacy, config)
  await api.ablation(legacy, config)
  assert.deepEqual(calls.map((c) => c.url), ['/api/backtest', '/api/backtest/robust', '/api/backtest/ablation'])
  for (const c of calls) {
    const body = JSON.parse(c.init.body)
    assert.equal(body.params.position.rule, '')
    assert.equal(body.params.valuationMode, 'erp')
    assert.equal(body.params.position.step, 0.2)
    assert.equal(body.params.skipTPct, true)
  }
  assert.equal(legacy.position.rule, undefined, 'caller params stay untouched')
  assert.equal('valuationMode' in legacy, false)
})

test('thermometer backtest bodies keep explicit rule and anchor, and omit params when none are given', async () => {
  const calls = respond({ paramsVersion: 'x', result: { dates: [], strategies: [] } })
  const config = { from: '2014-01-01', split: '2021-01-01', costBps: 5, execLag: 1, riskFree: 'fixed', cashYield: 'none', cashRate: 0.02, benchmark: 'price' }
  await api.backtest({ valuationMode: 'pe', signal: {}, weights: [1, 1, 1, 1], position: { rule: 'valuation', step: 0.2 } }, config)
  await api.backtest(null, config)
  const [withParams, active] = calls.map((c) => JSON.parse(c.init.body))
  assert.equal(withParams.params.position.rule, 'valuation')
  assert.equal(withParams.params.valuationMode, 'pe')
  assert.equal('params' in active, false, 'null params still means “use the active set”')
})

test('network save omits the AI section of the GET snapshot without changing the original', async () => {
  const calls = respond({ config: { ai: { model: 'preserve' }, news: { enabled: true } } })
  const { config } = await api.appConfig()
  await api.saveAppConfig(withNetworkDraft(config, { listen: 'localhost:9001', allowedHosts: '', httpProxy: 'http://localhost' }))
  const body = JSON.parse(calls[1].init.body)
  assert.equal(calls[1].init.method, 'PUT')
  assert.equal('ai' in body, false)
  assert.equal(config.ai.model, 'preserve')
  assert.equal(body.listen, 'localhost:9001')
  assert.equal(body.news.enabled, true)
})

test('预测市场只用 PATCH 更新限额，旧服务不支持时不得回退为 PUT', async () => {
  const calls = respond({ error: '不支持' }, 405)
  const patch = { maxOrderUsd: 25, maxDailyUsd: 500, maxMarketUsd: 100 }
  await assert.rejects(api.pmSimParams(7, patch), err => err instanceof ApiError && err.status === 405)
  assert.equal(calls.length, 1)
  assert.equal(calls[0].url, '/api/pm/sim/accounts/7/params')
  assert.equal(calls[0].init.method, 'PATCH')
  assert.deepEqual(JSON.parse(calls[0].init.body), patch)
})
