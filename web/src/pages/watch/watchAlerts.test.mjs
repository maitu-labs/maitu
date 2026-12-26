import '../../test/registerTsx.mjs'
import React from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import assert from 'node:assert/strict'
import test from 'node:test'
import { alertPollMs, alertsForSecurity, createWatchAlerts } from './watchAlerts.ts'

const logs = Array.from({ length: 50 }, (_, i) => ({ id: 50 - i, kind: i % 4 ? 'stock' : 'fund', code: String(i % 3) }))

test('资讯事件只留同证券的记录，第 11 条用来判断是否截断', () => {
  for (const kind of ['stock', 'fund']) for (const code of ['0', '1', '2', '3']) {
    assert.deepEqual(alertsForSecurity(logs, kind, code), logs.filter((it) => it.kind === kind && it.code === code).slice(0, 11))
  }
})

function setup() {
  const requests = []
  const load = (limit, signal) => {
    const pending = Promise.withResolvers()
    requests.push({ limit, signal, ...pending })
    return pending.promise
  }
  let shown
  const feed = createWatchAlerts(load, (state) => { shown = state })
  return { feed, requests, state: () => shown }
}

test('收起时不请求，打开后共用一份，新告警使旧响应失效，关闭后清除', async () => {
  const { feed, requests, state } = setup()
  for (let i = 0; i < 3; i++) feed.open(false)
  assert.equal(requests.length, 0)
  const close = feed.open(true)
  assert.deepEqual(state(), { status: 'loading', logs: null })
  requests[0].resolve(logs)
  await Promise.resolve()
  for (const code of ['0', '1', '2']) {
    feed.retryFailed()
    assert.ok(alertsForSecurity(state().logs, 'stock', code).length)
  }
  assert.equal(requests.length, 1)
  assert.equal(requests[0].limit, 11)
  close()
  const invalidate = feed.open(true)
  invalidate()
  feed.open(true)
  assert.equal(requests[1].signal.aborted, true)
  requests[2].resolve([{ id: 51 }])
  requests[1].resolve(logs)
  await Promise.resolve()
  assert.deepEqual(state().logs, [{ id: 51 }])
  feed.open(false)
  assert.equal(state().logs, null)
})

test('更新慢或失败时保留上次告警，切股后按新代码过滤并只重试一次', async () => {
  const { feed, requests, state } = setup()
  feed.open(true)
  requests[0].resolve(logs)
  await Promise.resolve()
  feed.open(true)
  assert.deepEqual(state(), { status: 'loading', logs })
  requests[1].reject(new Error('offline'))
  await Promise.resolve()
  assert.deepEqual(state(), { status: 'failed', logs })
  feed.retryFailed()
  feed.retryFailed()
  assert.equal(requests.length, 3)
  assert.deepEqual(alertsForSecurity(state().logs, 'stock', '1'), alertsForSecurity(logs, 'stock', '1'))
  requests[2].resolve([])
  await Promise.resolve()
  assert.deepEqual(state(), { status: 'ready', logs: [] })
})

test('首次失败不冒充空列表，支持手动重试，仅失败或断流且没有在途请求时轮询', async () => {
  const { feed, requests, state } = setup()
  feed.open(true)
  requests[0].reject(new Error('offline'))
  await Promise.resolve()
  assert.deepEqual(state(), { status: 'failed', logs: null })
  assert.equal(alertPollMs(true, state().status, true), 30_000)
  assert.equal(alertPollMs(false, state().status, false), null)
  feed.retryFailed()
  assert.equal(alertPollMs(true, state().status, false), null)
  requests[1].resolve(logs)
  await Promise.resolve()
  assert.deepEqual(state(), { status: 'ready', logs })
  assert.equal(alertPollMs(true, state().status, true), null)
  assert.equal(alertPollMs(true, state().status, false), 30_000)
})

test('告警未读完或读取失败时不显示没有告警，失败时有重试入口', async () => {
  const { EventsSection } = await import('./BottomTabs.tsx')
  const render = (status, alerts) => renderToStaticMarkup(React.createElement(EventsSection, {
    events: [], alerts: alerts ?? [], alertState: { status, logs: alerts }, retry: () => {},
  }))
  for (const status of ['loading', 'failed']) {
    const html = render(status, null)
    assert.doesNotMatch(html, /没有公司事件或价格告警/)
    assert.match(html, status === 'loading' ? /正在读取告警/ : /告警读取失败.*重试/)
  }
  const old = render('failed', [{ id: 1, triggeredAt: Date.now(), message: '价格达到阈值' }])
  assert.match(old, /告警更新失败，显示上次结果.*重试/)
  assert.match(old, /价格达到阈值/)
  assert.match(render('ready', []), /今天没有公司事件或价格告警/)
  const many = render('ready', Array.from({ length: 11 }, (_, id) => ({ id, triggeredAt: Date.now(), message: '触发记录' + id })))
  assert.match(many, /仅列最近 10 条/)
  assert.doesNotMatch(many, /触发记录10|触发 11 次/)
})
