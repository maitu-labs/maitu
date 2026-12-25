import test from 'node:test'
import assert from 'node:assert/strict'
import '../../test/registerTsx.mjs'
import { quickQty } from './watchModel.ts'

test('reopening the order panel refetches immediately, ignores an old request and blocks stale proportions', async t => {
  const { openOrderPanel } = await import('./orderPanel.ts')
  const { simLiveApi } = await import('../../api/endpoints.ts')
  const pending = []
  t.mock.method(simLiveApi, 'get', () => new Promise(resolve => pending.push(resolve)))
  globalThis.window = { setTimeout, clearTimeout }
  globalThis.document = { visibilityState: 'visible', addEventListener() {}, removeEventListener() {} }
  t.after(() => { stop(); delete globalThis.window; delete globalThis.document })
  let live = { rows: [{ sellable: 1000 }] }
  const show = value => { live = value }
  const close = openOrderPanel(1, show)
  close()
  const stop = openOrderPanel(1, show)
  assert.equal(pending.length, 2)
  assert.equal(live, null)
  pending[0]({ rows: [{ sellable: 1000 }] })
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(live, null)
  pending[1]({ rows: [{ sellable: 600 }] })
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(quickQty({ side: 'sell', fraction: 0.5, lot: 100, sellable: live.rows[0].sellable }), 300)
})

test('sell all keeps fractional shares in the final POST body', async t => {
  const { quickOrderInput } = await import('./orderPanel.ts')
  const { api } = await import('../../api/endpoints.ts')
  let body
  t.mock.method(globalThis, 'fetch', async (_, init) => {
    body = JSON.parse(init.body)
    return Response.json({ ids: [9] })
  })
  const qty = quickQty({ side: 'sell', fraction: 1, lot: 100, sellable: 1000.5 })
  await api.placeSimOrders(3, 'manual', [quickOrderInput('600000', 'sell', String(qty))])
  assert.equal(body.orders[0].qty, 1000.5)
  assert.equal(body.orders[0].side, 'sell')
})
