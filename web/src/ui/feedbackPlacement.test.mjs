import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import { TOAST_TOP_PX, toastTop } from './feedbackPlacement.ts'

test('v8 G7 P2-10：有待修复横幅时轻提示在横幅下面，不盖住“修复全部”“详情”', () => {
  assert.equal(toastTop(null), TOAST_TOP_PX)
  assert.equal(toastTop({ top: 66, bottom: 100 }), 108)
  assert.equal(toastTop({ top: 116, bottom: 150.4 }), 158, '上面还有上手清单')
  assert.equal(toastTop({ top: 66, bottom: 190 }), 198, '横幅带逐项失败原因')
  assert.equal(toastTop({ top: -80, bottom: -46 }), TOAST_TOP_PX, '已经滚出去')
  assert.equal(toastTop({ top: 400, bottom: 434 }), TOAST_TOP_PX, '离得远，碰不到')
})

test('v8 G7 P2-10：只在没有轻提示时量位置，点击过程中不移动', () => {
  const src = readFileSync(new URL('./Feedback.tsx', import.meta.url), 'utf8')
  assert.match(src, /if \(showing\.current === 0\) setTop\(toastTop\(/)
  assert.match(src, /top-\(--toast-top\)/)
})
