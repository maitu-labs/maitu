import assert from 'node:assert/strict'
import test from 'node:test'
import { readdir, readFile } from 'node:fs/promises'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { GLOBAL_SHORTCUTS, HELP, HELP_GROUPS, PAGE_HELP, AIM_LABEL, helpFor, pageHelpFor, searchHelp } from './registry.ts'
import { GLOSSARY } from '../glossary.ts'
import { PAGE_META } from '../navigationModel.ts'

const SRC = fileURLToPath(new URL('..', import.meta.url))

/** 取源码里全部 data-ux-block 值：属性字面量、{表达式} 里的全部字符串字面量（含三元）、对象字面量写法。 */
export function uxBlockKeys(text) {
  const keys = new Set()
  for (const m of text.matchAll(/data-ux-block=(?:"([^"]+)"|'([^']+)'|\{)/g)) {
    if (m[1] || m[2]) { keys.add(m[1] || m[2]); continue }
    const start = m.index + m[0].length - 1
    let depth = 0
    let end = start
    for (; end < text.length; end++) {
      if (text[end] === '{') depth++
      else if (text[end] === '}' && --depth === 0) break
    }
    for (const s of text.slice(start + 1, end).matchAll(/'([^'\\]+)'|"([^"\\]+)"|`([^`$\\]+)`/g)) keys.add(s[1] || s[2] || s[3])
  }
  for (const m of text.matchAll(/['"]data-ux-block['"]\s*:\s*['"]([^'"]+)['"]/g)) keys.add(m[1])
  keys.delete('data-ux-block')
  return keys
}

async function sourceFiles(dir) {
  const out = []
  for (const entry of await readdir(dir, { withFileTypes: true })) {
    const path = join(dir, entry.name)
    if (entry.isDirectory()) {
      if (entry.name !== 'test' && entry.name !== 'node_modules') out.push(...await sourceFiles(path))
    } else if (/\.(ts|tsx)$/.test(entry.name) && !entry.name.endsWith('.d.ts')) {
      out.push(path)
    }
  }
  return out
}

test('uxBlockKeys finds literal, ternary and object-literal markers but not the prop name itself', () => {
  const sample = `
    <section data-ux-block="market-strip">
    <li data-ux-block={focused ? 'focused-news' : undefined}>
    <section data-ux-block={group.key === 'global' ? 'global-markets' : "research-group"} data-group={group.key}>
    <section data-ux-block={rest['data-ux-block']}>
    h(Panel, { 'data-ux-block': 'position' })
    'data-ux-block'?: string
  `
  assert.deepEqual([...uxBlockKeys(sample)].sort(), ['focused-news', 'global', 'global-markets', 'market-strip', 'position', 'research-group'].sort())
})

// v4 方案第 9 节② / P0 自动检查：页面上每个 data-ux-block 都要有帮助条目（ⓘ 与 ⌘K 都从这里取内容）。
// 新增区块时请在 web/src/help/<页面>.ts 补一条；只用于比较的字面量（如上例的 'global'）请在 NOT_BLOCKS 里登记。
const NOT_BLOCKS = new Set(['global'])

test('every data-ux-block in the source has a help entry', async () => {
  const found = new Map()
  for (const file of await sourceFiles(SRC)) {
    if (file.includes(`${join('src', 'help')}`)) continue
    const text = await readFile(file, 'utf8')
    for (const key of uxBlockKeys(text)) if (!NOT_BLOCKS.has(key)) found.set(key, file.slice(SRC.length))
  }
  assert.ok(found.size >= 60, `scanner found only ${found.size} data-ux-block keys; is the extractor broken?`)
  const missing = [...found].filter(([key]) => !HELP[key]).map(([key, file]) => `${key}（${file}）`)
  assert.deepEqual(missing, [], `这些 data-ux-block 没有帮助条目，请在 web/src/help/<页面>.ts 补上：\n${missing.join('\n')}`)
})

test('help keys are unique across page files', () => {
  const owner = new Map()
  for (const [group, entries] of Object.entries(HELP_GROUPS)) {
    for (const key of Object.keys(entries)) {
      assert.ok(!owner.has(key), `help key ${key} is defined in both ${owner.get(key)} and ${group}`)
      owner.set(key, group)
    }
  }
  assert.equal(Object.keys(HELP).length, owner.size)
})

test('every help entry answers the five questions in plain Chinese', () => {
  const pages = new Set(PAGE_META.map((p) => p.path))
  for (const [key, entry] of Object.entries(HELP)) {
    for (const field of ['title', 'what', 'helps', 'source', 'track']) {
      assert.equal(typeof entry[field], 'string', `${key}.${field}`)
      assert.ok(entry[field].trim().length >= 2, `${key}.${field} is empty`)
    }
    assert.ok(AIM_LABEL[entry.aim], `${key}.aim must be one of the four questions`)
    assert.ok(entry.what.length <= 140 && entry.helps.length <= 140, `${key}: keep what / helps short (≤140 chars)`)
    for (const term of entry.terms ?? []) assert.ok(term in GLOSSARY, `${key} references unknown glossary term ${term}`)
    if (entry.trackPage) assert.ok(pages.has(entry.trackPage), `${key}.trackPage ${entry.trackPage} is not a page`)
    assert.doesNotMatch(entry.what + entry.helps, /context deadline|undefined|null|TODO/i, `${key} leaks raw text`)
  }
})

// 每个路由页都有“这页怎么用”（新页面由对应页面包补，例如 P6 的 help/cloud.ts）。v5 W11 起 18 个路由页，v6-W3 加 4 个策略路由共 22 个，v6-W7 删去旧的“策略回测”共 21 个，
// 被合并的页面（场外基金、事件日历、研究首页、估值与历史、温度计实验室、母组合、AI 工作台、永续）不再单独有页面帮助。
const CURRENT_PAGES = PAGE_META.map((p) => p.path)

test('v5 W11: page help only for live routes (no stale entries for merged pages)', () => {
  assert.equal(CURRENT_PAGES.length, 21)
  const pages = new Set(CURRENT_PAGES)
  for (const key of Object.keys(PAGE_HELP)) assert.ok(pages.has(key), `PAGE_HELP.${key} is not a route any more`)
  for (const gone of ['funds', 'calendar', 'research', 'history', 'temperature-lab', 'combo', 'ai', 'perp', 'backtest']) assert.equal(pageHelpFor(gone), undefined, gone)
})

test('every current page has a “how to use this page” entry whose blocks exist', () => {
  for (const path of CURRENT_PAGES) {
    const page = pageHelpFor(path)
    assert.ok(page, `page ${path} has no help`)
    assert.ok(page.title && page.summary, `page ${path} needs title and summary`)
    assert.ok(page.steps.length >= 2 && page.steps.length <= 6, `page ${path} should have 2–6 steps`)
    for (const block of page.blocks) assert.ok(helpFor(block), `page ${path} lists unknown block ${block}`)
    for (const s of page.shortcuts ?? []) assert.ok(s.keys.length > 0 && s.desc, `page ${path} shortcut is incomplete`)
  }
  assert.ok(Object.keys(PAGE_HELP).length >= CURRENT_PAGES.length)
})

test('global shortcuts include ? and the command palette', () => {
  const descs = GLOBAL_SHORTCUTS.map((s) => s.keys.join('+'))
  assert.ok(descs.includes('?'))
  assert.ok(descs.includes('Ctrl+K'))
})

test('helpFor / pageHelpFor tolerate missing keys and searchHelp ranks title hits first', () => {
  assert.equal(helpFor(undefined), undefined)
  assert.equal(helpFor('no-such-block'), undefined)
  assert.equal(pageHelpFor('no-such-page'), undefined)
  assert.deepEqual(searchHelp('  '), [])
  const hits = searchHelp('五档')
  assert.ok(hits.length > 0)
  assert.equal(hits[0].key, 'orderbook')
  assert.ok(searchHelp('仓位', 3).length <= 3)
})
