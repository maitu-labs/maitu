import test from 'node:test'
import assert from 'node:assert/strict'
import { createSortHold, SORT_HOLD_MS } from './sortHold.ts'

// 假定时器：advance(ms) 按时间顺序触发到期的回调。
function clock() {
  let now = 0, id = 0
  const timers = new Map()
  return {
    env: { setTimeout: (fn, ms) => { timers.set(++id, { fn, at: now + ms }); return id }, clearTimeout: (x) => timers.delete(x) },
    advance(ms) {
      const end = now + ms
      for (;;) {
        const due = [...timers].filter(([, t]) => t.at <= end).sort((a, b) => a[1].at - b[1].at)[0]
        if (!due) break
        now = due[1].at
        timers.delete(due[0])
        due[1].fn()
      }
      now = end
    },
  }
}

test('P2-15：点过一行后，最后一次按键或点击 10 秒后恢复重排，不看焦点还在不在', () => {
  assert.equal(SORT_HOLD_MS, 10_000)
  const c = clock()
  let held = false
  const hold = createSortHold((v) => { held = v }, c.env)
  hold.act()
  assert.equal(held, true)
  c.advance(9_000)
  hold.act() // 又按了一次 ↓：重新计时
  c.advance(9_999)
  assert.equal(held, true)
  c.advance(1)
  assert.equal(held, false)
})

test('鼠标停在行上不动也会到期；列表重排后浏览器补发的同坐标事件不重新计时；离开立即恢复', () => {
  const c = clock()
  let held = false
  const hold = createSortHold((v) => { held = v }, c.env)
  hold.hover(10, 20)
  c.advance(6_000)
  hold.hover(10, 20)
  c.advance(4_000)
  assert.equal(held, false, '坐标没变不算移动')
  hold.hover(10, 24)
  assert.equal(held, true)
  hold.leave()
  assert.equal(held, false)
  // 点过之后把鼠标移开：仍等满 10 秒
  hold.hover(10, 30)
  hold.act()
  hold.leave()
  assert.equal(held, true)
  c.advance(10_000)
  assert.equal(held, false)
})
