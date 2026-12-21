import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { STALL_MS, agoText, hasMarketTopic, marketStalledMs, spanText, streamDotView } from './streamDotModel.ts'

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
  assert.match(src, /className=\{`stream-dot stream-dot-\$\{dot\.tone\}`\} data-stream-status=\{streamStatus\} data-stream-tone=\{dot\.tone\}/)
  // Fable 评审 #158 建议 5：悬停用站内 HoverTip（键盘聚焦也能看到），不再用原生 title
  assert.match(src, /<HoverTip focusable=\{false\} tipId=\{tipId\}/)
  assert.match(src, /aria-describedby=\{open \? undefined : tipId\}/)
  assert.doesNotMatch(src, /title=\{`消息中心/)
  assert.match(src, /trading: market\?\.phase === 'open', marketTopics: hasMarketTopic\(streamHub\.debug\(\)\.topics\)/)
  assert.doesNotMatch(src, /new EventSource/)
})

// Fable 评审 #158 建议 2：网络半断时浏览器可以很久不报错。交易时段订了行情、却超过 30 秒没收到行情事件时点变黄。
test('connected but no market push for 30 s during trading turns the dot yellow', () => {
  assert.equal(STALL_MS, 30_000)
  assert.equal(hasMarketTopic(['news', 'alerts']), false)
  assert.equal(hasMarketTopic(['news', 'quote:stock:600519']), true)
  assert.equal(hasMarketTopic(['home']), true)
  const ctx = { trading: true, marketTopics: true }
  const base = { status: 'connected', since: NOW - 10 * 60_000, lastAt: { quote: NOW - 45_000, news: NOW - 5_000 }, failures: 0 }
  const v = streamDotView(base, NOW, ctx)
  assert.equal(v.tone, 'warn')
  assert.equal(v.label, '已连接，但行情没有更新')
  assert.match(v.lines[3], /^行情 45 秒未更新：连接可能半断/)
  // 不在交易时段、没订行情、刚连上不到 30 秒、行情刚到：都还是绿
  assert.equal(streamDotView(base, NOW, { trading: false, marketTopics: true }).tone, 'ok')
  assert.equal(streamDotView(base, NOW, { trading: true, marketTopics: false }).tone, 'ok')
  assert.equal(streamDotView({ ...base, since: NOW - 10_000, lastAt: {} }, NOW, ctx).tone, 'ok', '从连上那一刻算起')
  assert.equal(streamDotView({ ...base, lastAt: { tick: NOW - 3_000 } }, NOW, ctx).tone, 'ok', '任何一类行情推送都算')
  assert.equal(marketStalledMs({ ...base, status: 'reconnecting' }, NOW, ctx), 0, '断开时按断开显示，不重复报')
  assert.equal(streamDotView(base, NOW).tone, 'ok', '不传交易时段信息时不判')
})
