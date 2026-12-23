// v7-W3（方案 2.1、5.4、8.3）：断头路接上、设告警弹窗。纯逻辑在 alertTargetModel / eventCalendarRecent / trackOverviewModel 的测试里，
// 这里按源码检查接线：链接确实挂上了、推送列去掉了、触发提示（toast）那一段由 N2 接手（带“去看盘”）。
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'

const src = (path) => readFileSync(new URL(path, import.meta.url), 'utf8')

test('日历表里的证券带看盘链接，空态回落近 14 天', () => {
  const s = src('./pages/news/EventCalendar.tsx')
  assert.match(s, /<SecName [^>]*href=\{eventQuoteHref\(item\) \|\| undefined\}/)
  assert.match(s, /recentPastEvents\(items, today\)/)
  assert.match(s, /近 \{RECENT_DAYS\} 天已发生/)
})

test('估值雷达：气泡点击与表行名称进指数看盘，ETF 来自接口不另写映射', () => {
  const s = src('./pages/research/ValuationPage.tsx')
  assert.match(s, /onReady=\{bindRadarClick\}/)
  // 看盘页打不开的指数（接口 watchable=false，如 000922）不做成链接，气泡也不带代码（评审第 4 条）。
  assert.match(s, /<SecName code=\{x\.code\} name=\{x\.name\} kind="index"[^>]*href=\{\(x as RadarRowETF\)\.watchable \? radarIndexHref\(x\.code\)/)
  assert.match(s, /code: \(x as RadarRowETF\)\.watchable \? x\.code : ''/)
  assert.match(s, /\(x as RadarRowETF\)\.etf/)
  assert.doesNotMatch(s, /'000905': '510500'|INDEX_ETF/)
})

test('看盘行业标签进云图定位本股，概念标签保持文字', () => {
  const s = src('./pages/watch/StockBoardTags.tsx')
  assert.match(s, /<a className="tag tag-muted[^"]*" href=\{pageHref\('cloud', \{ code \}\)\}/)
  assert.match(s, /tags\.visible\.map\(\(name, index\) => <span /)
})

test('信号表现：名称是链接，独立的推送列去掉，开关在行尾', () => {
  const s = src('./pages/strategy/StrategyHome.tsx')
  assert.match(s, /<SignalName row=\{row\} \/>/)
  assert.doesNotMatch(s, /scope="col">推送<\/th>/)
  assert.match(s, /trailing=\{push\}/)
  assert.match(s, /const COLS = 8/)
})

test('设告警：现价一行、5 个预设、规则名称在前带距触发、触发记录整行可点；触发提示 toast 不动', () => {
  const s = src('./PriceAlerts.tsx')
  assert.match(s, /data-alert-part="quote"/)
  assert.match(s, /PRICE_PRESETS\.map/)
  assert.match(s, /<AlertTargetName kind=\{item\.kind\}/)
  assert.match(s, /<RuleDistance rule=\{item\}/)
  assert.match(s, /约 30 秒刷新一次/)
  assert.match(s, /<AlertLogRow item=\{item\} \/>/)
  // 弹窗的现价走行情订阅；规则表批量取（不占推流单连接 80 只的名额）。
  assert.match(s, /function useDialogQuote[\s\S]*?useQuoteFeed\(cn \? \[cn\] : \[\]\)/)
  assert.match(s, /addEventListener\('hashchange', onClose\)/)
  // 推流断开时弹窗现价变灰并写明停在哪一刻（v7 跨包约定）。
  assert.match(s, /stalledNote\(streamStatus, formQuote\.time\)/)
  // v7 N2 接手了触发提示那一段：仍是 toast.info(entry.message)，另带“去看盘”按钮（见 alertNotify.test.mjs）。
  assert.match(s, /toast\.info\(entry\.message[,)]/)
})

test('研究笔记：绑定对象用证券搜索，不再手敲 stock:600519', () => {
  const s = src('./pages/notes/NotesPage.tsx')
  assert.match(s, /<NoteTargetPicker target=\{editing\.target\}/)
  assert.match(s, /api\.searchSecurities\(kw\)/)
  assert.doesNotMatch(s, /绑定对象（如 stock:600519/)
})
