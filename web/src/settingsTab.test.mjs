import assert from 'node:assert/strict'
import test from 'node:test'
import { AI_MODEL_SETTINGS_HREF, DEFAULT_SETTINGS_TAB, LEGACY_SETTINGS_TABS, MODULE_SETTINGS_HREF, SETTINGS_COMMON_TABS, SETTINGS_MORE_TABS, SETTINGS_TABS, SETTINGS_TAB_HINT, SETTINGS_TAB_LABEL, isMoreSettingsTab, isSettingsHash, parseSettingsItem, parseSettingsTab, settingsTabHash } from './settingsTab.ts'
import { PERP_SETTINGS_HREF } from './pages/crypto/cryptoPerp.ts'
import { pageHref } from './navigationModel.ts'
import { settingHref } from './settings/settingsIndex.ts'

test('settings tab is parsed from the hash query and falls back to the notify group (the most used one)', () => {
  assert.equal(parseSettingsTab('#/settings?tab=ai'), 'ai')
  assert.equal(parseSettingsTab('#/settings?tab=data'), 'data')
  assert.equal(parseSettingsTab('#/settings?foo=1&tab=security'), 'security')
  assert.equal(parseSettingsTab('#/settings'), DEFAULT_SETTINGS_TAB)
  assert.equal(parseSettingsTab('#/settings?tab=bogus'), DEFAULT_SETTINGS_TAB)
  assert.equal(parseSettingsTab(''), DEFAULT_SETTINGS_TAB)
  assert.equal(DEFAULT_SETTINGS_TAB, 'notify')
  assert.equal(parseSettingsTab(AI_MODEL_SETTINGS_HREF), 'ai')
  assert.equal(parseSettingsTab('#/system/settings?tab=network'), 'network')
  assert.equal(AI_MODEL_SETTINGS_HREF, '#/system/settings?tab=ai')
})

test('v4 P7: nine groups (plan section 7.10), the default one first, each with a one-line hint', () => {
  assert.deepEqual(SETTINGS_TABS.map((tab) => SETTINGS_TAB_LABEL[tab]), ['通知', '数据与同步', 'AI', '功能模块', '通用', '网络', '存储与备份', '账户与安全', '操作记录'])
  for (const tab of SETTINGS_TABS) assert.ok(SETTINGS_TAB_HINT[tab].length > 8, `${tab} needs a hint`)
  assert.equal(SETTINGS_TABS[0], DEFAULT_SETTINGS_TAB, 'the group shown on entry is the first one in the nav')
  assert.equal(parseSettingsTab(MODULE_SETTINGS_HREF), 'modules')
  assert.equal(parseSettingsTab(PERP_SETTINGS_HREF), 'data', 'the crypto perp link still lands on the group that holds the perp settings')
  assert.ok(isSettingsHash(PERP_SETTINGS_HREF))
})

test('v11 P5：常用 4 组在前，其余 5 组收进“更多”；跳到“更多”里的设置时能认出要展开', () => {
  assert.deepEqual([...SETTINGS_COMMON_TABS], ['notify', 'data', 'ai', 'modules'])
  assert.deepEqual([...SETTINGS_COMMON_TABS, ...SETTINGS_MORE_TABS], [...SETTINGS_TABS])
  const inMore = (hash) => isMoreSettingsTab(parseSettingsTab(hash))
  assert.ok(inMore('#/system/settings?tab=general&item=riskMap.account'), '看盘页风险地图的“去设置”')
  assert.ok(inMore(settingHref('httpProxy')), '预测市场的代理设置')
  assert.ok(inMore('#/settings?tab=system'), '更早的旧地址')
  assert.ok(inMore('#/settings?tab=password'))
  assert.ok(!inMore('#/system/settings'))
  assert.ok(!inMore(AI_MODEL_SETTINGS_HREF))
})

test('old tab names keep working as aliases (bookmarks and in-app links)', () => {
  // V16 的四组：notify / data / ai 原样保留；account 最上面是功能模块（研究页“管理功能模块”链接 ?tab=account）。
  assert.equal(parseSettingsTab('#/system/settings?tab=notify'), 'notify')
  assert.equal(parseSettingsTab('#/system/settings?tab=account'), 'modules')
  assert.equal(parseSettingsTab(pageHref('settings', { tab: 'account' })), 'modules', 'ResearchHome “管理功能模块” still opens the module switches')
  // 更早的 tab 名。
  assert.equal(parseSettingsTab('#/settings?tab=system'), 'network', 'old network/password/storage tab opens the network group')
  assert.equal(parseSettingsTab('#/settings?foo=1&tab=audit'), 'audit', 'audit is now a group of its own')
  assert.equal(parseSettingsTab('#/system/settings?tab=modules'), 'modules', 'modules is now a group of its own')
  for (const [old, target] of Object.entries(LEGACY_SETTINGS_TABS)) {
    assert.ok(SETTINGS_TABS.includes(target), `${old} → ${target} is a current group`)
    assert.ok(!SETTINGS_TABS.includes(old), `${old} is not also a current group`)
  }
})

test('only settings hashes are treated as settings routes', () => {
  assert.equal(isSettingsHash('#/settings'), true)
  assert.equal(isSettingsHash('#/settings?tab=ai'), true)
  assert.equal(isSettingsHash('#/settingsx'), false)
  assert.equal(isSettingsHash('#/overview?tab=ai'), false)
  assert.equal(isSettingsHash('#/system/settings?tab=ai'), true)
  assert.equal(isSettingsHash('#/system'), false, 'the bare system route opens data sync')
})

test('switching group writes ?tab= back, keeps other params and controls ?item=', () => {
  assert.equal(settingsTabHash('#/settings', 'ai'), '#/system/settings?tab=ai', 'legacy hashes are rewritten to the new route')
  assert.equal(settingsTabHash('#/system/settings?tab=ai', 'data'), '#/system/settings?tab=data')
  assert.equal(settingsTabHash('#/settings?tab=system', 'security'), '#/system/settings?tab=security', 'switching away from a legacy alias writes the new name')
  assert.equal(settingsTabHash('#/system/settings?tab=ai', DEFAULT_SETTINGS_TAB), '#/system/settings', 'the default group is not written')
  assert.equal(settingsTabHash('#/system/settings?x=1&tab=ai', 'audit'), '#/system/settings?x=1&tab=audit')
  assert.equal(settingsTabHash('#/today?tab=brief', 'ai'), '#/system/settings?tab=ai')
  // ?item=：传键时写入，传 null 时去掉，不传保持原样。
  assert.equal(settingsTabHash('', 'data', 'news.sources'), '#/system/settings?tab=data&item=news.sources')
  assert.equal(settingsTabHash('#/system/settings?tab=data&item=news.sources', 'ai', null), '#/system/settings?tab=ai')
  assert.equal(settingsTabHash('#/system/settings?tab=data&item=news.sources', DEFAULT_SETTINGS_TAB, null), '#/system/settings')
  assert.equal(settingsTabHash('#/system/settings?tab=data&item=news.sources', 'data'), '#/system/settings?tab=data&item=news.sources')
  assert.equal(parseSettingsItem('#/system/settings?tab=data&item=news.sources'), 'news.sources')
  assert.equal(parseSettingsItem('#/system/settings?tab=data'), '')
  for (const tab of SETTINGS_TABS) assert.equal(parseSettingsTab(settingsTabHash('#/settings?tab=ai', tab)), tab)
})
