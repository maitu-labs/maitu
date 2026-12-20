// v5 W11：pageHref(未知页面键) 会静默回落今日，typecheck 抓不到。扫一遍源码里写死的页面键和旧地址，
// 确保它们都指向还存在的页面（被合并的页面一律改写成新位置）。
import assert from 'node:assert/strict'
import test from 'node:test'
import { readdirSync, readFileSync, statSync } from 'node:fs'
import { join, relative } from 'node:path'
import { fileURLToPath } from 'node:url'
import { MERGED_ROUTES, PAGE_META, STRATEGY_COMPAT_ROUTES } from './navigationModel.ts'

const root = fileURLToPath(new URL('.', import.meta.url))
const pages = new Set(PAGE_META.map((page) => page.path))

function sources(dir = root) {
  const out = []
  for (const name of readdirSync(dir)) {
    const path = join(dir, name)
    if (statSync(path).isDirectory()) out.push(...sources(path))
    else if (/\.(ts|tsx)$/.test(name) && !/\.test\./.test(name)) out.push(path)
  }
  return out
}

const files = sources().map((path) => ({ file: relative(root, path).replaceAll('\\', '/'), text: readFileSync(path, 'utf8') }))

test('page keys written in source code are live pages', () => {
  const patterns = [
    /pageHref\('([a-z-]+)'/g,
    /isPageHash\([^,()]+, '([a-z-]+)'\)/g,
    /trackPage: '([a-z-]+)'/g,
    /<(?:PageHeader|PageHelp)\b[^>]*\bpage="([a-z-]+)"/g,
  ]
  const bad = []
  for (const { file, text } of files) {
    for (const pattern of patterns) {
      for (const match of text.matchAll(pattern)) if (!pages.has(match[1])) bad.push(`${file}: ${match[0]}`)
    }
  }
  assert.deepEqual(bad, [])
})

test('no link points at a merged page’s old address', () => {
  // 只看链接字面量（'#/…'、`#/…`、"#/…"）；navigationModel 自己的跳转表与别名表除外。
  // v6-W7：旧的“策略回测”页（#/strategy/backtest、#/backtest）也删了，链接一律写新地址（策略编辑页、一句话建策略、高级工具）。
  const old = [...Object.keys(MERGED_ROUTES), ...STRATEGY_COMPAT_ROUTES, 'ai', 'funds', 'calendar', 'perp', 'combo', 'history', 'temperature-lab', 'backtest']
  const link = new RegExp(`['"\`]#/(?:${old.map((route) => route.replace(/[/-]/g, (c) => `\\${c}`)).join('|')})(?=[?'"\`/]|$)`, 'g')
  const bad = []
  for (const { file, text } of files) {
    if (file === 'navigationModel.ts') continue
    for (const match of text.matchAll(link)) bad.push(`${file}: ${match[0]}`)
  }
  assert.deepEqual(bad, [])
})
