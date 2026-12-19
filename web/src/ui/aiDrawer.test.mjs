import '../test/registerTsx.mjs'
import test from 'node:test'
import assert from 'node:assert/strict'
import { existsSync, readFileSync } from 'node:fs'
import React from 'react'
import ReactDOMServer from 'react-dom/server'

const { AISetupGuide, AISessionList } = await import('./AIChatView.tsx')
const h = React.createElement
const html = (element) => ReactDOMServer.renderToStaticMarkup(element)
const read = (path) => readFileSync(new URL(path, import.meta.url), 'utf8')

test('without a model the drawer shows one line plus three examples, no capability cards (v5 plan 6.7)', () => {
  const markup = html(h(AISetupGuide, { examples: ['问题一', '问题二', '问题三', '问题四'], pending: '茅台贵不贵' }))
  assert.match(markup, /配置 AI 模型后可以问这些问题/)
  assert.match(markup, /href="#\/system\/settings[^"]*"[^>]*>去配置/)
  assert.equal(markup.split('<li').length - 1, 3, '最多 3 个示例')
  assert.match(markup, /配置好以后可以再问：“茅台贵不贵”/)
  assert.doesNotMatch(markup, /class="[^"]*\bpanel\b|<article|<button/, 'U13 数抽屉里的卡片：不用 .panel / article，示例不可点')
})

test('history sessions list renders titles as text with time and a delete button per row', () => {
  const sessions = [
    { id: 7, title: '<b>茅台</b> 估值', context: {}, createdAt: '2026-12-17T06:00:00Z', updatedAt: '2026-12-17T06:30:00Z' },
    { id: 9, title: '宏观利率', context: {}, createdAt: '2026-12-16T06:00:00Z', updatedAt: '2026-12-16T06:30:00Z' },
  ]
  const markup = html(h(AISessionList, { sessions, error: '', activeId: 7, onOpen() {}, onNew() {}, onDeleted() {} }))
  assert.match(markup, /aria-label="历史会话"/)
  assert.match(markup, />历史会话</)
  assert.match(markup, /新建对话/)
  assert.match(markup, /&lt;b&gt;茅台&lt;\/b&gt; 估值/, '标题按纯文本显示')
  assert.match(markup, /aria-current="true"/)
  assert.equal(markup.split('aria-label="删除会话').length - 1, 2)
  assert.match(html(h(AISessionList, { sessions: [], error: '', activeId: null, onOpen() {}, onNew() {}, onDeleted() {} })), /data-empty=""/)
})

test('the drawer has its own fullscreen mode and history sessions instead of linking to the AI workbench page', () => {
  const src = read('./AIDrawer.tsx')
  const button = src.match(/<button[^>]*data-ux-block="ai-fullscreen"[^>]*>/)?.[0]
  assert.ok(button, '全屏是抽屉里的按钮（W0 标记 ai-fullscreen）')
  assert.doesNotMatch(button, /href=/)
  assert.doesNotMatch(src, /href=\{fullHref\}|#\/ai\?session=/, '不再跳到 AI 工作台页')
  assert.match(src, /历史会话/)
  assert.match(src, /createPortal\(/)
  assert.match(src, /role="dialog"/, '全屏层是对话框：外壳的“点外面关闭”会放过它')
  assert.match(src, /addEventListener\('keydown', onKey, true\)/, 'Esc 在捕获阶段处理：焦点还在抽屉按钮上时也只退出全屏')
  assert.match(src, /event\.key !== 'Escape'[\s\S]*event\.preventDefault\(\)[\s\S]*setFull\(false\)/, 'Esc 先退出全屏')
  assert.match(src, /closest\('dialog\[open\]\[role="alertdialog"\]'\)[\s\S]*preventDefault\(\)[\s\S]*dispatchEvent\(new Event\('cancel'/, '确认框里的 Esc 只关确认框，不连带关掉抽屉和全屏')
  assert.doesNotMatch(src, /AINotConfiguredHint|AI_CAPABILITIES/)
  assert.ok(!existsSync(new URL('../AICopilot.tsx', import.meta.url)), 'v5 W11：原 AI 工作台页已删除，旧地址打开抽屉全屏')
})
