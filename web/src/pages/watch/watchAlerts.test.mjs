import assert from 'node:assert/strict'
import test from 'node:test'
import { alertsForSecurity, loadWatchAlerts } from './watchAlerts.ts'

const logs = Array.from({ length: 50 }, (_, i) => ({ id: 50 - i, kind: i % 4 ? 'stock' : 'fund', code: String(i % 3) }))

test('资讯事件切股沿用按类别、代码过滤最近 50 条后截取 10 条的口径', () => {
  for (const kind of ['stock', 'fund']) for (const code of ['0', '1', '2', '3']) {
    assert.deepEqual(alertsForSecurity(logs, kind, code), logs.filter((it) => it.kind === kind && it.code === code).slice(0, 10))
  }
})

test('收起时不请求，打开后共用一份，收到新告警时旧响应不能覆盖新日志', async () => {
  const requests = []
  const load = (limit, signal) => new Promise((resolve) => requests.push({ limit, signal, resolve }))
  let shown
  const publish = (rows) => { shown = rows }
  for (let i = 0; i < 3; i++) loadWatchAlerts(false, load, publish)
  assert.equal(requests.length, 0)
  const close = loadWatchAlerts(true, load, publish)
  requests[0].resolve(logs)
  await Promise.resolve()
  for (const code of ['0', '1', '2']) assert.ok(alertsForSecurity(shown, 'stock', code).length)
  assert.equal(requests.length, 1)
  assert.equal(requests[0].limit, 50)
  close()
  const invalidate = loadWatchAlerts(true, load, publish)
  invalidate()
  loadWatchAlerts(true, load, publish)
  assert.equal(requests[1].signal.aborted, true)
  requests[2].resolve([{ id: 51 }])
  requests[1].resolve(logs)
  await Promise.resolve()
  assert.deepEqual(shown, [{ id: 51 }])
})
