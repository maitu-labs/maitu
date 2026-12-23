import assert from 'node:assert/strict'
import test from 'node:test'
import { addToPool, pickSecurityName, poolLabel, poolName, removeFromPool, splitCodes } from './backtestPool.ts'
import { MF_FACTORS, cleanWeights, defaultMultiFactorSpec, visibleFactorKeys } from '../../../multiFactor.ts'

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
  // 轮动只认场内基金：同代码的股票名不用（后端会把它当作不支持的标的）。
  assert.equal(pickSecurityName([{ code: '000001', kind: 'stock', name: '平安银行', hasData: true }], '000001'), '')
})

test('标的名称与后端认标的的先后一致：宽基指数优先，其次场内基金；非 6 位代码直接“名称未知”', () => {
  const index = { '000001': '上证指数', '000300': '沪深300' }
  assert.equal(poolName('000001', index, { '000001': '平安银行' }), '上证指数')
  assert.equal(poolName('510300', index, { 510300: '沪深300ETF' }), '沪深300ETF')
  assert.equal(poolName('510300', index, {}), undefined, '还在查')
  assert.equal(poolName('159999', index, { 159999: '' }), '', '查不到')
  assert.equal(poolName('global:SPX', index, {}), '', '非 6 位代码不再一直“名称同步中”')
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
