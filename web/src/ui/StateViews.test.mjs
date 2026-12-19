import '../test/registerTsx.mjs'
import test from 'node:test'
import assert from 'node:assert/strict'
import React from 'react'
import ReactDOMServer from 'react-dom/server'
import { readFileSync } from 'node:fs'

// .tsx 需在钩子注册后动态导入（见 src/test/registerTsx.mjs）。
const { EmptyState, ErrorState, InsufficientState, LoadingState, Spinner, SpinnerBlock, StaleState, StateActionButton } = await import('./StateViews.tsx')
const { Panel } = await import('./Panel.tsx')
const { KpiStrip } = await import('./KpiStrip.tsx')

const h = React.createElement
const html = (element) => ReactDOMServer.renderToStaticMarkup(element)
const count = (text, needle) => text.split(needle).length - 1

/** 在组件返回的元素树里找宿主元素（不展开子组件），用于断言事件回调。 */
function findAll(node, predicate, out = []) {
  if (Array.isArray(node)) {
    for (const child of node) findAll(child, predicate, out)
  } else if (node && typeof node === 'object' && 'props' in node) {
    if (predicate(node)) out.push(node)
    findAll(node.props.children, predicate, out)
  }
  return out
}

test('EmptyState explains the empty page and links to the next step', () => {
  const markup = html(h(EmptyState, { title: '尚未同步行情', hint: '先同步一次全市场日线。', action: { label: '去数据同步', href: '#/data' } }))
  assert.match(markup, /role="status"/)
  assert.match(markup, /尚未同步行情/)
  assert.match(markup, /先同步一次全市场日线。/)
  assert.match(markup, /<a class="btn btn-primary" href="#\/data">去数据同步<\/a>/)
})

test('EmptyState renders without hint or with action null, and supports a secondary ghost action', () => {
  const bare = html(h(EmptyState, { title: '暂无数据', action: null }))
  assert.equal(count(bare, '<a '), 0)
  assert.equal(count(bare, '<button'), 0)
  assert.equal(count(bare, '<p'), 0)
  const both = html(h(EmptyState, { title: '还没有组合', action: { label: '新建组合', onClick() {} }, secondary: { label: '看说明', href: '#/help' } }))
  assert.match(both, /<button type="button" class="btn btn-primary">新建组合<\/button>/)
  assert.match(both, /<a class="btn btn-ghost" href="#\/help">看说明<\/a>/)
})

test('state action links only allow in-app hash routes', () => {
  const markup = html(h(EmptyState, { title: 'x', action: { label: 'go', href: 'javascript:alert(1)' } }))
  assert.doesNotMatch(markup, /javascript:/)
  assert.match(markup, /href="#\/"/)
})

test('callback actions are wired to a real button and respect disabled', () => {
  const onClick = () => {}
  const button = StateActionButton({ action: { label: '新建组合', onClick, disabled: true } })
  assert.equal(button.type, 'button')
  assert.equal(button.props.onClick, onClick)
  assert.equal(button.props.disabled, true)
  assert.equal(button.props.type, 'button')
})

test('ErrorState shows the error summary and a retry button wired to onRetry', () => {
  const onRetry = () => {}
  const markup = html(h(ErrorState, { error: new Error('接口超时'), onRetry, title: '首页数据加载失败' }))
  assert.match(markup, /role="alert"/)
  assert.match(markup, /首页数据加载失败：/)
  assert.match(markup, /接口超时/)
  assert.match(markup, /重试<\/button>/)

  const buttons = findAll(ErrorState({ error: 'x', onRetry }), (el) => el.type === 'button')
  assert.equal(buttons.length, 1)
  assert.equal(buttons[0].props.onClick, onRetry)
})

test('ErrorState accepts strings and unknown values, and hides retry without onRetry', () => {
  const markup = html(h(ErrorState, { error: '网络不可用' }))
  assert.match(markup, /网络不可用/)
  assert.equal(count(markup, '<button'), 0)
  assert.match(html(h(ErrorState, { error: 404 })), /404/)
  assert.match(html(h(ErrorState, { error: 'boom', retryLabel: '再试一次', onRetry() {} })), /再试一次/)
})

test('LoadingState is an announced skeleton, or an inline spinner row', () => {
  const skeleton = html(h(LoadingState, { rows: 3, label: '正在加载择时信号…' }))
  assert.match(skeleton, /role="status"/)
  assert.match(skeleton, /aria-busy="true"/)
  assert.match(skeleton, /<span class="sr-only">正在加载择时信号…<\/span>/)
  assert.match(skeleton, /animate-pulse/)
  // 1 个标题条 + rows 个内容块。
  assert.equal(count(skeleton, 'rounded-xl border'), 3)
  assert.equal(count(skeleton, 'rounded-2xl border'), 1)

  const inline = html(h(LoadingState, { inline: true, label: '正在计算行业归因…' }))
  assert.match(inline, /正在计算行业归因…/)
  assert.match(inline, /animate-spin/)
  assert.doesNotMatch(inline, /animate-pulse/)
})

test('Spinner is decorative unless it carries a label', () => {
  const decorative = html(h(Spinner, {}))
  assert.match(decorative, /aria-hidden="true"/)
  assert.doesNotMatch(decorative, /role=/)
  assert.match(decorative, /h-6 w-6 animate-spin/)
  const labelled = html(h(Spinner, { size: 'sm', label: '加载中' }))
  assert.match(labelled, /role="status"/)
  assert.match(labelled, /aria-label="加载中"/)
  assert.match(labelled, /h-5 w-5/)
  assert.match(html(h(SpinnerBlock, { className: 'min-h-screen' })), /min-h-screen/)
})

test('Panel shows title, as-of badge and actions around its content', () => {
  const markup = html(h(Panel, { title: '行业归因', subtitle: '近 20 日', asOf: '2026-12-08', actions: h('button', { type: 'button' }, '刷新') }, h('p', null, '正文')))
  assert.match(markup, /<section class="panel overflow-hidden" aria-label="行业归因">/)
  assert.match(markup, /<strong>行业归因<\/strong>/)
  assert.match(markup, /近 20 日/)
  assert.match(markup, /数据截至 2026-12-08/)
  assert.match(markup, /刷新<\/button>/)
  assert.match(markup, /<p>正文<\/p>/)
  assert.doesNotMatch(html(h(Panel, { title: 't' }, 'x')), /数据截至/)
})

test('Panel state priority: error, then loading, then empty, then content', () => {
  const empty = { title: '暂无数据', action: { label: '去同步', href: '#/data' } }
  const errored = html(h(Panel, { title: 't', error: '失败了', loading: true, empty, onRetry() {} }, '正文'))
  assert.match(errored, /role="alert"/)
  assert.match(errored, /重试/)
  assert.doesNotMatch(errored, /正文|暂无数据/)

  const loading = html(h(Panel, { title: 't', loading: true, loadingLabel: '计算中…', empty }, '正文'))
  assert.match(loading, /计算中…/)
  assert.doesNotMatch(loading, /正文|暂无数据|role="alert"/)

  const blank = html(h(Panel, { title: 't', error: '', empty }, '正文'))
  assert.match(blank, /暂无数据/)
  assert.match(blank, /href="#\/data"/)
  assert.doesNotMatch(blank, /正文/)

  const ready = html(h(Panel, { title: 't', error: null, empty: false, bodyClassName: 'p-4' }, '正文'))
  assert.match(ready, /<div class="p-4">正文<\/div>/)
})

test('KpiStrip renders a definition list with tabular numbers and signed deltas', () => {
  const markup = html(h(KpiStrip, {
    'aria-label': '回测结论',
    items: [
      { label: '累计收益', value: '+12.3%', tone: 'up', sub: '年化 +4.1%' },
      { label: '最大回撤', value: '-8.0%', tone: 'down' },
      { label: '总资产', value: '1,000.00', delta: 0.0123 },
      { label: '浮动盈亏', value: '−$3.00', tone: 'us-down', delta: -0.05, deltaDigits: 1, sub: '' },
    ],
  }))
  assert.match(markup, /^<dl class="grid grid-cols-2 gap-3.5 xl:grid-cols-4" aria-label="回测结论">/)
  assert.equal(count(markup, '<dt'), 4)
  assert.equal(count(markup, 'class="min-w-0 panel p-4"'), 4)
  assert.equal(count(markup, 'tabular-nums'), 5, '4 个主数值 + 1 个补充行')
  assert.match(markup, /font-bold tracking-tight mono tabular-nums text-2xl up">\+12\.3%/)
  assert.match(markup, /tabular-nums text-2xl down">-8\.0%/)
  assert.match(markup, /年化 \+4\.1%/)
  assert.match(markup, /<span class="ml-1.5 text-xs font-medium up">\+1\.23%<\/span>/)
  assert.match(markup, /us-down">−\$3\.00<span class="ml-1.5 text-xs font-medium down">-5\.0%<\/span>/)
})

test('KpiStrip can sit inside an existing panel with custom columns and size', () => {
  const markup = html(h(KpiStrip, { card: false, size: 'sm', className: 'grid-cols-2 sm:grid-cols-4', items: [{ label: '近 1 月', value: '—', delta: null }] }))
  assert.match(markup, /grid-cols-2 sm:grid-cols-4/)
  assert.doesNotMatch(markup, /panel/)
  assert.match(markup, /tabular-nums text-lg"/)
  assert.doesNotMatch(markup, /ml-1.5/)
})

test('ErrorState shows a plain-language reason and folds the raw error into technical details', () => {
  const markup = html(h(ErrorState, { error: new Error('tdx: context deadline exceeded'), title: '盘中异动加载失败', onRetry() {} }))
  assert.match(markup, /data-state="error"/)
  assert.match(markup, /盘中异动加载失败：<\/strong>数据源响应超时/)
  assert.match(markup, /<details[^>]*><summary[^>]*>技术细节<\/summary><code[^>]*>tdx: context deadline exceeded<\/code><\/details>/)
  // 原始串只在折叠区出现一次，不出现在摘要里。
  assert.equal(count(markup, 'context deadline exceeded'), 1)
  // 业务文案没有技术细节可折叠。
  assert.doesNotMatch(html(h(ErrorState, { error: '方案名称须为 1–32 个字符' })), /<details/)
})

test('InsufficientState says what is missing, the impact, the fix, the ETA and offers a one-click action', () => {
  const markup = html(h(InsufficientState, {
    missing: '需要至少 300 只股票 × 24 个月的日线，当前 4 只 × 0 个月',
    impact: '看不到各因子的有效性结论',
    remedy: '回填全市场个股日线（后台运行，可随时离开本页）',
    eta: '约 4–6 小时',
    action: { label: '开始回填全市场日线', onClick() {} },
    secondary: { label: '查看同步进度', href: '#/data' },
  }))
  assert.match(markup, /role="status"/)
  assert.match(markup, /data-state="insufficient"/)
  assert.match(markup, /数据不足，暂时给不出结论/)
  for (const label of ['缺什么', '影响', '怎么补', '预计']) assert.match(markup, new RegExp(`<dt[^>]*>${label}</dt>`))
  assert.match(markup, /当前 4 只 × 0 个月/)
  assert.match(markup, /<button type="button" class="btn btn-primary">开始回填全市场日线<\/button>/)
  assert.match(markup, /<a class="btn btn-ghost" href="#\/data">查看同步进度<\/a>/)
  // 不用 0 或“—”冒充数据。
  assert.doesNotMatch(markup, />—</)
})

test('InsufficientState omits unknown fields and actions', () => {
  const markup = html(h(InsufficientState, { title: '广度样本不足', missing: '只有 6 只股票有日线', compact: true }))
  assert.match(markup, /广度样本不足/)
  assert.equal(count(markup, '<dt'), 1)
  assert.equal(count(markup, '<button'), 0)
  assert.equal(count(markup, '<a '), 0)
})

test('StaleState shows the data time and reason without blocking the content', () => {
  const markup = html(h(StaleState, { asOf: '2026-12-09', reason: '中证官网未响应，显示上一次成功的数据', action: { label: '去修复', href: '#/data' } }, h('p', null, '正文')))
  assert.match(markup, /data-state="stale"/)
  assert.match(markup, /数据截至 <span class="mono">2026-12-09<\/span>/)
  assert.match(markup, /中证官网未响应/)
  assert.match(markup, /<a class="btn btn-ghost" href="#\/data">去修复<\/a>/)
  assert.match(markup, /<p>正文<\/p>$/)
})

test('Panel shows insufficient before empty, and keeps the body visible under a stale notice', () => {
  const insufficient = { missing: '全市场日线只有 6 只' }
  const blocked = html(h(Panel, { title: 't', insufficient, empty: { title: '暂无数据' } }, '正文'))
  assert.match(blocked, /data-state="insufficient"/)
  assert.doesNotMatch(blocked, /正文|暂无数据/)
  const stale = html(h(Panel, { title: 't', stale: { asOf: '2026-12-09' }, bodyClassName: 'p-4' }, '正文'))
  assert.match(stale, /data-state="stale"/)
  assert.match(stale, /<div class="p-4">正文<\/div>/)
  const ready = html(h(Panel, { title: 't', insufficient: false, stale: null }, '正文'))
  assert.doesNotMatch(ready, /data-state/)
})

// V12（Panel v3，方案 12.3）：面板头下可选一行结论，只在有正文（正常或过期）时显示；评审标记透传到根元素。
test('Panel renders a conclusion row only with content, and passes data-ux-block through', () => {
  const ready = html(h(Panel, { title: '仓位', conclusion: h('b', null, '建议 80%'), 'data-ux-block': 'position' }, '正文'))
  assert.match(ready, /<section class="panel overflow-hidden" aria-label="仓位" data-ux-block="position">/)
  assert.match(ready, /<p class="panel-concl"[^>]*><b>建议 80%<\/b><\/p>正文/)
  const stale = html(h(Panel, { title: 't', conclusion: '结论', stale: { asOf: '2026-12-09' } }, '正文'))
  assert.match(stale, /panel-concl/)
  for (const state of [{ loading: true }, { error: '失败了' }, { empty: { title: '暂无数据' } }, { insufficient: { missing: '缺日线' } }]) {
    assert.doesNotMatch(html(h(Panel, { title: 't', conclusion: '一行结论', ...state }, '正文')), /panel-concl|一行结论/)
  }
})

// ---- v5（方案 4.4–4.6）----

test('v5 Panel: meta replaces subtitle (kept as an alias); over-long meta is counted per “字”', async () => {
  const { metaLength, metaWarning, nodeText, PANEL_META_MAX } = await import('./stateViewsModel.ts')
  const withMeta = html(h(Panel, { title: '我的', meta: '自选 9 · 持仓 5' }, 'x'))
  assert.match(withMeta, /<span class="muted text-xs" data-panel-meta="">自选 9 · 持仓 5<\/span>/)
  const alias = html(h(Panel, { title: '我的', subtitle: '近 20 日' }, 'x'))
  assert.match(alias, /data-panel-meta="">近 20 日</)
  const both = html(h(Panel, { title: '我的', meta: '新', subtitle: '旧' }, 'x'))
  assert.match(both, /data-panel-meta="">新</)
  assert.equal(PANEL_META_MAX, 12)
  assert.equal(metaLength('自选 9 · 持仓 5 · 12-18 收盘'), 9)
  assert.equal(metaLength('PE(TTM) 近 5 年'), 5)
  assert.equal(metaWarning('自选 9 · 持仓 5 · 12-18 收盘'), '')
  const long = '按申万一级行业汇总的近二十个交易日涨跌幅与成交额'
  assert.match(metaWarning(long, '行业'), /^\[Panel\] “行业”的副标题有 \d+ 个字（上限 12）/)
  assert.equal(nodeText(h('span', null, '近 ', h('b', null, '20'), ' 日')), '近 20 日')
  assert.equal(metaWarning(h('span', null, long)).length > 0, true, 'element children are counted too')
})

test('v5 Panel warns in the console only in development builds', () => {
  const src = readFileSync(new URL('./Panel.tsx', import.meta.url), 'utf8')
  assert.match(src, /import\.meta\.env\?\.DEV \|\| readStorage\(UI_WARNINGS_KEY\) === '1'/)
  assert.match(src, /console\.warn\(warning\)/)
  assert.match(src, /warnedMeta\.has\(warning\)/, 'each over-long meta warns once')
})

test('v5 EmptyState carries data-empty and keeps the hint to two lines', () => {
  const markup = html(h(EmptyState, { title: '还没有自选', hint: '一句话', action: null }))
  assert.match(markup, /role="status" data-empty=""/)
  assert.match(markup, /<p class="m-0 line-clamp-2 max-w-xl" title="一句话">一句话<\/p>/)
})

test('v5 MissingBlock: one line of reason + one action instead of a grid of “—”; MissingValue explains a single gap', async () => {
  const { MissingBlock, MissingValue } = await import('./StateViews.tsx')
  const block = html(h(MissingBlock, { reason: '东财超时，12-16 后未更新', action: { label: '去修复', href: '#/system/data' } }))
  assert.match(block, /class="mt-missing" role="status" data-missing=""/)
  assert.match(block, /东财超时，12-16 后未更新/)
  assert.match(block, /<a class="btn btn-ghost" href="#\/system\/data">去修复<\/a>/)
  assert.equal(count(block, '—'), 0)
  assert.doesNotMatch(html(h(MissingBlock, { reason: 'x', action: null })), /<a |<button/)
  const cell = html(h(MissingValue, { reason: '停牌' }))
  assert.match(cell, /<span aria-hidden="true">—<\/span>/)
  assert.match(cell, /role="tooltip"[^>]*hidden="">停牌<\/span>/)
  assert.match(html(h(MissingValue, {})), /hidden="">暂无数据</)
})

test('v5 EmptyQuickStart only renders caller-provided candidates', async () => {
  const { EmptyQuickStart } = await import('./EmptyQuickStart.tsx')
  assert.equal(html(h(EmptyQuickStart, { items: [] })), '')
  const items = Array.from({ length: 10 }, (_, i) => ({ key: `S${i}`, label: `S${i}`, onClick() {} }))
  const markup = html(h(EmptyQuickStart, { items, label: '成交额前 8' }))
  assert.match(markup, /data-quickstart="" data-empty=""/)
  assert.match(markup, /成交额前 8/)
  assert.equal(count(markup, 'class="mt-chip"'), 8)
  assert.match(html(h(EmptyQuickStart, { items: [{ key: 'q', label: 'QQQ', href: '#/us?code=QQQ' }] })), /<a class="mt-chip" href="#\/us\?code=QQQ">/)
  assert.match(html(h(EmptyQuickStart, { items: [{ key: 'q', label: 'x', href: 'javascript:alert(1)' }] })), /href="#\/"/)
})
