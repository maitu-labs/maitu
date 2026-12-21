import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { healthCheckedText } from './dataCheckedText.ts'

// v7 W1（X8）：数据健康页头拆成“日线应至 … · 检查于 hh:mm”，检查时间来自接口的 generatedAt（UTC），按北京时间显示。
test('data health header: expected trading day and check time are two things', () => {
  const now = new Date('2026-12-21T01:30:00Z') // 北京时间 09:30
  assert.equal(healthCheckedText({ expected: '2026-12-18', generatedAt: '2026-12-21T01:28:09Z' }, now), '日线应至 12-18 · 检查于 09:28')
  assert.equal(healthCheckedText({ expected: '2026-12-18', generatedAt: '2026-12-20T13:05:00Z' }, now), '日线应至 12-18 · 检查于 12-20 21:05')
  assert.equal(healthCheckedText({ expected: '2026-12-18' }, now), '日线应至 12-18')
  assert.equal(healthCheckedText(null, now), '')
})

test('DataPage header uses the check time, not the expected day, after “检查于”', () => {
  const src = readFileSync(new URL('./DataPage.tsx', import.meta.url), 'utf8')
  assert.match(src, /healthCheckedText\(health\)/)
  assert.doesNotMatch(src, /检查于 \{health\.expected\}/)
})
