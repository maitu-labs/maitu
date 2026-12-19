import assert from 'node:assert/strict'
import test from 'node:test'
import { readFile } from 'node:fs/promises'

// 主题 token 的可读性校验：解析 styles.css 里各主题的颜色变量并计算 WCAG 对比度。
// 只断言对比度阈值，不锁定具体色值——视觉 token 调整时随便换色，只要仍满足 AA 正文 4.5:1。
const luminance = (hex) => {
  const [r, g, b] = [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16) / 255)
    .map((c) => (c <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4))
  return 0.2126 * r + 0.7152 * g + 0.0722 * b
}
const contrast = (a, b) => {
  const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x)
  return (hi + 0.05) / (lo + 0.05)
}

/** 合并选择器里包含 [data-theme="<theme>"] 的规则块中的 --name: #rrggbb 变量。 */
async function themeTokens(theme) {
  const styles = await readFile(new URL('./styles.css', import.meta.url), 'utf8')
  const tokens = {}
  for (const [, selector, body] of styles.matchAll(/([^{}]*)\{([^{}]*)\}/g)) {
    if (!selector.includes(`:root[data-theme="${theme}"]`)) continue
    for (const [, name, value] of body.matchAll(/--([\w-]+):\s*(#[0-9a-f]{6})\s*;/gi)) tokens[name] = value
  }
  return tokens
}

const assertReadable = (tokens, fg, bg, theme) => {
  assert.ok(tokens[fg] && tokens[bg], `${theme} theme defines --${fg} and --${bg} as hex colors`)
  const ratio = contrast(tokens[fg], tokens[bg])
  assert.ok(ratio >= 4.5, `${theme}: --${fg} on --${bg} is ${ratio.toFixed(2)}:1`)
}

test('contrast helper matches known WCAG ratios', () => {
  assert.equal(contrast('#000000', '#ffffff').toFixed(1), '21.0')
  assert.equal(contrast('#059669', '#ffffff').toFixed(2), '3.77')
  assert.equal(contrast('#047857', '#ffffff').toFixed(2), '5.48')
  assert.equal(contrast('#b45309', '#ffffff').toFixed(2), '5.02')
})

// WP-5 U7 / WP-9：浅色主题下语义色（涨 / 跌 / 成功 / 警告 / 错误）在面板与页面底色上须达到 WCAG AA 正文对比度。
test('light theme semantic colors meet WCAG AA on panel and page background', async () => {
  const tokens = await themeTokens('light')
  for (const name of ['cn-up', 'cn-down', 'ok', 'warn', 'bad', 'us-up', 'us-down']) {
    for (const bg of ['panel', 'bg']) assertReadable(tokens, name, bg, 'light')
  }
})

// WP-9：错误色与 A 股“上涨”色必须是两个不同的颜色，否则“涨”和“出错”无法区分。
test('error color is distinct from the A-share up color in both themes', async () => {
  for (const theme of ['dark', 'light']) {
    const tokens = await themeTokens(theme)
    assert.ok(tokens.bad && tokens['cn-up'], `${theme} theme defines --bad and --cn-up`)
    assert.notEqual(tokens.bad.toLowerCase(), tokens['cn-up'].toLowerCase(), `${theme}: --bad must differ from --cn-up`)
  }
})

// 原 historyRegression / V12：三级文字（坐标轴、注释、面板元信息）在两种主题的页面底色、面板与表头底色上都须可读。
// 方案 12.1 的 --ink-3 目标值（深 #687286 / 浅 #7b8699）达不到 4.5:1，V12 取了同色相里最接近且达标的值。
test('text tokens stay readable on page, panel and table-header backgrounds in both themes', async () => {
  for (const theme of ['dark', 'light']) {
    const tokens = await themeTokens(theme)
    for (const fg of ['ink', 'ink-2', 'ink-3']) {
      for (const bg of ['bg', 'panel', 'panel-2']) assertReadable(tokens, fg, bg, theme)
    }
  }
})

// V12：深色主题下语义色（涨 / 跌 / 成功 / 警告 / 错误）与交互色在页面底色和面板上同样达到 AA 正文对比度。
test('dark theme semantic and accent colors meet WCAG AA on panel and page background', async () => {
  const tokens = await themeTokens('dark')
  for (const name of ['cn-up', 'cn-down', 'ok', 'warn', 'bad', 'us-up', 'us-down', 'accent']) {
    for (const bg of ['panel', 'bg']) assertReadable(tokens, name, bg, 'dark')
  }
})

// V12（方案 12.1）：“正常”色与 A 股“下跌”色也必须分开，否则“数据正常”和“下跌”会看成一回事；
// 两组语义色不仅色值不同，在 RGB 空间里也要拉开一段距离（≥ 25，方案 12.1 取值：品红 vs 红、青 vs 绿），避免只差一两个色阶。
const rgbDistance = (a, b) => {
  const [x, y] = [a, b].map((hex) => [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16)))
  return Math.hypot(x[0] - y[0], x[1] - y[1], x[2] - y[2])
}
test('ok/down and bad/up colors are clearly different in both themes', async () => {
  for (const theme of ['dark', 'light']) {
    const tokens = await themeTokens(theme)
    for (const [a, b] of [['ok', 'cn-down'], ['bad', 'cn-up']]) {
      assert.ok(tokens[a] && tokens[b], `${theme} theme defines --${a} and --${b}`)
      const distance = rgbDistance(tokens[a], tokens[b])
      assert.ok(distance >= 25, `${theme}: --${a} ${tokens[a]} vs --${b} ${tokens[b]} distance ${distance.toFixed(0)}`)
    }
  }
})

// V12（方案 12.4）：默认三条与可选周期（MA10/30/120/250）的均线配色在两种主题都有定义，且两两明显可区分（RGB 距离 ≥ 80）。
test('moving-average palette is defined per theme and pairwise distinct', async () => {
  for (const theme of ['dark', 'light']) {
    const tokens = await themeTokens(theme)
    const names = ['ma5', 'ma10', 'ma20', 'ma30', 'ma60', 'ma120', 'ma250']
    const colors = names.map((name) => tokens[name])
    assert.ok(colors.every(Boolean), `${theme} theme defines --${names.join(' / --')}`)
    for (let i = 0; i < colors.length; i++) {
      for (let j = i + 1; j < colors.length; j++) assert.ok(rgbDistance(colors[i], colors[j]) >= 80, `${theme}: ${colors[i]} vs ${colors[j]}`)
    }
  }
})

// v4 P6（方案 7.1）：云图 7 档涨跌色在两种主题都有定义；每档格内文字对底色 ≥4.5:1（小格 11px 字也要看得清），
// 相邻两档 RGB 距离 ≥20（分档要分得出），停牌灰与平盘档分开（停牌不能被看成“没涨没跌”），文字对停牌灰同样可读。
test('market cloud bands are defined per theme, readable and distinguishable', async () => {
  for (const theme of ['dark', 'light']) {
    const tokens = await themeTokens(theme)
    for (let i = 0; i < 7; i++) {
      assertReadable(tokens, `cloud-i${i}`, `cloud-b${i}`, theme)
      if (i > 0) {
        const d = rgbDistance(tokens[`cloud-b${i - 1}`], tokens[`cloud-b${i}`])
        assert.ok(d >= 20, `${theme}: --cloud-b${i - 1} vs --cloud-b${i} distance ${d.toFixed(0)}`)
      }
    }
    assertReadable(tokens, 'cloud-halt-ink', 'cloud-halt', theme)
    assert.ok(rgbDistance(tokens['cloud-halt'], tokens['cloud-b3']) >= 30, `${theme}: halted grey must differ from the flat band`)
    assert.ok(tokens['cloud-gap'], `${theme} theme defines --cloud-gap`)
  }
})

// v5 方案 4.1：--up / --down 是 --cn-up / --cn-down 的别名（新代码用短名）；“绿涨红跌”开关用的 --us-up / --us-down 保持和 A 股相反。
test('v5 up/down aliases point at the A-share colors, and the us palette stays inverted', async () => {
  const styles = await readFile(new URL('./styles.css', import.meta.url), 'utf8')
  assert.match(styles, /--up:\s*var\(--cn-up\);/)
  assert.match(styles, /--down:\s*var\(--cn-down\);/)
  for (const theme of ['dark', 'light']) {
    const tokens = await themeTokens(theme)
    assert.equal(tokens['us-up'], tokens['cn-down'], `${theme}: --us-up is the down green`)
    assert.equal(tokens['us-down'], tokens['cn-up'], `${theme}: --us-down is the up red`)
  }
})

// v5 方案 4.1：面板与抬升层（悬停行、输入框、表头）上的三级文字和警告色同样达到 AA；跳价闪烁的软底色上正文仍可读。
test('v5 tokens stay readable on the elevated layer and under the flash tint', async () => {
  for (const theme of ['dark', 'light']) {
    const tokens = await themeTokens(theme)
    assertReadable(tokens, 'warn', 'panel-2', theme)
    assertReadable(tokens, 'ink-3', 'panel-2', theme)
  }
})
