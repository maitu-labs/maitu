import assert from 'node:assert/strict'
import test from 'node:test'
import { readFileSync } from 'node:fs'
import { anomalyBadge, anomalyGap, anomalyReason, anomalyRow, anomalySections, shortDate } from './dataAnomalyModel.ts'
import { groupDomains } from '../../dataHealthModel.ts'

const d = (domain, status, extra = {}) => ({ domain, label: domain, group: '核心指标', status, coverage: null, affects: [], ...extra })

test('shortDate drops the year only when it matches the expected date', () => {
  assert.equal(shortDate('2026-12-16', '2026-12-18'), '12-16')
  assert.equal(shortDate('2025-12-31', '2026-01-02'), '2025-12-31')
  assert.equal(shortDate('2026-12-16'), '12-16')
  assert.equal(shortDate('12-16 10:00', '2026-12-18'), '12-16 10:00')
  assert.equal(shortDate(undefined, '2026-12-18'), '')
})

test('gap says where the data stopped and what is missing, never a bare dash or 0', () => {
  assert.equal(anomalyGap({ latest: '2026-12-16', expected: '2026-12-18', coverage: 1 }), '停在 12-16（应有 12-18）')
  assert.equal(anomalyGap({ latest: '2026-12-18', expected: '2026-12-18', coverage: 0.875 }), '最新 12-18 · 覆盖 87.5%')
  assert.equal(anomalyGap({ latest: '2026-12-14', expected: '2026-12-18', coverage: 0 }), '停在 12-14（应有 12-18） · 覆盖 0%')
  assert.equal(anomalyGap({ coverage: null }), '')
  assert.doesNotMatch(anomalyGap({ latest: '', expected: '', coverage: null }), /—|^0$/)
})

test('row keeps the plain reason in the cell and the raw error for the hover only', () => {
  const row = anomalyRow(d('margin', 'stale', {
    label: '融资买入额', latest: '2026-12-16', expected: '2026-12-18', coverage: 1, affects: ['温度计', '杠杆'],
    detail: '最新数据停在 12-16', lastError: { plain: '东方财富长时间无响应（超时）', raw: 'context deadline exceeded', at: '2026-12-18T02:00:00Z' },
    fix: { action: 'sync.core', label: '重拉', estimate: '约 1 分钟' },
  }))
  assert.equal(row.status, '已过期')
  assert.equal(row.tone, 'warn')
  assert.equal(row.gap, '停在 12-16（应有 12-18）')
  assert.match(row.reason, /东方财富长时间无响应/)
  assert.doesNotMatch(row.reason, /deadline/, 'raw error only goes into the L1 hover')
  assert.equal(row.raw, 'context deadline exceeded')
  assert.equal(row.affects, '温度计、杠杆')
  assert.deepEqual(row.fix, { label: '重拉', estimate: '约 1 分钟' })
  assert.equal(row.note, undefined)
})

test('scope note from the API goes with the row for the label hover (v5 P2-10)', () => {
  const row = anomalyRow(d('indices.cn', 'partial', { label: '境内宽基指数', note: '看本地指数日线库（收盘后入库），不是看盘页的实时快照' }))
  assert.match(row.note ?? '', /日线库/)
  assert.equal(row.label, '境内宽基指数')
})

test('a syncing row shows progress instead of a fix button', () => {
  const row = anomalyRow(d('stocks', 'partial', { syncing: true, fix: { action: 'sync.stocks', label: '补齐' } }))
  assert.equal(row.status, '补齐中')
  assert.equal(row.tone, 'muted')
  assert.equal(row.fix, undefined)
})

test('sections follow the health model order and keep D package consistency checks as their own group', () => {
  const domains = [
    d('consistency.volume', 'suspect', { group: '数值一致性', label: '放量倍数' }),
    d('core.margin', 'stale'),
    d('stocks', 'missing', { group: '证券与日线' }),
    d('core.cap', 'missing'),
    d('fine', 'ok'),
    d('names', 'partial', { group: '证券与日线', syncing: true }),
  ]
  const groups = groupDomains(domains)
  const sections = anomalySections(groups.problems, groups.syncing)
  assert.deepEqual(sections.map((s) => s.group), ['核心指标', '证券与日线', '数值一致性'])
  assert.deepEqual(sections[0].rows.map((r) => r.key), ['core.cap', 'core.margin'])
  assert.deepEqual(sections[1].rows.map((r) => r.key), ['stocks', 'names'], 'syncing rows join their own group, after the problems')
  assert.equal(sections.flatMap((s) => s.rows).some((r) => r.key === 'fine'), false)
  assert.deepEqual(anomalySections([], []), [])
})

test('header badge counts anomalies', () => {
  assert.deepEqual(anomalyBadge(4, false), { text: '4 项异常', tone: 'warn' })
  assert.deepEqual(anomalyBadge(0, true), { text: '初始化中', tone: 'muted' })
  assert.deepEqual(anomalyBadge(0, false), { text: '全部正常', tone: 'ok' })
  assert.deepEqual(anomalyBadge(0, false, 1), { text: '个别数据缺失', tone: 'muted' })
  assert.deepEqual(anomalyBadge(2, false, 1), { text: '2 项异常', tone: 'warn' })
})

test('data page: first screen is the anomaly table; logs and maintenance tools are folded', () => {
  const src = readFileSync(new URL('./DataPage.tsx', import.meta.url), 'utf8')
  assert.match(src, /data-ux-block="anomaly-table"/)
  assert.match(src, /data-ux-block="advanced-maint"/)
  assert.ok(src.indexOf('data-ux-block="anomaly-table"') < src.indexOf('data-ux-block="advanced-maint"'))
  // 任务日志只在 <details className="data-job-log"> 里出现；维护工具都在“高级维护”之后。
  const log = src.indexOf('<JobLog lines={job.log} />')
  assert.ok(log > src.indexOf('className="data-job-log"'), 'job log is folded by default')
  for (const tool of ['同步与回填工具', '核心指标来源与历史', '数据源请求统计', '日线缺口与多源核对']) {
    assert.ok(src.lastIndexOf(tool) > src.indexOf('data-ux-block="advanced-maint"'), `${tool} lives in 高级维护`)
  }
  assert.doesNotMatch(src, /<p className="sub/, 'no page subtitle (L0)')
  assert.doesNotMatch(src, /dangerouslySetInnerHTML/)
})

test('reason drops the clause that repeats the dates already in the gap column', () => {
  const dom = d('cap', 'stale', { latest: '2026-12-16', expected: '2026-12-18', detail: '最新数据停在 2026-12-16，应有 2026-12-18（落后 2 个交易日）', lastError: { plain: '东方财富：长时间无响应（超时）' } })
  const gap = anomalyGap(dom)
  assert.equal(anomalyReason(dom, gap), '东方财富：长时间无响应（超时）')
  // 只有日期那一句时保留原文，原因列不空。
  const only = d('cap', 'stale', { latest: '2026-12-16', expected: '2026-12-18', detail: '最新数据停在 2026-12-16' })
  assert.equal(anomalyReason(only, anomalyGap(only)), '最新数据停在 2026-12-16')
  // 缺口不是“停在”时（最新日期正常、只是覆盖不全），原因原样保留。
  const partial = d('idx', 'partial', { latest: '2026-12-18', expected: '2026-12-18', coverage: 0.875, detail: '7 / 8 个指数已更新到 2026-12-18；落后：沪深300（停在 2026-12-16）' })
  assert.equal(anomalyReason(partial, anomalyGap(partial)), partial.detail)
})

// v7 W1：主实例 12-21 17:17“成交额较上一交易日”报可疑、操作列是空的。没有一键修复的行要写什么时候自动恢复；有按钮时不重复写。
test('a row without a fix says when it recovers by itself; a row with a fix keeps the button and any recover note', () => {
  const recover = '分钟曲线是首页扫描当天记下的，下一个交易日开盘后基准换成新的一天，这条自动消失'
  const plain = anomalyRow(d('consistency.amount', 'suspect', { label: '成交额较上一交易日', detail: '对不上', recover }))
  assert.equal(plain.fix, undefined)
  assert.equal(plain.recover, recover)
  const fixable = anomalyRow(d('stocks', 'stale', { fix: { action: 'sync.stocks', label: '同步' }, recover }))
  assert.deepEqual(fixable.fix, { label: '同步', estimate: undefined })
  assert.equal(fixable.recover, recover)
  assert.equal(anomalyRow(d('core.cap', 'stale', { fix: { action: 'sync.core', label: '重拉' } })).recover, undefined)
  const syncing = anomalyRow(d('stocks', 'partial', { syncing: true, fix: { action: 'sync.stocks', label: '补齐' }, recover: '后台补齐完成后自动恢复' }))
  assert.equal(syncing.recover, '后台补齐完成后自动恢复')
})

test('健康页默认只展示异常，正常表点击展开，缺少操作时有反馈办法', () => {
  const src = readFileSync(new URL('./DataPage.tsx', import.meta.url), 'utf8')
  assert.match(src, /<details [^>]*data-health-summary=""/)
  assert.doesNotMatch(src.match(/<details [^>]*data-health-summary[^>]*>/)[0], /\bopen=/)
  assert.match(src, /anomalySections\(attention\)/)
  assert.match(anomalyRow(d('other', 'missing')).recover, /重新检查/)
})

test('只预取健康状态，维护折叠时停止订阅，展开哪个面板才读哪一项', async () => {
  const { maintenanceKeys } = await import('./maintenanceKeys.ts')
  const { firstApiFor } = await import('../../hooks/prefetchCore.ts')
  assert.deepEqual(firstApiFor('data'), ['/api/data/health'])
  assert.deepEqual(maintenanceKeys(false, true, true), { stocks: null, metrics: null, sources: null })
  assert.deepEqual(maintenanceKeys(true, false, false), { stocks: 'maintenance:stocks', metrics: null, sources: null })
  assert.equal(maintenanceKeys(true, true, false).metrics, 'maintenance:metrics')
  assert.equal(maintenanceKeys(true, false, true).sources, 'maintenance:sources')
})
