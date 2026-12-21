import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { alertJumpLabel } from './alertNotify.ts'
import { alertTargetHref } from './alertTargetModel.ts'

// v7 N2（X12 触发部分）：告警触发的站内提示、系统通知都能点进该证券的看盘页；去处用 W3 的 alertTargetHref（只留一个函数）。
test('alert jumps: A shares and ETFs open the watch page, crypto opens its market page, bad codes go nowhere', () => {
  assert.match(alertTargetHref('stock', '600519'), /^#\/.*600519/)
  assert.match(alertTargetHref('stock', '600519'), /kind=stock/)
  assert.match(alertTargetHref('fund', '510300'), /kind=fund/)
  assert.match(alertTargetHref('crypto', 'BTCUSDT'), /crypto.*symbol=BTCUSDT/)
  assert.equal(alertTargetHref('stock', '6005'), '')
  assert.equal(alertTargetHref('crypto', 'btc usdt'), '')
  assert.equal(alertJumpLabel('stock'), '去看盘')
  assert.equal(alertJumpLabel('crypto'), '去行情')
})

test('alert trigger toast carries a jump button; live triggers also go to system notifications, refilled ones do not', () => {
  const src = readFileSync(new URL('./PriceAlerts.tsx', import.meta.url), 'utf8')
  assert.match(src, /toast\.info\(entry\.message, href \? \{ action: \{ label: alertJumpLabel\(entry\.kind\), onClick: \(\) => \{ location\.hash = href \} \}/)
  assert.match(src, /if \(!live\) return/)
  assert.match(src, /sys\.show\(alertNoticeContent\(entry\), `alert-\$\{entry\.id\}`/)
  assert.match(src, /for \(const entry of missed\.slice\(-3\)\) announce\(entry, false\)/)
  assert.match(src, /alert_triggered: \(entry\) => \{[\s\S]*?announce\(entry, true\)/)
})

test('alert trigger uses W3 alertTargetHref; no second copy of the jump rule', () => {
  const src = readFileSync(new URL('./PriceAlerts.tsx', import.meta.url), 'utf8')
  assert.match(src, /const href = alertTargetHref\(entry\.kind, entry\.code\)/)
  const mod = readFileSync(new URL('./alertNotify.ts', import.meta.url), 'utf8')
  assert.doesNotMatch(mod, /export function alertWatchHref/)
})
