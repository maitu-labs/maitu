import assert from 'node:assert/strict'
import test from 'node:test'
import { readdir, readFile } from 'node:fs/promises'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { MODULE_SHORT_DESC, SETTING_DESC_MAX, SETTING_ITEMS, descLength, searchSettings, settingHref, settingItem, settingText, settingsOfGroup } from './settingsIndex.ts'
import { FIRST_CHANGE_TEXT, applyInstant, firstChangeHint } from './instantChange.ts'
import { NEWS_SOURCE_CHOICES, disabledNewsSources, effectiveNewsSources, toggleNewsSource } from './newsSources.ts'
import { auditActor, auditPhrase, auditSentence, auditTime, groupAudits, patchLeaves, pluginLabel } from './auditText.ts'
import { SETTINGS_TABS, parseSettingsItem, parseSettingsTab } from '../settingsTab.ts'
import { UNDO_WINDOW_MS } from '../ui/controlsModel.ts'

const SRC = fileURLToPath(new URL('..', import.meta.url))

// ---- 设置项注册表与搜索 ----

test('every group has settings and every key is unique', () => {
  const keys = SETTING_ITEMS.map((item) => item.key)
  assert.equal(new Set(keys).size, keys.length)
  for (const group of SETTINGS_TABS) assert.ok(settingsOfGroup(group).length > 0, `${group} has no settings`)
  for (const item of SETTING_ITEMS) {
    assert.ok(item.title.trim() && item.desc.trim(), `${item.key} needs title and description`)
    assert.doesNotMatch(item.title + item.desc, /undefined|null|TODO/i)
  }
})

test('search finds settings by title, synonym and description, best match first', () => {
  const first = (q) => searchSettings(q)[0]?.key
  assert.equal(first('免打扰'), 'news.notify.quiet')
  assert.equal(first('资讯源'), 'news.sources')
  assert.equal(first('新闻源'), 'news.sources', 'synonym')
  assert.equal(first('通知阈值'), 'news.notify.thresholds', 'the ⌘K phrase from scenario S19')
  assert.equal(first('密码'), 'security.password')
  assert.equal(first('模拟交易'), 'module.sim', 'module switches are searchable one by one')
  assert.match(settingText('httpProxy').more, /Yahoo.*Nasdaq.*同花顺.*直连/)
  assert.equal(first('PROXY'), 'httpProxy', 'case-insensitive')
  assert.equal(first('加密 交易所'), 'crypto.primary', 'every word must match')
  assert.ok(searchSettings('用量').some((item) => item.key === 'ai.usage'))
  assert.deepEqual(searchSettings(''), [])
  assert.deepEqual(searchSettings('   '), [])
  assert.deepEqual(searchSettings('完全不存在的设置项xyz'), [])
  assert.ok(searchSettings('资讯', 3).length <= 3)
})

test('v4 D3: settings copy names no model vendor', () => {
  for (const item of SETTING_ITEMS) assert.doesNotMatch(`${item.title} ${item.desc} ${item.keywords ?? ''}`, /deepseek|dashscope|通义|千问|智谱|glm|ollama/i, item.key)
})

test('settingHref opens the right group and the row', () => {
  for (const item of SETTING_ITEMS) {
    const href = settingHref(item.key)
    assert.equal(parseSettingsTab(href), item.group, item.key)
    assert.equal(parseSettingsItem(href), item.key, item.key)
  }
  assert.equal(settingItem('nope'), undefined)
  assert.throws(() => settingText('nope'), /未登记/)
})

async function sourceFiles(dir) {
  const out = []
  for (const entry of await readdir(dir, { withFileTypes: true })) {
    const path = join(dir, entry.name)
    if (entry.isDirectory()) {
      if (!['test', 'node_modules', 'help'].includes(entry.name)) out.push(...await sourceFiles(path))
    } else if (entry.name.endsWith('.tsx')) out.push(path)
  }
  return out
}

test('every registered setting has a row on the page (data-setting-key), so search and ⌘K can scroll to it', async () => {
  const literal = new Set()
  const prefixes = new Set()
  for (const file of await sourceFiles(SRC)) {
    const text = await readFile(file, 'utf8')
    for (const m of text.matchAll(/(?:settingKey|data-setting-key)=(?:"([^"]+)"|\{`([^`$]*)\$\{)/g)) {
      if (m[1]) literal.add(m[1])
      else if (m[2]) prefixes.add(m[2])
    }
  }
  const missing = SETTING_ITEMS.filter((item) => !literal.has(item.key) && ![...prefixes].some((p) => p && item.key.startsWith(p))).map((item) => item.key)
  assert.deepEqual(missing, [], `这些设置项在页面上找不到对应的行（data-setting-key）：${missing.join('、')}`)
})

// ---- 即时生效 + 撤销 ----

function fakeToast() {
  const calls = []
  return {
    calls,
    success: (message, options) => calls.push({ kind: 'success', message, options }),
    info: (message) => calls.push({ kind: 'info', message }),
    error: (message) => calls.push({ kind: 'error', message }),
  }
}

test('instant change: success shows “已开启” with a 5-second undo that writes the old value back', async () => {
  const toast = fakeToast()
  const writes = []
  let undone = 0
  const ok = await applyInstant({ label: '每日收盘简报', value: true, previous: false, apply: async (v) => { writes.push(v) }, onUndone: () => { undone++ } }, toast)
  assert.equal(ok, true)
  assert.deepEqual(writes, [true])
  const [success] = toast.calls
  assert.equal(success.kind, 'success')
  assert.equal(success.message, '已开启：每日收盘简报')
  assert.equal(success.options.durationMs, UNDO_WINDOW_MS)
  assert.equal(UNDO_WINDOW_MS, 5000)
  assert.equal(success.options.action.label, '撤销')
  success.options.action.onClick()
  await new Promise((r) => setTimeout(r, 0))
  assert.deepEqual(writes, [true, false], 'undo writes the previous value')
  assert.equal(undone, 1)
  assert.deepEqual(toast.calls.at(-1), { kind: 'info', message: '已撤销：每日收盘简报' })
})

test('instant change: undo can use the latest list and a separate revert call', async () => {
  const toast = fakeToast()
  const reverts = []
  let latest = ['a', 'b']
  await applyInstant({ label: '资讯源「a」', value: ['b'], previous: ['a', 'b'], apply: async () => {}, undoValue: () => [...latest, 'a'], revert: async (v) => { reverts.push(v) } }, toast)
  latest = ['c'] // 5 秒内又改了别的
  toast.calls[0].options.action.onClick()
  await new Promise((r) => setTimeout(r, 0))
  assert.deepEqual(reverts, [['c', 'a']], 'undo restores only this item on top of the latest value')
})

test('instant change: a failed write returns false (caller rolls back) and never offers undo', async () => {
  const toast = fakeToast()
  const ok = await applyInstant({ label: '异常与中断告警', value: true, previous: false, apply: async () => { throw new Error('网络断了') } }, toast)
  assert.equal(ok, false)
  assert.equal(toast.calls.length, 1)
  assert.equal(toast.calls[0].kind, 'error')
  assert.match(toast.calls[0].message, /没有保存：网络断了/)
})

test('instant change: a failed undo is reported with the setting name', async () => {
  const toast = fakeToast()
  let n = 0
  await applyInstant({ label: '每周温度周报', value: false, previous: true, valueText: undefined, apply: async () => { if (n++ > 0) throw new Error('超时') } }, toast)
  assert.equal(toast.calls[0].message, '已关闭：每周温度周报')
  toast.calls[0].options.action.onClick()
  await new Promise((r) => setTimeout(r, 0))
  const last = toast.calls.at(-1)
  assert.equal(last.kind, 'error')
  assert.match(last.message, /撤销没有成功（超时）.*每周温度周报/)
})

// ---- 资讯源：null 表示默认集合 ----

test('news sources: toggling from the default (null) materializes the defaults instead of turning everything off', () => {
  const defaults = NEWS_SOURCE_CHOICES.filter((s) => s.defaultOn).map((s) => s.key)
  assert.deepEqual(effectiveNewsSources(null), defaults)
  const off = toggleNewsSource(null, 'sina_724', false)
  assert.equal(off.length, defaults.length - 1)
  assert.ok(!off.includes('sina_724'))
  assert.ok(off.includes('eastmoney_101'))
  assert.deepEqual(toggleNewsSource(null, 'jin10', true), [...defaults, 'jin10'])
  assert.deepEqual(toggleNewsSource(['x_unknown', 'sina_724'], 'sina_724', true), ['x_unknown', 'sina_724'], 'no duplicates, unknown sources kept')
  assert.deepEqual(toggleNewsSource(['x_unknown', 'sina_724'], 'sina_724', false), ['x_unknown'])
  assert.deepEqual(toggleNewsSource([], 'sina_724', true), ['sina_724'], 'an explicit empty list stays explicit')
  assert.ok(disabledNewsSources(off).includes('新浪 7×24'))
})

// ---- 操作记录白话 ----

const patchEntry = (patch, extra = {}) => ({ at: '2026-12-11T12:44:00Z', actor: 'web', action: 'config.patch', target: 'app_config', detail: { patch, ...extra } })

test('audit: S14 changes read as plain Chinese sentences', () => {
  assert.equal(auditSentence(patchEntry({ news: { notify: { thresholds: { industry: 2 } } } })), '你把「行业」资讯的弹出阈值改为“≥重要”')
  const sources = NEWS_SOURCE_CHOICES.filter((s) => s.defaultOn && s.key !== 'sina_724').map((s) => s.key)
  const text = auditSentence(patchEntry({ news: { sources } }))
  assert.match(text, /^你调整了资讯源：现在打开 8 个，关闭的有 /)
  assert.match(text, /新浪 7×24/)
  assert.equal(auditSentence(patchEntry({ news: { notify: { quietStart: '23:00', quietEnd: '07:00' } } })), '你把免打扰时段改为 23:00–07:00')
  assert.equal(auditSentence(patchEntry({ news: { notify: { quietStart: '', quietEnd: '' } } })), '你取消了免打扰时段')
  assert.equal(auditSentence(patchEntry({ news: { push: { enabled: true } } })), '你开启了「资讯推送到机器人」')
  assert.equal(auditSentence(patchEntry({ crypto: { primary: 'okx' } })), '你把加密默认交易所改为 OKX')
})

test('audit: other actions use templates, unknown ones still read as Chinese without raw codes', () => {
  assert.equal(auditSentence({ at: '', actor: 'web', action: 'data.health.fix', target: 'index.cn', detail: { action: 'sync.cn-indices' } }), '你在数据健康点了「补齐指数」')
  assert.equal(auditSentence({ at: '', actor: 'web', action: 'notify.settings', target: 'settings', detail: { daily: true } }), '你开启了「每日收盘简报」')
  assert.equal(auditSentence({ at: '', actor: 'web', action: 'ui.modules', target: 'sidebar', detail: { modules: { sim: false } } }), '你关闭了功能模块「模拟交易」')
  assert.equal(auditSentence({ at: '', actor: 'web', action: 'data.freshness.settings', target: 'settings', detail: { 'schedule.full_stocks_mode': 'manual' } }), '你把全市场个股同步改为“仅手动”')
  assert.equal(auditSentence({ at: '', actor: 'web', action: 'auth.password', target: 'admin', detail: { changed: true } }), '你修改了登录口令')
  const failed = (detail) => auditSentence({ at: '', actor: 'system', action: 'auth.login_failed', target: 'login', detail })
  assert.equal(failed({ failures: 37, reauthFailures: 0, blocked: 10, busy: 2, sources: 6, slowed: true }), '系统记录到 37 次登录口令错误，来自 6 个地址，另拦下 12 次；失败异常多，已放慢登录')
  assert.equal(failed({ failures: 1, reauthFailures: 2, blocked: 0, busy: 0, sources: 1, slowed: false }), '系统记录到 1 次登录口令错误、2 次操作确认口令错误，来自 1 个地址')
  assert.equal(failed({ failures: 0, blocked: 3, sources: 1 }), '系统拦下了 3 次登录尝试，来自 1 个地址')
  assert.match(auditSentence({ at: '', actor: 'mcp', action: 'mcp.call', target: 'get_quote', detail: {} }), /^外部 AI 客户端/)
  for (const action of ['brand.new.thing', 'pm.something', 'storage.weird', 'zzz']) {
    const s = auditSentence({ at: '', actor: 'web', action, target: 'x', detail: { a: 1 } })
    assert.match(s, /^你/)
    assert.ok(!s.includes(action), `${action} must not leak into the sentence`)
    assert.doesNotMatch(s, /[{}"]|undefined|null/)
  }
  assert.equal(auditActor('system'), '系统')
  assert.equal(auditPhrase({ at: '', action: 'config.patch', detail: { patch: { news: { sources: [] } }, restartRequired: true } }).endsWith('（需要重启后生效）'), true)
})

test('audit: time is Beijing time and patch leaves flatten objects but keep arrays whole', () => {
  assert.equal(auditTime('2026-12-11T12:44:00Z'), '12-11 20:44')
  assert.equal(auditTime('not a date'), 'not a date')
  assert.deepEqual(patchLeaves({ news: { sources: ['a'], notify: { perMinute: 4 } } }), [['news.sources', ['a']], ['news.notify.perMinute', 4]])
  assert.deepEqual(patchLeaves(null), [])
})

// ---- v5 W10（D2c）：说明一行、不超过 20 个字；超出的进 ⓘ ----

test('v5 D2c: every setting description is one line of at most 20 characters (the rest goes into ⓘ)', () => {
  assert.equal(SETTING_DESC_MAX, 20)
  const over = SETTING_ITEMS.filter((item) => descLength(item.desc) > SETTING_DESC_MAX).map((item) => `${item.key}（${descLength(item.desc)} 字）：${item.desc}`)
  assert.deepEqual(over, [], `这些说明超过 20 个字，请把多出来的放进 more：\n${over.join('\n')}`)
  for (const item of SETTING_ITEMS) {
    assert.doesNotMatch(item.desc, /\n/, `${item.key} desc must be one line`)
    if (item.more) assert.ok(item.more.trim().length > 0 && item.more !== item.desc, `${item.key}.more`)
  }
  assert.equal(descLength('紧凑档行高 42px 收到 32px'), 15, 'whitespace is not counted, same as the U10 script')
})

test('v5 W10: every module has a short description; the long one stays searchable', () => {
  for (const item of SETTING_ITEMS.filter((i) => i.key.startsWith('module.'))) {
    const key = item.key.slice('module.'.length)
    assert.ok(MODULE_SHORT_DESC[key], `module ${key} needs a short description`)
    assert.ok(item.more, `module ${key} keeps its full description in ⓘ`)
  }
  // 说明里的话被挪进 ⓘ 之后照样能搜到。
  assert.ok(searchSettings('估值档切换').some((item) => item.key === 'notify.signals'))
})

test('v5 W10: the modules group has a “美股（由插件提供）” row that is findable by 美股', () => {
  const us = settingItem('modules.us')
  assert.equal(us.group, 'modules')
  assert.match(us.title, /美股/)
  assert.match(us.more, /插件页/)
  assert.ok(searchSettings('关掉美股').some((item) => item.key === 'modules.us'))
})

test('v5 W10: settings pages render no group-level explanations and no resident “改了就生效” line', async () => {
  for (const file of ['settings/SettingsPage.tsx', 'settings/NotifyGroup.tsx', 'settings/DataSyncGroup.tsx', 'settings/CryptoSettings.tsx', 'settings/NetworkGroup.tsx', 'settings/StorageGroup.tsx', 'settings/SecurityGroup.tsx', 'settings/GeneralSettings.tsx', 'settings/RiskMapSettings.tsx', 'settings/ModuleSwitches.tsx']) {
    const text = await readFile(join(SRC, file), 'utf8')
    assert.doesNotMatch(text, /<SettingGroup[^>]*\sdescription="/, `${file}: group descriptions go into ⓘ`)
    assert.doesNotMatch(text, /5 秒内可以撤销/, `${file}: the undo hint is a one-time toast now`)
  }
})

test('v5 W10: the “改了就生效” hint shows once per browser', () => {
  const store = new Map()
  const storage = { getItem: (k) => store.get(k) ?? null, setItem: (k, v) => store.set(k, v), removeItem: (k) => store.delete(k) }
  const shown = []
  assert.equal(firstChangeHint((t) => shown.push(t), storage), true)
  assert.equal(firstChangeHint((t) => shown.push(t), storage), false)
  assert.deepEqual(shown, [FIRST_CHANGE_TEXT])
  assert.match(FIRST_CHANGE_TEXT, /5 秒内可以撤销/)
})

test('v5 W10: plugin records read as plain sentences with the plugin name, not its id', () => {
  const e = (action, detail = {}) => ({ at: '', actor: 'web', action, target: 'market_source/us-market', detail })
  assert.equal(pluginLabel('market_source/us-market'), '美股行情')
  assert.equal(pluginLabel('news_source/foo-bar'), 'foo-bar')
  assert.equal(auditSentence(e('plugin.install', { requestedVersion: '1.2.0' })), '你安装了插件「美股行情」 v1.2.0')
  assert.equal(auditSentence(e('plugin.install', { error: 'boom' })), '你安装插件「美股行情」没有成功')
  assert.equal(auditSentence(e('plugin.upgrade', { previous: '1.1.0' })), '你升级了插件「美股行情」（原来是 v1.1.0）')
  assert.equal(auditSentence(e('plugin.rollback', { from: '1.2.0', to: '1.1.0' })), '你把插件「美股行情」从 v1.2.0切回了 v1.1.0')
  assert.equal(auditSentence(e('plugin.rollback.failed')), '你回滚插件「美股行情」没有成功')
  assert.equal(auditSentence(e('plugin.config', { enabled: false })), '你停用了插件「美股行情」')
  for (const action of ['plugin.install', 'plugin.upgrade', 'plugin.rollback', 'plugin.something.new']) {
    assert.doesNotMatch(auditSentence(e(action)), /相关的操作|market_source/, action)
  }
  assert.equal(auditSentence({ at: '', actor: 'web', action: 'pm.halt', target: 'global', detail: { on: true } }), '你暂停了 Polymarket 模拟交易')
  assert.equal(auditSentence({ at: '', actor: 'web', action: 'sim.follow.reject', target: '1', detail: {} }), '你拒绝了一批跟单委托')
})

test('v5 W10: consecutive identical operations collapse into one row', () => {
  const at = (min) => new Date(Date.UTC(2026, 11, 18, 12, min)).toISOString()
  const install = (min) => ({ id: min, at: at(min), actor: 'web', action: 'plugin.install', target: 'market_source/us-market', detail: {} })
  const other = { id: 99, at: at(5), actor: 'web', action: 'auth.password', target: 'admin', detail: {} }
  // 列表按时间倒序：20 分钟里 6 次安装，中间夹一条改密码。
  const rows = groupAudits([install(30), install(26), install(22), other, install(4), install(2), install(0)])
  assert.deepEqual(rows.map((r) => r.count), [3, 1, 3])
  assert.equal(rows[0].entry.id, 30, 'the newest entry leads the row')
  assert.equal(rows[0].firstAt, at(22))
  assert.equal(rows[0].items.length, 3)
  // 相隔超过窗口另起一条；不同对象不合并。
  assert.equal(groupAudits([install(59), install(0)], 30 * 60 * 1000).length, 2)
  assert.equal(groupAudits([install(2), { ...install(1), target: 'stock_source/ths-finance' }]).length, 2)
  assert.deepEqual(groupAudits([]), [])
})

test('v5 W11：通知设置的每一行（含 7 个分类阈值行）都是“一句说明 + ⓘ”，下面不再常驻一段级别说明', async () => {
  const src = await readFile(join(SRC, 'pages/news/NotifySettings.tsx'), 'utf8')
  assert.match(src, /settingKey=\{`news\.notify\.thresholds\.\$\{key\}`\}[\s\S]*?description=\{<Desc text=\{CATEGORY_HINT\[key\]\} more=/, 'threshold rows carry an ⓘ')
  for (const key of ['news.notify.thresholds"', 'news.notify.mineBoost"', 'news.notify.perMinute"']) {
    const at = src.indexOf(`settingKey="${key}`)
    assert.ok(at > 0, key)
    assert.match(src.slice(at, at + 260), /description=\{<Desc /, `${key} uses Desc`)
  }
  assert.doesNotMatch(src, /className="setting-note"/)
  assert.doesNotMatch(src, /右下角|铃铛/, 'v5: notices drop under the top bar and fold into the message center')
})

test('模拟盘缺价暂停记录展示账户与原因', () => {
  const text = auditPhrase({ action: 'pm.execution_paused', target: '7', detail: { reason: '持仓缺价，无法计算账户权益' } })
  assert.match(text, /账户 7.*持仓缺价/)
})

test('CoinDesk explains the access challenge and stays selectable', () => {
  const source = NEWS_SOURCE_CHOICES.find((s) => s.key === 'coindesk_rss')
  assert.equal(source.defaultOn, false)
  assert.match(source.desc, /验证/)
  assert.ok(toggleNewsSource(null, source.key, true).includes(source.key))
})
