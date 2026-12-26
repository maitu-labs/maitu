import test from 'node:test'
import assert from 'node:assert/strict'
import { PRESETS, dataGaps, dataNeeds, findPreset, restoredPreset } from './screenerPresets.ts'
import { SCREENER_INIT } from './screenerFilters.ts'

test('every built-in preset has a plain name and a one-line description', () => {
  assert.equal(new Set(PRESETS.map((p) => p.id)).size, PRESETS.length)
  for (const p of PRESETS) {
    assert.ok(p.name.length >= 4 && p.name.length <= 14, `${p.id} 名字长度`)
    assert.doesNotMatch(p.name, /GARP|MA200|PE|PB|\(/, `${p.id} 名字不用术语`)
    assert.ok(p.desc.length >= 12, `${p.id} 说明`)
  }
  assert.equal(findPreset('etf-mom').noBacktest, true)
  assert.equal(findPreset('nope'), undefined)
})

const withPreset = (id) => ({ ...SCREENER_INIT, ...findPreset(id).patch })

test('恢复会话只认条件与排序都相同的原方案，允许历史截面，保留自选方案', () => {
  for (const { id } of PRESETS) {
    const filter = withPreset(id)
    assert.equal(restoredPreset(id, { ...filter, asOf: '2026-12-25' }), id)
    for (const patch of [{ industry: '880301' }, { sort: 'price' }, { desc: filter.desc === '1' ? '0' : '1' },
      { watched: true }, { mvMin: '12345' }, { factorWeights: { quality: 1 } }]) {
      assert.equal(restoredPreset(id, { ...filter, ...patch }), '')
    }
  }
  assert.equal(restoredPreset('custom:4', SCREENER_INIT), 'custom:4')
  assert.equal(restoredPreset('obsolete', SCREENER_INIT), '')
})

test('data needs follow the filter fields: the default view already needs valuation, ETF needs nothing', () => {
  assert.deepEqual(dataNeeds(SCREENER_INIT), ['valuation'])
  assert.deepEqual(dataNeeds({ ...SCREENER_INIT, mvMin: '' }), [])
  assert.deepEqual(dataNeeds(withPreset('garp')), ['valuation', 'fundamentals'])
  assert.deepEqual(dataNeeds(withPreset('dividend-low-vol')), ['valuation', 'dividends'])
  assert.deepEqual(dataNeeds(withPreset('ma200-up')), ['valuation'])
  assert.deepEqual(dataNeeds(withPreset('etf-mom')), [])
})

test('data gaps: missing before partial, full coverage and unknown coverage are not gaps', () => {
  const none = { covered: 0, total: 5200 }
  const some = { covered: 310, total: 5200 }
  const full = { covered: 5000, total: 5200 }
  assert.deepEqual(dataGaps(withPreset('garp'), { valuation: none, fundamentals: some }), [
    { need: 'valuation', kind: 'missing', covered: 0, total: 5200 },
    { need: 'fundamentals', kind: 'partial', covered: 310, total: 5200 },
  ])
  assert.deepEqual(dataGaps(withPreset('garp'), { valuation: full, fundamentals: full }), [])
  assert.deepEqual(dataGaps(withPreset('dividend-low-vol'), { valuation: full }), [])
  assert.deepEqual(dataGaps(withPreset('dividend-low-vol'), { valuation: full, dividends: { covered: 0, total: 0 } }), [])
  assert.deepEqual(dataGaps(withPreset('etf-mom'), { valuation: none }), [])
})
