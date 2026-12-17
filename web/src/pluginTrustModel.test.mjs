import assert from 'node:assert/strict'
import test from 'node:test'
import { defaultVersion, needsUnsignedConfirm, signatureBadge, sourceTrustText, versionLabel } from './pluginTrustModel.ts'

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
