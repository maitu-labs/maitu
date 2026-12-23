import test from 'node:test'
import assert from 'node:assert/strict'
import { bigNum, fmtNumber, money, pct, round, signedMoney, signedPct, usdMoney } from './fmt.ts'

test('formatters render missing and non-finite values as em dash', () => {
  for (const value of [null, undefined, NaN, Infinity, -Infinity]) assert.equal(fmtNumber(value), '—')
  assert.equal(pct(null), '—')
  assert.equal(signedPct(undefined), '—')
})

test('formatters use stable numeric and sign conventions', () => {
  assert.equal(fmtNumber(1.236, 2), '1.24')
  assert.equal(pct(0.1234, 1), '12.3%')
  assert.equal(signedPct(-0.012, 1), '-1.2%')
  assert.equal(money(1234.5, 2), '1,234.50')
  assert.equal(bigNum(12345678, 1), '1234.6 万')
  assert.equal(round(1.236, 2), 1.24)
})

test('pct is unsigned while signedPct marks gains with + and leaves zero bare', () => {
  assert.equal(pct(0.0123, 2), '1.23%')
  assert.equal(pct(-0.0123, 2), '-1.23%')
  assert.equal(signedPct(0.0123, 2), '+1.23%')
  assert.equal(signedPct(-0.0123, 2), '-1.23%')
  // 与原 temperature.pct 一致：0 不加正号。
  assert.equal(signedPct(0), '0.0%')
  assert.equal(signedPct(NaN), '—')
  assert.equal(signedPct(0.5), '+50.0%')
})

test('signedMoney marks profits with + and leaves losses, zero and missing values as money does', () => {
  assert.equal(signedMoney(1234.5), '+1,234.50')
  assert.equal(signedMoney(-1234.5), '-1,234.50')
  assert.equal(signedMoney(0), '0.00')
  assert.equal(signedMoney(null), '—')
  assert.equal(signedMoney(NaN), '—')
  assert.equal(signedMoney(12.345, 1), '+12.3')
})

test('money keeps CNY grouping and usdMoney keeps the Polymarket dollar style', () => {
  assert.equal(money(-1234567.891), '-1,234,567.89')
  assert.equal(money(null), '—')
  assert.equal(usdMoney(12.5), '$12.50')
  assert.equal(usdMoney(-12.5), '−$12.50')
  assert.equal(usdMoney(0), '$0.00')
  assert.equal(usdMoney(1234.5), '$1234.50')
  assert.equal(usdMoney(0.123, 3), '$0.123')
  assert.equal(usdMoney(undefined), '—')
})

// v4 P18（复评 P2-7）：加密页时间按北京时间（不随开发机或浏览器时区）。
test('beijingStamp formats epoch ms in Asia/Shanghai', async () => {
  const { beijingStamp } = await import('./fmt.ts')
  const t = Date.UTC(2026, 11, 11, 19, 0) // UTC 19:00 = 北京 12-12 03:00
  assert.equal(beijingStamp(t), '2026-12-12 03:00')
  assert.equal(beijingStamp(t, true), '2026-12-12')
  assert.equal(beijingStamp(Date.UTC(2026, 11, 11, 16, 0)), '2026-12-12 00:00')
  assert.equal(beijingStamp(Number.NaN), '—')
})

test('crypto page does not format times as UTC', async () => {
  const { readFileSync } = await import('node:fs')
  const src = readFileSync(new URL('./pages/crypto/Crypto.tsx', import.meta.url), 'utf8')
  assert.doesNotMatch(src, /toISOString\(\)\.slice/)
  assert.doesNotMatch(src, /tz: 0\b/)
})
