import assert from 'node:assert/strict'
import test from 'node:test'
import { defaultVersion, needsUnsignedConfirm, pluginProcessError, pluginStateTag, signatureBadge, sourceTrustText, versionActions, versionLabel } from './pluginTrustModel.ts'

test('signature badges: official / pinned are ok, unsigned warns, unknown shows nothing', () => {
  assert.equal(signatureBadge('official')?.text, '官方签名')
  assert.equal(signatureBadge('pinned')?.cls, 'tag-ok')
  assert.equal(signatureBadge('unsigned')?.cls, 'tag-warn')
  assert.equal(signatureBadge('local')?.text, '本机目录')
  assert.equal(signatureBadge(''), null)
  assert.equal(signatureBadge('bogus'), null)
})

test('unsigned and local plugins need a second confirmation; signed ones do not', () => {
  assert.equal(needsUnsignedConfirm('unsigned'), true)
  assert.equal(needsUnsignedConfirm('local'), true)
  assert.equal(needsUnsignedConfirm('official'), false)
  assert.equal(needsUnsignedConfirm('pinned'), false)
  assert.equal(needsUnsignedConfirm(undefined), false)
})

test('default version is the newest installable one, never an incompatible version', () => {
  const versions = [
    { version: '2.0.0', compatible: false, reason: '需要先把主程序升级到 9.0.0' },
    { version: '1.1.0', compatible: true },
    { version: '1.0.0', compatible: true },
  ]
  assert.equal(defaultVersion(versions, '1.1.0'), '1.1.0')
  assert.equal(defaultVersion(versions, '2.0.0'), '1.1.0')
  assert.equal(defaultVersion(versions), '1.1.0')
  assert.equal(defaultVersion([{ version: '2.0.0', compatible: false }]), '')
  assert.equal(defaultVersion(undefined), '')
})

test('version labels mark the current version and say why a version cannot be installed', () => {
  assert.equal(versionLabel({ version: '1.0.0', compatible: true }, '1.0.0'), 'v1.0.0（当前版本）')
  assert.equal(versionLabel({ version: '2.0.0', compatible: false, reason: '没有当前平台（linux/arm64）的安装包' }), 'v2.0.0：没有当前平台（linux/arm64）的安装包')
})

test('source trust text: official waits for the first sync, pinned shows the key, unsigned warns', () => {
  assert.match(sourceTrustText({ builtin: true }).text, /还没同步/)
  assert.match(sourceTrustText({ builtin: true, updatedAt: '2026-12-17T08:00:00Z', keyId: 'FE15898B30F1F254', serial: 3 }).text, /FE15898B30F1F254.*#3/)
  assert.equal(sourceTrustText({ builtin: false, pubkey: 'RW...', keyId: 'AB', signed: true }).cls, 'tag-ok')
  assert.equal(sourceTrustText({ builtin: false }).cls, 'tag-warn')
})

test('version actions: one button per target version; after a rollback only offer the upgrade', () => {
  // 升级过：上一个版本更旧，可以回滚；没有更新的版本。
  assert.deepEqual(versionActions({ uninstallable: true, previousVersion: '0.1.0', updateAvailable: false, latestVersion: '0.1.1' }), {
    rollback: { version: '0.1.0', verb: '回滚' },
    upgrade: null,
  })
  // 刚回滚过：上一个版本就是最新版，只留“升级”。
  assert.deepEqual(versionActions({ uninstallable: true, previousVersion: '0.1.1', previousNewer: true, updateAvailable: true, latestVersion: '0.1.1' }), {
    rollback: null,
    upgrade: '0.1.1',
  })
  // 回滚后又出了更新的版本：升级到最新版，不给“切回”中间版本。
  assert.deepEqual(versionActions({ uninstallable: true, previousVersion: '0.1.1', previousNewer: true, updateAvailable: true, latestVersion: '0.1.2' }).rollback, null)
  // 回滚后插件源里没有可升级版本：“切回”是回到原版本的唯一入口。
  assert.deepEqual(versionActions({ uninstallable: true, previousVersion: '0.1.1', previousNewer: true }), {
    rollback: { version: '0.1.1', verb: '切回' },
    upgrade: null,
  })
  // 上一个版本更旧、同时有更新的版本：两个按钮去不同版本，都留着。
  assert.deepEqual(versionActions({ uninstallable: true, previousVersion: '0.1.0', updateAvailable: true, latestVersion: '0.1.2' }), {
    rollback: { version: '0.1.0', verb: '回滚' },
    upgrade: '0.1.2',
  })
  // 不能卸载的（本机目录登记的）插件、没有上一个版本：不给回滚。
  assert.equal(versionActions({ uninstallable: false, previousVersion: '0.1.0' }).rollback, null)
  assert.equal(versionActions({ uninstallable: true }).rollback, null)
  assert.equal(versionActions({ updateAvailable: true }).upgrade, null)
})

test('plugin state tag: only confirmed states are green; unchecked is neutral', () => {
  assert.deepEqual(pluginStateTag({ enabled: false, state: '已停用' }), { text: '已停用', cls: 'tag-muted' })
  assert.equal(pluginStateTag({ enabled: true, state: '已就绪' }).cls, 'tag-ok')
  assert.equal(pluginStateTag({ enabled: true, state: '运行中' }).cls, 'tag-ok')
  const unchecked = pluginStateTag({ enabled: true, state: '未检查' })
  assert.equal(unchecked.cls, 'tag-muted')
  assert.match(unchecked.title ?? '', /第一次用到时/)
  assert.equal(pluginStateTag({ enabled: true, state: '待填写设置', setup: '填写 Key 后启用' }).cls, 'tag-warn')
  assert.equal(pluginStateTag({ enabled: true, state: '运行异常' }).cls, 'tag-bad')
  assert.equal(pluginStateTag({ enabled: true, state: '' }).text, '已启用')
})

test('v5 W10: plugin card “打开 …” button comes from a static map; unmapped plugins get none', async () => {
  const { pluginEntry, pluginShortName } = await import('./pluginTrustModel.ts')
  const us = { id: 'market_source/us-market', name: 'us-market', installed: true, enabled: true }
  assert.deepEqual(pluginEntry(us), { href: '#/us', label: '打开美股看盘' })
  assert.equal(pluginShortName({ id: 'market_source/us-market' }), 'us-market')
  assert.deepEqual(pluginEntry({ id: 'market_source/us-market', installed: true, enabled: true }), { href: '#/us', label: '打开美股看盘' }, 'name falls back to the id')
  assert.equal(pluginEntry({ ...us, installed: false }), null, 'not installed')
  assert.equal(pluginEntry({ ...us, enabled: false }), null, 'disabled')
  assert.equal(pluginEntry({ ...us, setup: '先填 Key' }), null, 'settings still missing: the page would be empty')
  assert.deepEqual(pluginEntry({ id: 'crypto_source/okx', installed: true, enabled: true, uiModule: 'crypto' }), { href: '#/markets/crypto', label: '打开加密行情' })
  assert.equal(pluginEntry({ id: 'stock_source/ths-finance', name: 'ths-finance', installed: true, enabled: true }), null)
  assert.equal(pluginEntry({ id: 'news_source/x', installed: true, enabled: true, uiModule: 'unknown' }), null)
  for (const entry of [pluginEntry(us), pluginEntry({ id: 'p', installed: true, enabled: true, uiModule: 'predict' })]) {
    assert.match(entry.label, /^打开/, 'U9 looks for a main button starting with 打开')
    assert.match(entry.href, /^#\//)
  }
})

test('process error on the plugin card: plain words in the body, raw error and time only for the hover (v5 P1-1)', () => {
  assert.equal(pluginProcessError(undefined), null)
  assert.equal(pluginProcessError({}), null)
  assert.equal(pluginProcessError({ lastError: '  ' }), null)
  const e = pluginProcessError({ lastError: 'context deadline exceeded', lastErrorAt: '2026-12-19T09:30:00Z' })
  assert.equal(e?.raw, 'context deadline exceeded')
  assert.equal(e?.at, '2026-12-19T09:30:00Z')
  assert.doesNotMatch(e?.text ?? '', /[A-Za-z]/)
  assert.match(e?.text ?? '', /自动恢复/)
})
