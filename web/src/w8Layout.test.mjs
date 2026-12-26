// v5 W8（方案 6.6）：选股、战绩、回测三页的版面约定。页面组件依赖接口与浏览器，这里只核对源码里的结构，
// 行为由 tools/ux-review 的 U6、U7 在测试机上验收。
import assert from 'node:assert/strict'
import test from 'node:test'
import { readFileSync } from 'node:fs'

const src = (file) => readFileSync(new URL(file, import.meta.url), 'utf8')

test('窄幅收益归因轴和矮回撤轴减少刻度并保留零点', () => {
  const review = src('./pages/portfolio/ReviewTab.tsx')
  const mf = src('./pages/strategy/backtest/MultiFactorBacktest.tsx')
  assert.match(review, /xAxis: \{\s*type: 'value', splitNumber: 2, scale: false,\s*axisLabel: \{[^}]+hideOverlap: true/)
  assert.match(mf, /gridIndex: 1, max: 0, splitNumber: 2,[\s\S]*?hideOverlap: true, showMaxLabel: true/)
})

test('选股：方案是一行标签，每个标签只挂一个紧凑战绩徽章；结果表带 screener-result 标记且排在条件区之后、紧跟方案', () => {
  const s = src('./pages/screener/Screener.tsx')
  const presetBlock = src('./pages/screener/PresetBar.tsx')
  assert.equal((presetBlock.match(/api\.presetTracks\(/g) ?? []).length, 1)
  assert.equal((presetBlock.match(/data-ux-block="track-record"/g) ?? []).length, 1)
  assert.doesNotMatch(presetBlock, /<TrackRecordChip\b|api\.trackRecord\(/)
  assert.doesNotMatch(presetBlock, /历史战绩|\{p\.desc\}<\//, '方案说明进悬停（title），不再常驻')
  assert.match(s, /<PresetBar /)
  assert.match(presetBlock, /<\/button>\s*<HoverTip[\s\S]*?<\/HoverTip>[\s\S]*?<details>\s*<summary/, '应用条件、查看口径和展开成绩是独立入口')
  assert.match(s, /data-ux-block="screener-result"/)
  assert.match(s, /data-ux-block="screener-results"/, '保留旧标记，v4 的场景仍按它找')
  assert.ok(s.indexOf('<PresetBar ') < s.indexOf('data-ux-block="screener-result"'))
  assert.doesNotMatch(s, /<PageHelp\b/, '“这页怎么用”按钮改成 PageHeader 的 ⓘ')
  assert.doesNotMatch(s, /type="date"/, '日期统一用 DateField（YYYY-MM-DD）')
})

test('信号表现：表格带 signal-table 标记，表头分“历史回测”“上线以来”两组，页面不再常驻“怎么用这张表”，也没有回测入口和分档', () => {
  const s = src('./pages/strategy/StrategyHome.tsx')
  assert.match(s, /data-ux-block="signal-table"/)
  assert.match(s, /data-ux-block="track-overview"/)
  assert.doesNotMatch(s, /怎么用/)
  // v6-W3（方案 6.4）：页面改名“信号表现”；两组列各自的数字带 data-evidence；“回测一个策略”挪到策略库占位页；择时明细默认折叠。
  assert.match(s, /<PageHeader title="信号表现" page="signals"/)
  assert.match(s, /历史回测（用过去的数据算）/)
  assert.match(s, /上线以来/)
  assert.match(s, /evidence="backtest"/)
  assert.match(s, /evidence="live"/)
  assert.match(s, /<Signals collapsed \/>/)
  assert.doesNotMatch(s, /BacktestEntry|TIER_META|值得信|待观察|不建议参考/)
  const css = src('./pages/strategy/strategy.css')
  assert.match(css, /\.track-overview thead \{[^}]*position: sticky/)
})

test('回测：6 个工作台都套同一个“左参数 + 右结果”骨架，日期统一用 DateField，参网格与母组合懒加载', () => {
  for (const file of ['./pages/strategy/backtest/Backtest.tsx', './pages/strategy/backtest/CustomStrategy.tsx', './pages/strategy/backtest/RotationStrategy.tsx', './pages/strategy/backtest/MultiFactorBacktest.tsx', './pages/strategy/backtest/TemperatureLab.tsx', './pages/strategy/backtest/ComboWorkbench.tsx']) {
    const s = src(file)
    assert.match(s, /<BacktestWorkbench workbench="(thermo|custom|rotation|multifactor|lab|combo)"/, file)
    assert.doesNotMatch(s, /type="date"/, `${file} 还有浏览器原生日期框`)
  }
  // v6-W7：参数网格和母组合只在“高级工具”页（#/strategy/tools）里，旧地址跳到 ?tool=lab|combo。
  const tools = src('./pages/strategy/edit/ToolsPage.tsx')
  assert.match(tools, /const TemperatureLab = lazy\(\(\) => import\('\.\.\/backtest\/TemperatureLab'\)\)/)
  assert.match(tools, /const ComboWorkbench = lazy\(\(\) => import\('\.\.\/backtest\/ComboWorkbench'\)\)/)
  assert.match(tools, /<TemperatureLab \/>/)
  assert.doesNotMatch(src('./pages/strategy/backtest/Backtest.tsx'), /export default function Backtest/, 'v6-W7：旧的“策略回测”页删掉了')
})

test('轮动标的池按“名称 + 代码”显示，多因子只列非 0 的因子', () => {
  const rot = src('./pages/strategy/backtest/RotationStrategy.tsx')
  assert.match(rot, /<SecName code=\{code\} name=\{nameOf\(code\)\} \/>/)
  assert.match(rot, /poolName\(code, indexNames, fundNames\)/, "名称按后端认标的的先后取")
  assert.doesNotMatch(rot, /codes\.split/, '标的池不再是一串代码文本')
  const mf = src('./pages/strategy/backtest/MultiFactorBacktest.tsx')
  assert.match(mf, /visibleFactorKeys\(spec\.weights, extraFactors\)/)
  assert.match(mf, /\+ 加因子/)
  assert.doesNotMatch(mf, /MF_FACTORS\.map\(\(\[key, label\]\) => \(\s*<label/, '不再一排列出全部因子')
})
