import test from 'node:test'
import assert from 'node:assert/strict'
import {
  COMPARE_MAX, compareCandidates, defaultCompareKeys, parseEditQuery, pruneCompareKeys, readStoredCompare, shortVersion, specChanged,
} from './editModel.ts'

const item = (key, patch = {}) => ({ key, kind: 'rule', source: 'builtin', name: key, hidden: false, target: { kind: 'index', code: '000300', name: '沪深300' }, ...patch })

test('地址：key 打开已有策略，kind 只在没有 key 时表示新建', () => {
  assert.deepEqual(parseEditQuery('key=builtin%3Ama200'), { key: 'builtin:ma200', kind: null })
  assert.deepEqual(parseEditQuery('kind=multifactor'), { key: '', kind: 'multifactor' })
  assert.deepEqual(parseEditQuery('kind=bogus'), { key: '', kind: null })
  assert.deepEqual(parseEditQuery('key=cs:1&kind=rule'), { key: 'cs:1', kind: null })
})

test('“+ 加对比”候选：不含自己和已隐藏的，同标的排前面', () => {
  const self = item('builtin:thermo-valuation', { kind: 'thermo' })
  const items = [
    self,
    item('builtin:ma200', { hidden: true }),
    item('cs:1', { target: { kind: 'stock', code: '600519', name: '贵州茅台' } }),
    item('builtin:thermo-layered', { kind: 'thermo' }),
  ]
  assert.deepEqual(compareCandidates(self, items).map((x) => x.key), ['builtin:thermo-layered', 'cs:1'])
  assert.deepEqual(defaultCompareKeys(self, items), ['builtin:thermo-layered'])
})

test('本机记住的对比选择会剔除已不存在、已隐藏、重复和自己，最多 5 条', () => {
  const items = ['a', 'b', 'c', 'd', 'e', 'f', 'g'].map((k) => item(k)).concat([item('h', { hidden: true })])
  assert.deepEqual(pruneCompareKeys(['a', 'a', 'h', 'zz', 'self'], [...items, item('self')], 'self'), ['a'])
  assert.equal(pruneCompareKeys(['a', 'b', 'c', 'd', 'e', 'f', 'g'], items, 'x').length, COMPARE_MAX - 1)
  assert.deepEqual(readStoredCompare('["a",1,"b"]'), ['a', 'b'])
  assert.equal(readStoredCompare('oops'), null)
  assert.equal(readStoredCompare(null), null)
})

test('改动判断不受键顺序影响', () => {
  assert.equal(specChanged({ a: 1, b: { c: 2 } }, { b: { c: 2 }, a: 1 }), false)
  assert.equal(specChanged({ a: 1 }, { a: 2 }), true)
  assert.equal(specChanged(undefined, { a: 1 }), false)
  assert.equal(shortVersion('3792cafe12ab+abc'), '3792caf')
})
