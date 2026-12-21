import assert from 'node:assert/strict'
import test from 'node:test'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { ESLint } from 'eslint'

// 架构守卫由 eslint.config.js 执行（lint 脚本检查 tsc 编译到 .lint-dist 的 JS）。
// 这里用真实配置对反例代码做 lint，确认守卫仍然生效、且不误伤合法写法。
// 反例写成编译后的形态：JSX 是 jsx() 调用，`import type` 已被擦除。
const root = fileURLToPath(new URL('..', import.meta.url))
const eslint = new ESLint({ cwd: root })

async function lint(file, code) {
  const [result] = await eslint.lintText(code, { filePath: join(root, '.lint-dist', 'src', file) })
  return result.messages
}
const ruleIds = (messages) => messages.map((m) => m.ruleId)
async function assertFlags(file, code, ruleId) {
  const messages = await lint(file, code)
  assert.ok(ruleIds(messages).includes(ruleId), `${file} should be flagged by ${ruleId}: ${JSON.stringify(messages)}`)
}
async function assertClean(file, code) {
  const messages = await lint(file, code)
  assert.deepEqual(messages, [], `${file} should pass: ${JSON.stringify(messages)}`)
}

test('React Hooks rules stay enabled: conditional hooks fail, missing deps warn', async () => {
  const messages = await lint('Example.js', `
import { useEffect, useState } from 'react'
export function Conditional({ on }) { if (on) { const [x] = useState(0); return x } return null }
export function MissingDeps({ id }) { useEffect(() => { console.log(id) }, []); return null }
`)
  const hooks = messages.find((m) => m.ruleId === 'react-hooks/rules-of-hooks')
  const deps = messages.find((m) => m.ruleId === 'react-hooks/exhaustive-deps')
  assert.equal(hooks?.severity, 2, 'rules-of-hooks is an error')
  assert.equal(deps?.severity, 1, 'exhaustive-deps is a warning (warnings also fail lint)')
})

test('background polling must use useVisibilityPoll instead of setInterval', async () => {
  const poll = `import { useEffect } from 'react'
export function Page({ load }) { useEffect(() => { const t = setInterval(load, 5000); return () => clearInterval(t) }, [load]); return null }`
  for (const file of ['DataPage.js', 'PMArbQueue.js', 'Portfolio.js', 'hooks/useSomething.js']) await assertFlags(file, poll, 'no-restricted-syntax')
  await assertFlags('Funds.js', 'export const start = (f) => window.setInterval(f, 1000)', 'no-restricted-syntax')
  // 存量例外与同名变量不受影响。
  await assertClean('TdxMonitorCards.js', poll)
  await assertClean('Quote.js', `import { useState } from 'react'
export function Q() { const [iv, setInterval_] = useState('1d'); setInterval_(iv); return null }`)
})

test('untrusted content is never injected as HTML', async () => {
  await assertFlags('HoldingsNews.js', `import { jsx } from 'react/jsx-runtime'
export const Card = ({ html }) => jsx('div', { dangerouslySetInnerHTML: { __html: html } })`, 'no-restricted-syntax')
  await assertFlags('ui/SafeMarkdown.js', `export const put = (el, html) => { el.innerHTML = html }`, 'no-restricted-syntax')
  await assertFlags('QuoteResearchExt.js', `export const put = (el, html) => el.insertAdjacentHTML('beforeend', html)`, 'no-restricted-syntax')
  // 豁免 setInterval 的文件仍然禁止 HTML 注入。
  await assertFlags('TdxMonitorCards.js', `export const put = (el, html) => { el.innerHTML = html }`, 'no-restricted-syntax')
})

test('echarts is only imported through the echarts.ts registry', async () => {
  await assertFlags('EChart.js', `import * as echarts from 'echarts/core'
export default echarts`, 'no-restricted-imports')
  await assertFlags('Overview.js', `import * as echarts from 'echarts'
export default echarts`, 'no-restricted-imports')
  await assertClean('echarts.js', `import * as echarts from 'echarts/core'
import { CanvasRenderer } from 'echarts/renderers'
echarts.use([CanvasRenderer])
export default echarts`)
  await assertClean('EChart.js', `import echarts from './echarts'
export default echarts`)
})

test('heavy panels stay lazy-loaded', async () => {
  for (const [file, source] of [
    ['App.js', './CommandPalette'], ['App.js', './ui/AIDrawer'],
    // v4 P14：上手清单面板、帮助与新功能、粘贴代码加自选都只在打开时加载（旧 OnboardingModal 已删除）。
    ['onboarding/OnboardingTopbar.js', './OnboardingPanel'], ['onboarding/OnboardingTopbar.js', './HelpCenter'], ['onboarding/OnboardingPanel.js', './PasteWatchDialog'],
    ['Predict.js', './PredictHome'], ['Predict.js', './PredictEventDetail'], ['PredictHome.js', './PMEval'], ['PredictHome.js', './PMArbQueue'],
    ['Backtest.js', './MultiFactorBacktest'], ['ui/AIWorkflowButtons.js', './AIWorkflowModal'], ['Quote.js', './ui/AIWorkflowModal'],
    ['PredictHome.js', './PMSim'], ['Predict.js', './PMSim'],
  ]) {
    await assertFlags(file, `import Panel from '${source}'
export default Panel`, 'no-restricted-imports')
  }
  // 编译后 \`import { type X } from\` 会留下副作用导入，同样会把模块拉进来。
  await assertFlags('App.js', `import {} from './CommandPalette'`, 'no-restricted-imports')
  await assertClean('App.js', `import { lazy } from 'react'
export const CommandPalette = lazy(() => import('./CommandPalette'))
export const OnboardingPanel = lazy(() => import('./onboarding/OnboardingPanel'))`)
  // 事件详情页本身已懒加载，可以静态引用 PMSim 里的下单票据。
  await assertClean('PredictEventDetail.js', `import { OrderTicket } from './PMSim'
export default OrderTicket`)
})

test('hooks stay out of the ECharts chunk', async () => {
  await assertFlags('hooks/useChartTheme.js', `import { cssVar } from '../EChart'
export const useChartTheme = () => cssVar('--ink')`, 'no-restricted-imports')
  await assertClean('Overview.js', `import EChart from './EChart'
export default EChart`)
})

test('AI screens cannot place, resolve or cancel simulated orders', async () => {
  for (const call of ['api.placeSimOrders(1, "manual", [])', 'api.resolveSimProposal(1, true)', 'api.cancelSimOrder(1, 2)', 'api.placeAnything()']) {
    await assertFlags('ui/AIWorkflowModal.js', `import { api } from '../api'
export const run = () => ${call}`, 'no-restricted-syntax')
  }
  await assertFlags('ui/AIDrawer.js', `import { api } from '../api'
export const run = () => api.placeSimOrders(1, 'manual', [])`, 'no-restricted-syntax')
  await assertClean('Sim.js', `import { api } from './api'
export const run = () => api.placeSimOrders(1, 'manual', [])`)
})

test('perp and prediction panels take colors from theme tokens', async () => {
  for (const file of ['CryptoPerpPanel.js', 'PredictEventDetail.js']) {
    await assertFlags(file, `export const color = '#ef4444'`, 'no-restricted-syntax')
  }
  await assertClean('CryptoPerpPanel.js', `export const color = (css) => css('--cn-up')`)
})

test('external links go through safeExternalURL/safeHref and carry rel="noopener"', async () => {
  const header = `import { jsx as _jsx } from 'react/jsx-runtime'
import { safeExternalURL } from './newsLogic'
import { safeHref } from './researchExtView'
`
  const rule = 'local/safe-external-link'
  // 反例：未过滤的变量 / 成员 / 任意函数、http(s) 字面量、可被重新赋值的 let、缺少 noopener。
  for (const body of [
    `export const A = ({ item }) => _jsx('a', { href: item.url, target: '_blank', rel: 'noopener noreferrer' })`,
    `export const A = ({ url }) => _jsx('a', { href: url, rel: 'noopener' })`,
    `export const A = ({ raw }) => _jsx('a', { href: encodeURI(raw), rel: 'noopener' })`,
    `export const A = () => _jsx('a', { href: 'https://example.com', rel: 'noopener' })`,
    `export const A = ({ slug }) => _jsx('a', { href: \`https://polymarket.com/event/\${slug}\`, rel: 'noopener' })`,
    `export const A = () => _jsx('a', { href: 'javascript:alert(1)' })`,
    `export const A = ({ raw }) => { let url = safeExternalURL(raw); url = raw; return _jsx('a', { href: url, rel: 'noopener' }) }`,
    `export const A = ({ raw, ok }) => _jsx('a', { href: ok ? safeHref(raw) : raw, rel: 'noopener' })`,
    `export const A = ({ raw }) => { const url = safeExternalURL(raw); return _jsx('a', { href: url, target: '_blank' }) }`,
    `export const A = ({ raw }) => _jsx('a', { href: safeHref(raw), target: '_blank', rel: 'noreferrer' })`,
    `export const A = ({ raw, rel }) => _jsx('a', { href: safeHref(raw), rel })`,
  ]) await assertFlags('NewsCard.js', header + body, rule)

  // 合法：过滤后的外链带 noopener；站内 "#/…" / "/api/…" 字面量与模板、站内链接函数与常量、指向它们的 const。
  await assertClean('NewsCard.js', `${header}import { quoteHash } from './quoteTargets'
import { hashHref } from './ui/stateViewsModel'
import { PERP_SETTINGS_HREF } from './cryptoPerp'
const AI_SETTINGS_HREF = '#/settings?tab=ai'
function targetLink(target) { return target ? { href: \`#/quote/stock/\${target}\`, label: target } : null }
export const Links = ({ raw, item, code, sessionId, target }) => {
  const url = safeExternalURL(raw)
  const fullHref = sessionId ? \`#/ai?session=\${sessionId}\` : '#/ai'
  const link = targetLink(target)
  return [
    _jsx('a', { href: url, target: '_blank', rel: 'noopener noreferrer' }),
    _jsx('a', { href: safeHref(raw), target: '_blank', rel: 'noopener noreferrer nofollow' }),
    _jsx('a', { href: '#/overview' }),
    _jsx('a', { href: \`#/quote/stock/\${code}\` }),
    _jsx('a', { href: '/api/workspace/export', download: 'x.json' }),
    _jsx('a', { href: quoteHash(item) }),
    _jsx('a', { href: hashHref(item.href) }),
    _jsx('a', { href: PERP_SETTINGS_HREF }),
    _jsx('a', { href: AI_SETTINGS_HREF }),
    _jsx('a', { href: fullHref }),
    link && _jsx('a', { href: link.href }),
    _jsx('a', { className: 'btn' }),
    _jsx('span', { href: raw }),
  ]
}`)
})

// v4 P14（方案第 9 节③）：每个空状态都要给下一步；没有下一步时显式写 action={null}。
test('every EmptyState states its next step', async () => {
  const header = `import { jsx as _jsx } from 'react/jsx-runtime'
import { EmptyState } from './ui/StateViews'
import * as SV from './ui/StateViews'
`
  const rule = 'local/empty-state-action'
  for (const body of [
    `export const A = () => _jsx(EmptyState, { title: '暂无数据' })`,
    `export const A = () => _jsx(EmptyState, { title: '暂无数据', hint: 'x', secondary: { label: 'y', href: '#/data' } })`,
    `export const A = () => _jsx(SV.EmptyState, { title: '暂无数据' })`,
    `export const A = () => _jsx(EmptyState, { title: '暂无数据', action: undefined })`,
    // 嵌套在别的属性里的 action 不算。
    `export const A = () => _jsx(EmptyState, { title: '暂无数据', hint: _jsx('a', { action: 'x' }) })`,
  ]) await assertFlags('Example.js', header + body, rule)

  await assertClean('Example.js', `${header}export const A = ({ ok, props, reset }) => [
  _jsx(EmptyState, { title: '还没有组合', action: { label: '新建组合', onClick: reset } }),
  _jsx(EmptyState, { title: '不用调仓', action: null }),
  _jsx(EmptyState, { title: '没有符合条件的记录', action: ok ? { label: '清除筛选', onClick: reset } : null }),
  _jsx(EmptyState, { ...props }),
  _jsx('div', { className: 'empty', children: '别的组件不受影响' }),
]`)
})
