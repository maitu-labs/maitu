import assert from 'node:assert/strict'
import test from 'node:test'
import { stepItem, stepPeriod, terminalKey } from './terminalKeys.ts'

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
