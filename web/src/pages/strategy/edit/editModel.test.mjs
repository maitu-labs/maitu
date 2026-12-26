import test from 'node:test'
import assert from 'node:assert/strict'
import {
  COMPARE_MAX, HOME_FALLBACK_KEY, compareCandidates, defaultCompareKeys, homeStrategyKey, parseEditQuery, pruneCompareKeys, readStoredCompare, shortVersion, specChanged,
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

test('v6-W7：旧书签 workbench=thermo（edit?key=home）落到首页在用的那条：内置的落 builtin:…，我的副本落 thermo:…', () => {
  const thermo = (key, home, patch = {}) => item(key, { kind: 'thermo', home, ...patch })
  // 首页在用的是内置策略（新装默认，或把内置的分层持仓设为首页在用）：落到只读的内置策略
  assert.equal(homeStrategyKey([thermo('builtin:thermo-valuation', false), thermo('builtin:thermo-layered', true), item('builtin:ma200', { home: false })]), 'builtin:thermo-layered')
  assert.equal(homeStrategyKey([thermo('builtin:thermo-valuation', true), thermo('thermo:abc', false, { source: 'user' })]), 'builtin:thermo-valuation')
  // 首页在用的是我的副本
  assert.equal(homeStrategyKey([thermo('builtin:thermo-valuation', false), thermo('thermo:6095ae4030dd', true, { source: 'user' })]), 'thermo:6095ae4030dd')
  // 不是温度计的不算；都没有标 home、列表读不到时退回内置的估值档持仓
  assert.equal(homeStrategyKey([item('cs:1', { home: true })]), HOME_FALLBACK_KEY)
  assert.equal(homeStrategyKey([]), HOME_FALLBACK_KEY)
  assert.equal(homeStrategyKey(null), 'builtin:thermo-valuation')
})

test('v6-W7：编辑页体检卡挂在页底；有未保存改动时“重新体检”不可点，写“先保存再体检”', async () => {
  const { readFileSync } = await import('node:fs')
  const src = readFileSync(new URL('./StrategyEditor.tsx', import.meta.url), 'utf8')
  assert.ok(src.includes("item.kind === 'multifactor' && (!check || !!error)"))
  assert.ok(src.includes('item.pending || item.backtest?.checkError'))
  assert.match(src, /strategyApi\.checkState\(item.key, controller.signal\)/)
  assert.match(src, /setFresh\(normalizeCheck\(r.check\)\)/)
  assert.match(src, /r.specVersion !== item.specVersion/)
  assert.match(src, /clearTimeout\(timeout\)/)
  assert.match(src, /<StrategyCheckCard\b/)
  assert.match(src, /dirty\s*\?\s*<button[^>]*data-action="recheck"[^>]*disabled[^>]*>先保存再体检<\/button>/)
  assert.match(src, /onRetry=\{checkable && !dirty \?/)
})
