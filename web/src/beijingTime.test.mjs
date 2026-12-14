// 全站时刻按北京时间显示，不跟浏览器时区。
// 回归：数据健康页任务卡“开始于 06:31:32”，服务端时刻实为北京时间 22:31:32（UTC−8 的浏览器按本地时区格式化所致）。
// 这里把进程时区设成 UTC−8，等同于复现那台浏览器的环境。
process.env.TZ = 'America/Los_Angeles'

import test from 'node:test'
import assert from 'node:assert/strict'
import { readdirSync, readFileSync, statSync } from 'node:fs'
import { join, relative } from 'node:path'
import { fileURLToPath } from 'node:url'
import { beijingStamp, bjAxisLabel, bjClock, bjDate, bjDateTime } from './fmt.ts'
import { clockText } from './pages/today/todayModel.ts'

// 测试机实测的两种接口时间串：/api/jobs/current 带 +08:00 与纳秒，/api/jobs 是 UTC 的 Z 串。
const CURRENT_JOB = '2026-12-14T22:31:32.598105565+08:00'
const JOB_LIST = '2026-12-14T14:31:32Z'

test('environment really is UTC-8, where toLocaleTimeString reproduces the bug', () => {
  assert.equal(new Date(CURRENT_JOB).getTimezoneOffset(), 480)
  assert.equal(new Date(CURRENT_JOB).toLocaleTimeString('zh-CN', { hour12: false }), '06:31:32')
})

test('bjClock renders Beijing wall clock regardless of the browser time zone', () => {
  assert.equal(bjClock(CURRENT_JOB), '22:31:32')
  assert.equal(bjClock(JOB_LIST), '22:31:32')
  assert.equal(bjClock(Date.parse(JOB_LIST)), '22:31:32')
  assert.equal(bjClock(new Date(JOB_LIST)), '22:31:32')
  assert.equal(bjClock(JOB_LIST, false), '22:31')
})

test('bjDateTime / bjDate cross midnight into the next Beijing day without "24:00"', () => {
  assert.equal(bjDateTime('2026-12-14T16:00:00Z'), '2026-12-15 00:00:00')
  assert.equal(bjClock('2026-12-14T16:00:00Z'), '00:00:00')
  assert.equal(bjDateTime('2026-12-14T16:05:09Z', { year: false }), '12-15 00:05:09')
  assert.equal(bjDateTime('2026-12-14T16:05:09Z', { year: false, seconds: false }), '12-15 00:05')
  assert.equal(bjDateTime(JOB_LIST, { seconds: false }), '2026-12-14 22:31')
  assert.equal(bjDate('2026-12-14T15:59:59Z'), '2026-12-14')
  assert.equal(bjDate('2026-12-14T16:00:00Z'), '2026-12-15')
  assert.equal(beijingStamp(Date.parse('2026-12-14T16:00:00Z')), '2026-12-15 00:00')
  assert.equal(beijingStamp(Date.parse('2026-12-14T16:00:00Z'), true), '2026-12-15')
})

test('invalid or missing input renders an em dash', () => {
  for (const v of [null, undefined, '', 'not a time', NaN, Infinity]) {
    assert.equal(bjClock(v), '—')
    assert.equal(bjDateTime(v), '—')
    assert.equal(bjDate(v), '—')
  }
  assert.equal(beijingStamp(NaN), '—')
})

test('bjAxisLabel shows dates at Beijing midnight and clock times otherwise', () => {
  assert.equal(bjAxisLabel(Date.parse('2026-12-14T16:00:00Z')), '12-15')
  assert.equal(bjAxisLabel(Date.parse(JOB_LIST)), '22:31')
  assert.equal(bjAxisLabel(Date.parse(JOB_LIST), true), '12-14 22:31')
  assert.equal(bjAxisLabel(NaN), '')
})

test('clockText converts zoned timestamps to Beijing time and keeps zone-less ones as is', () => {
  assert.equal(clockText(JOB_LIST, '2026-12-14'), '22:31:32')
  assert.equal(clockText('2026-12-14T16:00:03Z', '2026-12-14'), '12-15 00:00')
  assert.equal(clockText(CURRENT_JOB, '2026-12-14'), '22:31:32')
  assert.equal(clockText('2026-12-10 15:00:03', '2026-12-11'), '12-10 15:00')
})

// 源码守卫：非测试源码里不再出现跟浏览器时区走的时刻格式化（数字的 toLocaleString 不受限）。
const SRC = fileURLToPath(new URL('.', import.meta.url))
function sources(dir) {
  return readdirSync(dir).flatMap((name) => {
    const p = join(dir, name)
    if (statSync(p).isDirectory()) return sources(p)
    return /\.(ts|tsx)$/.test(name) && !/\.test\./.test(name) && !name.endsWith('.d.ts') ? [p] : []
  })
}
const BROWSER_TZ = /toLocaleTimeString\(|toLocaleDateString\(|\.get(Hours|Minutes|Seconds)\(\)|new Date\([^)]*\)\.toLocaleString\(/

test('no source formats instants with the browser time zone', () => {
  const offenders = []
  for (const file of sources(SRC)) {
    readFileSync(file, 'utf8').split('\n').forEach((line, i) => {
      if (BROWSER_TZ.test(line) && !line.includes('timeZone')) offenders.push(`${relative(SRC, file)}:${i + 1}: ${line.trim().slice(0, 120)}`)
    })
  }
  assert.deepEqual(offenders, [], `用 fmt.ts 的 bjClock / bjDateTime 按北京时间显示：\n${offenders.join('\n')}`)
})

// ECharts 的时间轴（type: 'time'）刻度、tooltip 标题和 dataZoom 滑块标签默认都按浏览器时区格式化：
// 用到时间轴的文件要给刻度配 bjAxisLabel，给 slider 配 labelFormatter（部署后复核发现滑块标签仍是本地时区）。
test('ECharts time axes format ticks and dataZoom slider labels in Beijing time', () => {
  const offenders = []
  for (const file of sources(SRC)) {
    const src = readFileSync(file, 'utf8')
    if (!/type: 'time'/.test(src)) continue
    const name = relative(SRC, file)
    const visibleAxis = src.split('\n').some((l) => /type: 'time'/.test(l) && !/show: false/.test(l))
    if (visibleAxis && !src.includes('bjAxisLabel')) offenders.push(`${name}: visible time axis without bjAxisLabel`)
    src.split('\n').forEach((line, i) => {
      if (/type: 'slider'/.test(line) && !line.includes('labelFormatter')) offenders.push(`${name}:${i + 1}: slider dataZoom without labelFormatter`)
    })
  }
  assert.deepEqual(offenders, [], offenders.join('\n'))
})
