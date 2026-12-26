// v8-G6：首页“我的”里“美股 · 加密”那一组：没有情况时不渲染、折叠、链接、价格写法、配色。
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import { dropPerpSignals, foldRows, globalGroups, globalHeadText, globalNames, globalPctText, globalPriceText, globalReasonClass, globalRowHref, globalRowTips, globalToneClass } from './globalRowsModel.ts'

const row = (over = {}) => ({ kind: 'us', code: 'AAPL', name: '苹果', price: 202, pct: 1, reasons: [{ kind: 'earnings', tone: 'warn', text: '美东 12-24 盘后财报', detail: '2 天后', sev: 2 }], ...over })

test('刷新失败清除永续信号和入口，现货告警与美股仍在', () => {
  const alert = { kind: 'alert' }, signal = { kind: 'signal' }
  const coin = row({ kind: 'crypto', code: 'BTCUSDT', venue: 'okx', reasons: [alert, signal] })
  const data = dropPerpSignals({ us: [row()], crypto: [coin, { ...coin, code: 'ETHUSDT', reasons: [signal] }] })
  assert.equal(data.us.length, 1)
  assert.deepEqual(data.crypto, [{ ...coin, venue: undefined, reasons: [alert] }])
  assert.equal(dropPerpSignals(null), null)
})

test('v8-G6：两组都空、还没取到时整块不渲染', () => {
  assert.equal(globalGroups(null, true), null)
  assert.equal(globalGroups({ asOf: '', us: [], crypto: [] }, true), null)
  const btc = row({ kind: 'crypto', code: 'BTCUSDT' })
  assert.equal(globalGroups({ asOf: '', us: [], crypto: [btc] }, true).crypto.length, 1)
  assert.equal(globalGroups({ asOf: '', us: [], crypto: [btc] }, false), null, '加密模块关着时不列加密')
})

test('v8-G6：每组最多 5 条，多的折成“还有 n 只”', () => {
  const seven = [1, 2, 3, 4, 5, 6, 7]
  assert.deepEqual(foldRows(seven, false), { rows: [1, 2, 3, 4, 5], more: 2 })
  assert.deepEqual(foldRows(seven, true), { rows: seven, more: 2 })
  assert.deepEqual(foldRows([1, 2, 3, 4, 5], false), { rows: [1, 2, 3, 4, 5], more: 0 })
})

test('v8-G6：标题里的简称——没有名称用代码，加密用交易对', () => {
  assert.deepEqual(globalNames([row(), row({ code: 'PAYX', name: 'Paychex, Inc.' }), row({ code: 'NEWX', name: '' }), { kind: 'crypto', code: 'BTCUSDT' }]), ['苹果', 'Paychex', 'NEWX', 'BTC/USDT'])
})

test('v8 G7 P2-8：吸底标题写最要紧的一只和原因，其余写名字', () => {
  const alert = { kind: 'alert', tone: 'bad', text: '告警 北京 22:52 · 价格 $345.13（阈值 $345）', sev: 3 }
  const move = { kind: 'move', tone: 'down', text: '24 小时 −10.2%', sev: 2 }
  const btc = (reason) => row({ kind: 'crypto', code: 'BTCUSDT', reasons: [reason] })
  assert.equal(globalHeadText({ us: [row({ reasons: [alert] })], crypto: [] }), '苹果：告警 北京 22:52 · 价格 $345.13（阈值 $345）')
  assert.equal(globalHeadText({ us: [row(), row({ code: 'BABA', name: '阿里巴巴' })], crypto: [btc(move)] }), '苹果：美东 12-24 盘后财报；阿里巴巴、BTC/USDT')
  assert.equal(globalHeadText({ us: [row()], crypto: [btc(alert)] }).split('；')[0], 'BTC/USDT：告警 北京 22:52 · 价格 $345.13（阈值 $345）', '加密的告警比美股的财报要紧')
  assert.equal(globalHeadText({ us: [], crypto: [btc(move)] }), 'BTC/USDT：24 小时 −10.2%')
  assert.equal(globalHeadText({ us: [], crypto: [] }), '')
  const src = readFileSync(new URL('./GlobalRows.tsx', import.meta.url), 'utf8')
  assert.match(src, /useAlertFeed\(\)\.recent\?\.id/, '告警推送一到就取一次')
})

test('v8-G6：点进对应页面；信号亮着时到那个交易所的永续', () => {
  assert.equal(globalRowHref(row({ code: 'BRK.B' })), '#/us?code=BRK.B')
  assert.equal(globalRowHref({ kind: 'crypto', code: 'BTCUSDT' }), '#/markets/crypto?symbol=BTCUSDT&venue=auto&market=spot')
  assert.equal(globalRowHref({ kind: 'crypto', code: 'BTCUSDT', venue: 'okx' }), '#/markets/crypto?symbol=BTCUSDT&venue=okx&market=perp')
})

test('同一币种的价格告警回默认现货，过热和冰点分别跳到触发的交易所', () => {
  const btc = { kind: 'crypto', code: 'BTCUSDT', venue: 'okx' }
  const spot = '#/markets/crypto?symbol=BTCUSDT&venue=auto&market=spot'
  assert.equal(globalRowHref(btc, { kind: 'alert', market: 'spot' }), spot)
  assert.equal(globalRowHref(btc, { kind: 'move' }), spot)
  assert.equal(globalRowHref(btc, { kind: 'signal', venue: 'binance' }), '#/markets/crypto?symbol=BTCUSDT&venue=binance&market=perp')
  assert.equal(globalRowHref(btc, { kind: 'alert' }), '', '复合规则没有单一市场')
})

test('v8-G6：价格与涨跌——指数不带 $，拿不到为空串（不写“—”和 0）', () => {
  assert.equal(globalPriceText(row({ price: 1234.5 })), '$1,234.50')
  assert.equal(globalPriceText(row({ price: 0.4231 })), '$0.4231')
  assert.equal(globalPriceText(row({ type: 'index', price: 6400 })), '6,400.00')
  assert.equal(globalPriceText({ kind: 'crypto', code: 'BTCUSDT', price: 98000 }), '$98,000.00')
  for (const price of [undefined, null, 0, NaN]) assert.equal(globalPriceText(row({ price })), '')
  assert.equal(globalPctText({ pct: -6.2 }), '−6.20%')
  assert.equal(globalPctText({}), '')
})

test('v8-G6：涨跌色跟随各自市场的配色设置，悬停写依据和价格时间', () => {
  assert.equal(globalToneClass(-6.2, 'cn'), 'down')
  assert.equal(globalToneClass(6.2, 'us'), 'us-up')
  assert.equal(globalToneClass(undefined, 'us'), 'flat')
  assert.equal(globalReasonClass('up', 'us'), 'tag-us-up')
  assert.equal(globalReasonClass('bad', 'us'), 'tag-bad')
  assert.deepEqual(globalRowTips(row({ priceTip: '美东 12-22 10:31 · 北京 23:31' })), ['美东 12-24 盘后财报：2 天后', '价格：美东 12-22 10:31 · 北京 23:31'])
})

test('v8-G6：普通请求、不订推流，不引别的页面区；“持仓”标签不放', () => {
  const src = readFileSync(new URL('./GlobalRows.tsx', import.meta.url), 'utf8') + readFileSync(new URL('./globalRowsModel.ts', import.meta.url), 'utf8')
  assert.doesNotMatch(src, /useLiveStream|useLiveQuotes|StreamHub/)
  assert.doesNotMatch(src, /from '\.\.\/(?:us|watch|cloud|news|portfolio)\//)
  const panel = readFileSync(new URL('./MyDayPanel.tsx', import.meta.url), 'utf8')
  assert.match(panel, /tab !== 'hold' && <GlobalRows \/>/)
})

test('加密行不把第三个信号折进通用详情，原因链接在整行覆盖层上面', () => {
  const view = readFileSync(new URL('./GlobalRows.tsx', import.meta.url), 'utf8')
  const css = readFileSync(new URL('./today.css', import.meta.url), 'utf8')
  assert.match(view, /row.kind === 'crypto' \? row.reasons : row.reasons.slice/)
  assert.match(css, /\.myday-global \.reasons > a[^{]*\{[^}]*position: relative;[^}]*z-index: 1;/)
})
