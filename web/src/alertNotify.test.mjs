import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { alertJumpLabel, alertWatchHref } from './alertNotify.ts'

// v7 N2（X12 触发部分）：告警触发的站内提示、系统通知都能点进该证券的看盘页。
test('alert jumps: A shares and ETFs open the watch page, crypto opens its market page, bad codes go nowhere', () => {
  assert.match(alertWatchHref('stock', '600519'), /^#\/.*600519/)
  assert.match(alertWatchHref('stock', '600519'), /kind=stock/)
  assert.match(alertWatchHref('fund', '510300'), /kind=fund/)
  assert.match(alertWatchHref('crypto', 'BTCUSDT'), /crypto.*symbol=BTCUSDT/)
  assert.equal(alertWatchHref('stock', '6005'), '')
  assert.equal(alertWatchHref('crypto', 'btc usdt'), '')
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
