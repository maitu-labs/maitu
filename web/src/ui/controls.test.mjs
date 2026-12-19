import '../test/registerTsx.mjs'
import test from 'node:test'
import assert from 'node:assert/strict'
import React from 'react'
import ReactDOMServer from 'react-dom/server'

// .tsx 需在钩子注册后动态导入（见 src/test/registerTsx.mjs）。
const { Switch } = await import('./Switch.tsx')
const { Segmented } = await import('./Segmented.tsx')
const { SettingRow, SwitchRow } = await import('./SettingRow.tsx')
const { SettingGroup } = await import('./SettingGroup.tsx')
const { FilePicker } = await import('./FilePicker.tsx')
const { HelpCard, HelpTip } = await import('./HelpTip.tsx')
const { PageHelpContent, ShortcutList } = await import('./PageHelp.tsx')
const { Panel } = await import('./Panel.tsx')
const { HELP, PAGE_HELP, GLOBAL_SHORTCUTS, helpFor } = await import('../help/registry.ts')

const h = React.createElement
const html = (element) => ReactDOMServer.renderToStaticMarkup(element)
const count = (text, needle) => text.split(needle).length - 1
const esc = (text) => text.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")

test('Switch is a native button with role=switch and toggles to the opposite value', () => {
  const on = html(h(Switch, { checked: true, onChange() {}, 'aria-label': '资讯自动打标' }))
  assert.match(on, /<button type="button" role="switch" aria-checked="true"[^>]*class="mt-switch"/)
  assert.match(on, /aria-label="资讯自动打标"/)
  const small = html(h(Switch, { checked: false, onChange() {}, size: 'sm', disabled: true, busy: true }))
  assert.match(small, /aria-checked="false"/)
  assert.match(small, /aria-busy="true"/)
  assert.match(small, /disabled=""/)
  assert.match(small, /class="mt-switch sm"/)
  // 直接调用组件拿到 <button> 元素，触发 onClick：开 → 关，忙时不响应。
  const calls = []
  Switch({ checked: true, onChange: (v) => calls.push(v) }).props.onClick()
  Switch({ checked: false, onChange: (v) => calls.push(v) }).props.onClick()
  Switch({ checked: false, busy: true, onChange: (v) => calls.push(v) }).props.onClick()
  assert.deepEqual(calls, [false, true])
})

test('Segmented renders a radiogroup with one tab stop on the selected option', () => {
  const markup = html(h(Segmented, {
    'aria-label': '每分钟弹窗上限',
    value: 'b',
    onChange() {},
    options: [{ value: 'a', label: '1 条' }, { value: 'b', label: '3 条' }, { value: 'c', label: '5 条', disabled: true }],
  }))
  assert.match(markup, /role="radiogroup"[^>]*aria-label="每分钟弹窗上限"/)
  assert.equal(count(markup, 'role="radio"'), 3)
  assert.equal(count(markup, 'aria-checked="true"'), 1)
  assert.equal(count(markup, 'tabindex="0"'), 1)
  assert.match(markup, /aria-checked="true" tabindex="0"[^>]*>3 条</)
  assert.match(markup, /tabindex="-1" disabled=""[^>]*>5 条</)
})

test('SettingRow puts title, description and control on one row; SwitchRow wires the labels', () => {
  const row = html(h(SettingRow, { title: '历史回填起点', description: '从哪一天开始补日线。', badge: '需重启', control: h('input', { id: 'bf' }), htmlFor: 'bf', settingKey: 'backfillStart' }))
  assert.match(row, /class="setting-row" data-setting-key="backfillStart"/)
  assert.match(row, /<label for="bf">历史回填起点<\/label><span class="setting-row-badge">需重启<\/span>/)
  assert.match(row, /<p class="setting-row-desc">从哪一天开始补日线。<\/p>/)
  assert.match(row, /<div class="setting-row-control"><input id="bf"\/><\/div>/)

  const sw = html(h(SwitchRow, { title: '资讯自动打标', description: '用 AI 给资讯打分类与重要度。', checked: true, onChange() {}, settingKey: 'news.llmTags' }))
  const titleId = sw.match(/class="setting-row-title" id="([^"]+)"/)[1]
  const descId = sw.match(/class="setting-row-desc" id="([^"]+)"/)[1]
  assert.match(sw, new RegExp(`role="switch" aria-checked="true" class="mt-switch" aria-labelledby="${esc(titleId)}" aria-describedby="${esc(descId)}"`))
  assert.equal(count(sw, 'data-setting-key="news.llmTags"'), 2, 'row and switch are both findable by setting key')
})

test('SettingGroup has at most one save button and explains explicit saving', () => {
  const instant = html(h(SettingGroup, { title: '通知', description: '改了立即生效。' }, h(SettingRow, { title: 'x' })))
  assert.equal(count(instant, '<button'), 0)
  assert.match(instant, /data-ux-group="instant"/)
  const explicit = html(h(SettingGroup, { title: '网络', save: { onSave() {}, reason: '改了监听地址需要重启，保存前请核对。', disabled: true } }, h(SettingRow, { title: 'x' })))
  assert.equal(count(explicit, '<button'), 1)
  assert.match(explicit, /<p>改了监听地址需要重启，保存前请核对。<\/p><button type="button" class="btn btn-primary" disabled="">保存<\/button>/)
  assert.match(explicit, /data-ux-group="explicit-save"/)
  const busy = html(h(SettingGroup, { title: '网络', save: { onSave() {}, reason: 'r', busy: true } }, null))
  assert.match(busy, /aria-busy="true">正在保存…<\/button>/)
  const danger = html(h(SettingGroup, { title: '危险操作', danger: true }, null))
  assert.match(danger, /class="setting-group danger"/)
  const heading = danger.match(/<h3 id="([^"]+)">/)[1]
  assert.match(danger, new RegExp(`aria-labelledby="${esc(heading)}"`))
})

test('FilePicker shows a Chinese button and file name instead of the native file box', () => {
  const empty = html(h(FilePicker, { onFiles() {}, accept: '.json' }))
  assert.match(empty, /<input[^>]*type="file"[^>]*class="sr-only"[^>]*tabindex="-1"[^>]*accept="\.json"[^>]*aria-hidden="true"/)
  assert.match(empty, /选择文件<\/button>/)
  assert.match(empty, /role="status">未选择文件<\/span>/)
  assert.doesNotMatch(empty, /Choose File|No file chosen/)
  const chosen = html(h(FilePicker, { onFiles() {}, files: [{ name: 'workspace.json', size: 4096 }], label: '选择工作区文件' }))
  assert.match(chosen, /选择工作区文件<\/button>/)
  assert.match(chosen, />workspace\.json（4\.0 KB）<\/span>/)
})

test('HelpCard answers what / how it helps / source / track record / terms, with an in-app link', () => {
  const markup = html(h(HelpCard, { entry: helpFor('position'), headingId: 'h1' }))
  assert.match(markup, /<h4 id="h1">仓位建议<\/h4>/)
  for (const label of ['这块是什么', '怎么帮你买卖', '数据从哪来、多久更新', '战绩在哪看', '相关术语']) assert.match(markup, new RegExp(label))
  assert.match(markup, /帮你少亏钱/)
  assert.match(markup, /<a href="#\/strategy\/signals">去看 →<\/a>/)
  assert.match(markup, /<b>股债利差<\/b>：/)
  assert.doesNotMatch(html(h(HelpCard, { entry: helpFor('search') })), /相关术语/)
})

test('HelpTip renders a closed, labelled ⓘ button (content loads on first open)', () => {
  const markup = html(h(HelpTip, { helpKey: 'position', label: '仓位建议' }))
  assert.match(markup, /<button type="button" class="help-tip-btn" data-help-key="position" aria-label="仓位建议：这块是做什么的" aria-expanded="false" aria-haspopup="dialog"/)
  assert.doesNotMatch(markup, /role="dialog"/)
})

test('Panel shows ⓘ only when helpKey is passed', () => {
  const plain = html(h(Panel, { title: '仓位', 'data-ux-block': 'position' }, '正文'))
  assert.doesNotMatch(plain, /help-tip-btn|data-help-key/)
  const helped = html(h(Panel, { title: '仓位建议', 'data-ux-block': 'position', helpKey: 'position' }, '正文'))
  assert.match(helped, /<section[^>]*data-ux-block="position" data-help-key="position">/)
  assert.match(helped, /<strong>仓位建议<\/strong><button type="button" class="help-tip-btn" data-help-key="position" aria-label="仓位建议：这块是做什么的"/)
})

test('page help lists steps, block cards and page shortcuts; shortcut list renders keys', () => {
  const page = PAGE_HELP.news
  const blocks = page.blocks.map((key) => ({ key, entry: HELP[key] }))
  const markup = html(h(PageHelpContent, { page, blocks }))
  assert.equal(count(markup, '<li>'), page.steps.length + blocks.reduce((n, b) => n + (b.entry.terms?.length ?? 0), 0) + page.shortcuts.length)
  assert.equal(count(markup, 'class="help-card"'), blocks.length)
  assert.match(markup, /这一页的快捷键/)
  assert.match(markup, /<kbd class="kbd">J<\/kbd>/)
  const keys = html(h(ShortcutList, { items: GLOBAL_SHORTCUTS }))
  assert.match(keys, /<kbd class="kbd">Ctrl<\/kbd><kbd class="kbd">K<\/kbd>/)
  assert.match(keys, /<kbd class="kbd">\?<\/kbd>/)
})

test('the controls gallery (P7 usage sample) renders every component without a native file box', async () => {
  const { ControlsGallery } = await import('./ControlsGallery.tsx')
  const markup = html(h(ControlsGallery))
  for (const needle of ['role="switch"', 'role="radiogroup"', 'class="setting-group danger"', 'type="file"', 'class="help-card"', 'class="shortcut-list"', 'data-help-key="position"']) {
    assert.ok(markup.includes(needle), `gallery is missing ${needle}`)
  }
  // 每个设置分组至多一个保存按钮（体验评审自动检查口径）。
  for (const group of markup.split('<section class="setting-group').slice(1)) {
    assert.ok(count(group.split('</section>')[0], '>保存</button>') <= 1)
  }
})

test('settings time and date inputs do not use the browser-locale native pickers', async () => {
  const { readFileSync } = await import('node:fs')
  for (const file of ['../settings/DataSyncGroup.tsx', '../pages/news/NotifySettings.tsx']) {
    const src = readFileSync(new URL(file, import.meta.url), 'utf8')
    assert.doesNotMatch(src, /type="(time|date)"/, file)
  }
  const { TimeField, DateField } = await import('./TimeDateField.tsx')
  const markup = html(h('div', null,
    h(TimeField, { id: 'sync-start', value: '17:30', onCommit() {} }),
    h(DateField, { id: 'backfill-start', value: '2005-01-01', onCommit() {} })))
  assert.match(markup, /id="sync-start"[^>]*value="17:30"|value="17:30"[^>]*id="sync-start"/)
  assert.match(markup, /placeholder="HH:MM"/)
  assert.match(markup, /placeholder="YYYY-MM-DD"/)
  assert.doesNotMatch(markup, /type="(time|date)"/)
})

test('v5: the gallery shows every new shared component (screenshot source for W1)', async () => {
  const { ControlsGallery } = await import('./ControlsGallery.tsx')
  const markup = html(h(ControlsGallery))
  const needles = {
    PageHeader: 'class="mt-page-header"',
    DataBanner: 'data-ux-block="data-banner"',
    EvidenceText: 'data-evidence="F1"',
    TermSource: 'class="mt-tip-value mono">1.71 万亿元',
    MissingValue: 'mt-missing-value',
    FlashCell: 'class="mt-flash mono px-1"',
    SecNamePrefix: 'data-ux-block="sec-prefix"',
    SecNameStack: 'sec-stack',
    TrackCompact: 'data-compact=""',
    MissingBlock: 'data-missing=""',
    EmptyState: 'data-empty=""',
    EmptyQuickStart: 'data-quickstart=""',
    PanelMeta: 'data-panel-meta=""',
    TerminalLayout: 'data-ux-block="terminal"',
    TerminalBottom: 'data-ux-block="terminal-bottom"',
    MarketList: 'data-ux-block="market-list"',
    MarketFlag: 'data-flag=""',
  }
  for (const [name, needle] of Object.entries(needles)) assert.ok(markup.includes(needle), `gallery is missing ${name} (${needle})`)
  assert.doesNotMatch(markup, />F\d+</, 'no visible F chips in the evidence sample')
})
