// v5 W8（方案 6.6）：选股、战绩、回测三页的版面约定。页面组件依赖接口与浏览器，这里只核对源码里的结构，
// 行为由 tools/ux-review 的 U6、U7 在测试机上验收。
import assert from 'node:assert/strict'
import test from 'node:test'
import { readFileSync } from 'node:fs'

const src = (file) => readFileSync(new URL(file, import.meta.url), 'utf8')

test('选股：方案是一行标签，每个标签只挂一个紧凑战绩徽章；结果表带 screener-result 标记且排在条件区之后、紧跟方案', () => {
  const s = src('./Screener.tsx')
  const presetBlock = s.slice(s.indexOf('data-ux-block="preset"'), s.indexOf('data-ux-block="preset"') + 600)
  assert.equal((presetBlock.match(/<TrackRecordChip\b/g) ?? []).length, 1)
  assert.match(presetBlock, /<TrackRecordChip kind="screener" subject=\{p\.id\} compact \/>/)
  assert.doesNotMatch(presetBlock, /历史战绩|\{p\.desc\}<\//, '方案说明进悬停（title），不再常驻')
  assert.match(s, /data-ux-block="screener-result"/)
  assert.match(s, /data-ux-block="screener-results"/, '保留旧标记，v4 的场景仍按它找')
  assert.ok(s.indexOf('data-ux-block="preset"') < s.indexOf('data-ux-block="screener-result"'))
  assert.doesNotMatch(s, /<PageHelp\b/, '“这页怎么用”按钮改成 PageHeader 的 ⓘ')
  assert.doesNotMatch(s, /type="date"/, '日期统一用 DateField（YYYY-MM-DD）')
})

test('战绩：表格带 signal-table 标记，页面不再常驻“怎么用这张表”', () => {
  const s = src('./pages/strategy/StrategyHome.tsx')
  assert.match(s, /data-ux-block="signal-table"/)
  assert.match(s, /data-ux-block="track-overview"/)
  assert.doesNotMatch(s, /怎么用/)
  assert.match(s, /<PageHeader title="信号战绩" page="signals"/)
  const css = src('./pages/strategy/strategy.css')
  assert.match(css, /\.track-overview thead th \{[^}]*position: sticky/)
})
