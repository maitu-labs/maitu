import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import vm from 'node:vm'
import { DEFAULT_DENSITY, DENSITIES, DENSITY_LIST_ROW_PX, DENSITY_ROW_PX, DENSITY_STORAGE_KEY, parseDensity } from './densityMode.ts'

test('density defaults to comfortable (decision D10); only "compact" switches it', () => {
  assert.equal(DEFAULT_DENSITY, 'comfortable')
  assert.equal(DENSITY_STORAGE_KEY, 'mt-density')
  assert.equal(parseDensity('compact'), 'compact')
  assert.equal(parseDensity('comfortable'), 'comfortable')
  assert.equal(parseDensity(null), 'comfortable')
  assert.equal(parseDensity('dense'), 'comfortable')
})

const styles = readFileSync(new URL('./styles.css', import.meta.url), 'utf8')

/** 收集选择器满足 predicate 的规则块里的 --density-* 变量。 */
function densityVars(predicate) {
  const vars = {}
  for (const [, selector, body] of styles.matchAll(/([^{}]*)\{([^{}]*)\}/g)) {
    if (!predicate(selector.trim())) continue
    for (const [, name, value] of body.matchAll(/--(density-[\w-]+):\s*([^;]+);/g)) vars[name] = value.trim()
  }
  return vars
}

test('styles.css density tokens match the row heights used by virtual scrolling', () => {
  const comfortable = densityVars((s) => s.split(',').some((part) => part.trim() === ':root'))
  const compact = densityVars((s) => s.includes('[data-density="compact"]'))
  assert.equal(comfortable['density-row'], `${DENSITY_ROW_PX.comfortable}px`)
  assert.equal(comfortable['density-font'], '13px')
  assert.equal(compact['density-row'], `${DENSITY_ROW_PX.compact}px`)
  assert.equal(compact['density-font'], '12px')
  // v5 方案 4.3：舒适 34 / 46 / 12，紧凑 28 / 38 / 8（表格行高 / 看盘左栏行高 / 面板内边距）。
  assert.deepEqual(DENSITY_ROW_PX, { comfortable: 34, compact: 28 })
  assert.equal(comfortable['density-list-row'], `${DENSITY_LIST_ROW_PX.comfortable}px`)
  assert.equal(compact['density-list-row'], `${DENSITY_LIST_ROW_PX.compact}px`)
  assert.equal(comfortable['density-pad'], '12px')
  assert.equal(compact['density-pad'], '8px')
  // 表格单元格内边距由密度变量推导，而不是写死像素。
  assert.match(styles, /\.table \{[^}]*--cell-py:[^;]*var\(--density-row\)[^;]*var\(--density-font\)/)
  assert.match(styles, /\.table \{[^}]*font-size: var\(--density-font\)/)
  assert.match(styles, /\.table td \{[^}]*padding: var\(--cell-py\) var\(--cell-px\)/)
})

// index.html 的防闪屏脚本在 React 之前执行，必须与 parseDensity 得出同样的密度，否则首帧会跳一下。
const html = readFileSync(new URL('../index.html', import.meta.url), 'utf8')
const bootScript = /<script id="theme-boot">([\s\S]*?)<\/script>/.exec(html)?.[1]

function runBoot({ stored, storageThrows = false }) {
  const root = { dataset: {}, style: {} }
  const localStorage = { getItem: (key) => { if (storageThrows) throw new Error('denied'); return key === DENSITY_STORAGE_KEY ? stored : null } }
  vm.runInNewContext(bootScript, { localStorage, window: {}, document: { documentElement: root } })
  return root
}

test('index.html boot script sets data-density the same way as densityMode.ts', () => {
  assert.ok(bootScript, 'index.html keeps a <script id="theme-boot"> block')
  for (const stored of [...DENSITIES, null, 'bogus']) {
    assert.equal(runBoot({ stored }).dataset.density, parseDensity(stored), `stored=${stored}`)
  }
  assert.equal(runBoot({ stored: 'compact', storageThrows: true }).dataset.density, 'comfortable')
})

// 所有屏幕上的表格都要跟随界面密度：要么用 .table（内边距由 --density-row 推导），
// 要么单元格内边距直接引用 --density-row。研究报告打印页（research-print-sheet）按 A4 毫米排版，不参与密度。
test('every on-screen <table> follows the density tokens', async () => {
  const { readdirSync } = await import('node:fs')
  const root = new URL('./', import.meta.url)
  const files = readdirSync(root, { recursive: true }).filter((f) => String(f).endsWith('.tsx'))
  const offenders = []
  for (const file of files) {
    const src = readFileSync(new URL(String(file).replaceAll('\\', '/'), root), 'utf8')
    for (const [tag] of src.matchAll(/<table\b[^>]*>/g)) {
      const usesTableClass = /className=[{"`][^>]*(?<![\w-])table(?![\w-])/.test(tag)
      const usesDensity = src.includes('var(--density-row)')
      const printOnly = src.includes('research-print-sheet')
      if (!usesTableClass && !usesDensity && !printOnly) offenders.push(`${file}: ${tag}`)
    }
  }
  assert.deepEqual(offenders, [])
})
