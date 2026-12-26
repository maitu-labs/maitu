import assert from 'node:assert/strict'
import test from 'node:test'
import { simQuoteHash, simAccountFromHash } from '../../quoteTargets.ts'
import { accountOrders, loadOrderAccount } from './accountOrders.ts'

const accounts = [{ id: 1, name: '成长户' }, { id: 2, name: '稳健户' }]
const sec = { kind: 'fund', code: '510300' }

test('指定账户已删除或地址无效时绝不读其他户，不生成可下单视图', async () => {
  const link = simQuoteHash(sec, 2)
  assert.equal(simAccountFromHash(link), 2)
  const read = () => assert.fail('不能拿第一户兜底')
  for (const raw of ['2', '', '0', '-1', '2.1', '2e2', '9007199254740992', '1&simAccount=2']) {
    const pinned = simAccountFromHash(simQuoteHash(sec) + '&simAccount=' + raw)
    assert.equal(await loadOrderAccount(accounts.slice(0, 1), pinned, 1, read), null)
  }
  assert.equal(await loadOrderAccount(accounts, 2, 1, async () => ({ account: accounts[0] })), null)
})

test('账户链接优先于上次选择，普通链接照旧，存储里的旧账户失效才回到第一户', async () => {
  const fetch = async id => ({ account: accounts.find(a => a.id === id) })
  const selected = async (pinned, saved) => (await loadOrderAccount(accounts, pinned, saved, fetch)).account.id
  assert.equal(await selected(2, 1), 2)
  for (const href of ['#/watch/fund/510300', simQuoteHash(sec)]) {
    const pinned = simAccountFromHash(href)
    assert.equal(pinned, undefined)
    assert.equal(await selected(pinned, 2), 2)
    assert.equal(await selected(pinned, 9), 1)
  }
})

test('逐户取成交，最近一笔在前，同日看委托号，待买待卖分列，撤单和其他标的不计', () => {
  const order = { ...sec, side: 'buy', status: 'filled', qty: 100, fillPrice: 4.1, fillDate: '2026-12-20' }
  const orders = Array.from({ length: 201 }, (_, id) => ({ ...order, id }))
  orders.push({ ...order, id: 202, fillDate: '2026-12-21' }, { ...order, id: 203, kind: 'stock' })
  const sell = { ...sec, side: 'sell', qty: 700, status: 'pending' }
  orders.push(sell, { ...sell, status: 'canceled' }, { ...sell, code: '510500' },
    { ...sell, side: 'buy', qty: 200 }, { ...sell, side: 'buy', qty: 100 })
  const out = accountOrders({ account: accounts[1], orders }, sec)
  assert.equal(out.fills.length, 202)
  assert.deepEqual(out.fills.slice(0, 3).map(f => f.id), [202, 200, 199])
  assert.equal(out.fills[0].accountName, '稳健户')
  assert.deepEqual(out.pending, ['待买 300 份 · 2 笔', '待卖 700 份 · 1 笔'])
  assert.deepEqual(accountOrders(null, sec), { fills: [], pending: [] })
})
