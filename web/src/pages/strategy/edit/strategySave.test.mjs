// v6-W6：编辑页保存温度计策略时的请求体（#121、#132 同一类“缺键继承”）。
import assert from 'node:assert/strict'
import { afterEach, test } from 'node:test'
import { strategyApi, strategySpecBody } from '../../../api/endpoints.ts'

const realFetch = globalThis.fetch
afterEach(() => { globalThis.fetch = realFetch })

const respond = (body) => {
  const calls = []
  globalThis.fetch = async (url, init) => {
    calls.push({ url, init })
    return new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } })
  }
  return calls
}

test('温度计策略保存时显式写出空持仓规则和默认估值锚，调用方的参数不被改动', async () => {
  const layered = { skipTPct: true, signal: { topOnlyExpensive: true }, weights: [1, 1, 1, 1], position: { baseCheap: 0, baseFair: 0.5, baseExpensive: 0.2, step: 0.2 } }
  const calls = respond({ key: 'thermo:abc', strategy: {} })
  await strategyApi.update('thermo:abc', { name: '副本', spec: strategySpecBody('thermo', layered) })
  assert.equal(calls[0].url, '/api/strategies/thermo%3Aabc')
  assert.equal(calls[0].init.method, 'PUT')
  const body = JSON.parse(calls[0].init.body)
  assert.equal(body.spec.position.rule, '', '分层持仓要写出空 rule，不能缺键（服务端会继承已存的估值档）')
  assert.equal(body.spec.valuationMode, 'erp')
  assert.equal(body.spec.position.baseCheap, 0)
  assert.equal(layered.position.rule, undefined)
  assert.equal('valuationMode' in layered, false)
})

test('温度计的显式规则原样保留；其他类型的 spec 原样提交', () => {
  const valuation = { signal: {}, weights: [1, 1, 1, 1], position: { rule: 'valuation', step: 0.2 }, valuationMode: 'pe' }
  assert.deepEqual(strategySpecBody('thermo', valuation).position, { rule: 'valuation', step: 0.2 })
  assert.equal(strategySpecBody('thermo', valuation).valuationMode, 'pe')
  const rule = { target: { kind: 'index', code: '000300', name: '沪深300' }, buyRules: [], sellRules: [] }
  assert.equal(strategySpecBody('rule', rule), rule)
  assert.equal(strategySpecBody('rotation', rule), rule)
})

test('另存为走服务端复制（来源与来历由服务端定），复制请求只带名称', async () => {
  const calls = respond({ key: 'cs:9', strategy: {} })
  await strategyApi.copy('cs:3', '我的（另存）')
  assert.equal(calls[0].url, '/api/strategies/cs%3A3/copy')
  assert.equal(calls[0].init.method, 'POST')
  assert.deepEqual(JSON.parse(calls[0].init.body), { name: '我的（另存）' })
})
