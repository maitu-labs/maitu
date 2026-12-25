import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import { fileURLToPath } from 'node:url'
import { checkAI, usSymbols } from './browser.mjs'
import { compare, items, pages, render, summarize } from './report.mjs'

test('三次取中位数和最慢值，失败时不剔除慢样本', () => {
  const samples = [{ ms: 220, requests: 2, bytes: 30 }, { ms: 10, requests: 3, bytes: 15 }, { ms: 100, requests: 1, bytes: 20 }]
  assert.deepEqual(summarize(samples), { count: 3, medianMs: 100, worstMs: 220, requests: 2, bytes: 20 })
  assert.deepEqual(summarize([...samples.slice(1), { error: 'timeout' }]), { count: 2 })
  assert.equal(pages.length, 8)
  assert.equal(new Set(pages.map(p => p.hash)).size, 8)
  assert.equal(items('restart').length, 8)
})

test('AI 配置缺字段、启用模型或保留任一密钥都不能打开页面', () => {
  const off = { config: { enabled: false }, apiKeySet: false, effectiveConfigured: false, status: { envApiKeySet: false } }
  checkAI(off)
  for (const change of [{ status: {} }, { config: { enabled: true } }, { apiKeySet: true },
    { effectiveConfigured: true }, { status: { envApiKeySet: true } }]) {
    assert.throws(() => checkAI({ ...off, ...change }))
  }
  assert.deepEqual(usSymbols({ installed: false }), [])
  const codes = usSymbols({ installed: true, items: [{ code: 'ADP' }] })
  assert.equal(codes.includes('ADP'), false)
  assert.equal(new Set(codes.slice(0, 3)).size, 3)
})

function fixture() {
  const results = Object.fromEntries(items('normal').map(([key]) => [key, { count: 3, medianMs: 100 }]))
  return { schema: 1, started: '20261225-1200', engine: 'duckdb', mode: 'normal', results }
}

test('严格超过 20% 才标出，拒绝不同口径、缺失或无效的结果', () => {
  const a = fixture(), b = fixture()
  b.results.today.medianMs = 120
  b.results.news.medianMs = 50
  assert.equal(compare(a, b).exitCode, 0)
  b.results.cloud.medianMs = 120.1
  assert.equal(compare(a, b).exitCode, 1)
  assert.match(compare(a, b).table, /云图首开.*变慢超过/)
  assert.throws(() => compare(a, { ...b, mode: 'restart' }))
  assert.throws(() => compare(a, { ...b, engine: 'sqlite-fallback' }))
  delete b.results.cloud
  assert.equal(compare(a, b).exitCode, 2)
  assert.match(compare(a, b).table, /云图首开.*缺样本/)
})

test('离线比较不需浏览器，不回显额外字段、异常文本或环境变量', () => {
  const dir = mkdtempSync(join(tmpdir(), 'mt-perf-test-'))
  try {
    const file = join(dir, 'test.json')
    const cli = fileURLToPath(new URL('./run.mjs', import.meta.url))
    const run = { ...fixture(), debug: 'should-stay-private' }
    assert.doesNotMatch(render(run), /should-stay-private/)
    const exec = () => spawnSync(process.execPath, [cli, 'compare', file, file], {
      encoding: 'utf8', env: { MT_PASSWORD: run.debug, MT_BASE_URL: run.debug },
    })
    writeFileSync(file, JSON.stringify(run))
    const good = exec()
    assert.equal(good.status, 0)
    assert.doesNotMatch(good.stdout + good.stderr, /should-stay-private/)
    writeFileSync(file, run.debug)
    const bad = exec()
    assert.equal(bad.status, 2)
    assert.doesNotMatch(bad.stdout + bad.stderr, /should-stay-private/)
  } finally {
    rmSync(dir, { recursive: true })
  }
})
