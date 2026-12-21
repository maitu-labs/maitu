import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { agoText, spanText, streamDotView } from './streamDotModel.ts'

const NOW = Date.parse('2026-12-21T09:20:00Z') // 北京时间 17:20:00

// v7 N3：顶栏铃铛上的推送连接状态点（主人 12-21）。
test('stream dot: colour by status; hover lines say how, when the last push came, and how long it has been down', () => {
  const ok = streamDotView({ status: 'connected', since: NOW - 125_000, lastAt: { news: NOW - 30_000, quote: NOW - 2_000 }, failures: 0 }, NOW)
  assert.equal(ok.tone, 'ok')
  assert.equal(ok.label, '已连接')
  assert.match(ok.lines[0], /SSE.*资讯、告警和行情共用这一条连接/)
  assert.equal(ok.lines[1], '最近一次收到资讯推送：17:19:30（30 秒前）')
  assert.equal(ok.lines[2], '最近一次收到行情推送：17:19:58（2 秒前）')
  assert.equal(ok.lines[3], '已连上 2 分 5 秒')

  const re = streamDotView({ status: 'reconnecting', since: NOW - 40_000, lastAt: {}, failures: 2 }, NOW)
  assert.equal(re.tone, 'warn')
  assert.equal(re.lines[1], '还没有收到资讯推送')
  assert.equal(re.lines[2], '这一页还没有收到行情推送')
  // 首页指数（home）也算行情推送；取各类行情里最新的一次
  const home = streamDotView({ status: 'connected', since: NOW, lastAt: { home: NOW - 5_000, quote: NOW - 60_000 }, failures: 0 }, NOW)
  assert.equal(home.lines[2], '最近一次收到行情推送：17:19:55（5 秒前）')
  assert.match(re.lines[3], /已断开 40 秒，正在自动重连（第 2 次失败后）/)

  const off = streamDotView({ status: 'offline', since: NOW - 7 * 60_000, lastAt: { news: NOW - 8 * 60_000 }, failures: 3 }, NOW)
  assert.equal(off.tone, 'bad')
  assert.match(off.lines[3], /已断开 7 分 0 秒：新资讯暂停弹出，铃铛数字每 2 分钟刷新一次/)
  // 断开时长从离开“已连接”算起（含前面重连失败的那几秒），不是从进入离线算起
  assert.match(streamDotView({ status: 'offline', since: NOW - 60_000, downSince: NOW - 75_000, lastAt: {}, failures: 3 }, NOW).lines[3], /^已断开 1 分 15 秒/)
  assert.equal(streamDotView({ status: 'idle', since: NOW, lastAt: {}, failures: 0 }, NOW).tone, 'idle')
  assert.equal(streamDotView({ status: 'connecting', since: NOW - 3000, lastAt: {}, failures: 0 }, NOW).tone, 'warn')

  assert.equal(agoText(NOW - 90 * 60_000, NOW), '1 小时 30 分钟前')
  assert.equal(spanText(3 * 3600_000 + 5 * 60_000), '3 小时 5 分')
})

test('the dot sits on the bell and reuses the shared stream status (no second connection)', () => {
  const src = readFileSync(new URL('./MessageCenter.tsx', import.meta.url), 'utf8')
  assert.match(src, /const streamStatus = useStreamStatus\(\)/)
  assert.match(src, /streamDotView\(streamHub\.stats\(\)/)
  assert.match(src, /className=\{`stream-dot stream-dot-\$\{dot\.tone\}`\} data-stream-status=\{streamStatus\}/)
  assert.doesNotMatch(src, /new EventSource/)
})
