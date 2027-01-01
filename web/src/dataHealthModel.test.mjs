import assert from 'node:assert/strict'
import test from 'node:test'
import { coverageText, domainReason, groupDomains, healthProgress, healthSummary, healthTone, isProblem, totalReturnPollMs, totalReturnProgress } from './dataHealthModel.ts'

const d = (domain, status, extra = {}) => ({ domain, label: domain, group: 'g', status, coverage: null, affects: [], ...extra })
const health = (domains, extra = {}) => {
  const rank = { missing: 4, stale: 3, partial: 2, suspect: 1 }
  const problems = domains.filter((x) => rank[x.status] && !x.syncing)
  const status = problems.reduce((worst, x) => (rank[x.status] > (rank[worst] ?? 0) ? x.status : worst), 'ok')
  return { generatedAt: '', status, problems: problems.length, critical: false, initializing: false, expected: '2026-12-10', domains, ...extra }
}

test('status tone and problem classification', () => {
  assert.equal(healthTone('ok'), 'ok')
  assert.equal(healthTone('missing'), 'bad')
  for (const s of ['stale', 'partial', 'suspect']) assert.equal(healthTone(s), 'warn')
  for (const s of ['disabled', 'idle']) {
    assert.equal(healthTone(s), 'muted')
    assert.equal(isProblem(s), false)
  }
})

test('problems come first by severity, healthy domains are folded', () => {
  const groups = groupDomains([d('a', 'ok'), d('b', 'suspect'), d('c', 'missing'), d('d', 'stale', { fix: { action: 'x', label: '修' } }),
    d('e', 'stale'), d('f', 'partial', { syncing: true }), d('g', 'idle'), d('h', 'disabled')])
  assert.deepEqual(groups.problems.map((x) => x.domain), ['c', 'd', 'e', 'b'])
  assert.deepEqual(groups.syncing.map((x) => x.domain), ['f'])
  assert.deepEqual(groups.healthy.map((x) => x.domain), ['a', 'g', 'h'])
  assert.deepEqual(groupDomains(null), { problems: [], syncing: [], minor: [], healthy: [] })
})

test('core scoring inputs lead even when other data is more severely broken', () => {
  const groups = groupDomains([d('财报', 'missing', { group: '证券与日线' }), d('海外指数', 'missing', { group: '其他' }),
    d('沪深300 收盘价', 'stale', { group: '核心指标' })])
  assert.deepEqual(groups.problems.map((x) => x.domain), ['沪深300 收盘价', '财报', '海外指数'])
})

test('numeric consistency problems are listed after feeds and before other data', () => {
  const groups = groupDomains([d('海外指数', 'stale', { group: '其他' }), d('放量倍数', 'suspect', { group: '数值一致性' }),
    d('资讯源', 'partial', { group: '资讯与行情' }), d('分时根数', 'idle', { group: '数值一致性' })])
  assert.deepEqual(groups.problems.map((x) => x.domain), ['资讯源', '放量倍数', '海外指数'])
  assert.deepEqual(groups.healthy.map((x) => x.domain), ['分时根数'], 'no sample yet is not a problem')
})

test('one-line summary names the first problem and its plain reason', () => {
  assert.equal(healthSummary(health([d('a', 'ok')])), '数据完整 · 截至 2026-12-10')
  const one = health([d('沪深300 市盈率', 'stale', { lastError: { plain: '中证官网：长时间无响应（超时）', raw: 'context deadline exceeded' } })])
  assert.equal(healthSummary(one), '1 项数据有问题：沪深300 市盈率已过期（中证官网：长时间无响应（超时））')
  assert.doesNotMatch(healthSummary(one), /deadline/, 'raw errors never reach the summary')
  const two = health([d('全市场日线', 'partial', { detail: '2700 / 5400 只' }), d('资讯源', 'missing')])
  assert.match(healthSummary(two), /^2 项数据有问题：资讯源缺失/)
  assert.match(healthSummary(health([d('a', 'partial', { syncing: true })])), /正在后台补齐/)
  assert.match(healthSummary(health([], { initializing: true })), /首次初始化中/)
  assert.equal(healthSummary(null), '')
})

test('coverage text never shows a dash or fake zero', () => {
  assert.equal(coverageText(null), '')
  assert.equal(coverageText(undefined), '')
  assert.equal(coverageText(1), '100%')
  assert.equal(coverageText(0.5), '50.0%')
  assert.equal(coverageText(0.9996), '100%')
  assert.equal(coverageText(0), '0%')
})

test('domain reason joins detail and plain error once', () => {
  assert.equal(domainReason(d('a', 'stale', { detail: '落后 3 个交易日', lastError: { plain: '中证官网：超时' } })), '落后 3 个交易日；中证官网：超时')
  assert.equal(domainReason(d('a', 'stale', { detail: '中证官网：超时', lastError: { plain: '中证官网：超时' } })), '中证官网：超时')
  assert.equal(domainReason(d('a', 'stale')), '')
})

// v7 H3：“当日温度”正常时不常驻，并进“其余正常”；没算出时才进异常表。
test('today temperature row only shows up in the anomaly table when it is not computed', () => {
  const ok = { domain: 'core.temperature', label: '当日温度', group: '核心指标', status: 'ok', coverage: null, affects: [], detail: '2026-12-21 温度 31.1°' }
  const g1 = groupDomains([ok])
  assert.equal(g1.problems.length, 0)
  assert.deepEqual(g1.healthy.map((d) => d.domain), ['core.temperature'])
  const missing = { ...ok, status: 'partial', detail: '2026-12-21 的温度没算出：缺「交投热度、两融杠杆」维度', fix: { action: 'sync.core', label: '立即补数' } }
  assert.deepEqual(groupDomains([missing]).problems.map((d) => d.domain), ['core.temperature'])
})

test('轻微异常不触发横幅，展开状态显示数量，不报数据完整', async () => {
  const { bannerProblems } = await import('./ui/dataBannerModel.ts')
  const us = d('us.earnings', 'partial', { minor: true, fix: { action: 'sync.us-earnings', label: '立即重试' } })
  const groups = groupDomains([d('a', 'ok'), us])
  assert.deepEqual([groups.problems.length, groups.minor.map((x) => x.domain), groups.healthy.length], [0, ['us.earnings'], 1])
  const health = { domains: [d('a', 'ok'), us], status: 'ok', problems: 0, critical: false, initializing: false, expected: '2026-12-22', generatedAt: '' }
  assert.deepEqual(bannerProblems(health), [])
  assert.equal(healthSummary(health), '1 项轻微异常 · 截至 2026-12-22')
  assert.match(healthSummary({ ...health, domains: [us, { ...us, domain: 'news.sources' }] }), /^2 项轻微异常/)
  assert.match(healthSummary({ ...health, initializing: true }), /首次初始化中/)
  assert.deepEqual(groupDomains([{ ...us, syncing: true }]).syncing.length, 1)
  assert.deepEqual(groupDomains([{ ...us, minor: false }]).problems.length, 1)
})

test('初始化、暂停、历史重算和后台补齐分别说明，不算异常', () => {
  const h = health([d('stocks', 'missing', { syncing: true })])
  assert.equal(groupDomains(h.domains).problems.length, 0)
  assert.equal(healthProgress(h), '1 项正在后台补齐')
  assert.match(healthProgress({ ...h, initializing: true, initPhase: '全市场日线' }), /首次初始化中.*全市场日线/)
  assert.match(healthProgress({ ...h, initPaused: true }), /已暂停/)
  assert.match(healthSummary({ ...h, initPaused: true }), /继续初始化/)
  assert.match(healthProgress(h, { state: 'running', phase: 'derived' }), /重算历史数据/)
  assert.equal(healthProgress(health([]), { state: 'done', phase: 'derived' }), '')
})

test('全收益自动补齐时显示中证实值覆盖率，价格外推说明进悬浮提示', () => {
  const detail = '价格外推不计入对照，暂无其他实值来源'
  const tr = d('core.hs300_tr', 'partial', { syncing: true, coverage: 0.004, note: '对照数据正在补，约 2 分钟', detail })
  assert.deepEqual(totalReturnProgress([tr]), { text: '沪深300 全收益 · 中证实值 0.4% · 对照数据正在补，约 2 分钟', detail })
  assert.equal(totalReturnProgress([]), null)
  assert.equal(totalReturnPollMs([tr]), 10_000)
  assert.equal(totalReturnPollMs([{ ...tr, syncing: false, recover: '自动再试' }]), 60_000)
  assert.equal(totalReturnPollMs([{ ...tr, status: 'ok' }]), null)
})
