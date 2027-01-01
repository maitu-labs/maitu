import '../../test/registerTsx.mjs'
import test from 'node:test'
import assert from 'node:assert/strict'
import React from 'react'
import { renderToStaticMarkup } from 'react-dom/server'

const { WatchList } = await import('./LowerPanels.tsx')

test('名单、行情和名次常显，样本和上线记录只在展开内，证券与方案分开跳转', () => {
  const item = {
    code: '601997', name: '贵阳银行', preset: 'big-value', presetLabel: '便宜的大公司',
    newEntry: false, rank: 1, tradeDate: '2026-12-31', pct: 0.025,
    track: { excessCAGR: 0.086, from: '2024-01-02', to: '2026-12-30', rebalances: 36, updating: true, liveAvailable: true, liveN: 0 },
  }
  const items = [item, { ...item, code: '601456', name: '国联民生', newEntry: true, rank: 4 }]
  const html = renderToStaticMarkup(React.createElement(WatchList, { initial: { sufficient: true, items, minSamples: 30 } }))
  assert.match(html, /<details><summary[^]*便宜的大公司[^]*回测年化超额 \+8.6 点[^]*<\/summary>[^]*2024–2026 · 36 期 · 沪深300 全收益[^]*上线 20 日 · 暂无到期[^]*href="#\/strategy\/signals\?preset=big-value"[^]*核对上线记录[^]*<\/details>/)
  assert.match(html, /12-31 名单[^]*回测截至 2026-12-30，正在更新[^]*行情/)
  assert.match(html, /href="[^"]*601997"[^]*贵阳银行[^]*601997[^]*第 1[^]*\+2.50%[^]*国联民生[^]*新进 · 第 4/)
  assert.doesNotMatch(html, /0\/30|新进 · 第 1/)
})
