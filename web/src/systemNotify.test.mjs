import test from 'node:test'
import assert from 'node:assert/strict'
import {
  CLAIM_TTL_MS, DENIED_HELP, claimNotice, mergedNoticeContent, permissionOutcome, shouldSystemNotify, systemNoticeContent, systemNoticeTarget,
  systemNotifyAvailable, systemNotifyHint, systemNotifyState,
} from './systemNotify.ts'
import { defaultNewsPrefs, parseNewsPrefs, readNewsPrefs, writeNewsPrefs } from './newsPrefs.ts'

// v7 N1：权限四种状态 + 非安全上下文。
test('system notify state covers granted / denied / default / unsupported / insecure', () => {
  assert.equal(systemNotifyState({ hasNotification: true, secure: true, permission: 'granted' }), 'granted')
  assert.equal(systemNotifyState({ hasNotification: true, secure: true, permission: 'denied' }), 'denied')
  assert.equal(systemNotifyState({ hasNotification: true, secure: true, permission: 'default' }), 'default')
  assert.equal(systemNotifyState({ hasNotification: true, secure: true }), 'default')
  assert.equal(systemNotifyState({ hasNotification: false, secure: true }), 'unsupported')
  // HTTP（非 localhost）打开时浏览器不给 Notification：说明原因是“不是安全连接”，不是“不支持”。
  assert.equal(systemNotifyState({ hasNotification: false, secure: false }), 'insecure')
  assert.equal(systemNotifyState({ hasNotification: true, secure: false, permission: 'granted' }), 'insecure')

  // 不可用的两种置灰，被拒绝的仍可点（点了提示怎么在浏览器里改回允许）。
  assert.equal(systemNotifyAvailable('insecure'), false)
  assert.equal(systemNotifyAvailable('unsupported'), false)
  assert.equal(systemNotifyAvailable('denied'), true)
  assert.equal(systemNotifyAvailable('default'), true)
  assert.match(systemNotifyHint('insecure'), /HTTPS 或 localhost/)
  assert.match(systemNotifyHint('unsupported'), /不支持/)
  assert.equal(systemNotifyHint('denied'), DENIED_HELP)
  assert.match(DENIED_HELP, /地址栏.*通知.*允许/)
})

test('permission request outcome: only granted turns the switch on; denied explains how to re-enable', () => {
  assert.deepEqual(permissionOutcome('granted'), { on: true, message: '已打开系统通知', kind: 'success' })
  const denied = permissionOutcome('denied')
  assert.equal(denied.on, false)
  assert.equal(denied.kind, 'error')
  assert.equal(denied.message, DENIED_HELP)
  const dismissed = permissionOutcome('default')
  assert.equal(dismissed.on, false)
  assert.equal(dismissed.kind, 'warn')
})

test('shouldSystemNotify: leader only, background by default, foreground when opted in, never for restored items', () => {
  const base = { enabled: true, state: 'granted', leader: true, anyVisible: false, foreground: false }
  assert.equal(shouldSystemNotify(base), true, '所有标签页都在后台：主标签页弹')
  assert.equal(shouldSystemNotify({ ...base, anyVisible: true }), false, '有本站标签页在前台：用站内一行通知')
  assert.equal(shouldSystemNotify({ ...base, anyVisible: true, foreground: true }), true, '勾了“前台也弹”')
  assert.equal(shouldSystemNotify({ ...base, leader: false }), false, '非主标签页不弹（多标签去重）')
  assert.equal(shouldSystemNotify({ ...base, enabled: false }), false)
  for (const state of ['denied', 'default', 'unsupported', 'insecure']) assert.equal(shouldSystemNotify({ ...base, state }), false, state)
  assert.equal(shouldSystemNotify({ ...base, restore: true }), false, '打开页面时恢复的旧资讯不弹系统通知')
})

test('claimNotice: without Web Locks the first tab to claim an event wins; claims expire', () => {
  let r = claimNotice({}, 'c1', 'tabA', 1000)
  assert.equal(r.ok, true)
  const afterA = r.claims
  r = claimNotice(afterA, 'c1', 'tabB', 1500)
  assert.equal(r.ok, false, '另一个标签页已认领同一事件')
  assert.equal(claimNotice(afterA, 'c1', 'tabA', 1600).ok, true, '同一标签页重复认领仍算自己的')
  assert.equal(claimNotice(afterA, 'c2', 'tabB', 1500).ok, true, '不同事件互不影响')
  // 过期记录被清掉，之后别的标签页可以认领。
  r = claimNotice(afterA, 'c3', 'tabB', 1000 + CLAIM_TTL_MS)
  assert.equal(r.ok, true)
  assert.equal(r.claims.c1, undefined)
  assert.equal(claimNotice({ bad: null, worse: { tab: 'x' } }, 'k', 't', 5).ok, true, '脏数据不报错')
})

test('notice content: title has level and headline, body is summary + source, tag dedupes the event', () => {
  const content = systemNoticeContent({ id: 'cls:1', clusterId: 'k9', title: '【央行宣布降准】', content: '央行宣布下调存款准备金率 0.5 个百分点。', importance: 3, source: 'cls_telegraph' }, '财联社')
  assert.equal(content.title, '紧急 · 央行宣布降准', '标题写发生了什么，不是“级别 · 来源”')
  assert.match(content.body, /^央行宣布下调.*\n来源：财联社$/)
  assert.equal(content.tag, 'mt-news-k9', '同一事件不同来源同一个 tag：浏览器只保留一条')
  assert.equal(systemNoticeContent({ id: 'x', title: 'a', importance: 2, source: 's' }, 'S').tag, 'mt-news-x')
  const long = systemNoticeContent({ id: 'x', title: '重'.repeat(400), content: '文'.repeat(400), importance: 1, source: 's' }, 'S')
  assert.ok(long.title.length <= 90 && long.body.length <= 180, `${long.title.length} ${long.body.length}`)
  assert.match(long.body, /来源：S$/, '正文截断时来源仍在')
  assert.equal(mergedNoticeContent(4).tag, 'mt-news-merged')
  assert.match(mergedNoticeContent(4).body, /另有 4 条/)
  // 点击打开资讯页的这一条详情（不是看盘页）。
  assert.equal(systemNoticeTarget('cls:1'), '#/news/cls%3A1')
})

test('news prefs: auto refresh on, system notifications off by default; stored values survive', () => {
  assert.deepEqual(defaultNewsPrefs, { autoRefresh: true, systemNotify: false, systemForeground: false, toastMax: 3, toastPosition: 'bottom-center' })
  assert.deepEqual(parseNewsPrefs(null), defaultNewsPrefs)
  assert.deepEqual(parseNewsPrefs({ autoRefresh: false, systemNotify: 'yes' }), { autoRefresh: false, systemNotify: false, systemForeground: false, toastMax: 3, toastPosition: 'bottom-center' })
  const mem = new Map()
  const storage = { getItem: (k) => mem.get(k) ?? null, setItem: (k, v) => mem.set(k, String(v)), removeItem: (k) => mem.delete(k) }
  writeNewsPrefs({ autoRefresh: false, systemNotify: true, systemForeground: true, toastMax: 5, toastPosition: 'right-top' }, storage)
  assert.deepEqual(readNewsPrefs(storage), { autoRefresh: false, systemNotify: true, systemForeground: true, toastMax: 5, toastPosition: 'right-top' })
})

test('settings: the three local switches live in the notify settings, system notify asks permission in the click', async () => {
  const { readFileSync } = await import('node:fs')
  const src = readFileSync(new URL('./pages/news/NotifySettings.tsx', import.meta.url), 'utf8')
  for (const key of ['news.autoRefresh', 'news.systemNotify', 'news.systemForeground']) assert.match(src, new RegExp(`settingKey="${key.replace('.', '\\.')}"`), key)
  assert.match(src, /Notification\.requestPermission\(\)/)
  assert.match(src, /disabled=\{!available\}/, 'unavailable → greyed out, reason in ⓘ')
  // 不加说明小字：原因只进 ⓘ（Desc 的 more）。
  assert.doesNotMatch(src, /className="setting-note"/)
})

// Fable 评审建议 4：安卓 Chrome 权限是 granted 但 new Notification 会抛错——第一次失败就关掉开关并说明。
test('a failed system notice turns the switch off and explains why', async () => {
  const { SHOW_FAILED_HELP } = await import('./systemNotify.ts')
  assert.match(SHOW_FAILED_HELP, /不支持网页直接发系统通知.*已关掉/)
  const { readFileSync } = await import('node:fs')
  // v7 N2 起在资讯与告警共用的 useSystemNotifier 里。
  const hook = readFileSync(new URL('./hooks/useSystemNotifier.ts', import.meta.url), 'utf8')
  assert.match(hook, /if \(!ok\) \{\s+setPrefs\(\{ systemNotify: false \}\)\s+feedback\.warn\(SHOW_FAILED_HELP/)
})

// ---- v7 N2：资讯与告警共用一个系统通知闸门 ----

test('the system-notify gate is one per tab: several users share one leader election, released by refcount', async () => {
  const { acquireSystemNotifyGate, isSystemNotifyLeader } = await import('./systemNotify.ts')
  const tick = () => new Promise(resolve => setTimeout(resolve, 30))
  const a = acquireSystemNotifyGate()
  const b = acquireSystemNotifyGate()
  await tick()
  assert.equal(isSystemNotifyLeader(), true, '只有一个标签页时它就是主标签页')
  a()
  a() // 重复释放不多减
  await tick()
  assert.equal(isSystemNotifyLeader(), true, '还有一处在用：继续当主')
  b()
  await tick()
  assert.equal(isSystemNotifyLeader(), false, '都不用了：退出竞选')
})

test('alert notices: title names the security, tag dedupes the trigger record', async () => {
  const { alertNoticeContent } = await import('./systemNotify.ts')
  const c = alertNoticeContent({ id: 42, code: '600519', name: '贵州茅台', message: '600519 贵州茅台，价格 1500.00 ≤ 1505（下穿或达到）' })
  assert.equal(c.title, '告警 · 贵州茅台 600519')
  assert.equal(c.tag, 'mt-alert-42', '同一条触发记录多标签页、重连补拉都只留一条')
  assert.match(c.body, /价格 1500\.00/)
  assert.equal(alertNoticeContent({ id: 1, code: 'BTCUSDT', name: 'BTCUSDT', message: 'x' }).title, '告警 · BTCUSDT')
  assert.equal(alertNoticeContent({ id: 1, code: '600519', message: 'y'.repeat(300) }).body.length, 180)
})

test('news and alerts both go through useSystemNotifier; a news notice opens the same place as the in-page bar', async () => {
  const { readFileSync } = await import('node:fs')
  const center = readFileSync(new URL('./ui/NotificationCenter.tsx', import.meta.url), 'utf8')
  const alerts = readFileSync(new URL('./PriceAlerts.tsx', import.meta.url), 'utf8')
  assert.match(center, /const sys = useSystemNotifier\(\)/)
  assert.match(alerts, /const sys = useSystemNotifier\(\)/)
  assert.doesNotMatch(center, /startLeaderElection|trackVisibleLock/, '选主只在闸门单例里做，一个标签页只竞选一次')
  // Fable 评审 6：系统通知的点击去处与站内一行一致（有关联证券去看盘页，否则资讯详情）。
  assert.match(center, /const target = notifyTarget\(item\)/)
})
