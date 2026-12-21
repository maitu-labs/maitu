import '../test/registerTsx.mjs'
import test from 'node:test'
import assert from 'node:assert/strict'
import React from 'react'
import ReactDOMServer from 'react-dom/server'
import { cleanSecName, secLabel, NAME_PENDING } from './secNameModel.ts'

const { SecName } = await import('./SecName.tsx')
const html = (props) => ReactDOMServer.renderToStaticMarkup(React.createElement(SecName, props))

test('cleanSecName：空白与“名称 = 代码”视为缺失', () => {
  assert.equal(cleanSecName('600519', ' 贵州茅台 '), '贵州茅台')
  assert.equal(cleanSecName('000858', '五 粮 液'), '五粮液', 'TDX pads short names with spaces between characters')
  assert.equal(cleanSecName('510300', '沪深300ETF 华泰'), '沪深300ETF 华泰', 'spaces next to non-Han characters are kept')
  assert.equal(cleanSecName('600519', '600519'), '')
  assert.equal(cleanSecName('600519', ''), '')
  assert.equal(cleanSecName('600519', null), '')
  assert.equal(cleanSecName('600519', undefined), '')
})

test('secLabel：名称 + 代码；缺名时提示同步中', () => {
  assert.equal(secLabel('920000', '安徽凤凰'), '安徽凤凰 920000')
  assert.equal(secLabel('920000', ''), `920000（${NAME_PENDING}）`)
  assert.equal(secLabel('600519', '600519'), '600519（名称同步中）')
})

test('SecName 渲染名称与灰色代码，链接可选', () => {
  const a = html({ code: '600519', name: '贵州茅台', href: '#/quote/stock/600519' })
  assert.match(a, /^<a /)
  assert.match(a, /href="#\/quote\/stock\/600519"/)
  assert.match(a, /<span class="sec-name truncate">贵州茅台<\/span>/)
  assert.match(a, /class="sec-code mono muted[^"]*">600519</)
  assert.match(a, /title="贵州茅台 600519"/)
  const b = html({ code: '920000', name: '' })
  assert.match(b, /^<span /)
  assert.match(b, /920000/)
  assert.match(b, /（名称同步中）/)
  assert.doesNotMatch(b, /sec-name/)
})

test('美股（kind=us）：有中文名用中文名，英文名换成简称；A 股不受 kind 影响', async () => {
  const { shortUSName } = await import('./secNameModel.ts')
  assert.equal(cleanSecName('AAPL', '苹果', 'us'), '苹果')
  assert.equal(cleanSecName('AAPL', 'Apple Inc. - Common Stock', 'us'), 'Apple')
  assert.equal(cleanSecName('TSLA', 'Tesla, Inc.', 'us'), 'Tesla')
  assert.equal(cleanSecName('NVDA', 'NVIDIA Corporation - Common Stock', 'us'), 'NVIDIA')
  assert.equal(cleanSecName('BRK.B', 'Berkshire Hathaway Inc. Class B', 'us'), 'Berkshire Hathaway')
  assert.equal(cleanSecName('BABA', 'Alibaba Group Holding Limited American Depositary Shares each representing eight Ordinary share', 'us'), 'Alibaba Group Holding')
  assert.equal(cleanSecName('QQQ', 'Invesco QQQ Trust, Series 1', 'us'), 'Invesco QQQ Trust, Series 1')
  assert.equal(cleanSecName('AAPL', '', 'us'), '')
  assert.equal(cleanSecName('AAPL', 'AAPL', 'us'), '')
  assert.equal(shortUSName('Inc.'), 'Inc.', '去光了就保留原名')
  assert.equal(secLabel('AAPL', 'Apple Inc.', 'us'), 'Apple AAPL')
  assert.equal(secLabel('AAPL', null, 'us'), `AAPL（${NAME_PENDING}）`)
  // A 股：kind 只是提示，名称照旧
  assert.equal(cleanSecName('600519', ' 贵州茅台 ', 'stock'), '贵州茅台')
  assert.equal(cleanSecName('510300', '沪深300ETF 华泰', 'fund'), '沪深300ETF 华泰')
  assert.match(html({ code: 'AAPL', name: 'Apple Inc. - Common Stock', kind: 'us' }), /<span class="sec-name truncate">Apple<\/span>/)
  assert.match(html({ code: 'AAPL', name: 'Apple Inc. - Common Stock', kind: 'us' }), /title="Apple AAPL"/)
})

test('v5：XD、XR、DR、N、C 前缀拆成小标签；ST 不拆；窄列两行模式；根元素带 data-sec', async () => {
  const { splitSecPrefix } = await import('./secNameModel.ts')
  assert.deepEqual(splitSecPrefix('XD贵州茅'), { prefix: 'XD', name: '贵州茅' })
  assert.deepEqual(splitSecPrefix('DR平安银'), { prefix: 'DR', name: '平安银' })
  assert.deepEqual(splitSecPrefix('N中芯'), { prefix: 'N', name: '中芯' })
  assert.deepEqual(splitSecPrefix('C摩尔'), { prefix: 'C', name: '摩尔' })
  assert.deepEqual(splitSecPrefix('*ST国华'), { prefix: '', name: '*ST国华' })
  assert.deepEqual(splitSecPrefix('TCL科技'), { prefix: '', name: 'TCL科技' })
  assert.deepEqual(splitSecPrefix('NVIDIA'), { prefix: '', name: 'NVIDIA' }, '英文名不当成 N 前缀')
  assert.deepEqual(splitSecPrefix('XD'), { prefix: '', name: 'XD' })
  const a = html({ code: '600519', name: 'XD贵州茅台' })
  assert.match(a, /data-sec="a:600519"/)
  assert.match(a, /<span class="sec-prefix" data-ux-block="sec-prefix" title="除息日（XD）">XD<\/span><span class="sec-name truncate">贵州茅台<\/span>/)
  assert.match(a, /title="XD贵州茅台 600519"/, 'the full original name stays in the tooltip')
  const s = html({ code: '600519', name: '贵州茅台', layout: 'stack' })
  assert.match(s, /class="sec sec-stack grid min-w-0"/)
  assert.match(s, /<span class="sec-line"><span class="sec-name truncate">贵州茅台<\/span><\/span><span class="sec-code mono muted">600519<\/span>/)
  assert.match(html({ code: '920000', name: '' }), /data-sec="a:920000"/)
  assert.match(html({ code: 'AAPL', name: 'Apple Inc.', kind: 'us' }), /data-sec="us:AAPL"/)
  const { secAttr, secMarket } = await import('./secNameModel.ts')
  assert.equal(secAttr('BTC/USDT', 'crypto'), 'crypto:BTCUSDT')
  assert.equal(secMarket('fund'), 'a')
  assert.equal(secMarket('us'), 'us')
})

test('SecShortName：只有名称（不带代码），交易所临时前缀拆成小标签（看盘左栏“贡献”一行，v5 P2-6）', async () => {
  const { SecShortName } = await import('./SecName.tsx')
  const short = (props) => ReactDOMServer.renderToStaticMarkup(React.createElement(SecShortName, props))
  const out = short({ code: '600519', name: 'XD贵州茅台', className: 'n' })
  assert.match(out, /data-ux-block="sec-prefix"[^>]*>XD</)
  assert.match(out, /class="sec-name truncate">贵州茅台</)
  assert.match(out, /class="sec [^"]* n"/)
  assert.doesNotMatch(out, /600519/)
  assert.match(short({ code: '600519', name: '' }), />600519</)
  assert.doesNotMatch(short({ code: '000001', name: '平安银行' }), /sec-prefix/)
})
