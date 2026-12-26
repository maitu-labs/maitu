import '../test/registerTsx.mjs'
import test from 'node:test'
import assert from 'node:assert/strict'
import React from 'react'
import ReactDOMServer from 'react-dom/server'

const { default: DataTable, headerAriaSort, isRowActivation, tableLacksData } = await import('./DataTable.tsx')
const h = React.createElement
const html = (element) => ReactDOMServer.renderToStaticMarkup(element)

const rows = [{ code: '600519', name: '贵州茅台' }, { code: '000001', name: '平安银行' }]
const columns = [
  { key: 'code', label: '代码', render: (r) => r.code, sortValue: (r) => r.code },
  { key: 'name', label: '名称', render: (r) => r.name, sortable: false },
]
const table = (props = {}) => html(h(DataTable, { rows, columns, rowKey: (r) => r.code, storageKey: 'test-table', ...props }))

test('详情紧跟原记录并跨过当前可见列，换序不串行，移除记录后收起', () => {
  const expanded = { key: '600519', render: (row) => '复盘 ' + row.name }
  assert.match(table({ expanded }), /贵州茅台<\/td><\/tr><tr[^>]*><td colSpan="2">复盘 贵州茅台<\/td><\/tr><tr><td>000001/i)
  const moved = table({ expanded, rows: [...rows].reverse(), columns: columns.slice(0, 1) })
  assert.match(moved, /000001.*600519<\/td><\/tr><tr[^>]*><td colSpan="1">复盘 贵州茅台/i)
  assert.doesNotMatch(table({ expanded, rows: rows.slice(1) }), /复盘/)
})

test('长表展开一笔仍只渲染当前窗口，滚出窗口保留编辑器', () => {
  const many = Array.from({ length: 600 }, (_, i) => ({ code: String(i), name: '证券' + i }))
  const view = (key) => table({ rows: many, expanded: { key, render: () => '未保存的复盘' } })
  assert.match(view('2'), /证券2<\/td><\/tr><tr><td colSpan="2">未保存的复盘/i)
  assert.doesNotMatch(view('2'), /证券599/)
  assert.match(view('599'), /<tr hidden=""><td colSpan="2">未保存的复盘/i)
})

test('aria-sort lives on the column header, not on the sort button', () => {
  const markup = table({ sortKey: 'code', sortDir: 'desc', onSortChange() {} })
  assert.match(markup, /<th[^>]*aria-sort="descending"[^>]*><button type="button" class="btn btn-ghost">代码<\/button><\/th>/)
  assert.doesNotMatch(markup, /<button[^>]*aria-sort/)
  // 不可排序的列既不带 aria-sort，也没有排序按钮。
  assert.match(markup, /<th(?![^>]*aria-sort)[^>]*><span>名称<\/span><\/th>/)
})

test('v5 W11: column notes are L1 tips (rich text, keyboard focus opens them), not mouse-only native titles', () => {
  const withTips = [
    { key: 'pe', label: 'PE(TTM)', tip: h('span', null, '市盈率（', h('b', null, 'TTM'), '）'), render: (r) => r.code, sortValue: (r) => r.code },
    { key: 'name', label: '名称', title: '证券简称', render: (r) => r.name, sortable: false },
  ]
  const markup = table({ columns: withTips })
  assert.doesNotMatch(markup, /<th[^>]*title=/, 'no native title on the header')
  // 可排序列：排序按钮本身是唯一的 Tab 停靠点，用 aria-describedby 指向提示；外层只负责虚线和弹出。
  const sortable = markup.match(/<th[^>]*aria-sort="none"[^>]*>(.*?)<\/th>/)?.[1] ?? ''
  assert.doesNotMatch(sortable, /^<span[^>]*tabindex/)
  // 虚线画在按钮里的文字上（外层 span 的文字装饰传不进按钮）。
  const id = sortable.match(/<button type="button" class="btn btn-ghost" aria-describedby="([^"]+)"><span class="[^"]*decoration-dotted[^"]*">PE\(TTM\)<\/span><\/button>/)?.[1]
  assert.ok(id, 'the sort button describes itself with the tip')
  assert.match(sortable, new RegExp(`role="tooltip" id="${id}" hidden=""><span>市盈率（<b>TTM</b>）</span>`), 'rich text tip')
  // 不可排序列：列名本身可聚焦（tabindex=0），旧写法 title 也走同一个提示。
  assert.match(markup, /<span tabindex="0" aria-describedby="[^"]+" class="[^"]*decoration-dotted[^"]*">名称<span role="tooltip"[^>]*hidden="">证券简称<\/span><\/span>/)
  // 没有说明的列保持原样。
  assert.match(table(), /<button type="button" class="btn btn-ghost">代码<\/button>/)
})

test('headerAriaSort reports none / ascending / descending only for sortable columns', () => {
  assert.equal(headerAriaSort(false, { key: 'a', direction: 'asc' }, 'a'), undefined)
  assert.equal(headerAriaSort(true, undefined, 'a'), 'none')
  assert.equal(headerAriaSort(true, { key: 'b', direction: 'asc' }, 'a'), 'none')
  assert.equal(headerAriaSort(true, { key: 'a', direction: 'asc' }, 'a'), 'ascending')
  assert.equal(headerAriaSort(true, { key: 'a', direction: 'desc' }, 'a'), 'descending')
})

test('clickable rows are keyboard reachable; plain rows stay out of the tab order', () => {
  const clickable = table({ onRowClick() {} })
  assert.equal(clickable.match(/<tr[^>]*tabindex="0"/g)?.length, rows.length)
  const plain = table()
  assert.doesNotMatch(plain, /tabindex/)
})

test('Enter or Space on the focused row activates it, but keys inside row controls do not', () => {
  const row = {}
  assert.equal(isRowActivation({ key: 'Enter', target: row, currentTarget: row }), true)
  assert.equal(isRowActivation({ key: ' ', target: row, currentTarget: row }), true)
  assert.equal(isRowActivation({ key: 'a', target: row, currentTarget: row }), false)
  // 例如选股表里的自选星标按钮：Enter 只切换自选，不应同时跳转到 K 线页。
  assert.equal(isRowActivation({ key: 'Enter', target: {}, currentTarget: row }), false)
})

const factorRows = [{ key: 'value', label: '价值', ic: 0, months: 0 }, { key: 'pb', label: 'PB', ic: 0, months: null }]
const factorColumns = [
  { key: 'label', label: '因子', render: (r) => r.label, sortValue: (r) => r.label },
  { key: 'ic', label: 'Rank IC', render: (r) => r.ic.toFixed(3), sortValue: (r) => r.ic },
  { key: 'months', label: '月数', render: (r) => r.months ?? '—', dataValue: (r) => r.months, sortable: false },
]
const requireData = { missing: '需要至少 300 只股票 × 24 个月的日线', action: { label: '开始回填', href: '#/data' } }

test('requireData swaps a zero / dash wall for the insufficient state', () => {
  const markup = html(h(DataTable, { rows: factorRows, columns: factorColumns, rowKey: (r) => r.key, storageKey: 't', requireData }))
  assert.match(markup, /data-state="insufficient"/)
  assert.match(markup, /需要至少 300 只股票/)
  assert.doesNotMatch(markup, /<table/)
})

test('requireData keeps the table when any numeric cell has data, and keeps Empty for zero rows', () => {
  const withData = html(h(DataTable, { rows: [...factorRows, { key: 'growth', label: '成长', ic: 0.031, months: 120 }], columns: factorColumns, rowKey: (r) => r.key, storageKey: 't', requireData }))
  assert.match(withData, /<table/)
  assert.doesNotMatch(withData, /data-state="insufficient"/)
  const none = html(h(DataTable, { rows: [], columns: factorColumns, rowKey: (r) => r.key, storageKey: 't', requireData, empty: '还没有因子' }))
  assert.match(none, /还没有因子/)
  assert.doesNotMatch(none, /data-state="insufficient"/)
  // 不传 requireData 时行为不变。
  assert.match(html(h(DataTable, { rows: factorRows, columns: factorColumns, rowKey: (r) => r.key, storageKey: 't' })), /<table/)
})

test('tableLacksData prefers dataValue over sortValue and ignores columns without accessors', () => {
  assert.equal(tableLacksData(factorRows, factorColumns), true)
  assert.equal(tableLacksData(factorRows, [{ key: 'x', label: 'x', render: () => '1' }]), false)
  assert.equal(tableLacksData([{ v: 5 }], [{ key: 'v', label: 'v', render: () => '', sortValue: () => 5, dataValue: () => 0 }]), true)
})
