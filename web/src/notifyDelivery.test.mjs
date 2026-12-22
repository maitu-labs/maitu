import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { deliveryView, failureNotice } from './notifyDelivery.ts'

const row = (over) => ({ id: 1, category: 'alert', channelId: 1, channel: '飞书机器人', title: '盯盘告警 · 苹果 AAPL', status: 'sent', attempts: 1, createdAt: 1000, updatedAt: 1000, nextAt: 0, expiresAt: 0, ...over })

test('发送记录：成功、重试后成功、等待重试、放弃', () => {
  assert.deepEqual(deliveryView(row({})), { tone: 'ok', text: '已发出', detail: '' })
  assert.equal(deliveryView(row({ attempts: 3 })).detail, '第 3 次发出')
  const retry = deliveryView(row({ status: 'pending', error: 'HTTP 500', nextAt: Date.UTC(2026, 11, 22, 14, 0, 10) }))
  assert.deepEqual(retry, { tone: 'warn', text: '22:00:10 重试', detail: '第 1 次失败：HTTP 500' })
  assert.equal(deliveryView(row({ status: 'pending', attempts: 0 })).text, '等待发送')
  const failed = deliveryView(row({ status: 'failed', error: '飞书返回错误 19001：invalid' }))
  assert.deepEqual(failed, { tone: 'bad', text: '没发出去', detail: '飞书返回错误 19001：invalid' })
  assert.equal(deliveryView(row({ status: 'failed', attempts: 6, error: '试了 6 次没发出去，已超过有效时间，不再重试。最后一次：HTTP 500' })).detail.match(/6 次/g).length, 1)
})

test('没发出去的站内提示：只提示没看过的，多条合成一条', () => {
  const a = row({ id: 1, status: 'failed', updatedAt: 100 }), b = row({ id: 2, status: 'failed', updatedAt: 200, title: '策略收盘信号 · 双均线' })
  assert.equal(failureNotice([], 0), null)
  assert.deepEqual(failureNotice([a], 0), { text: '没推送到「飞书机器人」：盯盘告警 · 苹果 AAPL', seen: 100 })
  assert.deepEqual(failureNotice([a, b], 0), { text: '有 2 条消息没推送出去，最近一条：策略收盘信号 · 双均线', seen: 200 })
  assert.equal(failureNotice([a, b], 200), null)
  assert.equal(failureNotice([a, b], 100).text, '没推送到「飞书机器人」：策略收盘信号 · 双均线')
})

test('外壳接了 notify_failed 事件；设置页显示发送记录', () => {
  const read = (file) => readFileSync(new URL(file, import.meta.url), 'utf8')
  assert.match(read('./PriceAlerts.tsx'), /notify_failed/)
  assert.match(read('./settings/NotifyGroup.tsx'), /data-setting-key="notify\.log"/)
})
