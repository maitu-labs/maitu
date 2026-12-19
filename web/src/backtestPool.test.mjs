import assert from 'node:assert/strict'
import test from 'node:test'
import { addToPool, pickSecurityName, poolLabel, removeFromPool, splitCodes } from './backtestPool.ts'
import { MF_FACTORS, cleanWeights, defaultMultiFactorSpec, visibleFactorKeys } from './multiFactor.ts'

test('轮动标的池：拆分规则与原文本框一致，加入时去重、保持顺序', () => {
  assert.deepEqual(splitCodes('510300、159915，588000  510300'), ['510300', '159915', '588000', '510300'])
  assert.deepEqual(splitCodes(''), [])
  assert.deepEqual(addToPool(['510300', '159915'], ['159915', '588000']), ['510300', '159915', '588000'])
  assert.deepEqual(removeFromPool(['510300', '159915'], '510300'), ['159915'])
})

test('名称只取接口给的场内股票 / 基金名称；查不到为空串（界面写“名称未知”，不编名字）', () => {
  const items = [
    { code: '510300', kind: 'ofund', name: '某联接基金', hasData: true },
    { code: '510300', kind: 'fund', name: '沪深300ETF', hasData: true },
  ]
  assert.equal(pickSecurityName(items, '510300'), '沪深300ETF')
  assert.equal(pickSecurityName(items, '159915'), '')
  assert.equal(pickSecurityName(undefined, '159915'), '')
  assert.equal(poolLabel('510300', { 510300: '沪深300ETF' }), '沪深300ETF 510300')
  assert.equal(poolLabel('159915', {}), '159915')
  assert.equal(poolLabel('cash', {}), '现金')
})

test('多因子：只列非 0 的因子和刚加的因子，顺序跟 MF_FACTORS；请求里的权重不变', () => {
  const spec = defaultMultiFactorSpec(new Date('2026-12-18T00:00:00Z'))
  const shown = visibleFactorKeys(spec.weights)
  assert.deepEqual(shown, ['value', 'quality', 'lowVol', 'momentum'])
  assert.ok(!shown.includes('pb') && !shown.includes('dividend') && !shown.includes('growth'), '权重为 0 的不列')
  // 刚加的因子还是 0 也要留着（正在填），顺序仍按 MF_FACTORS。
  assert.deepEqual(visibleFactorKeys({ value: 30, pb: 0 }, ['pb']), ['value', 'pb'])
  assert.deepEqual(visibleFactorKeys(undefined), [])
  assert.equal(MF_FACTORS.length, 7)
  // 只影响显示：发给后端的仍是 cleanWeights 去掉 0 之后的权重。
  assert.deepEqual(cleanWeights({ ...spec.weights, pb: 0 }), spec.weights)
})
