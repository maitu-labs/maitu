import './test/registerTsx.mjs'
import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import React from 'react'
import ReactDOMServer from 'react-dom/server'
import { claimHintScope, clearHintDismissed, dismissHint, HINT_DISMISS_KEY, hintDismissed } from './channelHintPrefs.ts'
import { channelHint, firstChannelKind } from './notifyChannel.ts'
import { SETTING_ITEMS } from './settings/settingsIndex.ts'

const { ChannelHintView } = await import('./ui/ChannelHint.tsx')
const html = (props) => ReactDOMServer.renderToStaticMarkup(React.createElement(ChannelHintView, props))
const status = (state, over = {}) => ({ state, usable: state === 'ready' ? 1 : 0, opsAlerts: true, newsPush: true, ...over })
const FEATURES = ['alert', 'news', 'strategy', 'timing', 'auto', 'pmProposal']

test('没有渠道、都停用、都发不了、最近都没发出去：每类提醒都提示，链接都指向机器人设置', () => {
  for (const feature of FEATURES) {
    for (const state of ['none', 'disabled', 'broken', 'failing']) {
      const hint = channelHint(feature, status(state))
      assert.equal(hint?.reason, state, `${feature}/${state}`)
      assert.equal(hint.settingKey, 'notify.channels')
      assert.ok(`${hint.text} · ${hint.action}`.length <= 30, `${feature}/${state} 太长：${hint.text} · ${hint.action}`)
    }
  }
  assert.equal(channelHint('alert', status('none')).text, '只在页面打开时提醒')
  assert.equal(channelHint('alert', status('none')).action, '去配置手机推送')
  assert.match(channelHint('alert', status('disabled')).action, /停用.*启用/)
})

test('有能用的渠道就不提示；状态没读到也不提示', () => {
  for (const feature of FEATURES) {
    assert.equal(channelHint(feature, status('ready')), null)
    assert.equal(channelHint(feature, undefined), null)
    assert.equal(channelHint(feature, null), null)
  }
})

test('勾了提案推送但总开关关着：指向总开关；资讯推送没开是用户自己的选择，不提示', () => {
  const off = status('ready', { opsAlerts: false, newsPush: false })
  assert.equal(channelHint('pmProposal', off).settingKey, 'notify.opsAlerts')
  for (const feature of ['alert', 'news', 'strategy', 'timing', 'auto']) assert.equal(channelHint(feature, off), null)
  // 没有渠道时先说渠道，不说开关
  assert.equal(channelHint('pmProposal', status('none', { opsAlerts: false })).reason, 'none')
  for (const state of ['none', 'disabled', 'broken', 'failing']) assert.equal(channelHint('news', status(state, { newsPush: false })), null, state)
})

test('出厂状态（没有机器人、资讯推送关、运维告警关）：资讯不提示，告警照常提示', () => {
  const factory = { state: 'none', usable: 0, opsAlerts: false, newsPush: false }
  assert.equal(channelHint('news', factory), null)
  assert.equal(html({ feature: 'news', status: factory }), '')
  assert.equal(channelHint('alert', factory).reason, 'none')
  assert.equal(channelHint('news', { ...factory, newsPush: true }).reason, 'none') // 打开了却没有机器人才提示
})

const memory = () => { const m = new Map(); return { getItem: (k) => m.get(k) ?? null, setItem: (k, v) => { m.set(k, v) }, removeItem: (k) => { m.delete(k) } } }

test('不再提示：按“功能 + 原因”记住，原因变了重新出现，不影响别的功能', () => {
  const s = memory()
  assert.equal(hintDismissed('alert', 'none', s), false)
  dismissHint('alert', 'none', s)
  assert.equal(hintDismissed('alert', 'none', s), true)
  assert.equal(hintDismissed('alert', 'disabled', s), false)
  assert.equal(hintDismissed('strategy', 'none', s), false)
  dismissHint('strategy', 'none', s)
  assert.equal(hintDismissed('alert', 'none', s), true)
  clearHintDismissed('alert', s) // 恢复正常后忘掉，再坏要重新提示；别的功能不受影响
  assert.equal(hintDismissed('alert', 'none', s), false)
  assert.equal(hintDismissed('strategy', 'none', s), true)
  s.setItem(HINT_DISMISS_KEY, '坏数据')
  assert.equal(hintDismissed('alert', 'none', s), false)
})

test('多条策略只在一条上提示；原因变了重新选一条', () => {
  const s = memory()
  assert.equal(claimHintScope('strategy', 'none', '1', s), true)
  assert.equal(claimHintScope('strategy', 'none', '2', s), false)
  assert.equal(claimHintScope('strategy', 'none', '1', s), true)
  assert.equal(claimHintScope('strategy', 'broken', '2', s), true)
})

test('提示去的设置项都登记过', () => {
  const keys = new Set(SETTING_ITEMS.map((item) => item.key))
  for (const key of ['notify.channels', 'notify.opsAlerts']) assert.ok(keys.has(key), key)
})

test('渲染：一行短句加直达链接，解释在悬浮里；配好后什么都不输出', () => {
  const markup = html({ feature: 'alert', status: status('none') })
  assert.match(markup, /data-channel-hint="alert"/)
  assert.match(markup, /只在页面打开时提醒 · <a [^>]*href="#\/system\/settings\?item=notify\.channels"[^>]*>去配置手机推送<\/a>/)
  assert.match(markup, /role="tooltip"[^>]*hidden/)
  assert.match(markup, /<button type="button"[^>]*>不再提示<\/button>/)
  assert.equal(html({ feature: 'alert', status: status('ready') }), '')
  assert.equal(html({ feature: 'alert', status: undefined }), '')
})

test('推荐先配飞书；没有飞书渠道时用第一种', () => {
  assert.equal(firstChannelKind([{ name: 'dingtalk' }, { name: 'feishu' }]).name, 'feishu')
  assert.equal(firstChannelKind([{ name: 'wecom' }]).name, 'wecom')
  assert.equal(firstChannelKind([]), undefined)
})

test('会外发的各处都用同一个组件，没有自己再数一遍渠道', () => {
  const read = (file) => readFileSync(new URL(file, import.meta.url), 'utf8')
  assert.equal(read('./PriceAlerts.tsx').match(/<ChannelHint feature="alert" \/>/g)?.length, 2, '设告警表单和规则表各一处')
  for (const [file, feature] of [['./pages/strategy/backtest/StrategyWatch.tsx', 'strategy'], ['./pages/predict/PMArbQueue.tsx', 'pmProposal'], ['./pages/strategy/StrategyHome.tsx', 'timing'], ['./pages/news/NotifySettings.tsx', 'news'], ['./settings/NotifyGroup.tsx', 'auto']]) {
    assert.match(read(file), new RegExp(`<ChannelHint feature="${feature}"`), file)
  }
  assert.doesNotMatch(read('./settings/NotifyGroup.tsx'), /filter\(\(c\) => c\.enabled\)/)
})
