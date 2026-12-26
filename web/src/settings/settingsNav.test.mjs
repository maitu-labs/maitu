import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'

const src = (path) => readFileSync(new URL(path, import.meta.url), 'utf8')

test('v11 P5：定位到折叠的设置项时先把它展开', () => {
  assert.match(src('./SettingsPage.tsx'), /closest\('details'\)[\s\S]{0,80}\.open = true/)
})

test('v11 P5：策略库右上角只留“新建”，参数网格和母组合在策略编辑页的“⋯”里', () => {
  const library = src('../pages/strategy/library/LibraryPage.tsx')
  const editor = src('../pages/strategy/edit/StrategyEditor.tsx')
  assert.doesNotMatch(library, /strategy-tools/)
  assert.match(editor, /pageHref\('strategy-tools', \{ tool: 'lab' \}\)/)
  assert.match(editor, /pageHref\('strategy-tools', \{ tool: 'combo' \}\)/)
})
