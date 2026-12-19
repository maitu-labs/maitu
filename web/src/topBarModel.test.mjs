import assert from 'node:assert/strict'
import test from 'node:test'
import { beijingClock, marketStatusRefreshDelay, spriteKey } from './topBarModel.ts'

test('market clock always shows Beijing time regardless of the browser time zone', () => {
  assert.equal(beijingClock(Date.parse('2026-12-10T02:42:15Z')), '10:42:15')
  assert.equal(beijingClock(Date.parse('2026-12-10T16:00:01Z')), '00:00:01')
  assert.equal(beijingClock(Number.NaN), '--:--:--')
})

test('market status refreshes right after the next phase change, bounded to 1s..5min', () => {
  assert.equal(marketStatusRefreshDelay('2026-12-10T11:30:00+08:00', '2026-12-10T11:29:30+08:00'), 31_000)
  assert.equal(marketStatusRefreshDelay('2026-12-10T11:30:00+08:00', '2026-12-10T11:30:05+08:00'), 1_000)
  assert.equal(marketStatusRefreshDelay('2026-12-11T00:00:00+08:00', '2026-12-10T15:00:00+08:00'), 300_000)
  assert.equal(marketStatusRefreshDelay('', 'bad'), 300_000)
})

test('keyboard sprite opens on bare digits and letters only outside inputs and dialogs', () => {
  assert.equal(spriteKey({ key: '6' }), '6')
  assert.equal(spriteKey({ key: 'G' }), 'g')
  assert.equal(spriteKey({ key: 'z' }), 'z')
  for (const blocked of [
    { key: '6', editable: true },
    { key: '6', dialogOpen: true },
    { key: '6', ctrlKey: true },
    { key: 'k', metaKey: true },
    { key: '6', altKey: true },
    { key: 'a', isComposing: true },
    { key: '6', defaultPrevented: true },
    { key: 'Enter' },
    { key: 'ArrowDown' },
    { key: ' ' },
    { key: '/' },
    { key: '?' },
  ]) assert.equal(spriteKey(blocked), null, JSON.stringify(blocked))
  assert.equal(spriteKey({ key: 'j', pageOwnsLetters: true }), null, 'pages with letter hotkeys keep their letters')
  assert.equal(spriteKey({ key: '3', pageOwnsLetters: true }), '3', 'digits still open the sprite')
})

test('v5 W2: the status capsule shows HH:MM, the anomaly count and a job dot, all from the APIs', async () => {
  const { beijingHM, statusCapsuleView } = await import('./topBarModel.ts')
  assert.equal(beijingHM(Date.parse('2026-12-10T02:39:15Z')), '10:39')
  assert.equal(beijingHM(Number.NaN), '--:--')
  const calm = statusCapsuleView({ marketLabel: '休市', clock: '10:39', problems: 0 })
  assert.equal(calm.text, '休市 10:39')
  assert.equal(calm.warn, '', 'no anomalies: no amber chip')
  assert.match(calm.label, /数据正常/)
  const broken = statusCapsuleView({ marketLabel: '休市', clock: '10:39', problems: 4 })
  assert.equal(broken.warn, '4 异常')
  assert.equal(broken.warnTone, 'warn')
  assert.match(broken.label, /4 项数据需要处理/)
  assert.equal(statusCapsuleView({ marketLabel: '交易中', clock: '10:39', problems: 2, critical: true }).warnTone, 'bad', 'data the position advice depends on is missing: red')
  const failed = statusCapsuleView({ clock: '10:39', problems: 0, healthFailed: true })
  assert.equal(failed.text, '10:39', 'market status not read yet: only the clock')
  assert.equal(failed.warn, '状态未知')
  const job = statusCapsuleView({ marketLabel: '已收盘', clock: '15:30', problems: 0, job: { phase: '同步日线', progress: '12/40' } })
  assert.match(job.label, /后台任务：同步日线 12\/40/)
  assert.equal(statusCapsuleView({ marketLabel: '已收盘', clock: '15:30', problems: 0, initializing: true }).label.includes('首次初始化中'), true)
})

test('v5 W2: the system menu shows onboarding progress until everything is done', async () => {
  const { systemMenuProgress } = await import('./topBarModel.ts')
  assert.deepEqual(systemMenuProgress({ ready: true }, { done: 2, total: 6, complete: false }), { done: 2, total: 6, percent: 33 })
  assert.equal(systemMenuProgress({ ready: true }, { done: 6, total: 6, complete: true }), null, 'all done: hidden')
  assert.equal(systemMenuProgress(undefined, { done: 0, total: 6, complete: false }), null, 'not read yet')
  assert.equal(systemMenuProgress({ ready: false }, { done: 0, total: 6, complete: false }), null, 'still initialising')
  assert.equal(systemMenuProgress({ ready: true }, { done: 0, total: 0, complete: false }), null)
})

test('v5 W2: the message center badge is one number for news and alerts', async () => {
  const { messageBadge, messageCenterTab, NOTIFY_BAR_MS } = await import('./topBarModel.ts')
  assert.equal(messageBadge(0, 0), '')
  assert.equal(messageBadge(5, 3), '8')
  assert.equal(messageBadge(0, 2), '2')
  assert.equal(messageBadge(98, 5), '99+')
  assert.equal(messageBadge(Number.NaN, 1), '1')
  assert.equal(messageCenterTab(0, 2), 'alerts', 'only alerts are new: open on the alerts tab')
  assert.equal(messageCenterTab(3, 2), 'news')
  assert.equal(messageCenterTab(0, 2, 1), 'news', 'a folded urgent news item wins')
  assert.equal(messageCenterTab(0, 0), 'news')
  assert.equal(NOTIFY_BAR_MS, 3000, 'plan 5.2: the urgent bar folds into the message center after 3 seconds')
})
