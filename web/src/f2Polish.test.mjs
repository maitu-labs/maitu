// v5 F2（复评报告 2026-12-19-v5-final.md 第 4 节 P2）：收尾修复的版面约定。页面组件依赖接口与浏览器，
// 这里只核对源码里的结构，行为由 tools/ux-review 在测试机上验收。
import assert from 'node:assert/strict'
import test from 'node:test'
import { readFileSync } from 'node:fs'

const src = (file) => readFileSync(new URL(file, import.meta.url), 'utf8')

test('P2-3 Polymarket：标题用 PageHeader 的 ⓘ，没有独立的“这页怎么用”；没有模拟账户时权益卡换成一行入口', () => {
  const s = src('./PredictHome.tsx')
  assert.doesNotMatch(s, /<PageHelp\b/, '“这页怎么用”按钮改成标题 ⓘ（D2d）')
  assert.equal((s.match(/<PageHeader title="Polymarket 预测市场" page="predict"/g) ?? []).length, 2, '未配置与已配置两处都用 PageHeader')
  assert.match(s, /const noSimAccount = !!simSummary && simSummary\.accounts\.length === 0/)
  assert.match(s, /\{!noSimAccount && <button/, '没有账户时不画“$0.00 · 0 个模拟账户”的卡')
  assert.match(s, /noSimAccount && \([\s\S]{0,200}data-ux-block="predict-sim-entry"/, '换成一行入口')
})
