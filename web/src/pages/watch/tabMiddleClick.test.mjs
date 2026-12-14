import assert from 'node:assert/strict'
import test from 'node:test'
import { middleClickClose } from './tabMiddleClick.ts'
import { closeTab, tabKey } from './watchModel.ts'

const ev = (button) => {
  const e = { button, prevented: 0, stopped: 0 }
  e.preventDefault = () => { e.prevented++ }
  e.stopPropagation = () => { e.stopped++ }
  return e
}

test('middle mousedown only suppresses autoscroll, it does not close', () => {
  let closed = 0
  const h = middleClickClose(() => { closed++ })
  const e = ev(1)
  h.onMouseDown(e)
  assert.equal(e.prevented, 1)
  assert.equal(closed, 0)
})

test('middle auxclick closes once and blocks the browser opening the link', () => {
  let closed = 0
  const h = middleClickClose(() => { closed++ })
  const down = ev(1)
  const aux = ev(1)
  h.onMouseDown(down)
  h.onAuxClick(aux)
  assert.equal(closed, 1)
  assert.equal(aux.prevented, 1)
  assert.equal(aux.stopped, 1)
})

test('left and right buttons are left alone', () => {
  let closed = 0
  const h = middleClickClose(() => { closed++ })
  for (const b of [0, 2, 3, 4]) {
    const down = ev(b)
    const aux = ev(b)
    h.onMouseDown(down)
    h.onAuxClick(aux)
    assert.equal(down.prevented, 0, `button ${b} mousedown`)
    assert.equal(aux.prevented, 0, `button ${b} auxclick`)
    assert.equal(aux.stopped, 0, `button ${b} auxclick`)
  }
  assert.equal(closed, 0)
})

test('middle-closing tabs behaves like the × button', () => {
  const a = { kind: 'stock', code: '601318', name: '中国平安' }
  const b = { kind: 'stock', code: '600519', name: '贵州茅台' }
  const c = { kind: 'stock', code: '000001', name: '平安银行' }
  let tabs = [a, b, c]
  let active = tabKey(b)
  const closeVia = (t) => {
    const h = middleClickClose(() => {
      const r = closeTab(tabs, tabKey(t), active)
      tabs = r.tabs
      active = r.next ? tabKey(r.next) : ''
    })
    h.onMouseDown(ev(1))
    h.onAuxClick(ev(1))
  }
  // 关掉激活标签：切到右侧相邻
  closeVia(b)
  assert.deepEqual(tabs, [a, c])
  assert.equal(active, tabKey(c))
  // 关掉非激活标签：激活不变
  closeVia(a)
  assert.deepEqual(tabs, [c])
  assert.equal(active, tabKey(c))
  // 最后一个：清空，与 × 一样
  closeVia(c)
  assert.deepEqual(tabs, [])
  assert.equal(active, '')
})
