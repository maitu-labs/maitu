import assert from 'node:assert/strict'
import test from 'node:test'
import { COMPUTE_QUEUE_LIMIT_MS, COMPUTE_RUN_LIMIT_MS, DEFAULT_TIMEOUT_MS, LONG_TIMEOUT_MS, QUEUED_TIMEOUT_MS, requestTimeoutMs, withTimeout } from './timeouts.ts'

test('long-running endpoints get a relaxed timeout, everything else 30s', () => {
  for (const path of ['/api/backtest', '/api/backtest/temperature-lab', '/api/backtest/custom/scan', '/api/jobs/sync', '/api/screener?refresh=1', '/api/screener/factor-research?from=2020', '/api/ai/research-brief', '/api/storage/compact', '/api/securities/stock/600519/series', '/api/portfolios/3/analysis', '/api/indices/history?code=000300', '/api/crypto/klines?symbol=BTCUSDT', '/api/plugins/stock/tdx/test', '/api/sim/accounts/1/rebalance']) {
    assert.equal(requestTimeoutMs(path), LONG_TIMEOUT_MS, path)
  }
  for (const path of ['/api/overview', '/api/jobs', '/api/news?limit=50', '/api/config', '/api/auth/me', '/api/portfolios', '/api/sim/accounts', '/api/plugins']) {
    assert.equal(requestTimeoutMs(path), DEFAULT_TIMEOUT_MS, path)
  }
  assert.equal(DEFAULT_TIMEOUT_MS, 30_000)
  assert.equal(LONG_TIMEOUT_MS, 180_000)
})

test('要排队的多因子计算：时限大于后端排队加计算的上限，查排队情况的请求不放宽', () => {
  for (const path of ['/api/multifactor/backtest?run=1', '/api/strategies/compare']) assert.equal(requestTimeoutMs(path), QUEUED_TIMEOUT_MS, path)
  assert.ok(QUEUED_TIMEOUT_MS > COMPUTE_QUEUE_LIMIT_MS + COMPUTE_RUN_LIMIT_MS)
  assert.equal(requestTimeoutMs('/api/multifactor/backtest/wait?run=1'), LONG_TIMEOUT_MS)
  assert.equal(requestTimeoutMs('/api/strategies'), DEFAULT_TIMEOUT_MS)
})

function fakeTimers() {
  const timers = new Map()
  let seq = 0
  return {
    env: { setTimeout: (fn, ms) => { const id = ++seq; timers.set(id, { fn, ms }); return id }, clearTimeout: id => { timers.delete(id) } },
    fire: () => { for (const [id, t] of [...timers]) { timers.delete(id); t.fn() } },
    size: () => timers.size,
  }
}

test('withTimeout aborts and flags timeouts, propagates caller aborts and cleans up', () => {
  const t1 = fakeTimers()
  const g1 = withTimeout(undefined, 1000, t1.env)
  assert.equal(g1.signal.aborted, false)
  t1.fire()
  assert.equal(g1.signal.aborted, true)
  assert.equal(g1.timedOut(), true)

  const t2 = fakeTimers()
  const caller = new AbortController()
  const g2 = withTimeout(caller.signal, 1000, t2.env)
  caller.abort()
  assert.equal(g2.signal.aborted, true)
  assert.equal(g2.timedOut(), false, 'caller cancellation is not a timeout')
  g2.dispose()
  assert.equal(t2.size(), 0)

  const t3 = fakeTimers()
  const pre = new AbortController()
  pre.abort()
  assert.equal(withTimeout(pre.signal, 1000, t3.env).signal.aborted, true)
})
