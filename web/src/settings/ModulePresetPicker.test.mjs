import '../test/registerTsx.mjs'
import test from 'node:test'
import assert from 'node:assert/strict'
import React from 'react'
import ReactDOMServer from 'react-dom/server'

// .tsx 需在钩子注册后动态导入（见 src/test/registerTsx.mjs）。
const { ModulePresetPicker, ModulePresetPreview } = await import('./ModulePresetPicker.tsx')
const { MODULE_PRESETS, applyModulePreset, modulePresetDiff } = await import('../moduleCatalog.ts')

const h = React.createElement
const html = (element) => ReactDOMServer.renderToStaticMarkup(element)
const preset = (key) => MODULE_PRESETS.find((item) => item.key === key)
const serverDefaults = { backtest: true, portfolio: false, sim: false, notes: false, crypto: false, predict: false }

function findAll(node, predicate, out = []) {
  if (Array.isArray(node)) {
    for (const child of node) findAll(child, predicate, out)
  } else if (node && typeof node === 'object' && 'props' in node) {
    if (predicate(node)) out.push(node)
    findAll(node.props.children, predicate, out)
  }
  return out
}

test('picker lists the three presets as toggle buttons without a preview until one is chosen', () => {
  const markup = html(h(ModulePresetPicker, { modules: serverDefaults, onApply() {} }))
  for (const item of MODULE_PRESETS) assert.match(markup, new RegExp(item.label))
  assert.equal(markup.split('aria-pressed="false"').length - 1, 3)
  assert.doesNotMatch(markup, /变更预览/)
  assert.doesNotMatch(markup, />当前</)
})

test('picker marks the preset that matches the current switches', () => {
  const markup = html(h(ModulePresetPicker, { modules: applyModulePreset({}, preset('quant')), onApply() {} }))
  assert.equal(markup.split('>当前<').length - 1, 1)
  assert.match(markup, /全市场量化<span class="tag tag-ok">当前<\/span>/)
})

test('preview lists modules to turn on and off before confirming', () => {
  const markup = html(h(ModulePresetPreview, {
    preset: preset('global'), diff: modulePresetDiff(serverDefaults, preset('global')), onConfirm() {}, onCancel() {},
  }))
  assert.match(markup, /应用「加密与预测市场」将调整 6 个模块/)
  assert.match(markup, /将开启（3）/)
  assert.match(markup, /将关闭（3）/)
  assert.match(markup, /加密行情/)
  assert.match(markup, /盘中异动卡片/)
  assert.match(markup, /不安装插件/)
  assert.match(markup, /内置 Polymarket 公共行情/) // v4 P15：数据源已内置，不再引导去插件市场
})

test('preview wires confirm and cancel, and disables confirm when nothing changes', () => {
  const onConfirm = () => {}
  const onCancel = () => {}
  const props = { preset: preset('ashare'), diff: modulePresetDiff(serverDefaults, preset('ashare')), onConfirm, onCancel, note: '点击「下一步」时保存。' }
  const buttons = findAll(ModulePresetPreview(props), (node) => node.type === 'button')
  assert.equal(buttons.length, 2)
  assert.equal(buttons[0].props.onClick, onCancel)
  assert.equal(buttons[1].props.onClick, onConfirm)
  assert.equal(buttons[1].props.disabled, false)
  assert.match(html(h(ModulePresetPreview, props)), /点击「下一步」时保存。/)

  const same = applyModulePreset(serverDefaults, preset('ashare'))
  const idle = { ...props, diff: modulePresetDiff(same, preset('ashare')) }
  const confirmButton = findAll(ModulePresetPreview(idle), (node) => node.type === 'button')[1]
  assert.equal(confirmButton.props.disabled, true)
  assert.match(html(h(ModulePresetPreview, idle)), /当前设置已与「A 股择时与选股」一致/)
})

test('preview uses the caller label (onboarding shows guide labels) and surfaces apply errors', () => {
  const markup = html(h(ModulePresetPreview, {
    preset: preset('global'), diff: modulePresetDiff(serverDefaults, preset('global')), onConfirm() {}, onCancel() {},
    label: (def) => def.guideLabel, error: '应用预设失败：网络错误',
  }))
  assert.match(markup, /7×24 加密行情/)
  assert.match(markup, /role="alert"[^>]*>应用预设失败：网络错误/)
})
