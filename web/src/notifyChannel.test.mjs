import './test/registerTsx.mjs'
import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import React from 'react'
import ReactDOMServer from 'react-dom/server'
import { channelHint, firstChannelKind } from './notifyChannel.ts'
import { SETTING_ITEMS } from './settings/settingsIndex.ts'

const { ChannelHintView } = await import('./ui/ChannelHint.tsx')
const html = (props) => ReactDOMServer.renderToStaticMarkup(React.createElement(ChannelHintView, props))
const status = (state, over = {}) => ({ state, usable: state === 'ready' ? 1 : 0, opsAlerts: true, newsPush: true, ...over })
const FEATURES = ['alert', 'news', 'strategy', 'timing', 'auto', 'pmProposal']

test('没有渠道、都停用、都发不了：每类提醒都提示，链接都指向机器人设置', () => {
  for (const feature of FEATURES) {
    for (const state of ['none', 'disabled', 'broken']) {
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
  for (const state of ['none', 'disabled', 'broken']) assert.equal(channelHint('news', status(state, { newsPush: false })), null, state)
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
  for (const [file, feature] of [['./StrategyWatch.tsx', 'strategy'], ['./PMArbQueue.tsx', 'pmProposal'], ['./pages/strategy/StrategyHome.tsx', 'timing'], ['./pages/news/NotifySettings.tsx', 'news'], ['./settings/NotifyGroup.tsx', 'auto']]) {
    assert.match(read(file), new RegExp(`<ChannelHint feature="${feature}"`), file)
  }
  assert.doesNotMatch(read('./settings/NotifyGroup.tsx'), /filter\(\(c\) => c\.enabled\)/)
})
