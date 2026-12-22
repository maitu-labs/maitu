import assert from 'node:assert/strict'
import test from 'node:test'
import { KEY_ACTIVATABLE, TERMINAL_KEY_BLOCKERS, focusOwnsActivation, shouldFocusMainAfterNav, stepItem, stepPeriod, terminalKey, terminalKeyBlocked } from './terminalKeys.ts'

const ev = (key, extra = {}) => ({ key, ctrlKey: false, metaKey: false, altKey: false, shiftKey: false, defaultPrevented: false, ...extra })
const all = { step: true, period: true, toggle: true }

test('v7-W2：↑↓ 与 PageUp / PageDown 等同，[ ] 切周期，F5 切分时 / 日 K', () => {
  assert.deepEqual(terminalKey(ev('ArrowUp'), false, all), { type: 'step', delta: -1 })
  assert.deepEqual(terminalKey(ev('PageUp'), false, all), { type: 'step', delta: -1 })
  assert.deepEqual(terminalKey(ev('ArrowDown'), false, all), { type: 'step', delta: 1 })
  assert.deepEqual(terminalKey(ev('PageDown'), false, all), { type: 'step', delta: 1 })
  assert.deepEqual(terminalKey(ev('['), false, all), { type: 'period', delta: -1 })
  assert.deepEqual(terminalKey(ev(']'), false, all), { type: 'period', delta: 1 })
  assert.deepEqual(terminalKey(ev('F5'), false, all), { type: 'toggle' })
  assert.equal(terminalKey(ev('a'), false, all), null)
})

test('v7-W2：输入框、对话框里不抢键；别人处理过的、带修饰键的、输入法组字中的不处理', () => {
  assert.equal(terminalKey(ev('ArrowDown'), true, all), null)
  assert.equal(terminalKey(ev(']'), true, all), null)
  // F5 不看焦点（和 A 股一样，免得在输入框里按 F5 整页刷新）
  assert.deepEqual(terminalKey(ev('F5'), true, all), { type: 'toggle' })
  assert.equal(terminalKey(ev('F5', { shiftKey: true }), false, all), null)
  assert.equal(terminalKey(ev('F5', { ctrlKey: true }), false, all), null)
  assert.equal(terminalKey(ev('ArrowDown', { defaultPrevented: true }), false, all), null)
  assert.equal(terminalKey(ev('ArrowDown', { altKey: true }), false, all), null)
  assert.equal(terminalKey(ev(']', { metaKey: true }), false, all), null)
  assert.equal(terminalKey(ev(']', { isComposing: true }), false, all), null)
})

test('v7-W2：页面没开的那类键不处理（加密只开 [ ]）', () => {
  const crypto = { period: true }
  assert.equal(terminalKey(ev('ArrowDown'), false, crypto), null)
  assert.equal(terminalKey(ev('F5'), false, crypto), null)
  assert.deepEqual(terminalKey(ev('['), false, crypto), { type: 'period', delta: -1 })
})

test('v7-W2：列表切换回绕；周期到头停住', () => {
  const codes = ['AAPL', 'NVDA', 'BABA']
  assert.equal(stepItem(codes, 'NVDA', 1), 'BABA')
  assert.equal(stepItem(codes, 'BABA', 1), 'AAPL')
  assert.equal(stepItem(codes, 'AAPL', -1), 'BABA')
  assert.equal(stepItem(codes, 'TSLA', 1), 'AAPL')
  assert.equal(stepItem(codes, 'TSLA', -1), 'BABA')
  assert.equal(stepItem([], 'TSLA', 1), null)
  const periods = ['1m', '5m', '1d']
  assert.equal(stepPeriod(periods, '1m', 1), '5m')
  assert.equal(stepPeriod(periods, '5m', -1), '1m')
  assert.equal(stepPeriod(periods, '1d', 1), null)
  assert.equal(stepPeriod(periods, '1m', -1), null)
  assert.equal(stepPeriod(periods, '4h', 1), null)
})

// 假 DOM：kind 决定 closest 命中哪类选择器；inside 是它所在的容器（顶栏或页面）。
const node = (kind, inside, extra = {}) => ({
  inside,
  closest: (sel) => (sel === KEY_ACTIVATABLE && (kind === 'link' || kind === 'button')) || (sel === TERMINAL_KEY_BLOCKERS && kind === 'input') ? {} : null,
  ...extra,
})
const box = (name) => ({ contains: (n) => n?.inside === name })
const topbar = box('topbar'), page = box('page')

test('v7（12-21 反馈）：点导航进云图后焦点停在顶栏链接上，空格 / 回车照样归页面快捷键', () => {
  assert.equal(focusOwnsActivation(' ', node('link', 'topbar'), page), false, '顶栏导航链接不吃空格')
  assert.equal(focusOwnsActivation('Enter', node('link', 'topbar'), page), false)
  assert.equal(focusOwnsActivation(' ', node('button', 'page'), page), true, '页面里的按钮（左栏范围、浮窗图钉）自己处理空格')
  assert.equal(focusOwnsActivation('Enter', node('link', 'page'), page), true)
  assert.equal(focusOwnsActivation('s', node('button', 'page'), page), false, '只管空格与回车')
  assert.equal(focusOwnsActivation(' ', node('plain', 'page'), page), false, '焦点在主内容区本身')
  assert.equal(focusOwnsActivation(' ', null, page), false)
})

test('v7：切页后焦点只从顶栏的链接 / 按钮移到主内容区，输入框和页面里的焦点不动', () => {
  assert.equal(shouldFocusMainAfterNav(node('link', 'topbar'), topbar), true)
  assert.equal(shouldFocusMainAfterNav(node('button', 'topbar'), topbar), true)
  assert.equal(shouldFocusMainAfterNav(node('input', 'topbar'), topbar), false, '顶栏搜索框里不抢')
  assert.equal(shouldFocusMainAfterNav(node('input', 'page'), topbar), false, '页面自己聚焦的搜索框不抢')
  assert.equal(shouldFocusMainAfterNav(node('link', 'page'), topbar), false)
  assert.equal(shouldFocusMainAfterNav(null, topbar), false)
  assert.equal(shouldFocusMainAfterNav(node('link', 'topbar'), null), false)
})

test('terminalKeyBlocked：输入框等与可编辑区域', () => {
  assert.equal(terminalKeyBlocked(node('input', 'page')), true)
  assert.equal(terminalKeyBlocked(node('plain', 'page', { isContentEditable: true })), true)
  assert.equal(terminalKeyBlocked(node('link', 'topbar')), false)
  assert.equal(terminalKeyBlocked(null), false)
})
