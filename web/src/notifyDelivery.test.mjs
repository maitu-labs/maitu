import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { onBarNotice, showBarNotice } from './ui/barNotice.ts'
import { createBootstrapPrimer } from './api/bootstrap.ts'
import { deliveryView, failureNotice, failureReason, parseFailureSeen, rawTip } from './notifyDelivery.ts'

const row = (over) => ({ id: 1, category: 'alert', channelId: 1, channel: '飞书机器人', title: '盯盘告警 · 苹果 AAPL', status: 'sent', attempts: 1, createdAt: 1000, updatedAt: 1000, nextAt: 0, expiresAt: 0, ...over })

test('发送记录：成功、重试后成功、等待重试、放弃', () => {
  assert.deepEqual(deliveryView(row({})), { tone: 'ok', text: '已发出', detail: '', raw: '' })
  assert.equal(deliveryView(row({ attempts: 3 })).detail, '第 3 次发出')
  const retry = deliveryView(row({ status: 'pending', error: '对方服务器出错（HTTP 500）', nextAt: Date.UTC(2026, 11, 22, 14, 0, 10) }))
  assert.deepEqual(retry, { tone: 'warn', text: '22:00:10 重试', detail: '第 1 次失败：对方服务器出错（HTTP 500）', raw: '' })
  assert.equal(deliveryView(row({ status: 'pending', attempts: 0 })).text, '等待发送')
  assert.equal(deliveryView(row({ status: 'failed', attempts: 6, error: '试了 6 次没发出去，已超过有效时间，不再重试。最后一次：对方服务器出错（HTTP 500）' })).detail.match(/6 次/g).length, 1)
})

test('对方返回的原文只进悬停，不进页面上的原因', () => {
  const failed = deliveryView(row({ status: 'failed', error: '对方服务器出错（HTTP 500）', detail: '{"trace":"boom"}' }))
  assert.deepEqual(failed, { tone: 'bad', text: '没发出去', detail: '对方服务器出错（HTTP 500）', raw: '对方返回的原文：{"trace":"boom"}' })
  assert.equal(rawTip(undefined), '')
  assert.equal(rawTip(''), '')
  const src = readFileSync(new URL('./settings/NotifyGroup.tsx', import.meta.url), 'utf8')
  assert.match(src, /<Desc text=\{v\.detail\} more=\{v\.raw\} \/>/)
  assert.match(src, /<Desc text=\{`发送失败：\$\{t\.error\}`\} more=\{rawTip\(t\.detail\)\} \/>/)
})

test('“没推送到”走悬浮条：有地方显示就不用右上角轻提示；有弹窗开着时用轻提示', () => {
  assert.equal(showBarNotice({ text: 'a', href: '#/x', action: '查看' }), false, '没挂载时让调用方换别的方式')
  const got = []
  const off = onBarNotice((n) => got.push(n.text))
  assert.equal(showBarNotice({ text: 'b', href: '#/x', action: '查看' }), true)
  off()
  assert.equal(showBarNotice({ text: 'c', href: '#/x', action: '查看' }), false)
  assert.deepEqual(got, ['b'])
  const src = readFileSync(new URL('./hooks/usePushFailureNotice.ts', import.meta.url), 'utf8')
  assert.match(src, /document\.querySelector\('dialog\[open\]'\) \|\| !showBarNotice\(/)
})

const bad = (id, at, over) => row({ id, status: 'failed', updatedAt: at, error: '飞书返回错误 19001：invalid', ...over })

test('没发出去的站内提示：多条合成一条，看过的不再提示', () => {
  assert.equal(failureNotice([], {}, {}), null)
  const one = failureNotice([bad(1, 100)], {}, {})
  assert.equal(one.text, '没推送到「飞书机器人」：盯盘告警 · 苹果 AAPL')
  assert.equal(failureNotice([bad(1, 100)], {}, one.seen), null)
  assert.equal(failureNotice([bad(1, 100), bad(2, 200, { title: '策略收盘信号 · 双均线' })], {}, {}).text, '有 2 条消息没推送出去，最近一条：策略收盘信号 · 双均线')
})

test('坏掉的 Webhook 一晚上反复失败只提示一次；换了原因、换了渠道、恢复后再坏才重新提示', () => {
  let seen = {}, shown = 0
  const feed = (items, okAt = {}) => { const n = failureNotice(items, okAt, seen); if (n) { shown++; seen = n.seen } return n?.text }
  for (let i = 0; i < 9; i++) feed([bad(1, 1000 + i * 1800)]) // 每 30 分钟同一条重开又失败
  feed([bad(1, 20_000), bad(2, 20_001, { title: '另一条告警' })])
  assert.equal(shown, 1)
  feed([bad(3, 21_000, { error: '请求超时' })]); assert.equal(shown, 2)
  feed([bad(4, 22_000)]); assert.equal(shown, 2) // 两种原因来回变也不重复
  feed([bad(5, 22_500, { channelId: 2, channel: '企业微信' })]); assert.equal(shown, 3)
  feed([bad(6, 24_000)], { 1: 23_000 }); assert.equal(shown, 4) // 中间发成功过（例如点了发测试消息）
  feed([bad(6, 24_000), bad(7, 25_000)], { 1: 23_000 }); assert.equal(shown, 4)
})

test('失败原因归一：重试次数、请求号不同算同一个原因', () => {
  assert.equal(failureReason('试了 6 次没发出去，已超过有效时间，不再重试。最后一次：HTTP 500'), failureReason('HTTP 500'))
  assert.equal(failureReason('已超过有效时间，没有再发。上一次：HTTP 500'), 'HTTP 500')
  assert.equal(failureReason('HTTP 502：request 7f3a9c21b8d4'), failureReason('HTTP 502：request 91bb02ce77aa'))
  assert.notEqual(failureReason('HTTP 500'), failureReason('HTTP 404'))
  assert.deepEqual(parseFailureSeen('1766000000000'), {}) // 看不懂的旧值当没看过
  assert.deepEqual(parseFailureSeen('坏数据'), {})
})

test('收到失败事件时不拿首屏预置的旧数据', async () => {
  const primer = createBootstrapPrimer({ now: () => 0, setTimeout, clearTimeout })
  await primer.adopt(Promise.resolve({ at: '', since: 0, auth: { initialized: true, authenticated: true }, items: { notifyFailures: { path: '/api/notify/failures', data: { items: [], okAt: {} } } } }))
  assert.deepEqual(primer.take('/api/notify/failures'), { data: { items: [], okAt: {} } }) // 刚打开页面时直接用
  assert.equal(primer.take('/api/notify/failures?live=1'), undefined) // 事件来了要重新请求
  assert.match(readFileSync(new URL('./PriceAlerts.tsx', import.meta.url), 'utf8'), /notify_failed: \(\) => checkPushFailures\(true\)/)
})

test('外壳接了 notify_failed 事件；设置页显示发送记录', () => {
  const read = (file) => readFileSync(new URL(file, import.meta.url), 'utf8')
  assert.match(read('./PriceAlerts.tsx'), /notify_failed/)
  assert.match(read('./settings/NotifyGroup.tsx'), /data-setting-key="notify\.log"/)
})

test('消息中心保留每批日历提醒的完整更正内容', () => {
  const view = readFileSync(new URL('./PriceAlerts.tsx', import.meta.url), 'utf8')
  assert.match(view, /calendar\.map\(\(batch, index\) => <details/)
  assert.match(view, /open=\{index === 0\}/)
  assert.match(view, /batch\.lines\.map\(/)
  assert.doesNotMatch(view, /latest\.lines\.slice/)
})
