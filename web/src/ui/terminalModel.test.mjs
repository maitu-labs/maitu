import '../test/registerTsx.mjs'
import test from 'node:test'
import assert from 'node:assert/strict'
import React from 'react'
import ReactDOMServer from 'react-dom/server'
import { readFileSync } from 'node:fs'
import {
  BOTTOM_DEFAULT, BOTTOM_EXPANDED, BOTTOM_MAX, BOTTOM_MIN, LEFT_WIDTH, RIGHT_WIDTH, bottomKeyHeight, bottomMax, bottomStorageKey, changeDirection,
  clampBottom, dragBottom, flashDirection, isBottomExpanded, listKeyIndex, moveId, parseStoredBottom, parseStoredCollapsed, pctText, reorderTarget, toggleBottom,
} from './terminalModel.ts'

const { TerminalLayout } = await import('./TerminalLayout.tsx')
const { MarketList } = await import('./MarketList.tsx')
const { FlashCell } = await import('./FlashCell.tsx')
const h = React.createElement
const html = (el) => ReactDOMServer.renderToStaticMarkup(el)

test('三栏宽度与下方面板两档：左 240、右 268；216 ↔ 440', () => {
  assert.equal(LEFT_WIDTH, 240)
  assert.equal(RIGHT_WIDTH, 268)
  assert.equal(BOTTOM_DEFAULT, 216)
  assert.equal(BOTTOM_EXPANDED, 440)
  assert.equal(toggleBottom(216), 440)
  assert.equal(toggleBottom(440), 216)
  assert.equal(toggleBottom(350), 216, '比中点（328）高就算展开，切回 216')
  assert.equal(toggleBottom(300), 440, '比中点低算收起，切到 440')
  assert.equal(toggleBottom(200), 440)
  assert.equal(toggleBottom(216, 380), 380, '容器不够高时展开到能放下的最高')
  // 矮容器（上限 300 < 中点 328）里也能来回切，不会卡在“展开”上。
  assert.equal(toggleBottom(216, 300), 300)
  assert.equal(toggleBottom(300, 300), 216)
  assert.equal(isBottomExpanded(300, 300), true)
  assert.equal(isBottomExpanded(216, 300), false)
  assert.equal(isBottomExpanded(200, 200), false, '放不下 216 以上时没有展开档')
  assert.equal(bottomKeyHeight('Enter', false, 300, 300), 216)
  assert.equal(isBottomExpanded(BOTTOM_DEFAULT), false)
  assert.equal(isBottomExpanded(BOTTOM_EXPANDED), true)
})

test('高度夹取、存储解析与容器上限', () => {
  assert.equal(clampBottom(50), BOTTOM_MIN)
  assert.equal(clampBottom(9999), BOTTOM_MAX)
  assert.equal(clampBottom(NaN), BOTTOM_DEFAULT)
  assert.equal(parseStoredBottom(null), 216)
  assert.equal(parseStoredBottom(''), 216)
  assert.equal(parseStoredBottom('abc'), 216)
  assert.equal(parseStoredBottom('440'), 440)
  assert.equal(parseStoredBottom('5000'), BOTTOM_MAX)
  assert.equal(bottomMax(0), BOTTOM_MAX)
  assert.equal(bottomMax(500), 340, '中间主图至少留 160')
  assert.equal(bottomMax(812, 520), 292, '看盘页主区（报价头 + 周期栏 + K 线）至少留 520，K 线不被压成一条')
  assert.equal(bottomMax(1000, 520), 480)
  assert.equal(bottomMax(500, 100), 340, 'mainMin 不低于 MAIN_MIN')
  assert.equal(bottomMax(200), BOTTOM_MIN)
  assert.equal(bottomStorageKey('watch'), 'mt-terminal-bottom:watch')
  assert.equal(parseStoredCollapsed('1'), true)
  assert.equal(parseStoredCollapsed(null), false)
})

test('拖动：手柄往上拖变高，往下拖变矮，超出范围夹住', () => {
  assert.equal(dragBottom(216, 500, 400), 316)
  assert.equal(dragBottom(216, 500, 600), 120)
  assert.equal(dragBottom(216, 500, 0, 380), 380)
})

test('分隔条键盘：↑↓ 8px、Shift 40px、PageUp/PageDown、Home/End、Enter 切换，其他键不处理', () => {
  assert.equal(bottomKeyHeight('ArrowUp', false, 216), 224)
  assert.equal(bottomKeyHeight('ArrowDown', false, 216), 208)
  assert.equal(bottomKeyHeight('ArrowUp', true, 216), 256)
  assert.equal(bottomKeyHeight('PageDown', false, 216), 176)
  assert.equal(bottomKeyHeight('Home', false, 300), BOTTOM_MIN)
  assert.equal(bottomKeyHeight('End', false, 300, 500), 500)
  assert.equal(bottomKeyHeight('Enter', false, 216), 440)
  assert.equal(bottomKeyHeight('Enter', false, 440), 216)
  assert.equal(bottomKeyHeight('a', false, 216), null)
})

test('列表键盘导航与排序', () => {
  assert.equal(listKeyIndex('ArrowDown', 0, 3), 1)
  assert.equal(listKeyIndex('ArrowDown', 2, 3), 2, '到底不循环')
  assert.equal(listKeyIndex('ArrowUp', 0, 3), 0)
  assert.equal(listKeyIndex('ArrowDown', -1, 3), 0)
  assert.equal(listKeyIndex('ArrowUp', -1, 3), 2)
  assert.equal(listKeyIndex('End', 0, 3), 2)
  assert.equal(listKeyIndex('Home', 2, 3), 0)
  assert.equal(listKeyIndex('x', 0, 3), null)
  assert.equal(listKeyIndex('ArrowDown', 0, 0), null)
  assert.deepEqual(moveId(['a', 'b', 'c', 'd'], 'a', 'c'), ['b', 'c', 'a', 'd'])
  assert.deepEqual(moveId(['a', 'b', 'c', 'd'], 'd', 'b'), ['a', 'd', 'b', 'c'])
  assert.deepEqual(moveId(['a', 'b'], 'x', 'b'), ['a', 'b'])
  assert.equal(reorderTarget('ArrowUp', ['a', 'b', 'c'], 'b'), 'a')
  assert.equal(reorderTarget('ArrowDown', ['a', 'b', 'c'], 'c'), null)
  assert.equal(reorderTarget('Enter', ['a', 'b'], 'a'), null)
})

test('涨跌文字、方向与跳价闪烁方向', () => {
  assert.equal(pctText(3.2219), '+3.22%')
  assert.equal(pctText(-0.19), '−0.19%')
  assert.equal(pctText(0.001), '0.00%')
  assert.equal(pctText(null), '')
  assert.equal(changeDirection(1), 'up')
  assert.equal(changeDirection(-1), 'down')
  assert.equal(changeDirection(0), 'flat')
  assert.equal(changeDirection(undefined), 'flat')
  assert.equal(flashDirection(10, 10.5), 'up')
  assert.equal(flashDirection(10, 9), 'down')
  assert.equal(flashDirection(10, 10), null)
  assert.equal(flashDirection(undefined, 10), null, '第一次出现不闪')
  assert.equal(flashDirection(10, null), null)
})

test('TerminalLayout renders four slots, a keyboard-operable splitter and the 216/440 toggle', () => {
  const markup = html(h(TerminalLayout, { storageKey: 'watch', left: h('p', null, 'L'), main: h('p', null, 'M'), right: h('p', null, 'R'), bottom: h('p', null, 'B'), bottomBar: h('nav', null, 'tabs') }))
  assert.match(markup, /<div class="term" style="--term-left:240px;--term-right:268px;--term-bottom:216px" data-terminal="watch" data-ux-block="terminal">/)
  assert.match(markup, /<aside class="term-left" aria-label="标的列表"><p>L<\/p><\/aside>/)
  assert.match(markup, /<div class="term-main"><p>M<\/p><\/div>/)
  // 体验评审约定：下方面板 data-ux-block="terminal-bottom"，拖拽手柄是面板里的 role=separator。
  assert.match(markup, /<section class="term-bottom" aria-label="资料" data-ux-block="terminal-bottom"><div class="term-split" role="separator" aria-orientation="horizontal" aria-label="调整资料面板高度" aria-valuemin="120" aria-valuemax="640" aria-valuenow="216" tabindex="0"/)
  assert.match(markup, /<div class="term-bottom-bar"><nav>tabs<\/nav><\/div><button type="button" class="term-icon-btn" aria-pressed="false"/)
  assert.match(markup, /展开面板/)
  assert.match(markup, /<div class="term-bottom-body"><p>B<\/p><\/div>/)
  assert.match(markup, /<aside class="term-right" aria-label="盘口与实况">/)
  assert.match(markup, /收起右栏/)
  const bare = html(h(TerminalLayout, { main: 'M' }))
  assert.match(bare, /class="term no-left no-right"/)
  assert.doesNotMatch(bare, /role="separator"|class="term-bottom"|class="term-right"/)
})

test('terminal.css is pulled in by styles.css (not imported by components) and folds the right rail at ≤1366px', () => {
  const styles = readFileSync(new URL('../styles.css', import.meta.url), 'utf8')
  assert.match(styles, /^@import "tailwindcss";\n[\s\S]*?@import "\.\/ui\/terminal\.css";/)
  for (const file of ['./TerminalLayout.tsx', './MarketList.tsx', './FlashCell.tsx']) {
    assert.doesNotMatch(readFileSync(new URL(file, import.meta.url), 'utf8'), /import '.*\.css'/, file)
  }
  const css = readFileSync(new URL('./terminal.css', import.meta.url), 'utf8')
  assert.match(css, /@media \(max-width: 1366px\)/)
  assert.match(css, /\.term-bottom \{[^}]*height: var\(--term-bottom\)/)
  assert.match(css, /\.mlist-row \{[^}]*min-height: var\(--density-list-row\)/)
  assert.match(css, /@keyframes mt-flash-up \{ from \{ background-color: var\(--up-soft\)/)
})

const rows = [
  { id: '600519', code: '600519', name: 'XD贵州茅台', price: '1516.44', change: 2.02, flag: { reason: '放量 2.4 倍 · 有公告' } },
  { id: '601398', code: '601398', name: '工商银行', price: '8.73', change: -0.46, starred: true },
  { id: 'BTC/USDT', code: 'BTC/USDT', name: '', price: '98,000', change: null, changeText: '—' },
]

test('MarketList: two-line rows with name + code, coloured change, ● flag with a reason, ★ and drag handle', () => {
  const markup = html(h(MarketList, {
    rows, activeId: '600519', onSelect() {}, onStar() {}, onReorder() {},
    tabs: [{ key: 'watch', label: '自选', count: 3 }, { key: 'hold', label: '持仓' }], tab: 'watch',
    search: { value: '', onChange() {}, placeholder: '筛选自选或输入代码添加' }, footer: '自选等权 +0.61%', 'aria-label': '自选',
  }))
  assert.match(markup, /role="search"/)
  assert.match(markup, /placeholder="筛选自选或输入代码添加"/)
  assert.match(markup, /role="tablist" aria-label="自选分类"/)
  assert.match(markup, /role="tab" aria-selected="true" tabindex="0" data-tab="watch">自选<span class="mlist-count">3<\/span>/)
  assert.match(markup, /<div class="mlist" data-ux-block="market-list">/)
  assert.match(markup, /<li data-sec="a:600519" class="mlist-item is-active" draggable="true">/)
  assert.match(markup, /data-row-id="600519" aria-current="true" tabindex="0"/)
  assert.match(markup, /<span class="mlist-name"><span class="sec-prefix" data-ux-block="sec-prefix">XD<\/span>贵州茅台<\/span><span class="mlist-price mono">1516.44<\/span>/)
  assert.match(markup, /<span class="mlist-code mono">600519<\/span><span class="mlist-change mono up">\+2\.02%<\/span>/)
  assert.match(markup, /<span class="mlist-change mono down">−0\.46%<\/span>/)
  assert.match(markup, /class="[^"]*mlist-flag[^"]*" data-flag=""><span aria-hidden="true">●<\/span><span class="sr-only">有情况<\/span><span role="tooltip" id="[^"]+" hidden="">放量 2\.4 倍 · 有公告<\/span>/)
  assert.match(markup, /aria-pressed="true" aria-label="取消收藏 工商银行"/)
  assert.match(markup, /<span class="mlist-name"><span class="mono">BTC\/USDT<\/span><\/span>/, 'no name: the pair is the title line')
  assert.match(markup, /<div class="mlist-footer">自选等权 \+0\.61%<\/div>/)
})

test('MarketList: us palette, no ★ / drag without callbacks, empty slot', () => {
  const us = html(h(MarketList, { rows: rows.slice(0, 2), onSelect() {}, palette: 'us', market: 'us' }))
  assert.match(us, /<li data-sec="us:600519"/)
  assert.match(html(h(MarketList, { rows: rows.slice(2), onSelect() {}, market: 'crypto' })), /<li data-sec="crypto:BTCUSDT"/)
  assert.match(us, /mlist-change mono us-up/)
  assert.match(us, /mlist-change mono us-down/)
  assert.doesNotMatch(us, /mlist-star|draggable="true"|mlist-grip/)
  assert.match(us, /data-row-id="600519"[^>]*tabindex="0"/, 'without a selection the first row is the tab stop')
  const empty = html(h(MarketList, { rows: [], onSelect() {}, empty: h('p', null, '还没有自选') }))
  assert.match(empty, /还没有自选/)
  assert.match(html(h(MarketList, { rows: [], onSelect() {}, loading: true })), /正在加载…/)
})

test('FlashCell renders a stable wrapper (no flash on first paint)', () => {
  assert.equal(html(h(FlashCell, { value: 10 }, '10.00')), '<span class="mt-flash">10.00</span>')
  assert.equal(html(h(FlashCell, { value: 10, as: 'td', className: 'num' }, '10.00')), '<td class="mt-flash num">10.00</td>')
})

test('only a click that really switches the security scrolls the page back on narrow screens', async () => {
  const { switchesSecurity } = await import('./terminalModel.ts')
  const row = (current) => ({ getAttribute: (name) => (name === 'aria-current' ? current : null) })
  assert.equal(switchesSecurity({ closest: () => row(null) }), true)
  assert.equal(switchesSecurity({ closest: () => row('true') }), false, 'the active row')
  assert.equal(switchesSecurity({ closest: () => null }), false, 'star, tabs, search box…')
  const markup = html(h(MarketList, { market: 'cn', rows: [{ id: 'a', code: '600519', name: '贵州茅台', kind: 'stock', starred: true }], activeId: '', onSelect() {}, onStar() {} }))
  assert.match(markup, /<button[^>]*class="mlist-row"(?:(?!<button).)*?<\/button>.*?<button[^>]*class="mlist-star/s, 'the star is a sibling of the row button, not inside it')
})
