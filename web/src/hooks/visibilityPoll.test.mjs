import assert from 'node:assert/strict'
import test from 'node:test'
import { createVisibilityPoller } from './visibilityPoll.ts'

function fakeEnv() {
  let now = 0
  let seq = 0
  let hidden = false
  const timers = new Map()
  const listeners = new Set()
  const env = {
    setTimeout: (fn, ms) => { const id = ++seq; timers.set(id, { at: now + ms, fn }); return id },
    clearTimeout: id => { timers.delete(id) },
    isHidden: () => hidden,
    onVisibilityChange: fn => { listeners.add(fn); return () => listeners.delete(fn) },
  }
  const flush = () => new Promise(resolve => setImmediate(resolve))
  const advance = async ms => {
    const until = now + ms
    for (;;) {
      const due = [...timers.entries()].filter(([, t]) => t.at <= until).sort((a, b) => a[1].at - b[1].at)[0]
      if (!due) break
      timers.delete(due[0])
      now = due[1].at
      due[1].fn()
      await flush()
    }
    now = until
  }
  const setHidden = async value => { hidden = value; for (const fn of [...listeners]) fn(); await flush() }
  return { env, advance, setHidden, flush, timers, listeners }
}

test('polls on the interval and pauses while the tab is hidden', async () => {
  const { env, advance, setHidden } = fakeEnv()
  let calls = 0
  const poller = createVisibilityPoller({ run: () => { calls++ }, intervalMs: 1000, env })
  await advance(3000)
  assert.equal(calls, 3)
  await setHidden(true)
  await advance(10_000)
  assert.equal(calls, 3, 'no requests while hidden')
  await setHidden(false)
  assert.equal(calls, 4, 'returning to the foreground refreshes immediately')
  await advance(1000)
  assert.equal(calls, 5)
  poller.stop()
  await advance(5000)
  assert.equal(calls, 5, 'stopped poller never runs again')
})

test('immediate runs once at start and in-flight requests are never overlapped', async () => {
  const { env, advance, setHidden, flush } = fakeEnv()
  let calls = 0
  let release
  const poller = createVisibilityPoller({ run: () => { calls++; return new Promise(resolve => { release = resolve }) }, intervalMs: 1000, immediate: true, env })
  assert.equal(calls, 1)
  await advance(5000)
  await setHidden(true)
  await setHidden(false)
  assert.equal(calls, 1, 'still waiting on the first request')
  assert.equal(poller.isInFlight(), true)
  release()
  await flush()
  await advance(1000)
  assert.equal(calls, 2, 'next round is scheduled only after completion')
  poller.stop()
})

test('failures keep polling and stop() marks the context inactive and removes listeners', async () => {
  const { env, advance, listeners } = fakeEnv()
  let calls = 0
  let ctxSeen
  const poller = createVisibilityPoller({ run: ctx => { calls++; ctxSeen = ctx; throw new Error('boom') }, intervalMs: 500, env })
  await advance(1500)
  assert.equal(calls, 3)
  assert.equal(ctxSeen.active(), true)
  poller.stop()
  assert.equal(ctxSeen.active(), false)
  assert.equal(listeners.size, 0)
})

test('hidden at start does not run immediate fetch until visible', async () => {
  const { env, setHidden, advance } = fakeEnv()
  await setHidden(true)
  let calls = 0
  createVisibilityPoller({ run: () => { calls++ }, intervalMs: 1000, immediate: true, env })
  await advance(5000)
  assert.equal(calls, 0)
  await setHidden(false)
  assert.equal(calls, 1)
})

test('foreground invalidates the still-running pre-hide sellable request and refreshes once it settles', async () => {
  const { env, setHidden, flush, timers } = fakeEnv()
  const pending = []
  let sellable = null
  const poll = createVisibilityPoller({ env, immediate: true, intervalMs: 60_000, run: async ({ active }) => {
    sellable = null
    const result = await new Promise(resolve => pending.push(resolve))
    if (active()) sellable = result
  } })
  await setHidden(true)
  await setHidden(false)
  assert.equal(pending.length, 1)
  pending.shift()(1000)
  await flush()
  assert.equal(sellable, null)
  assert.equal(pending.length, 1)
  pending.shift()(600)
  await flush()
  assert.equal(sellable, 600)
  assert.equal(timers.size, 1)
  poll.stop()
})
