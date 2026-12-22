import assert from 'node:assert/strict'
import test from 'node:test'
import { loginInQueue, loginWaitText, passwordTooShort, QUEUE_GIVE_UP_MS, secondsLeft } from './loginWait.ts'

test('倒计时向上取整且不为负', () => {
  assert.equal(secondsLeft(30_000, 0), 30)
  assert.equal(secondsLeft(30_000, 29_001), 1)
  assert.equal(secondsLeft(30_000, 31_000), 0)
})

test('提示里的剩余秒数跟着倒计时走，规则里的秒数不变', () => {
  const slow = '口令错误。近期登录失败次数异常多，已放慢登录：输错后要隔 30 秒才能再试，请 30 秒后再试'
  assert.equal(loginWaitText(slow, 12), '口令错误。近期登录失败次数异常多，已放慢登录：输错后要隔 30 秒才能再试，请 12 秒后再试')
  assert.match(loginWaitText(slow, 0), /要隔 30 秒才能再试，现在可以再试$/)
  assert.equal(loginWaitText('当前网络所在的 IPv6 网段 1 分钟内登录失败过多，请 9 秒后再试，或换一个网络', 3), '当前网络所在的 IPv6 网段 1 分钟内登录失败过多，请 3 秒后再试，或换一个网络')
  assert.equal(loginWaitText('口令错误', 0), '口令错误')
})

test('口令长度按字符算，首尾空白不算', () => {
  assert.equal(passwordTooShort('  short-one  '), true)
  assert.equal(passwordTooShort('ten-chars!'), false)
  assert.equal(passwordTooShort('十个汉字的口令是可以'), false)
})

test('排队没轮到时自动接着排，其他错误直接抛出，太久就放弃', async () => {
  const busy = Object.assign(new Error('busy'), { reason: 'busy', retryAfterSec: 2 })
  let clock = 0
  const opts = (onQueued = () => {}) => ({ onQueued, now: () => clock, sleep: async (ms) => { clock += ms } })
  let tries = 0
  let queued = 0
  await loginInQueue(async () => { if (++tries < 4) throw busy }, opts(() => { queued++ }))
  assert.deepEqual([tries, queued, clock], [4, 3, 6000])

  tries = 0
  const wrong = Object.assign(new Error('口令错误'), { reason: 'slow', retryAfterSec: 30 })
  await assert.rejects(loginInQueue(async () => { tries++; throw wrong }, opts()), wrong)
  assert.equal(tries, 1)

  clock = 0
  await assert.rejects(loginInQueue(async () => { throw busy }, opts()), busy)
  assert.ok(clock > QUEUE_GIVE_UP_MS && clock < QUEUE_GIVE_UP_MS + 10_000)

  let mounted = true
  tries = 0
  await assert.rejects(loginInQueue(async () => { tries++; throw busy }, { ...opts(() => { mounted = false }), active: () => mounted }), busy)
  assert.equal(tries, 1)
})
