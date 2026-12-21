import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { TOAST_AVOID_SELECTORS, avoidSelectorsFor, overflowToFold, placeStack, stackBox } from './toastPlacement.ts'
import { parseNewsPrefs } from '../newsPrefs.ts'

const VP = { width: 1440, height: 900 }

// v7 N3：已存的偏好只加不改：N1 时存下的值缺这两项时用默认值，条数夹在 1–5，未知位置回默认。
test('stored prefs gain toastMax and toastPosition without touching existing values', () => {
  const old = parseNewsPrefs({ autoRefresh: false, systemNotify: true, systemForeground: false })
  assert.equal(old.autoRefresh, false)
  assert.equal(old.systemNotify, true)
  assert.equal(old.toastMax, 3)
  assert.equal(old.toastPosition, 'bottom-center')
  assert.equal(parseNewsPrefs({ toastMax: 9 }).toastMax, 5)
  assert.equal(parseNewsPrefs({ toastMax: 0 }).toastMax, 1)
  assert.equal(parseNewsPrefs({ toastPosition: 'top-left' }).toastPosition, 'bottom-center')
  assert.equal(parseNewsPrefs({ toastPosition: 'left-bottom' }).toastPosition, 'left-bottom')
})

test('stack boxes for the four positions', () => {
  assert.deepEqual(stackBox('bottom-center', VP, 34), { left: 480, right: 960, top: 850, bottom: 884 })
  assert.deepEqual(stackBox('right-bottom', VP, 34), { left: 1024, right: 1424, top: 850, bottom: 884 })
  assert.deepEqual(stackBox('right-top', VP, 34), { left: 1024, right: 1424, top: 56, bottom: 90 }, '右上从顶栏下方开始')
  assert.deepEqual(stackBox('left-bottom', VP, 34), { left: 16, right: 416, top: 850, bottom: 884 })
  // 窄屏一律贴底整宽
  assert.deepEqual(stackBox('right-top', { width: 390, height: 844 }, 34), { left: 8, right: 382, top: 802, bottom: 836 })
})

test('corners step aside from guarded areas; bottom-center never moves; fall back when there is no room', () => {
  // 看盘页右栏：逐笔与快捷下单占 x 1150–1418
  const ticks = { left: 1150, top: 370, right: 1418, bottom: 790 }
  const quick = { left: 1150, top: 795, right: 1418, bottom: 880 }
  const p = placeStack('right-bottom', VP, 110, [ticks, quick])
  assert.equal(p.position, 'right-bottom')
  assert.equal(p.fellBack, false)
  const box = stackBox('right-bottom', VP, 110, p.inset)
  assert.ok(box.right <= ticks.left - 8, `让到逐笔左边：${JSON.stringify(box)}`)
  // 左下碰到左栏的东西往右让
  const left = placeStack('left-bottom', VP, 34, [{ left: 0, top: 800, right: 262, bottom: 880 }])
  assert.ok(stackBox('left-bottom', VP, 34, left.inset).left >= 270)
  // 整宽的横条挡着时让不开：退回底部居中
  const strip = { left: 0, top: 40, right: 1440, bottom: 200 }
  assert.deepEqual(placeStack('right-top', VP, 110, [strip]), { position: 'bottom-center', inset: 0, fellBack: true })
  // 不相交就待在原位；底部居中不量
  assert.deepEqual(placeStack('right-top', VP, 34, [{ left: 0, top: 0, right: 1440, bottom: 48 }]), { position: 'right-top', inset: 0, fellBack: false }, '顶栏在 48px 以上，不相交')
  assert.deepEqual(placeStack('bottom-center', VP, 34, [ticks]), { position: 'bottom-center', inset: 0, fellBack: false })
  assert.ok(TOAST_AVOID_SELECTORS.includes('[data-ux-block="ticks"]') && TOAST_AVOID_SELECTORS.includes('[data-ux-block="quick-order"]') && TOAST_AVOID_SELECTORS.includes('header.topbar'))
})

test('top-right only steps aside from the top bar and page-header actions (it would otherwise never stay top-right on the watch page)', () => {
  assert.deepEqual(avoidSelectorsFor('right-top'), ['header.topbar', '.mt-page-header-actions'])
  assert.equal(avoidSelectorsFor('right-bottom'), TOAST_AVOID_SELECTORS)
  assert.equal(avoidSelectorsFor('left-bottom'), TOAST_AVOID_SELECTORS)
})

test('several toasts at once: when over the limit the oldest folds first', () => {
  assert.deepEqual(overflowToFold(['a', 'b', 'c', 'd'], 3), ['a'])
  assert.deepEqual(overflowToFold(['a', 'b'], 3), [])
  assert.deepEqual(overflowToFold(['a', 'b', 'c'], 1), ['a', 'b'])
  assert.deepEqual(overflowToFold(['a', 'b'], 0), ['a'], '至少显示 1 条')
})

test('NotificationCenter renders up to toastMax bars, each with its own timer, at the configured position', () => {
  const src = readFileSync(new URL('./NotificationCenter.tsx', import.meta.url), 'utf8')
  assert.match(src, /const shown = toasts\.filter\(toast => !hidden\.has\(toast\.key\)\)\.slice\(-prefs\.toastMax\)/)
  assert.match(src, /for \(const old of overflowToFold\(\[\.\.\.showing, toast\], max\)\)/)
  assert.match(src, /shown\.map\(toast => <ToastBar key=\{toast\.key\}/)
  assert.match(src, /data-position=\{placement\.position\}/)
  assert.match(src, /document\.querySelectorAll\(avoidSelectorsFor\(prefs\.toastPosition\)\.join\(','\)\)/)
  const css = readFileSync(new URL('./shell.css', import.meta.url), 'utf8')
  assert.match(css, /\.notify-bar-row\[data-position='right-top'\] \{[^}]*top: 56px;[^}]*flex-direction: column-reverse;/, '右上：最新的在最上面')
  assert.match(css, /right: calc\(16px \+ var\(--notify-inset, 0px\)\)/)
  assert.match(css, /body:has\(\.notify-bar-row\[data-position='right-top'\]\) \.mt-toast-stack \{ top: auto; bottom: 1rem; \}/, '右上被资讯占着时轻提示挪到右下')
})
