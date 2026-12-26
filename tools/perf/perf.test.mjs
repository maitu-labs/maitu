import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import { fileURLToPath } from 'node:url'
import { loginState } from '../ux-review/perf.mjs'
import { checkAI, usSymbols, visible } from './browser.mjs'
import { compare, items, pages, render, summarize } from './report.mjs'
import { checkCopy, prepareReports, reviewTarget } from './review.mjs'

test('测速只接受专用回环地址和本次命令的副本确认', () => {
  const confirm = ['--confirm-copy']
  const local = 'http://127.0.0.1'
  const env = { MT_PERF_REVIEW_URL: local }
  assert.deepEqual(reviewTarget(confirm, env), { base: local, mode: 'normal' })
  assert.deepEqual(reviewTarget(['--restart', ...confirm], { MT_PERF_REVIEW_URL: 'https://[::1]/' }),
    { base: 'https://[::1]', mode: 'restart' })
  assert.throws(() => reviewTarget([], env))
  assert.throws(() => reviewTarget(['--restart'], env))
  assert.throws(() => reviewTarget(confirm, { MT_BASE_URL: local }))
  assert.throws(() => reviewTarget([...confirm, '--other'], env))
  for (const url of ['https://example.invalid', 'http://0.0.0.0', 'http://[::]', 'http://127.0.0.1.invalid',
    'http://127.0.0.1@example.invalid', 'http://user@127.0.0.1', 'ftp://127.0.0.1', local + '/other', local + '?q', local + '#x']) {
    assert.throws(() => reviewTarget(confirm, { MT_PERF_REVIEW_URL: url }))
  }
})

test('副本标记必须获准且对照 Host 必须被拒绝，禁止重定向', async () => {
  const probe = (marker, control) => checkCopy({
    async get(path, options) {
      assert.equal(path, '/healthz')
      assert.equal(options.maxRedirects, 0)
      const status = options.headers.Host === 'mt-perf-copy' ? marker : control
      return { status: () => status, json: async () => ({ ok: true }) }
    },
  })
  await probe(200, 403)
  await assert.rejects(probe(403, 403))
  await assert.rejects(probe(200, 200))
  await assert.rejects(probe(307, 403))
})

test('共用登录函数对 307 不跟随、不返回会话，正常登录仍只发一次', async () => {
  for (const status of [307, 200]) {
    let calls = 0, closed = false
    const ctx = {
      request: {
        async post(path, options) {
          calls++
          assert.equal(path, '/api/auth/login')
          assert.equal(options.maxRedirects, 0)
          return { ok: () => status === 200, status: () => status }
        },
      },
      storageState: async () => ({ cookies: [] }),
      close: async () => { closed = true },
    }
    const login = loginState({ newContext: async () => ctx }, {}, '', { MT_PASSWORD: '' })
    if (status === 307) await assert.rejects(login, /HTTP 307/)
    else assert.deepEqual(await login, { cookies: [] })
    assert.equal(calls, 1)
    assert.ok(closed)
  }
})

test('已有任一报告时提前拒绝，检查后出现的文件也不会覆盖', t => {
  for (const name of ['perf.md', 'perf.json']) {
    const dir = mkdtempSync(join(tmpdir(), 'mt-perf-output-'))
    t.after(() => rmSync(dir, { recursive: true }))
    const write = prepareReports(dir)
    const old = join(dir, name)
    writeFileSync(old, 'old')
    assert.throws(() => prepareReports(dir))
    assert.throws(() => write({}, 'new'))
    assert.equal(readFileSync(old, 'utf8'), 'old')
  }
})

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

test('数据健康页有异常或全部正常都算打开完成，检查中不算', t => {
  const target = pages.find(p => p.key === 'data')
  const src = readFileSync(new URL('../../web/src/pages/data/DataPage.tsx', import.meta.url), 'utf8')
  const attrs = target.selector.split(',').map(s => s.trim().slice(1, -1))
  for (const attr of attrs) assert.ok(src.includes(attr + '='), `页面里已经没有 ${attr}`)
  const old = globalThis.document
  t.after(() => { globalThis.document = old })
  const ready = (...shown) => {
    globalThis.document = { querySelectorAll: selector => shown.filter(attr => selector.split(',').some(s => s.trim() === `[${attr}]`))
      .map(() => ({ checkVisibility: () => true, getClientRects: () => [{}] })) }
    return visible(target) !== false
  }
  assert.equal(ready(), false, '正在检查')
  assert.equal(ready('data-anomaly-count'), true, '全是异常')
  assert.equal(ready('data-anomaly-count', 'data-health-summary'), true, '部分异常')
  assert.equal(ready('data-health-summary'), true, '全部正常')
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
