import test from 'node:test'
import assert from 'node:assert/strict'
import { DIM_INPUT_ROLES, VALUATION_INPUT_ROLES, lackingInputs, lackingSentence, radarLagDate, radarMissingSentence, splitRadarRows } from './overviewInsufficient.ts'

const inputs = [
  { role: 'index_close', label: '沪深300 收盘价', status: 'ok', count: 5000, affects: '' },
  { role: 'pe_ttm', label: '沪深300 市盈率', status: 'missing', count: 0, affects: '' },
  { role: 'bond_y10', label: '10 年期国债收益率', status: 'stale', count: 5000, affects: '' },
  { role: 'amount', label: '全市场成交额', status: 'short', count: 3, affects: '' },
  { role: 'margin_buy', label: '融资买入额', status: 'ok', count: 4000, affects: '' },
  { role: 'breadth', label: '市场广度', status: 'disabled', count: 0, affects: '' },
]

test('lackingInputs reports missing, short and stale inputs but not disabled ones', () => {
  assert.deepEqual(lackingInputs(inputs, VALUATION_INPUT_ROLES), ['沪深300 市盈率', '10 年期国债收益率'])
  assert.deepEqual(lackingInputs(inputs, DIM_INPUT_ROLES['杠杆']), ['全市场成交额'])
  assert.deepEqual(lackingInputs(inputs, DIM_INPUT_ROLES['广度']), [])
  assert.deepEqual(lackingInputs(inputs, DIM_INPUT_ROLES['动量']), [])
  assert.deepEqual(lackingInputs(undefined, ['pe_ttm']), [])
})

test('lackingSentence names the missing inputs or falls back', () => {
  assert.equal(lackingSentence(['沪深300 市盈率', '10 年期国债收益率'], 'x'), '缺沪深300 市盈率、10 年期国债收益率')
  assert.equal(lackingSentence([], '今天的数据还没算出来'), '今天的数据还没算出来')
})

test('radar rows without PE collapse into one sentence with de-duplicated reasons', () => {
  const row = (code, name, pe, error) => ({ code, name, style: '', date: '', close: 1, pe, erp: null, pePct5Y: null, pePct10Y: null, ret20d: null, ret60d: null, ret250d: null, ma200Dist: null, tier: '', error })
  const items = [row('000300', '沪深300', null), row('H00300', '沪深300全收益', 13.07), row('000905', '中证500', null, '无行情数据'), row('000852', '中证1000', 20, '无行情数据'), row('000922', '中证红利', 9.1)]
  const { ready, missing } = splitRadarRows(items)
  assert.deepEqual(ready.map((r) => r.code), ['H00300', '000922'])
  assert.deepEqual(missing.map((r) => r.code), ['000300', '000905', '000852'])
  assert.equal(radarMissingSentence(missing), '另有 3 个指数暂无估值数据：沪深300、中证500、中证1000（无行情数据）')
  assert.equal(radarMissingSentence([]), '')
})

test('点位比应到的交易日旧时写日期，最新的不写', () => {
  const items = [{ code: '000300', date: '2026-12-25' }, { code: '000905', date: '2026-12-22' }, { code: '000922', date: '2026-12-28', error: '无行情数据' }]
  assert.equal(radarLagDate(items[1], items, '2026-12-25'), '12-22')
  assert.equal(radarLagDate(items[0], items, '2026-12-25'), '')
  assert.equal(radarLagDate(items[0], items, '2026-12-28'), '12-25', '整张表都旧也要写')
  assert.equal(radarLagDate(items[1], items), '12-22', '没有应到日期时和表里最新的有效行比')
  assert.equal(radarLagDate(items[0], items), '')
  assert.equal(radarLagDate({ code: 'x', date: '' }, items, '2026-12-25'), '')
})
