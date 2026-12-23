import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import { SCENARIOS } from '../../tools/ux-review/scenarios.mjs'

// v8 G7 P2-11：方案 5.1 节的 Y1–Y12 都有脚本场景。
test('v8 G7：Y1–Y12 都有脚本场景，编号不重复', () => {
  const ids = SCENARIOS.filter((s) => s.suite === 'v8').map((s) => s.id)
  assert.equal(new Set(ids).size, ids.length)
  for (let i = 1; i <= 12; i++) assert.ok(ids.includes(`Y${i}`), `缺 Y${i}`)
})

test('v8 G7：Y4、Y12 的写入步骤只在允许写入时做，做完还原', () => {
  const src = readFileSync(new URL('../../tools/ux-review/scenarios.mjs', import.meta.url), 'utf8')
  const y4 = src.slice(src.indexOf("id: 'Y4'"), src.indexOf("id: 'Y11'"))
  assert.match(y4, /us\.name !== 'us-market-fake' \|\| !h\.allowWrite/)
  assert.match(y4, /finally \{\s*const back = await save\(''\)/)
  const y12 = src.slice(src.indexOf("id: 'Y12'"))
  assert.match(y12, /if \(h\.allowWrite\) \{/)
  assert.match(y12, /finally \{\s*for \(const id of added\)/)
})
