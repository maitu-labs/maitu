import assert from 'node:assert/strict'
import test from 'node:test'
import {
  classifyAICard,
  classifyApiRequests,
  classifyCell,
  classifyCodeOccurrence,
  evaluateFirstScreen,
  evaluateHelpCoverage,
  evaluatePerfTargets,
  evaluateSettingsGroup,
  findBareCodes,
  findCodes,
  findRawErrors,
  findRawJson,
  findUnmarkedAICards,
  findZeroRows,
  findZeroWalls,
  hasNameToken,
  marketPhase,
  median,
  percentile,
  requestBudgetFindings,
  runPageChecks,
  summarizePerf,
  zeroWallStats,
  SHELL_API_KEYS,
} from '../../tools/ux-review/checks.mjs'
import { BOOTSTRAP_COVERED, canonicalPath } from './api/bootstrap.ts'
import { renderPerfReport, renderReport } from '../../tools/ux-review/report.mjs'
import { SCENARIOS } from '../../tools/ux-review/scenarios.mjs'

// V0 体验评审脚本（tools/ux-review）的自动检查口径。脚本本身在测试机上用 Playwright 跑，
// 这里只覆盖不依赖浏览器的判定函数，夹具取自现状页面（d859c59）的真实文本。

const cells = (...texts) => texts.map((text) => ({ text, header: false }))
const rowHeader = (text) => ({ text, header: true })

test('findCodes 只认 6 位证券代码，不把数值、日期和时间当代码', () => {
  assert.deepEqual(findCodes('300047'), ['300047'])
  assert.deepEqual(findCodes('sh600519 / 000001.SZ'), ['600519', '000001'])
  assert.deepEqual(findCodes('920670 北交所'), ['920670'])
  assert.deepEqual(findCodes('12.48/610300.00'), [])
  assert.deepEqual(findCodes('0.82%/1183.00'), [])
  assert.deepEqual(findCodes('2026-12-10 15:00:03'), [])
  assert.deepEqual(findCodes('20261210'), [])
  assert.deepEqual(findCodes('700001'), [], '7 开头不是 A 股代码')
})

test('裸代码：现状首页异动与排行（名称列里只有代码）判为裸代码', () => {
  // 盘中异动：时间 | 名称(=代码) | 描述 | 数值，描述列的中文不能当名称。
  assert.equal(classifyCodeOccurrence({ code: '300047', context: '300047', nameCells: ['300047'] }), 'bare')
  // 涨跌排行：北交所 920 开头同样没有名称。
  assert.equal(classifyCodeOccurrence({ code: '920670', context: '920670', nameCells: ['920670'] }), 'bare')
  // 看盘自选：“600519 600519”与“600519 股票”都不算有名称。
  assert.equal(classifyCodeOccurrence({ code: '600519', context: '600519 600519' }), 'bare')
  assert.equal(classifyCodeOccurrence({ code: '600519', context: '600519 股票' }), 'bare')
})

test('裸代码：名称 + 代码、ETF 简称、名称同步中', () => {
  assert.equal(classifyCodeOccurrence({ code: '600519', context: '贵州茅台 600519' }), 'named')
  assert.equal(classifyCodeOccurrence({ code: '300047', context: '300047', nameCells: ['天源迪科'] }), 'named')
  assert.equal(classifyCodeOccurrence({ code: '159915', context: '159915 创业板ETF' }), 'named')
  assert.equal(classifyCodeOccurrence({ code: '510300', context: '510300 300ETF' }), 'named')
  assert.equal(classifyCodeOccurrence({ code: '000001', context: '*ST 平安 000001' }), 'named')
  assert.equal(classifyCodeOccurrence({ code: '600519', context: '600519（名称同步中）' }), 'pending')
  assert.equal(hasNameToken('加入自选 600519 查看', '600519'), false)
})

test('findBareCodes 按位置与代码去重，并分出名称同步中', () => {
  const { bare, pending } = findBareCodes([
    { where: '表格「盘中异动」', code: '300049', context: '300049', nameCells: ['300049'], rowText: '15:00:03 | 300049 | 尾盘拉升 | 0.82%/1183.00' },
    { where: '表格「盘中异动」', code: '300049', context: '300049', nameCells: ['300049'], rowText: '15:00:03 | 300049 | 大单托盘 | 42.85/138200.00' },
    { where: '表格「涨跌排行」', code: '300049', context: '300049', nameCells: ['300049'] },
    { where: '列表「自选」', code: '600519', context: '600519（名称同步中）' },
    { where: '列表「自选」', code: '159915', context: '159915 创业板ETF' },
  ])
  assert.deepEqual(bare.map((b) => `${b.where}:${b.code}`), ['表格「盘中异动」:300049', '表格「涨跌排行」:300049'])
  assert.deepEqual(pending.map((p) => p.code), ['600519'])
})

test('classifyCell：0、占位符、复合单元格与文字', () => {
  for (const text of ['0', '0.000', '0.0%', '+0.00%', '-0.00', '−0.0%', '0/0', 'Q1 0.0%Q2 0.0%Q3 0.0%Q4 0.0%Q5 0.0%', '1M:0.0%2M:0.0%12M:0.0%']) {
    assert.equal(classifyCell(text), 'zero', text)
  }
  for (const text of ['—', '-', '--', '暂无', 'N/A']) assert.equal(classifyCell(text), 'placeholder', text)
  for (const text of ['12.38', '26.33%', '-0.75%', '1,234', '3.2 亿', 'Q1 1.2%Q2 0.0%']) assert.equal(classifyCell(text), 'number', text)
  for (const text of ['大单压盘', '12.48/610300.00 大单', '2026-12-10', '15:00:03', '600519', '东方财富', '']) {
    assert.equal(classifyCell(text), 'text', text)
  }
})

test('0 墙：现状因子研究（样本不足时满屏 0）判为 0 墙', () => {
  const factor = (label) => [rowHeader(label), ...cells('0', '0.000', '0.00', '0.00', 'Q1 0.0%Q2 0.0%Q3 0.0%Q4 0.0%Q5 0.0%', '1M:0.0%2M:0.0%3M:0.0%', '4')]
  const table = { where: '因子研究', rows: ['估值', '动量', '红利', '质量', '低波', '规模', '成长'].map(factor) }
  const stats = zeroWallStats(table)
  assert.equal(stats.isWall, true)
  assert.equal(stats.numericCells, 49)
  assert.equal(stats.zeroCells, 42)
  assert.equal(findZeroWalls([table]).length, 1)
})

test('0 墙：整列“—”的数值表判墙；文字列里的“—”不计入', () => {
  // 现状 ETF 热度：名称列是文字，其余数值列全是“—”。
  const etf = { where: 'ETF 热度', rows: Array.from({ length: 5 }, (_, i) => cells(`红利ETF${i}`, '—', '—', '—')) }
  assert.equal(zeroWallStats(etf).isWall, true)
  // 现状健康诊断：数据源与日期列里的“—”是“缺失”而不是数值 0，不能算 0 墙。
  const quality = {
    where: '指标新鲜度检查',
    rows: [
      cells('沪深300 收盘价', '东方财富', '2026-12-10', '2026-12-10', '最新'),
      cells('沪深300 市盈率(TTM)', '—', '—', '2026-12-10', '暂无数据'),
      cells('全市场成交额', '—', '—', '2026-12-10', '暂无数据'),
      cells('两融融资买入额', '东方财富', '2026-12-09', '2026-12-09', '最新'),
    ],
  }
  assert.equal(zeroWallStats(quality).numericCells, 0)
  assert.equal(findZeroWalls([quality]).length, 0)
})

test('0 墙：正常表格、少量 0 与小表不判墙；整行为 0 单独提示', () => {
  const board = { where: '涨跌排行', rows: [cells('920670', '12.38', '26.33%'), cells('688203', '20.74', '20.02%'), cells('300859', '24.53', '20.01%'), cells('688797', '212.16', '0.00%')] }
  assert.equal(zeroWallStats(board).isWall, false)
  const tiny = { where: '小表', rows: [cells('0', '0'), cells('0', '—')] }
  assert.equal(zeroWallStats(tiny).isWall, false, '数值单元格少于 6 个不判墙')
  const backtest = {
    where: '策略收益对比',
    rows: [
      [rowHeader('估值档持仓'), ...cells('0.0%', '0.0%', '0.0%', '0%')],
      [rowHeader('估值底仓 + 温度计加减仓'), ...cells('+36.5%', '+2.4%', '-32.6%', '62%')],
      [rowHeader('200 日均线择时'), ...cells('+100.0%', '+5.5%', '-35.4%', '55%')],
      [rowHeader('买入持有'), ...cells('+73.0%', '+4.3%', '-46.7%', '100%')],
    ],
  }
  assert.equal(zeroWallStats(backtest).isWall, false)
  assert.equal(zeroWallStats(backtest).zeroRows, 1)
  assert.equal(findZeroRows([backtest]).length, 1)
})

test('原始错误串：现状异动超时原文与 NaN、undefined', () => {
  const hits = findRawErrors('盘中异动 获取失败：context deadline exceeded · 涨幅 NaN% · 名称 undefined · [object Object]')
  assert.deepEqual(hits.map((h) => h.key).sort(), ['NaN', '[object Object]', 'context deadline exceeded', 'undefined'].sort())
  assert.deepEqual(findRawErrors('数据完整 · 截至 15:00；Undefined Behavior 不是错误串前缀'), [])
  assert.deepEqual(findRawErrors('Nanjing 银行'), [])
})

test('首屏四块：全部露出才算通过，顶部必须落在视口内', () => {
  const ok = { found: true, top: 120, bottom: 300, via: 'data-ux-block' }
  const all = { 'market-strip': ok, 'my-day': ok, position: ok, 'data-status': ok }
  assert.equal(evaluateFirstScreen(all, 900).pass, true)
  const below = { ...all, 'data-status': { found: true, top: 890, bottom: 960, via: 'data-ux-block' } }
  assert.deepEqual(evaluateFirstScreen(below, 900).missing, ['数据状态'])
  // 现状首页：只找得到“模型目标仓位”。
  const current = { position: { found: true, top: 130, bottom: 210, via: 'text:模型目标仓位' } }
  assert.deepEqual(evaluateFirstScreen(current, 900).missing, ['市场带', '我的今天', '数据状态'])
})

test('marketPhase 按北京时间判断盘前、盘中、午休、盘后与周末', () => {
  assert.equal(marketPhase(new Date('2026-12-10T01:00:00Z')), 'pre') // 09:00
  assert.equal(marketPhase(new Date('2026-12-10T02:00:00Z')), 'intraday') // 10:00
  assert.equal(marketPhase(new Date('2026-12-10T04:00:00Z')), 'midday') // 12:00
  assert.equal(marketPhase(new Date('2026-12-10T06:30:00Z')), 'intraday') // 14:30
  assert.equal(marketPhase(new Date('2026-12-10T08:40:00Z')), 'post') // 16:40
  assert.equal(marketPhase(new Date('2026-12-12T02:00:00Z')), 'closed') // 周六
})

test('runPageChecks 汇总一页，报告草稿不含实例地址', () => {
  const snapshot = {
    tables: [{ where: '因子研究', rows: Array.from({ length: 3 }, () => cells('0.000', '0.00', '0.0%')) }],
    codeOccurrences: [{ where: '表格「涨跌排行」', code: '920670', context: '920670', nameCells: ['920670'] }],
    visibleText: '盘中异动 context deadline exceeded',
  }
  const result = runPageChecks(snapshot)
  assert.equal(result.bareCodes.length, 1)
  assert.equal(result.zeroWalls.length, 1)
  assert.equal(result.rawErrors.length, 1)
  const md = renderReport({
    startedAtShanghai: '2026-12-10 16:45', marketPhase: 'post', viewport: '1440x900', themes: ['dark'], fresh: false, allowWrite: false, completeness: null,
    results: [{ id: 'S1', title: '首页', phase: 'pre', pass: '—', theme: 'dark', clicks: 0, seconds: 1, steps: [], shots: ['S1-dark-01-first-screen.png'], checks: [{ label: '首页', ...result }], firstScreen: null, error: '' }],
  })
  assert.match(md, /裸代码 920670/)
  assert.match(md, /0 墙 @ 表格「因子研究」/)
  assert.doesNotMatch(md, /https?:\/\//)
})

// ---------------------------------------------------------------------------
// v4 P0：场景 S11–S19、维度 H / I 与方案 11.4 的自动检查。夹具取自主实例 main-86fc8a3 的真实文本。
// ---------------------------------------------------------------------------

test('场景清单：S1–S25 齐全，每个场景都标了适用维度，H、I 有场景覆盖', () => {
  const ids = SCENARIOS.map((s) => s.id)
  assert.deepEqual(ids, Array.from({ length: 25 }, (_, i) => `S${i + 1}`))
  for (const s of SCENARIOS) {
    assert.ok(s.dims?.length, `${s.id} 没有适用维度`)
    assert.ok(s.dims.every((d) => 'ABCDEFGHI'.includes(d)), `${s.id} 维度非法`)
    assert.equal(typeof s.run, 'function')
  }
  assert.ok(SCENARIOS.some((s) => s.dims.includes('H')))
  assert.ok(SCENARIOS.some((s) => s.dims.includes('I')))
})

test('原始错误串：任务日志里的英文错误（deadline exceeded、connection refused、EOF），长串不重复计数', () => {
  // 数据健康页“当前任务”日志原文。
  const log = '中证指数预热 #84 部分成功 9/9 开始于 20:44:28 20:44:38 ✗ context deadline exceeded'
  assert.deepEqual(findRawErrors(log).map((h) => h.key), ['context deadline exceeded'])
  assert.deepEqual(findRawErrors('20:45:01 ✗ 请求失败：deadline exceeded').map((h) => h.key), ['deadline exceeded'])
  assert.deepEqual(findRawErrors('拉取失败：read tcp: EOF').map((h) => h.key), ['EOF'])
  assert.deepEqual(findRawErrors('拉取失败：unexpected EOF').map((h) => h.key), ['unexpected EOF'])
  assert.deepEqual(findRawErrors('dial tcp 10.0.0.1:443: connect: connection refused').map((h) => h.key).sort(), ['connection refused', 'dial tcp'])
  assert.deepEqual(findRawErrors('GEOFENCE 与 EOFY 不是错误串'), [])
})

test('原始 JSON：操作记录把审计明细原样摊开', () => {
  assert.equal(findRawJson('2026/12/11 20:44:05 data.health {"action":"sync.cn-indices"}').length, 1)
  assert.equal(findRawJson('{"aiApiKeyChanged":false,"hotApplied":["runtime"]}').length, 1)
  assert.deepEqual(findRawJson('估值 {PE 12.3}、集合 {a, b}'), [])
})

test('帮助条目：整页没有 data-help-key 记“未接入”，部分接入时列出缺的面板，条目级标记不要求', () => {
  const blocks = [
    { key: 'market-strip', helpKey: '', panel: true },
    { key: 'my-day', helpKey: '', panel: true },
    { key: 'news-item', helpKey: '', panel: true },
    { key: 'last-price', helpKey: '', panel: false },
  ]
  assert.deepEqual(evaluateHelpCoverage(blocks), { status: 'not-wired', total: 2, covered: 0, missing: ['market-strip', 'my-day'] })
  const partial = evaluateHelpCoverage([{ ...blocks[0], helpKey: 'market-strip' }, blocks[1], blocks[2]])
  assert.equal(partial.status, 'partial')
  assert.deepEqual(partial.missing, ['my-day'])
  const repeated = evaluateHelpCoverage([{ key: 'research-group', helpKey: '', panel: true }, { key: 'research-group', helpKey: 'research-group', panel: true }])
  assert.equal(repeated.status, 'ok')
  assert.equal(evaluateHelpCoverage([]).status, 'none')
})

test('AI 卡片：有引用或标“规则摘要”才算可核对，否则记 P1', () => {
  assert.equal(classifyAICard({ text: 'AI 解读 · 今天跌的多', cites: 3 }), 'cited')
  assert.equal(classifyAICard({ text: '规则摘要 · 今天跌的多（涨 2924 / 跌 2479）', cites: 0 }), 'rule')
  assert.equal(classifyAICard({ text: '今日解读', cites: 0, source: 'rule' }), 'rule')
  assert.equal(classifyAICard({ text: 'AI 解读 · 半导体利空', cites: 0 }), 'unmarked')
  assert.deepEqual(findUnmarkedAICards([{ where: '首页', text: 'AI 解读 · 半导体利空', cites: 0 }]).map((c) => c.where), ['首页'])
})

test('设置页：每组保存按钮 ≤1，原生英文文件框单独记', () => {
  // 主实例“数据与网络”分组：5 个分散的保存按钮。
  const data = evaluateSettingsGroup({
    group: '数据与网络',
    saveButtons: ['保存时间', '保存新闻源设置', '保存', '保存永续设置', '保存网络设置'].map((text) => ({ text, where: '' })),
  })
  assert.deepEqual(data.map((f) => [f.kind, f.count]), [['multiSave', 5]])
  assert.deepEqual(evaluateSettingsGroup({ group: 'AI', saveButtons: [{ text: '保存并生效' }] }), [])
  const account = evaluateSettingsGroup({ group: '账户', fileInputs: [{ where: '投研工作区备份', native: true }, { where: '事件日历', native: false }] })
  assert.deepEqual(account.map((f) => f.kind), ['nativeFile'])
  // runPageChecks：只有传了 settingsGroup 才数保存按钮；原生文件框任何页面都记。
  const snapshot = { tables: [], codeOccurrences: [], visibleText: '', ux: { blocks: [], aiCards: [], saveButtons: [{ text: '保存' }, { text: '保存规则' }], fileInputs: [{ where: 'x', native: true }] } }
  assert.deepEqual(runPageChecks(snapshot).settings.map((f) => f.kind), ['nativeFile'])
  assert.deepEqual(runPageChecks(snapshot, { settingsGroup: '通知' }).settings.map((f) => f.kind), ['multiSave', 'nativeFile'])
})

test('外壳请求与首屏 API：重复请求计入，SSE 不计入，超目标记 P2', () => {
  const bellMine = '/api/news?unread=1&limit=20&category=mine&minImportance=1&collapse=cluster' // 参数顺序不同也算同一个外壳请求
  const urls = [
    '/api/auth/status', '/api/config', '/api/modules', '/api/modules', bellMine, bellMine,
    '/api/news/counts', '/api/news/counts?since=1', '/api/home/market', '/api/stream?mux=1&topics=quotes', '/assets/index.js',
  ].map((u) => `http://127.0.0.1:1${u}`)
  const stats = classifyApiRequests(urls)
  assert.equal(stats.shell, 7)
  assert.equal(stats.pageOwn, 1) // /api/config 是数据健康等页面自己的请求，不算外壳
  assert.equal(stats.api, 9)
  assert.equal(stats.stream, 1)
  assert.deepEqual(stats.duplicates.sort(), ['/api/modules', '/api/news/counts', '/api/news?category=mine&collapse=cluster&limit=20&minImportance=1&unread=1'])
  assert.deepEqual(requestBudgetFindings(stats, { hash: '#/today' }).map((f) => f.kind), ['shellRequests', 'firstScreenApi'])
  assert.deepEqual(requestBudgetFindings(stats, { hash: '#/screener' }).map((f) => f.kind), ['shellRequests'])
  assert.deepEqual(requestBudgetFindings(classifyApiRequests(['/api/bootstrap', '/api/home/bundle']), { hash: '#/today' }), [])
})

test('外壳请求口径（v4 P17）：页面自身请求落在外壳路径上不算外壳', () => {
  // 资讯页列表、看盘告警、数据健康配置、模拟盘持仓资讯：都是页面自己的请求。
  const urls = ['/api/bootstrap?since=1', '/api/news?category=all&limit=50', '/api/alerts/logs?limit=50', '/api/config', '/api/news?codes=600519']
  const stats = classifyApiRequests(urls.map((u) => `http://127.0.0.1:1${u}`))
  assert.equal(stats.shell, 1)
  assert.equal(stats.pageOwn, 4)
  assert.deepEqual(requestBudgetFindings(stats, { hash: '#/news' }), [])
  // 外壳回落请求（bootstrap 某项超时后单独发出）仍按外壳计。
  assert.equal(classifyApiRequests(['/api/bootstrap', '/api/alerts/logs?limit=1', '/api/pm']).shell, 3)
})

test('外壳请求口径与前端 bootstrap 覆盖清单一致', () => {
  assert.deepEqual([...SHELL_API_KEYS].sort(), BOOTSTRAP_COVERED.map(canonicalPath).sort())
})

test('性能统计：中位数与 P75（线性插值），按页面 × 上下文汇总并对照 10.4 目标', () => {
  assert.equal(median([5, 1, 3]), 3)
  assert.equal(median([1, 2, 3, 4]), 2.5)
  assert.equal(percentile([1000, 2000, 3000, 4000, 5000], 75), 4000)
  assert.equal(percentile([], 75), null)
  assert.equal(percentile([null, 7], 75), 7)
  const samples = [1, 2, 3, 4, 5].flatMap((round) => [
    { page: 'today', mode: 'warm', round, key: 1500 + round * 100, dcl: 600, shell: 13, api: 27, protocols: ['h2'] },
    { page: 'today', mode: 'cold', round, key: 5000, dcl: 3000, shell: 13, api: 27, tls: 300, protocols: ['h2'] },
  ])
  samples.push({ page: 'cloud', mode: 'cold', round: 1, skipped: '页面尚未上线' })
  const summary = summarizePerf(samples)
  assert.equal(summary.length, 2)
  const warm = summary.find((r) => r.mode === 'warm')
  assert.deepEqual(warm.key, { median: 1800, p75: 1900, missing: 0 })
  assert.equal(warm.tls.missing, 5)
  const targets = evaluatePerfTargets(summary)
  const verdict = Object.fromEntries(targets.map((t) => [`${t.label}|${t.mode}`, t.pass]))
  assert.equal(verdict['今日关键区块可见（缓存命中）|warm'], true)
  assert.equal(verdict['今日关键区块可见（冷）|cold'], false)
  assert.equal(verdict['冷加载 DOMContentLoaded|cold'], false)
  assert.equal(verdict['每次导航的外壳请求数|warm'], false)
  const md = renderPerfReport({ startedAtShanghai: '2026-12-11 22:00', marketPhase: 'post', access: '公网域名', rounds: 5, pages: [{ key: 'today', label: '今日' }], samples, summary, targets })
  assert.match(md, /\| 今日 \| 热（缓存命中） \| 5 \| 600 \/ 600 \| 1800 \/ 1900 \|/)
  assert.match(md, /\*\*未达标\*\*：今日关键区块可见（冷） · today\/冷/)
  assert.doesNotMatch(md, /https?:\/\//)
})

test('报告草稿：新维度、场景状态、帮助条目与设置页问题都写进去，旧结果文件照常渲染', () => {
  const ux = { blocks: [{ key: 'market-strip', helpKey: '', panel: true }], aiCards: [{ where: '首页', text: 'AI 解读 · 利空', cites: 0 }], saveButtons: [], fileInputs: [] }
  const result = runPageChecks({ tables: [], codeOccurrences: [], visibleText: '', ux })
  const md = renderReport({
    startedAtShanghai: '2026-12-11 22:00', marketPhase: 'post', viewport: '1440x900', themes: ['dark'], fresh: false, allowWrite: false, target: 'main-86fc8a3',
    completeness: { domains: [], aiConfigured: false },
    results: [{
      id: 'S16', title: 'AI', phase: 'both', pass: '—', theme: 'dark', clicks: 0, seconds: 1, steps: [], shots: [], firstScreen: null, error: '',
      dims: ['A', 'I'], status: [{ kind: 'no-model', text: '实例未配置模型' }, { kind: 'not-live', text: '云图' }], clues: [{ dim: 'I', text: '1 张 AI 卡片' }],
      requests: [{ label: '打开 #/today', hash: '#/today', shell: 16, api: 26, stream: 2, duplicates: ['/api/modules'], findings: [{ kind: 'shellRequests', text: '外壳请求 16 个（目标 ≤1）' }] }],
      checks: [{ label: '首页', ...result }],
    }],
  })
  assert.match(md, /被评审版本：main-86fc8a3/)
  assert.match(md, /AI 模型：未配置模型/)
  assert.match(md, /\| S16 \| dark \| AI \| 未配置模型、页面尚未上线 \|/)
  assert.match(md, /\[P1\] AI 卡片既没有引用也没标“规则摘要”/)
  assert.match(md, /\[P2\] 外壳请求 16 个/)
  assert.match(md, /I AI 可核对：1 张 AI 卡片/)
  assert.match(md, /帮助条目：首页 未接入/)
  // 旧版 results.json：没有 dims / status / requests / help 等字段。
  const old = renderReport({ startedAtShanghai: '2026-12-10 16:45', marketPhase: 'post', viewport: '1440x900', themes: ['dark'], fresh: false, allowWrite: false, completeness: null,
    results: [{ id: 'S1', title: '首页', phase: 'pre', pass: '—', theme: 'dark', clicks: 0, seconds: 1, steps: [], shots: [], checks: [{ label: '首页', bareCodes: [], pendingNames: [], zeroWalls: [], rawErrors: [] }], firstScreen: null, error: '' }] })
  assert.match(old, /\| S1 \| dark \| — \| — \|/)
})

// v4 P18（复评 P2-1）：悬浮通知盖住不能挡的区域时，自动检查记一条 P2，报告汇总表有“通知遮挡”一列。
test('notification overlap with protected areas is reported', async () => {
  const { findNotifyOverlap, autoFindingSeverity } = await import('../../tools/ux-review/checks.mjs')
  assert.deepEqual(findNotifyOverlap([
    { notice: 'notification', covered: 'data-status' }, { notice: 'notification', covered: 'data-status' }, { notice: 'notification-collapsed', covered: '开关「news.sources.sina_724」' }, { covered: '' },
  ]), [{ notice: 'notification', covered: 'data-status' }, { notice: 'notification-collapsed', covered: '开关「news.sources.sina_724」' }])
  assert.deepEqual(findNotifyOverlap(undefined), [])
  assert.equal(autoFindingSeverity('notifyOverlap'), 'P2')
  const ux = { blocks: [], aiCards: [], saveButtons: [], fileInputs: [], notifyOverlap: [{ notice: 'notification', covered: 'data-status' }] }
  const result = runPageChecks({ tables: [], codeOccurrences: [], visibleText: '', ux })
  const md = renderReport({
    startedAtShanghai: '2026-12-12 05:00', marketPhase: 'closed', viewport: '1280x800', themes: ['dark'], fresh: false, allowWrite: false, completeness: null,
    results: [{ id: 'S1', title: '首页', phase: 'pre', pass: '—', theme: 'dark', clicks: 0, seconds: 1, steps: [], shots: [], checks: [{ label: '首页', ...result }], firstScreen: null, error: '' }],
  })
  assert.match(md, /\| 通知遮挡 \|/)
  assert.match(md, /\[P2\] 悬浮通知（卡片）盖住「data-status」（首页）/)
})
