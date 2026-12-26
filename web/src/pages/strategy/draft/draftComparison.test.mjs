import assert from 'node:assert/strict'
import test from 'node:test'
import { compareDraft } from './draftComparison.ts'
import { pushVersion, saveRequest, versionFromDraft, versionFromEdit, versionFromStrategy } from './draftModel.ts'

const spec = { target: { kind: 'index', code: '000300' }, costBps: 5, execLag: 1, buyRules: [], sellRules: [], stopLossPct: 10 }
const resp = { via: 'rules', kind: 'rule', spec, generatedAt: '2024-03-01', dataTo: '2024-02-29', complete: true }
const curve = {
  dates: ['2020-02-28', '2021-02-26', '2022-02-28', '2023-02-28', '2023-03-01', '2024-02-29'],
  equity: [1, 1, 1.1, 1, 1.04, 1.05], benchEquity: [1, 1, 1, 1, 1.01, 1.06],
}
const backtest = { from: curve.dates[0], to: curve.dates.at(-1), cagr: .04, benchCagr: .015, benchMaxDD: -.11, maxDD: -.1 }
const base = { ...versionFromDraft(10, resp, null), stage: 'done', curve, check: { backtest } }
const next = { ...base, id: 13, seq: 4, baseId: 10, baseSeq: 1, curve: { ...curve, equity: [1, 1, 1.2, 1, 1.01, 1.03] },
  check: { backtest: { ...backtest, cagr: .048, maxDD: .14 } } }

test('只比较来源版，周年日按原终点往前找，闰日、周末不偏移', () => {
  const result = compareDraft(next, [base, { ...base, id: 12, seq: 3, spec: {} }, next])
  assert.match(result.summary, /年化多 0.8.*回撤加深 4.0/)
  assert.deepEqual(result.periods.map(p => [p.from, p.to]), [
    ['2023-02-28', '2024-02-29'], ['2022-02-28', '2023-02-28'], ['2021-02-26', '2022-02-28'],
  ])
  const [recent, prior] = result.periods
  assert.deepEqual([recent.current, recent.original, recent.benchmark].map(x => x.toFixed(2)), ['0.03', '0.05', '0.06'])
  assert.ok(prior.current < prior.original && prior.original < 0)
  assert.match(compareDraft({ ...base, baseId: 10 }, [base]).summary, /年化持平.*回撤持平/)
  assert.match(compareDraft({ ...next, check: { backtest: { ...backtest, cagr: -.01 } } }, [base]).summary, /少 5.0/)
})

test('假设变化、短历史和任意一天的缺口均不显示差额', () => {
  for (const [patch, reason] of [
    [{ dataTo: '2024-02-28' }, /截止/], [{ kind: 'rotation' }, /类型/],
    [{ spec: { ...spec, costBps: 8 } }, /费用/], [{ spec: { ...spec, execLag: 0 } }, /成交/],
    [{ spec: { ...spec, from: '2022-01-01' } }, /区间/], [{ spec: { ...spec, benchmark: '000905' } }, /基准/],
    [{ spec: { ...spec, target: { ...spec.target, code: '000905' } } }, /标的/],
    [{ curve: { ...curve, dates: curve.dates.with(2, '2022-02-25') } }, /日期/],
    [{ curve: { ...curve, benchEquity: curve.benchEquity.with(1, null) } }, /基准/],
    [{ curve: { ...curve, benchEquity: curve.benchEquity.with(2, 1.01) } }, /基准/],
    [{ curve: { ...curve, equity: curve.equity.with(3, 0) } }, /净值/],
    [{ check: { backtest: { ...backtest, cagr: null } } }, /年化/],
    [{ check: { backtest: { ...backtest, benchCagr: null } } }, /基准/],
    [{ check: { backtest: { ...backtest, to: '2024-02-28' } } }, /日期/],
    [{ spec: { ...spec, roundLots: true } }, /整手/],
    [{ spec: { ...spec, target: { ...spec.target, kind: 'stock' } } }, /标的/],
  ]) {
    const cmp = compareDraft({ ...next, ...patch }, [base])
    assert.match(cmp.reason, reason)
    assert.equal(cmp.summary, undefined)
    assert.equal(cmp.periods, undefined)
  }
  const short = { ...base, curve: Object.fromEntries(Object.entries(curve).map(([k, v]) => [k, v.slice(-2)])),
    check: { backtest: { ...backtest, from: '2023-03-01' } } }
  assert.match(compareDraft({ ...short, baseId: 10 }, [short]).reason, /12 个月/)
  const list = Array.from({ length: 8 }, (_, i) => ({ ...base, id: 10 + i }))
  assert.match(compareDraft(next, pushVersion(list, next)).reason, /8 版/)
})

test('轮动按同池等权基准比较，换池则不归因', () => {
  const original = { ...base, kind: 'rotation', spec: { universe: ['510300', '510500'] } }
  const modified = { ...next, kind: 'rotation', spec: { ...original.spec, top: 2 } }
  assert.equal(compareDraft(modified, [original]).periods.length, 3)
  assert.match(compareDraft({ ...modified, spec: { universe: ['510300', '159915'] } }, [original]).reason, /标的池/)
})

test('从 v1 另改 v4，手改继承所选版本的来源和日期', () => {
  const model = versionFromDraft(11, { ...resp, via: 'model', model: 'replay', dataTo: '2024-03-01' }, base, 2)
  const edited = versionFromEdit(13, 4, base, { ...spec, stopLossPct: 8 })
  assert.equal(edited.baseId, 10)
  assert.equal(edited.baseSeq, 1)
  assert.equal(edited.ai, false)
  assert.equal(saveRequest(edited, '均线', '', null).body.origin.dataTo, resp.dataTo)
  const saved = saveRequest(versionFromEdit(14, 5, model, spec), '均线', '', null).body.origin
  assert.equal(saved.dataTo, model.dataTo)
  assert.equal(saved.type, 'ai')
  assert.equal(versionFromStrategy(15, { ...model, source: 'ai', origin: saved }).generatedAt, resp.generatedAt)
})
