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
  assert.equal(alertJumpLabel('crypto'), '去现货')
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
  assert.match(src, /const href = alertTargetHref\(entry\.kind, entry\.code, entry\.id\)/)
  assert.match(src, /alertTargetHref\(item\.kind, item\.code, item\.id\)/)
  const mod = readFileSync(new URL('./alertNotify.ts', import.meta.url), 'utf8')
  assert.doesNotMatch(mod, /export function alertWatchHref/)
})

// v8-G4：美股告警的触发提示进美股页；设告警弹窗对美股只给价格、涨跌幅两种指标，并常驻“仅美股常规时段监控”。
test('US alert jumps to the US page and the dialog says it only watches the regular session', () => {
  assert.equal(alertJumpLabel('us'), '去美股页')
  assert.match(alertTargetHref('us', 'AAPL'), /^#\/us/)
  const src = readFileSync(new URL('./PriceAlerts.tsx', import.meta.url), 'utf8')
  assert.match(src, /kind === 'us' && <p [^>]*data-alert-part="us-session">\{US_SESSION_NOTE\}<\/p>/)
  assert.match(src, /alertMetricsFor\(kind\)\.map/)
  assert.match(src, /item\.kind === 'us' && <span [^>]*>仅常规时段<\/span>/)
  assert.match(src, /target\?\.kind === 'us'.*target\.name !== target\.code.*\{target\.code\}/)
  assert.match(src, /data-alert-part="us-risk">\s*按保存时的价格固定监控/)
})

// v8-G4 跟进：美股页报价头挂上“设告警”（和 A 股、加密报价头同位），报价头常驻按钮 2 → 3 个。
test('US quote header mounts the set-alert button next to watch', () => {
  const src = readFileSync(new URL('./pages/us/USTerminal.tsx', import.meta.url), 'utf8')
  assert.match(src, /import \{ USAlertButton \} from '\.\/USAlertButton'/)
  assert.match(src, /<div className="us-qhead-act">[\s\S]*?加自选[\s\S]*?<USAlertButton code=\{code\} name=\{name\} \/>[\s\S]*?交易规则/)
})

// 1280 宽时三个按钮放不下，报价头会折成两行：1366 以下“设告警”只留图标（与加密报价头同一写法）。
test('US set-alert button shrinks to an icon below 1366px so the quote header stays on one line', () => {
  const src = readFileSync(new URL('./pages/us/USAlertButton.tsx', import.meta.url), 'utf8')
  assert.match(src, /max-\[1366px\]:text-\[0px\]/)
  assert.match(src, /title="设价格告警"/)
})
