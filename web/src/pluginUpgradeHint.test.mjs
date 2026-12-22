import assert from 'node:assert/strict'
import test from 'node:test'
import { pluginUpgradeHint } from './pluginUpgradeHint.ts'

const v011 = ['meta', 'calendar', 'securities', 'search', 'quotes', 'bars.daily', 'bars.intraday', 'actions', 'fundamentals']

test('v8-G3b: us-market 0.1.1 (none of the v8 capabilities) gets a one-line upgrade hint', () => {
  assert.equal(pluginUpgradeHint({ name: 'us-market', kind: 'market_source', installed: true, capabilities: v011 }), '升级到 0.2 可看财报日、资讯和季度财务')
  assert.equal(pluginUpgradeHint({ name: 'us-market', kind: 'market_source', installed: true }), '升级到 0.2 可看财报日、资讯和季度财务')
})

test('v8-G3b: no hint for 0.2, other plugins, or plugins that are not installed', () => {
  assert.equal(pluginUpgradeHint({ name: 'us-market', kind: 'market_source', installed: true, capabilities: [...v011, 'events', 'estimates', 'news', 'financials'] }), '')
  assert.equal(pluginUpgradeHint({ name: 'us-market', kind: 'market_source', installed: false, capabilities: v011 }), '')
  assert.equal(pluginUpgradeHint({ name: 'hk-market', kind: 'market_source', installed: true, capabilities: v011 }), '')
  assert.equal(pluginUpgradeHint({ name: 'us-market', kind: 'news_source', installed: true, capabilities: [] }), '')
})
