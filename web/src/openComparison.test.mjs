import './test/registerTsx.mjs'
import { strict as assert } from 'node:assert'
import test from 'node:test'
import React from 'react'
import { renderToStaticMarkup } from 'react-dom/server'

const { OpenComparison, ComparisonRows, SampleDetails } = await import('./OpenComparison.tsx')
const data = { ndx: { change: -1 }, sessions: ['2026-12-24'] }
const section = (patch) => renderToStaticMarkup(React.createElement(OpenComparison, { data: { ...data, ...patch }, recent: true }))
test('只有同源完整的单场达到阈值才挂载分组样本', () => {
  assert.match(section({}), /单场跌.*≥1%/)
  assert.match(section({ ndx: { change: 1 } }), /单场涨.*≥1%/)
  assert.doesNotMatch(section({ ndx: { change: 0.99 } }), /正在核对/)
  assert.doesNotMatch(section({ sessions: ['a', 'b'] }), /正在核对/)
  assert.equal(section({ mismatch: 'a' }), '')
  assert.equal(section({ sessions: [] }), '')
})

test('按当前名单列名称代码与次数，未过关不写出方向数值', () => {
  const base = { kind: 'stock', name: '测试股份', code: '600123', count: 42, normal: 0.1, gap: -0.8, day: 0.3 }
  const html = status => renderToStaticMarkup(React.createElement(ComparisonRows, {
    result: { hold: 1, watch: 0, group: 'hold', page: 0, rows: [{ ...base, status }] }, switchPage: () => {},
  }))
  for (const text of ['测试股份', '600123', '42', '−0.80%', '+0.10%', '+0.30%']) assert.ok(html('stable').includes(text), text)
  assert.ok(html('stable').includes('class="down">−0.80%'))
  assert.ok(html('stable').includes('class="up">+0.10%'))
  assert.match(html('unstable'), /未见稳定差别/)
  assert.match(html('few'), /样本不足/)
  assert.doesNotMatch(html('unstable'), /0.80%|0.10%|0.30%/)
})

test('核对页只在样本含除权时显示乘数，误差和剔除次数收在提示中', () => {
  const html = mult => renderToStaticMarkup(React.createElement(SampleDetails, {
    row: { kind: 'stock', code: '600123', name: '测试股份', status: 'unstable', baseMae: 0.9, groupMae: 1.1,
      missingBar: 1, missingOpen: 3, recent: [{ date: '2025-05-08', mult, prev: 10, open: 11, gap: 10 }] },
  }))
  assert.doesNotMatch(html(1), /除权乘数/)
  assert.match(html(1.02), /除权乘数.*1[.]02/)
  assert.match(html(1), /核对样本统计口径.*hidden.*样本外平均绝对误差.*剔除/)
})
