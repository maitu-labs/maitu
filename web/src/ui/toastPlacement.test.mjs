import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { TOAST_AVOID_SELECTORS, TOAST_CRITICAL_SELECTORS, TOAST_SOFT_SELECTORS, overflowToFold, placeStack, stackBox } from './toastPlacement.ts'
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

test('corners step aside from guarded areas; bottom-center never moves', () => {
  // 看盘页右栏：逐笔与快捷下单占 x 1150–1418
  const ticks = { left: 1150, top: 370, right: 1418, bottom: 790 }
  const quick = { left: 1150, top: 795, right: 1418, bottom: 880 }
  const p = placeStack('right-bottom', VP, 110, [ticks, quick])
  assert.deepEqual([p.position, p.covers, p.lift], ['right-bottom', 'none', 0])
  const box = stackBox('right-bottom', VP, 110, p.inset)
  assert.ok(box.right <= ticks.left - 8, `让到逐笔左边：${JSON.stringify(box)}`)
  // 左下碰到左栏的东西往右让
  const left = placeStack('left-bottom', VP, 34, [{ left: 0, top: 800, right: 262, bottom: 880 }])
  assert.ok(stackBox('left-bottom', VP, 34, left.inset).left >= 270)
  // 不相交就待在原位；底部居中不量
  assert.deepEqual(placeStack('right-top', VP, 34, [{ left: 0, top: 0, right: 1440, bottom: 48 }]), { position: 'right-top', inset: 0, lift: 0, covers: 'none' }, '顶栏在 48px 以上，不相交')
  assert.deepEqual(placeStack('bottom-center', VP, 34, [ticks]), { position: 'bottom-center', inset: 0, lift: 0, covers: 'none' })
  assert.ok(TOAST_AVOID_SELECTORS.includes('[data-ux-block="ticks"]') && TOAST_AVOID_SELECTORS.includes('[data-ux-block="quick-order"]') && TOAST_AVOID_SELECTORS.includes('header.topbar'))
})

// v7 N3 修复（主人 12-21 晚：“已经调整成右下了，但在看盘页看加密货币时它在正下方弹出来了”）：三个角任何页面都不退回底部居中。
test('a chosen corner is never replaced by bottom-center: step aside vertically, then cover only soft areas, else stay put', () => {
  // 加密看盘页：下方面板页签栏从左栏一直横到右边缘（右栏收起时），右下原位碰到它、横向让到中线另一侧也碰到
  const bottomHead = { left: 262, top: 800, right: 1424, bottom: 830 }
  const p = placeStack('right-bottom', VP, 114, [], [bottomHead])
  assert.equal(p.position, 'right-bottom', '仍在右下')
  assert.equal(p.covers, 'none')
  assert.equal(p.inset, 0, '不横移')
  const box = stackBox('right-bottom', VP, 114, p.inset, p.lift)
  assert.ok(box.bottom <= bottomHead.top - 8 && box.left >= 720, `往上挪到页签栏之上，仍在右侧：${JSON.stringify(box)}`)
  // 纵向也让不开（右侧整列都是次要区域）时：只让关键区域，可以盖次要区域
  const softColumn = { left: 900, top: 48, right: 1440, bottom: 900 }
  const q = placeStack('right-bottom', VP, 114, [], [softColumn])
  assert.deepEqual([q.position, q.covers], ['right-bottom', 'soft'])
  // 关键区域整列挡着（例如五档 + 逐笔 + 快捷下单从上到下），也留在右下原位（盖住，3 秒收起、悬停暂停、可关）
  const keyColumn = { left: 700, top: 48, right: 1440, bottom: 900 }
  assert.deepEqual(placeStack('right-bottom', VP, 114, [keyColumn], []), { position: 'right-bottom', inset: 0, lift: 0, covers: 'critical' })
  // 右上：五档在右上（关键），横向让到它左边，可以盖标签栏（次要），不会去底部
  const orderbook = { left: 1150, top: 66, right: 1418, bottom: 340 }
  const tabs = { left: 263, top: 66, right: 1148, bottom: 96 }
  const rail = [orderbook, { left: 1150, top: 345, right: 1418, bottom: 790 }, { left: 1150, top: 795, right: 1418, bottom: 880 }] // 五档、逐笔、快捷下单
  const t = placeStack('right-top', VP, 114, rail, [tabs])
  assert.deepEqual([t.position, t.covers, t.lift], ['right-top', 'soft', 0], '右栏从上到下都是关键区域：横向让到五档左边，盖住标签栏右段')
  assert.ok(stackBox('right-top', VP, 114, t.inset, t.lift).right <= orderbook.left - 8, '让开五档')
  // 任何组合下三个角都不返回 bottom-center
  for (const pos of ['right-bottom', 'right-top', 'left-bottom']) {
    for (const crit of [[], [keyColumn], [{ left: 0, top: 0, right: 1440, bottom: 900 }]]) {
      assert.equal(placeStack(pos, VP, 194, crit, [bottomHead, softColumn]).position, pos, `${pos}`)
    }
  }
  assert.ok(TOAST_CRITICAL_SELECTORS.includes('[data-ux-block="quote-stats"]'), 'A 股的今开 / 最高 / 最低一行也是价格')
  assert.ok(TOAST_CRITICAL_SELECTORS.includes('.crypto-price') && TOAST_CRITICAL_SELECTORS.includes('.qhead-px') && TOAST_CRITICAL_SELECTORS.includes('.us-qhead-px'), '三种看盘页的现价都是关键区域')
  assert.ok(TOAST_SOFT_SELECTORS.includes('.term-bottom-head') && !TOAST_CRITICAL_SELECTORS.includes('.term-bottom-head'))
})

// v9 L13-A（v7 终审 P2-10）：底部居中碰到今日页的“涨跌榜”折叠条时整摞往上挪，不左右移。
test('bottom-center lifts above the rank fold bar on the today page, and only for that bar', async () => {
  const { TOAST_LIFT_SELECTORS, placeFullStack } = await import('./toastPlacement.ts')
  assert.deepEqual(TOAST_LIFT_SELECTORS, ['.today-rank > .panel-head'])
  const fold = { left: 547, top: 852, right: 1030, bottom: 888 }
  for (const max of [1, 3, 5]) {
    const p = placeFullStack('bottom-center', VP, max, [], [], [fold])
    assert.deepEqual([p.position, p.inset, p.covers], ['bottom-center', 0, 'none'])
    assert.equal(stackBox('bottom-center', VP, 34, 0, p.lift).bottom, fold.top - 8, `${max} 条都停在折叠条上方 8px`)
  }
  assert.equal(placeStack('bottom-center', VP, 114, [], [], []).lift, 0, '别的页面不挪')
  assert.equal(placeStack('bottom-center', VP, 114, [], [], [{ ...fold, top: 960, bottom: 996 }]).lift, 0, '折叠条在视口外')
  assert.equal(placeStack('bottom-center', { width: 390, height: 844 }, 34, [], [], [{ left: 0, top: 800, right: 390, bottom: 840 }]).lift, 0, '窄屏一律贴底')
  const css = readFileSync(new URL('./shell.css', import.meta.url), 'utf8')
  assert.match(css, /\.notify-bar-row\[data-lifted\] \.notify-bar \{ box-shadow: var\(--shadow-sm\); \}/, '大阴影会压暗折叠条的文字')
  assert.match(css, /\.notify-bar-row \{\s*position: fixed;\s*bottom: calc\(16px \+ var\(--notify-lift, 0px\)\);/)
})

test('several toasts at once: when over the limit the oldest folds first', () => {
  assert.deepEqual(overflowToFold(['a', 'b', 'c', 'd'], 3), ['a'])
  assert.deepEqual(overflowToFold(['a', 'b'], 3), [])
  assert.deepEqual(overflowToFold(['a', 'b', 'c'], 1), ['a', 'b'])
  assert.deepEqual(overflowToFold(['a', 'b'], 0), ['a'], '至少显示 1 条')
})

test('NotificationCenter renders up to toastMax bars, each with its own timer, at the configured position', () => {
  const src = readFileSync(new URL('./NotificationCenter.tsx', import.meta.url), 'utf8')
  assert.match(src, /const shown = toasts\.filter\(toast => !hidden\.has\(toast\.key\)\)\.slice\(-maxShown\)/)
  assert.match(src, /for \(const old of overflowToFold\(\[\.\.\.showing, toast\], max\)\)/)
  assert.match(src, /shown\.map\(toast => <ToastBar key=\{toast\.key\}/)
  assert.match(src, /data-position=\{placement\.position\}/)
  assert.match(src, /placeFullStack\(prefs\.toastPosition, viewport, prefs\.toastMax, boxes\(TOAST_CRITICAL_SELECTORS\), boxes\(TOAST_SOFT_SELECTORS\), boxes\(TOAST_LIFT_SELECTORS\)\)/)
  assert.match(src, /'--notify-lift': `\$\{Math\.round\(placement\.lift\)\}px`/)
  assert.doesNotMatch(src, /data-fell-back/)
  const css = readFileSync(new URL('./shell.css', import.meta.url), 'utf8')
  assert.match(css, /\.notify-bar-row\[data-position='right-top'\] \{[^}]*top: calc\(56px \+ var\(--notify-lift, 0px\)\);[^}]*flex-direction: column-reverse;/, '右上：最新的在最上面，纵向让开时往下挪')
  assert.match(css, /right: calc\(16px \+ var\(--notify-inset, 0px\)\)/)
  assert.match(css, /body:has\(\.notify-bar-row\[data-position='right-top'\]\) \.mt-toast-stack \{ top: auto; bottom: 1rem; \}/, '右上被资讯占着时轻提示挪到右下')
})

// Fable 评审 #158 必须改 1：位置按“满摞”高度算，来第几条都在同一个地方堆，正要点的那条不会跳开。
test('placement uses the full-stack height, so the first toast never jumps when the third arrives', async () => {
  const { effectiveToastMax, fullStackHeight, placeFullStack, TOAST_TOP_MAX } = await import('./toastPlacement.ts')
  assert.equal(fullStackHeight(1), 34)
  assert.equal(fullStackHeight(3), 114)
  assert.equal(fullStackHeight(5), 194)
  assert.equal(TOAST_TOP_MAX, 3)
  assert.equal(effectiveToastMax('right-top', 5), 3, '右上最多 3 条')
  assert.equal(effectiveToastMax('right-top', 2), 2)
  assert.equal(effectiveToastMax('right-bottom', 5), 5)
  // 逐笔面板下沿在 820：只放 1 条（top 850）碰不到，满摞 3 条（top 770）会碰到
  const ticks = { left: 1150, top: 370, right: 1418, bottom: 820 }
  assert.equal(placeStack('right-bottom', VP, fullStackHeight(1), [ticks]).inset, 0, '按当前 1 条的高度算时不会让（这就是以前第 3 条来时整摞横移的原因）')
  const full = placeFullStack('right-bottom', VP, 3, [ticks])
  assert.ok(full.inset > 0 && full.position === 'right-bottom', '按满摞算：从第 1 条起就让到逐笔左边')
  assert.deepEqual(full, placeStack('right-bottom', VP, fullStackHeight(3), [ticks]))
  // 右上按封顶后的 3 条算高度
  assert.deepEqual(placeFullStack('right-top', VP, 5, []), placeStack('right-top', VP, fullStackHeight(3), []))
  const src = readFileSync(new URL('./NotificationCenter.tsx', import.meta.url), 'utf8')
  assert.match(src, /const next = placeFullStack\(prefs\.toastPosition, viewport, prefs\.toastMax, boxes/)
  assert.doesNotMatch(src, /row\.getBoundingClientRect\(\)\.height/, '不再按当前实际高度算')
  assert.match(src, /const maxShown = effectiveToastMax\(prefs\.toastPosition, prefs\.toastMax\)/)
})

// v8 复验 9.3：“没推送到…”原来固定在右上角，盖住首页的沪深成交额、涨跌家数。现在和资讯同一摞，跟着用户选的位置，并让开市场概况那一排。
test('home market strip is never covered: right-top drops below it, the other positions keep their spot', async () => {
  const { placeFullStack } = await import('./toastPlacement.ts')
  assert.ok(TOAST_CRITICAL_SELECTORS.includes('[data-ux-block="market-strip"]'))
  assert.match(readFileSync(new URL('../pages/today/MarketStrip.tsx', import.meta.url), 'utf8'), /data-ux-block="market-strip"/)
  for (const viewport of [VP, { width: 1280, height: 720 }]) {
    const bar = { left: 0, top: 0, right: viewport.width, bottom: 48 }
    const strip = { left: 22, top: 112, right: viewport.width - 22, bottom: 214 }
    for (const pos of ['bottom-center', 'right-bottom', 'right-top', 'left-bottom']) {
      const p = placeFullStack(pos, viewport, 3, [bar, strip])
      const box = stackBox(pos, viewport, 114, p.inset, p.lift)
      assert.equal(p.position, pos, '仍在用户选的那一角')
      assert.ok(box.bottom <= strip.top || box.top >= strip.bottom, `${viewport.width} ${pos} 盖住了市场概况：${JSON.stringify(box)}`)
      if (pos !== 'right-top') assert.deepEqual([p.inset, p.lift], [0, 0], `${pos} 原位就碰不到`)
    }
  }
})

test('the push-failure bar shares the news stack without entering its queue, limits or bell counts', () => {
  const src = readFileSync(new URL('./NotificationCenter.tsx', import.meta.url), 'utf8')
  assert.match(src, /\{shown\.map\([^\n]+\n\s*\{notice && <NoticeBar key=\{notice\.id\}/, '同一个容器，放在最靠边')
  assert.match(src, /if \(shown\.length === 0 && !notice\) return null/)
  assert.match(src, /role="alert" data-ux-block="bar-notice"/)
  assert.match(src, /setFolded\(\{ count: folded\.length/, '铃铛只数资讯')
})

// 真机上量到的：选右上时先弹在 165px，之后上手清单、待修复横幅画出来，市场概况落到 158–232px，正好压在下面。
test('content that arrives later and slides under the bar triggers a re-place; otherwise the bar stays put', async () => {
  const { coversAny, placeFullStack } = await import('./toastPlacement.ts')
  const early = placeFullStack('right-top', VP, 3, [{ left: 0, top: 0, right: 1440, bottom: 48 }, { left: 21, top: 66, right: 1419, bottom: 157 }])
  assert.equal(stackBox('right-top', VP, 34, early.inset, early.lift).top, 165)
  const settled = [{ left: 21, top: 158, right: 1419, bottom: 232 }]
  assert.equal(coversAny(early, VP, 3, settled), true)
  const moved = placeFullStack('right-top', VP, 3, settled)
  assert.equal(coversAny(moved, VP, 3, settled), false)
  assert.equal(stackBox('right-top', VP, 34, moved.inset, moved.lift).top, 240)
  assert.equal(coversAny(moved, VP, 3, [{ left: 21, top: 100, right: 1419, bottom: 174 }]), false, '往上收了不算盖住，不跳回去')
  const src = readFileSync(new URL('./NotificationCenter.tsx', import.meta.url), 'utf8')
  assert.match(src, /useVisibilityPoll\(async \(\) => place\(true\), shownSig \? 500 : null\)/)
  assert.match(src, /onlyIfCovered && row\.matches\(':hover'\)/)
})
