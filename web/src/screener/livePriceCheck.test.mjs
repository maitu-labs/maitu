import assert from 'node:assert/strict'
import test from 'node:test'
import { evaluateLivePrices } from '../../../tools/ux-review/checks.mjs'

test('v7 7.2 第 1 项：同一证券的多个现价相差不超过 0.5% 才算一致', () => {
  const ok = evaluateLivePrices([
    { sec: 'stock:600519', price: '1519.00', where: 'screener-result' },
    { sec: 'stock:600519', price: '1520.5', where: 'quote-header' }, // 0.099%
    { sec: 'fund:510300', price: '4.012', where: 'screener-result' },
  ])
  assert.deepEqual(ok, { checked: 3, groups: 2, unlabeled: 0, invalid: 0, mismatches: [] })
  const bad = evaluateLivePrices([
    { sec: 'fund:510300', price: '4.012', where: 'screener-result' },
    { sec: 'fund:510300', price: '40.12', where: 'today' }, // ETF 10 倍
  ])
  assert.equal(bad.mismatches.length, 1)
  assert.equal(bad.mismatches[0].sec, 'fund:510300')
  assert.ok(bad.mismatches[0].spread > 8)
  assert.deepEqual(bad.mismatches[0].where, ['screener-result', 'today'])
})

test('v7 7.2 第 1 项：恰好 0.5% 算一致；缺 data-live-sec 与非正数价格分别计数，不参与比较', () => {
  assert.equal(evaluateLivePrices([{ sec: 'stock:1', price: '100' }, { sec: 'stock:1', price: '100.5' }]).mismatches.length, 0)
  assert.equal(evaluateLivePrices([{ sec: 'stock:1', price: '100' }, { sec: 'stock:1', price: '100.51' }]).mismatches.length, 1)
  const r = evaluateLivePrices([{ sec: '', price: '10' }, { price: '10' }, { sec: 'stock:1', price: '0' }, { sec: 'stock:1', price: 'abc' }, { sec: 'stock:1', price: '10' }])
  assert.deepEqual({ unlabeled: r.unlabeled, invalid: r.invalid, groups: r.groups, mismatches: r.mismatches }, { unlabeled: 2, invalid: 2, groups: 1, mismatches: [] })
  assert.deepEqual(evaluateLivePrices(undefined), { checked: 0, groups: 0, unlabeled: 0, invalid: 0, mismatches: [] })
})
