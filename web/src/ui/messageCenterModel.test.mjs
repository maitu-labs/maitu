import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import { KEEP_MESSAGE_CENTER_OPEN, keepsMessageCenterOpen } from './messageCenterModel.ts'

const inside = (...matches) => ({ closest: (selector) => selector.split(', ').find((s) => matches.includes(s)) ?? null })

test('v8 G7 P2-7：按在轻提示、弹窗里不收起消息中心，按在别处收起', () => {
  assert.equal(keepsMessageCenterOpen(inside('.mt-toast-stack')), true, '“去美股页 / 去看盘 / 去行情”、撤销、关闭都在这一摞里')
  assert.equal(keepsMessageCenterOpen(inside('dialog')), true)
  assert.equal(keepsMessageCenterOpen(inside('[role="alertdialog"]')), true)
  assert.equal(keepsMessageCenterOpen(inside('main')), false)
  assert.equal(keepsMessageCenterOpen(null), false)
})

test('v8 G7 P2-7：起因还在——消息中心开着时轻提示让到左边；类名对得上，消息中心用的是这个判断', () => {
  const read = (p) => readFileSync(new URL(p, import.meta.url), 'utf8')
  assert.match(read('./shell.css'), /body:has\(\.msg-center\) \.mt-toast-stack \{ right:/)
  assert.match(read('./Feedback.tsx'), /className="mt-toast-stack /)
  assert.match(read('./MessageCenter.tsx'), /keepsMessageCenterOpen\(target\)\) return/)
  assert.ok(KEEP_MESSAGE_CENTER_OPEN.includes('.mt-toast-stack'))
})
