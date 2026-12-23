import test from 'node:test'
import assert from 'node:assert/strict'
import { parseCodeList, formatCodeList, riskSummary, EMPTY_RISK_RULES } from './simRisk.ts'

test('parseCodeList 支持多种分隔符、去重并报告无效代码', () => {
  assert.deepEqual(parseCodeList('600000, 000001，600000\n510300、abc 12345'), { codes: ['600000', '000001', '510300'], invalid: ['abc', '12345'] })
  assert.deepEqual(parseCodeList(''), { codes: [], invalid: [] })
  assert.equal(formatCodeList(['600000', '000001']), '600000, 000001')
})

test('riskSummary 只列出生效的限制', () => {
  assert.deepEqual(riskSummary(EMPTY_RISK_RULES), [])
  const s = riskSummary({ ...EMPTY_RISK_RULES, halted: true, haltReason: '回撤', maxDailyBuy: 50000, maxPositionPct: 20, maxDailyOrders: 10, whitelist: ['600000'], blacklist: ['000001', '000002'], rejectST: true })
  assert.equal(s.length, 7)
  assert.match(s[0], /已熔断（回撤）.*仅允许人工卖出/)
  assert.ok(s.includes('单标的持仓 ≤ 总资产 20%'))
  assert.ok(s.includes('黑名单 2 只'))
})
