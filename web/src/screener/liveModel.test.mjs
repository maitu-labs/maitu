import assert from 'node:assert/strict'
import test from 'node:test'
import { narrowScreenerColumns, neededKey } from "./liveModel.ts"
import { displayColumns } from "../ui/dataTableColumns.ts"
import { pricedBasisText, SCREENER_DEFAULT_HIDDEN, SCREENER_TABLE_KEY, closeBasisText, closeColumnLabel, haltedToday, rowNeedsQuote, sectionDay, liveBasisText, priceMode, liveFeedCap, liveFeedItems, seedScreenerHidden, showLiveColumns } from './liveModel.ts'
import { backtestedOnText, beijingDay, readBacktestCache, wideHint, writeBacktestEntry, BACKTEST_CACHE_KEY, BACKTEST_CACHE_MAX } from './backtestCache.ts'

const memory = (init = {}) => {
  const m = new Map(Object.entries(init))
  return { get: (k) => (m.has(k) ? m.get(k) : null), set: (k, v) => { m.set(k, v) }, m }
}

test('v7 W4 默认列：第一次用新表格时写入默认隐藏列，旧版自己隐藏的列一并带上', () => {
  const s = memory({ 'screener:hidden': JSON.stringify(['industry']) })
  const hidden = seedScreenerHidden(s.get, s.set)
  assert.deepEqual(new Set(hidden), new Set([...SCREENER_DEFAULT_HIDDEN, 'industry']))
  assert.deepEqual(JSON.parse(s.m.get(`${SCREENER_TABLE_KEY}:hidden`)), hidden)
  // 默认列（方案 5.5）不在隐藏集合里
  for (const key of ['watch', 'code', 'livePrice', 'liveChg', 'close', 'mv', 'pe', 'pePct', 'ret20', 'distMa200', 'actions']) assert.ok(!SCREENER_DEFAULT_HIDDEN.includes(key), key)
  assert.ok(!SCREENER_DEFAULT_HIDDEN.includes('industry'))
})

test('v7 W4 默认列：已经有新偏好（用户勾选过）时不覆盖；存储不可用时不抛错', () => {
  const s = memory({ [`${SCREENER_TABLE_KEY}:hidden`]: '[]' })
  assert.equal(seedScreenerHidden(s.get, s.set), null)
  assert.equal(s.m.get(`${SCREENER_TABLE_KEY}:hidden`), '[]')
  assert.equal(seedScreenerHidden(() => { throw new Error('denied') }, () => {}), null)
  const broken = memory({ 'screener:hidden': '{oops' })
  assert.deepEqual(seedScreenerHidden(broken.get, broken.set), [...SCREENER_DEFAULT_HIDDEN])
})

test('v7 W4 现价列只在交易日的交易时段、看最新截面时出现', () => {
  for (const phase of ['auction', 'preopen', 'open', 'lunch', 'closing']) assert.equal(showLiveColumns({ tradingDay: true, phase }, false), true, phase)
  for (const phase of ['pre', 'closed', 'holiday']) assert.equal(showLiveColumns({ tradingDay: true, phase }, false), false, phase)
  assert.equal(showLiveColumns({ tradingDay: false, phase: 'open' }, false), false)
  assert.equal(showLiveColumns({ tradingDay: true, phase: 'open' }, true), false, '回看历史截面时不显示')
  assert.equal(showLiveColumns(null, false), false, '市场状态还没读到时按收盘口径')
})

test('v9 L13-A 收盘后到零点仍有当天的价和涨跌；盘前、休市日、历史截面照旧', () => {
  const mode = (phase, historical = false, tradingDay = true) => priceMode({ tradingDay, phase }, historical)
  for (const phase of ['auction', 'preopen', 'open', 'lunch', 'closing']) assert.equal(mode(phase), 'live', phase)
  assert.equal(mode('closed'), 'close')
  assert.equal(mode('pre'), '')
  assert.equal(mode('holiday', false, false), '')
  assert.equal(mode('closed', true), '', '历史截面')
  assert.equal(priceMode(null, false), '')
  assert.equal(closeBasisText('2026-12-21', '2026-12-22'), '筛选条件按 12-21 收盘，价格为 12-22 收盘 15:00')
  assert.equal(closeBasisText('2026-12-22', '2026-12-22'), '', '日线同步后同一天，不用写')
  assert.equal(closeBasisText(undefined, '2026-12-22'), '')
  assert.equal(haltedToday('2026-12-18', '2026-12-22'), true)
  assert.equal(haltedToday('2026-12-22', '2026-12-22'), false)
  assert.equal(haltedToday(undefined, '2026-12-22'), false)
})

// 评审容器实测（12-22 16:56 的库）：极速同步只写了几只，接口 asOf 已是 12-22，500 行里 498 行还是 12-21 的收盘价。
test('v9 L13-A 只同步到几只时按每行自己的日期取价，截面日期按多数行', () => {
  const rows = [...Array.from({ length: 8 }, () => ({ date: '2026-12-21' })), { date: '2026-12-22' }, { date: '2026-11-30' }]
  assert.equal(sectionDay(rows, '2026-12-22'), '2026-12-21')
  const synced = [...Array.from({ length: 8 }, () => ({ date: '2026-12-22' })), { date: '2026-11-30' }]
  assert.equal(sectionDay(synced, '2026-12-22'), '2026-12-22', '停牌股不影响截面日期')
  assert.equal(sectionDay([], '2026-12-22'), '2026-12-22')
  assert.equal(sectionDay([], undefined), undefined)
  assert.equal(rowNeedsQuote('close', '2026-12-21', '2026-12-22'), true)
  assert.equal(rowNeedsQuote('close', '2026-12-22', '2026-12-22'), false)
  assert.equal(rowNeedsQuote('', '2026-12-21', '2026-12-22'), false, '盘前、休市日、历史截面照旧显示截面日收盘价')
})

test('v7 W4 当前页订阅：只订个股和场内基金，去重，按页内顺序取前 N 只；没开引擎时少订', () => {
  const rows = [
    { kind: 'stock', code: '600519' }, { kind: 'fund', code: '510300' }, { kind: 'stock', code: '600519' },
    { kind: 'index', code: '000300' }, { kind: 'stock', code: 'bad' },
    ...Array.from({ length: 40 }, (_, i) => ({ kind: 'stock', code: String(600000 + i) })),
  ]
  const items = liveFeedItems(rows, liveFeedCap(true))
  assert.equal(items.length, 25)
  assert.deepEqual(items.slice(0, 3), [{ kind: 'stock', code: '600519' }, { kind: 'fund', code: '510300' }, { kind: 'stock', code: '600000' }])
  assert.equal(liveFeedItems(rows, liveFeedCap(false)).length, 12)
  assert.ok(liveFeedCap(false) < 16, '没开引擎时服务端只收 16 个行情主题')
  assert.deepEqual(liveFeedItems([], 25), [])
})

test('v7 W4 非交易时段的价格列写明收盘日', () => {
  assert.equal(closeColumnLabel('2026-12-18'), '收盘价（12-18）')
  assert.equal(closeColumnLabel(''), '收盘价')
  assert.equal(closeColumnLabel(undefined), '收盘价')
  assert.equal(liveBasisText('2026-12-18'), '筛选条件按 12-18 收盘，现价为实时')
  assert.equal(liveBasisText(''), '筛选条件按上一交易日收盘，现价为实时')
})

test('旧口径的选股条件回测不从本地缓存恢复', () => {
  const old = memory({ 'mt-screener-backtests': '{"old":{"id":"previous","result":{"cagr":0.1}}}' })
  assert.deepEqual(readBacktestCache(old.get), {})
})

test('v7 W4 条件回测本地记录：读写、删除、按时间只留最近 32 组，坏数据当没有', () => {
  const s = memory()
  writeBacktestEntry(s.get, s.set, 'k1', { id: 'a', at: 1 })
  writeBacktestEntry(s.get, s.set, 'k2', { id: 'b', at: 2, done: true })
  assert.deepEqual(Object.keys(readBacktestCache(s.get)).sort(), ['k1', 'k2'])
  assert.deepEqual(readBacktestCache(s.get), { k1: { id: 'a', done: false, at: 1 }, k2: { id: 'b', done: true, at: 2 } })
  assert.ok(!s.m.get(BACKTEST_CACHE_KEY).includes('result'), '本地只记键和“算过”，不记结果')
  writeBacktestEntry(s.get, s.set, 'k1', null)
  assert.deepEqual(Object.keys(readBacktestCache(s.get)), ['k2'])
  for (let i = 0; i < 40; i++) writeBacktestEntry(s.get, s.set, `n${i}`, { id: `x${i}`, at: 100 + i })
  const kept = readBacktestCache(s.get)
  assert.equal(Object.keys(kept).length, BACKTEST_CACHE_MAX)
  assert.ok(kept.n39 && !kept.k2 && !kept.n0, '丢最旧的')
  assert.deepEqual(readBacktestCache(memory({ [BACKTEST_CACHE_KEY]: '[1,2]' }).get), {})
  assert.deepEqual(readBacktestCache(memory({ [BACKTEST_CACHE_KEY]: '{"k":{"id":""},"j":{"id":"ok"}}' }).get), { j: { id: 'ok', done: false, at: 0 } })
  // 旧版本存过结果的记录：当作“算过”，结果丢掉
  assert.deepEqual(readBacktestCache(memory({ [BACKTEST_CACHE_KEY]: '{"k":{"id":"old","at":3,"result":{"cagr":0.1}}}' }).get), { k: { id: 'old', done: true, at: 3 } })
  assert.deepEqual(readBacktestCache(() => { throw new Error('denied') }), {})
})

test('v7 W4 回测日期按北京时间；命中超过 500 只提示先收窄', () => {
  assert.equal(beijingDay(Date.UTC(2026, 11, 20, 17, 0)), '2026-12-21')
  assert.equal(backtestedOnText('2026-12-21'), '回测于 12-21')
  assert.equal(backtestedOnText(undefined), '')
  assert.equal(wideHint(2816), '条件较宽，建议先收窄')
  assert.equal(wideHint(500), '')
  assert.equal(wideHint(undefined), '')
})

test('v7 W4 没点过的条件进页、改条件、刷新列表都不自动发起回测；发请求只有一处', async () => {
  const fs = await import('node:fs')
  const src = fs.readFileSync(new URL('./ConditionBacktest.tsx', import.meta.url), 'utf8')
  assert.ok(!/SETTLE_MS/.test(src), '不再有“条件停下来几秒后自动开始”')
  const calls = src.split('api.startScreenerBacktest(').length - 1
  assert.equal(calls, 1, '只有一处发起回测')
  const startFn = src.indexOf('const start = () => {')
  const call = src.indexOf('api.startScreenerBacktest(')
  const nextFn = src.indexOf('\n  const job = ', startFn)
  assert.ok(startFn > 0 && call > startFn && call < nextFn, '发起回测只在 start 之后的 submit 里')
  assert.match(src, /\}, \[key, disabledReason\]\)/, '进页 / 换条件的副作用不依赖 ready，列表刷新不会重新发起')
  assert.ok(!/useEffect\([^]*?startScreenerBacktest[^]*?\}, \[/.test(src.slice(0, startFn)), '副作用里没有发起回测')
  assert.match(src, /status === 404\) \{ remember\(k, null\); setView\(\{ k: 'idle' \}\)/, '接着查的任务没了时回到按钮，不卡在“正在查询”')
  assert.match(src, /回测这组条件（过去 3 年，通常不到半分钟）/)
})

test('v11 条件回测算完只记“算过”：回到同一组条件自动提交一次非强制回测，失败回到按钮；没点过、键变了的不自动跑', async () => {
  const fs = await import('node:fs')
  const src = fs.readFileSync(new URL('./ConditionBacktest.tsx', import.meta.url), 'utf8')
  assert.ok(!/remember\(k, \{[^}]*result:/.test(src), '跑完的结果不写进本地记录')
  assert.match(src, /remember\(k, j\.state === 'done' && j\.result \? \{ id: j\.id, done: true, at: Date\.now\(\) \} : null\)/, '算完只记键和“算过”，失败的不记')
  assert.match(src, /if \(entry\?\.done\) \{\s*setView\(\{ k: 'loading', text: '正在取上次的回测…' \}\)\s*setRevisit\(key\)/, '只有本地记着“算过”的键才自动提交；记录按键存，数据版本或日历变了键就变')
  assert.match(src, /\} else \{\s*setView\(\{ k: 'idle' \}\)/, '没点过的条件停在按钮')
  assert.match(src, /force: !auto && view\.k === 'job'/, '自动提交不强制重算')
  assert.match(src, /setView\(auto \? \{ k: 'idle' \} : \{ k: 'error'/, '自动提交失败回到按钮，不弹错误')
  assert.match(src, /if \(revisit === key && !disabledReason\) again\(\)/, '条件已经换掉时不提交')
})

test('v7 W4 快速翻页不泄漏订阅：推流里始终只有当前页的行情主题（最多 25 个），离开页面后全部退订', async () => {
  const { createStreamHub } = await import('../hooks/streamHubCore.ts')
  let now = 0, seq = 0
  const timers = new Map()
  const sources = []
  const env = {
    debounceMs: 80,
    setTimeout: (fn, ms) => { const id = ++seq; timers.set(id, { at: now + ms, fn }); return id },
    clearTimeout: (id) => { timers.delete(id) },
    isHidden: () => false,
    createEventSource: (url) => { const s = { url, closed: false, addEventListener() {}, close() { this.closed = true } }; sources.push(s); return s },
  }
  const advance = (ms) => {
    const until = now + ms
    for (;;) {
      const due = [...timers.entries()].filter(([, t]) => t.at <= until).sort((a, b) => a[1].at - b[1].at)[0]
      if (!due) break
      timers.delete(due[0]); now = due[1].at; due[1].fn()
    }
    now = until
  }
  const hub = createStreamHub(env)
  const offNews = hub.subscribe({ topics: 'news', handlers: { news: () => {} } }) // 全站常驻的资讯订阅
  const rows = Array.from({ length: 200 }, (_, i) => ({ kind: i % 7 ? 'stock' : 'fund', code: String(600000 + i) }))
  // 与 useQuoteFeed 同样的主题写法；每翻一页 = 上一页的副作用清理（退订）+ 新一页订阅（useLiveStream 的生命周期）。
  const topicsOf = (items) => items.map((it) => `quote:${it.kind}:${it.code}`)
  let off = () => {}
  let last = []
  for (const page of [0, 1, 2, 3, 4, 5, 6, 7]) {
    off()
    last = topicsOf(liveFeedItems(rows.slice(page * 25, page * 25 + 25), liveFeedCap(true)))
    off = hub.subscribe({ topics: last.join(','), handlers: { quote: () => {} } })
    advance(page % 2 ? 30 : 200) // 有的页在防抖窗口内就翻走了
  }
  advance(200)
  const quoteTopics = Object.keys(hub.debug().refs).filter((t) => t.startsWith('quote:'))
  assert.deepEqual(quoteTopics.sort(), [...last].sort(), '只剩最后一页的主题')
  assert.ok(quoteTopics.length <= 25)
  assert.equal(sources.filter((s) => !s.closed).length, 1, '始终一条连接')
  off()
  advance(200)
  assert.deepEqual(Object.keys(hub.debug().refs), ['news'], '离开选股页后行情主题全部退订，资讯订阅不受影响')
  offNews()
})

test('v7 W4 评审 1：推流断开（重连中、降级）时现价“停住”，并带这一页最新的行情时间；恢复后不再提示', async () => {
  const { liveFeedState, stalledText } = await import('./liveModel.ts')
  const times = ['2026-12-21 10:41:03', '2026-12-21 10:41:07', undefined, '2026-12-21 10:40:59']
  for (const status of ['reconnecting', 'offline']) {
    const s = liveFeedState(status, times)
    assert.deepEqual(s, { stalled: true, at: '10:41:07' }, status)
    assert.equal(stalledText(s), '推送中断，价格停在 10:41:07')
  }
  assert.deepEqual(liveFeedState('connected', times), { stalled: false, at: '' })
  assert.equal(stalledText(liveFeedState('connected', times)), '')
  assert.equal(liveFeedState('connecting', times).stalled, false, '进页第一次连接不算中断，格子写“取价中”')
  assert.equal(liveFeedState('idle', []).stalled, false)
  assert.equal(stalledText(liveFeedState('offline', [])), '推送中断，正在重连', '还没有任何快照时不编时间')
})

test('v7 W4 评审 2：方案或条件用到的默认隐藏列自动带出，排序列优先，最多 2 列', async () => {
  const { neededColumns, neededKey, plainKey, NEEDED_COLUMNS_MAX } = await import('./liveModel.ts')
  const { PRESETS } = await import('../screenerPresets.ts')
  const preset = (id) => ({ ...SCREENER_INIT_LIKE, ...PRESETS.find((p) => p.id === id).patch })
  assert.deepEqual(neededColumns(preset('dividend-low-vol')), ['divYieldTtm'], '高股息、走势稳 → 股息率')
  assert.deepEqual(neededColumns(preset('deep-pb')), ['pb'], '股价低于净资产 → PB')
  assert.deepEqual(neededColumns(preset('garp')), ['profitYoY', 'roe'], '赚钱多、增长快 → 排序列净利润同比，再 ROE（负债率超出上限）')
  assert.deepEqual(neededColumns(preset('big-value')), [], 'PE 已是默认列')
  assert.deepEqual(neededColumns(preset('ma200-up')), [])
  assert.deepEqual(neededColumns({ sort: 'mv', amtMin: '5000', industryPePctMax: '30' }), ['industryPePct', 'amount'])
  assert.deepEqual(neededColumns({ sort: 'ret60' }), ['ret60'], '按 60 日涨跌排序时带出这一列')
  assert.deepEqual(neededColumns({ sort: 'mv', roeMin: '  ' }), [], '空白条件不算')
  assert.equal(NEEDED_COLUMNS_MAX, 2)
  assert.equal(plainKey(neededKey('pb')), 'pb')
  assert.equal(plainKey('pb'), 'pb')
  assert.ok(!SCREENER_DEFAULT_HIDDEN.includes(neededKey('pb')), '带出的列不受默认隐藏影响')
})

const SCREENER_INIT_LIKE = { sort: 'mv', mvMin: '50', peMin: '', peMax: '', pbMin: '', pbMax: '', pePctMax: '', pbPctMax: '', industryPePctMax: '', roeMin: '', divYieldMin: '', profitYoYMin: '', debtRatioMax: '', amtMin: '' }

test('用了价格条件时写明价格是哪一刻的、其余是哪天的', () => {
  assert.equal(pricedBasisText('2026-12-22', '2026-12-23 14:32:05'), '价格、涨跌按 14:32 的价筛，其余按 12-22 收盘')
})

test('手机首列固定证券，当前排序指标紧随，切回宽表仍用原来的列顺序与隐藏偏好', () => {
  for (const [sort, key] of [['divYieldTtm', neededKey('divYieldTtm')], ['compositeScore', 'compositeScore'], ['pe', 'pe']]) {
    const columns = ['watch', 'code', 'close', key, 'actions'].map((k) => ({ key: k }))
    const hidden = new Set(['code', key, 'watch'])
    const mobile = narrowScreenerColumns(columns, sort)
    assert.deepEqual(displayColumns(mobile, hidden).map((c) => c.key), ['code', key, 'close', 'actions'])
    assert.deepEqual(displayColumns(columns, hidden).map((c) => c.key), ['close', 'actions'])
    assert.equal(columns[0].key, 'watch')
  }
})
