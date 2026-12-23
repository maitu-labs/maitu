import '../../test/registerTsx.mjs'
import test from 'node:test'
import assert from 'node:assert/strict'
import React from 'react'
import ReactDOMServer from 'react-dom/server'

const { default: MarketBreadthPanel } = await import('./MarketBreadth.tsx')
const h = React.createElement
const html = (element) => ReactDOMServer.renderToStaticMarkup(element)

const keys = ['limitUp', 'aboveFive', 'up', 'flat', 'down', 'belowFive', 'limitDown']
const theme = (code, name, date = '', ret = null) => ({ code, name, date, ret1d: ret, ret5d: ret, ret20d: ret, distMa20: ret })
const breadth = (overrides) => ({
  asOf: '2026-12-09', stockCount: 0, comparedCount: 0, listedCount: 0,
  distribution: keys.map((key) => ({ key, count: 0 })),
  movingAverage: [20, 60, 200].map((period) => ({ period, above: 0, coverage: 0 })),
  themes: [theme('510300', '沪深300', '2026-12-09', 0.01), theme('515080', '中证红利'), theme('512480', '半导体')],
  ...overrides,
})

test('insufficient breadth explains what is missing instead of a 0/0 distribution', () => {
  const markup = html(h(MarketBreadthPanel, { data: breadth({ sufficient: false, reason: '全市场个股日线只覆盖 6 只（至少需要 1000 只）' }), error: '' }))
  assert.match(markup, /data-state="insufficient"/)
  assert.match(markup, /只覆盖 6 只/)
  assert.match(markup, /开始回填全市场日线/)
  assert.doesNotMatch(markup, /涨跌家数<\/h3>|站上均线<\/h3>/)
})

test('theme ETFs without local bars collapse into one summary line instead of dash rows', () => {
  const markup = html(h(MarketBreadthPanel, { data: breadth({ sufficient: false, reason: 'x' }), error: '' }))
  assert.match(markup, /1 \/ 3 只有本地数据/)
  assert.match(markup, /另有 2 只暂无本地数据：中证红利、半导体/)
  assert.equal(markup.split('<tr').length - 1, 2, '表头 1 行 + 有数据的 1 行')
  assert.doesNotMatch(markup, /<td class="muted mono nowrap">—<\/td>/)
})

test('no theme ETF data at all shows an insufficient note with the backfill action', () => {
  const markup = html(h(MarketBreadthPanel, { data: breadth({ sufficient: false, reason: 'x', themes: [theme('515080', '中证红利')] }), error: '' }))
  assert.match(markup, /核心主题 ETF 还没有本地日线/)
  assert.match(markup, /1 只核心主题 ETF 都没有本地日线（中证红利）/)
  assert.match(markup, /回填全市场日线时会一并补齐这些 ETF/)
  assert.equal(markup.split('开始回填全市场日线').length - 1, 2, '广度与主题 ETF 各一个回填按钮')
  assert.doesNotMatch(markup, /aria-label="核心主题 ETF 热度"/)
})

test('sufficient breadth keeps the distribution and moving-average figures', () => {
  const data = breadth({ sufficient: true, stockCount: 5100, comparedCount: 5080, listedCount: 5400,
    distribution: keys.map((key, i) => ({ key, count: 100 * (i + 1) })),
    movingAverage: [20, 60, 200].map((period) => ({ period, above: 2500, coverage: 5000 })) })
  const markup = html(h(MarketBreadthPanel, { data, error: '' }))
  assert.match(markup, /涨跌家数<\/h3>/)
  assert.match(markup, /5,080 \/ 5,100 只有前收/)
  assert.match(markup, /50\.0%/)
  assert.doesNotMatch(markup, /data-state="insufficient"/)
})
