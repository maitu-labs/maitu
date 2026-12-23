import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import { fixConfirmText } from './dataFixConfirm.ts'

test('v8 G7 P2-9：确认框只对走后台任务的修复提任务面板', () => {
  assert.equal(fixConfirmText({ action: 'sync.stocks', estimate: '约 5 分钟' }), '预计约 5 分钟。在后台进行，进度见本页下方的任务面板；期间可以离开本页面。确定开始？')
  const us = fixConfirmText({ action: 'sync.us-earnings', estimate: '约 1 分钟' })
  assert.match(us, /^预计约 1 分钟。在后台重新取一次，取到后这一行自动恢复正常/)
  for (const action of ['sync.us-earnings', 'news.fetch', 'sync.crypto', 'sync.boards', 'repair.index-offdays']) assert.doesNotMatch(fixConfirmText({ action }), /任务面板/, action)
  assert.match(fixConfirmText({ action: 'repair.index-offdays' }), /删掉/)
})

test('v8 G7 P2-9：提任务面板的动作在后端都走后台任务（startOrQueue），其余都不走', () => {
  const go = readFileSync(new URL('../../../../internal/web/data_health.go', import.meta.url), 'utf8')
  const body = go.slice(go.indexOf('switch d.Fix.Action {'))
  const cases = body.slice(0, body.indexOf('default:')).split(/\n\tcase /).slice(1)
  let checked = 0
  for (const c of cases) {
    for (const [, action] of c.slice(0, c.indexOf(':\n')).matchAll(/"([^"]+)"/g)) {
      assert.equal(/任务面板/.test(fixConfirmText({ action })), c.includes('startOrQueue('), action)
      checked++
    }
  }
  assert.ok(checked >= 14, `只核对到 ${checked} 个动作`)
})
