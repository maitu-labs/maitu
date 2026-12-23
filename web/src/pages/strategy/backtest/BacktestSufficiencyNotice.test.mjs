import '../../../test/registerTsx.mjs'
import test from 'node:test'
import assert from 'node:assert/strict'
import React from 'react'
import ReactDOMServer from 'react-dom/server'

const { BacktestSufficiencyNotice } = await import('./BacktestSufficiencyNotice.tsx')
const h = React.createElement
const html = (element) => ReactDOMServer.renderToStaticMarkup(element)

test('renders nothing unless the backend says sufficient:false', () => {
  assert.equal(html(h(BacktestSufficiencyNotice, { value: { sufficient: true } })), '')
  assert.equal(html(h(BacktestSufficiencyNotice, { value: {} })), '')
  assert.equal(html(h(BacktestSufficiencyNotice, { value: undefined })), '')
})

test('explains the gap and links to data sync by default', () => {
  const markup = html(h(BacktestSufficiencyNotice, { value: { sufficient: false, reason: '所选区间里轮动池只有 100 个交易日的日线' } }))
  assert.match(markup, /data-state="insufficient"/)
  assert.match(markup, /数据不全，下面的统计不能当结论/)
  assert.match(markup, /轮动池只有 100 个交易日/)
  assert.match(markup, /href="#\/data">去数据同步<\/a>/)
})

test('pages can override the remedy and the one-click action', () => {
  const markup = html(h(BacktestSufficiencyNotice, { value: { sufficient: false, reason: 'x' }, remedy: '回填全市场日线', eta: '约 4–6 小时', action: { label: '开始回填全市场日线', onClick() {} } }))
  assert.match(markup, /回填全市场日线<\/dd>/)
  assert.match(markup, /约 4–6 小时/)
  assert.match(markup, /<button type="button" class="btn btn-primary">开始回填全市场日线<\/button>/)
  assert.doesNotMatch(markup, /去数据同步/)
})
