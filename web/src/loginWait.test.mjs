import assert from 'node:assert/strict'
import test from 'node:test'
import { loginWaitText, secondsLeft } from './loginWait.ts'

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
