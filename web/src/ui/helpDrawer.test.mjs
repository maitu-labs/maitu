import '../test/registerTsx.mjs'
import test from 'node:test'
import assert from 'node:assert/strict'
import React from 'react'
import ReactDOMServer from 'react-dom/server'
import { readFileSync } from 'node:fs'

const { HelpDrawer, PageHelpContent: DrawerContent } = await import('./HelpDrawer.tsx')
const { PageHelp, PageHelpContent, ShortcutList } = await import('./PageHelp.tsx')
const { PageHeader } = await import('./PageHeader.tsx')
const { HelpTip } = await import('./HelpTip.tsx')
const h = React.createElement
const html = (el) => ReactDOMServer.renderToStaticMarkup(el)

test('HelpDrawer is a labelled modal dialog with a close button; page help loads lazily', () => {
  const markup = html(h(HelpDrawer, { page: 'news', onClose() {} }))
  assert.match(markup, /^<dialog class="mt-drawer" aria-modal="true" aria-labelledby="[^"]+" data-help-drawer="news">/)
  assert.match(markup, /<h2 id="[^"]+">这页怎么用<\/h2>/)
  assert.match(markup, /aria-label="关闭帮助"/)
  assert.match(markup, /正在加载说明…/, 'the registry chunk is only fetched once the drawer is open')
  const custom = html(h(HelpDrawer, { title: '帮助与新功能', onClose() {} }, h('p', null, '自定义正文')))
  assert.match(custom, /帮助与新功能/)
  assert.match(custom, /<div class="mt-drawer-body"><p>自定义正文<\/p><\/div>/)
})

test('PageHelp keeps its export name and button, and opens the drawer instead of a modal', () => {
  assert.equal(PageHelpContent, DrawerContent, 'PageHelpContent is re-exported from HelpDrawer')
  assert.equal(typeof ShortcutList, 'function')
  const closed = html(h(PageHelp, { page: 'overview' }))
  assert.match(closed, /data-page-help="overview"/)
  assert.match(closed, />这页怎么用<\/button>$/)
  assert.doesNotMatch(closed, /<dialog/)
  const open = html(h(PageHelp, { page: 'overview', defaultOpen: true }))
  assert.match(open, /<dialog class="mt-drawer"[^>]*data-help-drawer="overview"/)
  const src = readFileSync(new URL('./PageHelp.tsx', import.meta.url), 'utf8')
  assert.doesNotMatch(src, /from '\.\/Modal'/)
})

test('PageHeader: title + ⓘ that opens the help drawer + actions; no subtitle slot', () => {
  const markup = html(h(PageHeader, { title: '资讯', page: 'news', actions: h('button', { type: 'button' }, '刷新') }))
  assert.match(markup, /<header class="mt-page-header" data-page-header="news"><h1>资讯<\/h1>/)
  assert.match(markup, /<button type="button" class="help-tip-btn" aria-label="这页帮你做什么（打开帮助）" aria-haspopup="dialog" data-page-help="news">/)
  assert.match(markup, /<div class="mt-page-header-actions"><button type="button">刷新<\/button><\/div>/)
  assert.doesNotMatch(markup, /role="tooltip"|<dialog/, 'the one-line summary and the drawer only appear on hover / click')
  const bare = html(h(PageHeader, { title: '设置' }))
  assert.doesNotMatch(bare, /help-tip-btn/)
})

test('HelpTip ⓘ opens on hover (no native title tooltip) and pins on click', () => {
  const markup = html(h(HelpTip, { helpKey: 'position', label: '仓位建议' }))
  assert.doesNotMatch(markup, /title=/)
  const src = readFileSync(new URL('./HelpTip.tsx', import.meta.url), 'utf8')
  assert.match(src, /onMouseEnter=\{hoverIn\}/)
  assert.match(src, /setPinned\(true\)/)
  const css = readFileSync(new URL('../styles.css', import.meta.url), 'utf8')
  assert.match(css, /\.help-pop \{[^}]*width: min\(320px/)
})

test('HelpCenter renders inside the shared help drawer', () => {
  const src = readFileSync(new URL('../onboarding/HelpCenter.tsx', import.meta.url), 'utf8')
  assert.match(src, /<HelpDrawer title="帮助与新功能"/)
  assert.doesNotMatch(src, /<Modal\b/)
})
