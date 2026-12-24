import '../test/registerTsx.mjs'
import test from 'node:test'
import assert from 'node:assert/strict'
import React from 'react'
import ReactDOMServer from 'react-dom/server'

const { StorageGroup } = await import('./StorageGroup.tsx')
const { FeedbackProvider } = await import('../ui/Feedback.tsx')

const h = React.createElement
const snapshots = [{ name: '20261224-120000', createdAt: '2026-12-24T12:00:00+08:00', bytes: 1, tables: {} }]
const markup = (engineStats) => ReactDOMServer.renderToStaticMarkup(
  h(FeedbackProvider, null, h(StorageGroup, { resp: { dbPath: 'data/mt.db', engineStats }, onAudit() {} })))
const importButton = (html) => html.match(/<button[^>]*>(?:(?!<\/button>).)*导入<\/button>/)[0]

test('行情快照：普通版不放“导出快照”按钮，写明需要 DuckDB 版，已有的快照不能导入但能删除', () => {
  const html = markup({ snapshotSupported: false, snapshots })
  assert.doesNotMatch(html, /导出快照/)
  assert.match(html, /需要 DuckDB 版/)
  assert.match(importButton(html), /disabled=""/)
  assert.match(html, /aria-label="删除快照 20261224-120000"/)
})

test('行情快照：DuckDB 版照常导出、导入；还没读到版本时不先说不支持', () => {
  const html = markup({ snapshotSupported: true, snapshots })
  assert.match(html, /导出快照/)
  assert.doesNotMatch(html, /需要 DuckDB 版/)
  assert.doesNotMatch(importButton(html), /disabled=""/)
  assert.match(markup(undefined), /导出快照/)
})
