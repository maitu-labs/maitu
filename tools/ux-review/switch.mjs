#!/usr/bin/env node
// v4 P18：页面切换计时（方案 10.4“页面首次切换 ≤0.8 秒、再次进入 ≤150ms”，S18）。P17 复评用的是一次性脚本，这里固化下来。
//
// 测法（与 P17 第 7 节一致）：已登录打开今日页，等 15 秒（空闲预取已发生）；悬停顶栏入口 300ms 再点，
// 计时到目标页关键区块出现（关键区块与 perf.mjs 的 PERF_PAGES 同一套）；切回今日页再点一次记“再次进入”。
// 每页 SWITCH_ROUNDS 轮，输出中位数与 P75。每次切换同时记下点击到关键区块之间发出的接口请求（路径与耗时），
// 用来找“多出来的一次串行往返”。
//
// 环境变量：PLAYWRIGHT_DIR、MT_BASE_URL、MT_SESSION 或 MT_PASSWORD（只在内存中使用）同 perf.mjs；
//   SWITCH_ROUNDS  每页轮数，默认 3
//   SWITCH_PAGES   默认 signals,screener,news,cloud
//   UX_OUT_DIR     输出目录（写 switch.json），默认系统临时目录
// 输出里不出现实例地址：请求只记路径。
import { createRequire } from 'node:module'
import { mkdirSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { pathToFileURL } from 'node:url'
import { loginState, missingAuthEnv, PERF_PAGES } from './perf.mjs'
import { shanghaiStamp } from './checks.mjs'

/** 顶栏入口的文字（宽屏 1440 下都在顶栏，不在“更多”里）。 */
export const SWITCH_LINKS = { signals: '策略与战绩', screener: '选股', news: '资讯', cloud: '云图', today: '今日' }

const sleep = (ms) => new Promise((r) => setTimeout(r, ms))

function keyVisible(selectors) {
  for (const sel of selectors) {
    for (const el of Array.from(document.querySelectorAll(sel))) {
      if (!el.getClientRects().length) continue
      const text = el.innerText || ''
      if (/\d/.test(text) && !/加载中|正在加载|计算中/.test(text)) return true
    }
  }
  return false
}

/** 中位数与 P75（最近秩）。 */
export function quantiles(values) {
  const v = values.filter((x) => Number.isFinite(x)).sort((a, b) => a - b)
  if (!v.length) return { median: null, p75: null }
  const at = (q) => v[Math.min(v.length - 1, Math.max(0, Math.ceil(q * v.length) - 1))]
  return { median: at(0.5), p75: at(0.75) }
}

async function navLink(page, key) {
  const text = SWITCH_LINKS[key]
  return page.locator('header nav a, header a').filter({ hasText: new RegExp(`^\\s*${text}\\s*$`) }).first()
}

async function timedSwitch(page, key, hover) {
  const link = await navLink(page, key)
  const reqs = []
  const onReq = (req) => {
    const url = new URL(req.url())
    if (!url.pathname.startsWith('/api/') || url.pathname === '/api/stream') return
    const started = Date.now()
    req.response().then(() => reqs.push({ path: url.pathname + url.search, at: started - t0, ms: Date.now() - started }), () => {})
  }
  if (hover) {
    await link.hover()
    await sleep(300)
  }
  page.on('request', onReq)
  const t0 = Date.now()
  await link.click()
  const ok = await page.waitForFunction(keyVisible, PERF_PAGES[key].key, { polling: 'raf', timeout: 20000 }).then(() => true, () => false)
  const ms = Date.now() - t0
  await sleep(300)
  page.off('request', onReq)
  return { ms: ok ? ms : null, requests: reqs.filter((r) => r.at <= ms) }
}

async function main() {
  const env = process.env
  const missing = missingAuthEnv(env)
  if (missing.length) { console.error(`缺少环境变量 ${missing.join('、')}`); process.exit(2) }
  const require = createRequire(join(resolve(env.PLAYWRIGHT_DIR), 'package.json'))
  const { chromium } = require('playwright')
  const BASE = env.MT_BASE_URL.replace(/\/+$/, '')
  const rounds = Math.max(1, Number(env.SWITCH_ROUNDS || 3))
  const keys = (env.SWITCH_PAGES || 'signals,screener,news,cloud').split(',').map((s) => s.trim()).filter((k) => PERF_PAGES[k] && SWITCH_LINKS[k])
  const out = resolve(env.UX_OUT_DIR || join(tmpdir(), `mt-switch-${shanghaiStamp()}`))
  mkdirSync(out, { recursive: true })
  const browser = await chromium.launch()
  const options = { viewport: { width: 1440, height: 900 }, locale: 'zh-CN', timezoneId: 'Asia/Shanghai', colorScheme: 'dark' }
  const results = []
  try {
    const storageState = await loginState(browser, options, BASE, env)
    for (let round = 0; round < rounds; round++) {
      for (const key of keys) {
        // 每页一个新上下文：“首次切换”不吃上一页留下的缓存。
        const ctx = await browser.newContext({ ...options, storageState })
        await ctx.addInitScript(() => { try { localStorage.setItem('mt-theme', 'dark'); localStorage.setItem('mt-onboarded-v1', '1') } catch { /* 忽略 */ } })
        const page = await ctx.newPage()
        await page.goto(`${BASE}/#/today`, { waitUntil: 'domcontentloaded' })
        await page.waitForFunction(keyVisible, PERF_PAGES.today.key, { polling: 500, timeout: 30000 }).catch(() => {})
        await sleep(15000)
        const first = await timedSwitch(page, key, true)
        await timedSwitch(page, 'today', false)
        await sleep(1500)
        const again = await timedSwitch(page, key, true)
        await ctx.close()
        results.push({ round, key, first: first.ms, again: again.ms, firstRequests: first.requests, againRequests: again.requests })
        console.log(`round ${round} ${PERF_PAGES[key].label}: 首次 ${first.ms ?? '—'}ms，再次 ${again.ms ?? '—'}ms`)
        for (const r of first.requests) console.log(`    首次 +${r.at}ms ${r.ms}ms ${r.path}`)
        for (const r of again.requests) console.log(`    再次 +${r.at}ms ${r.ms}ms ${r.path}`)
      }
    }
  } finally {
    await browser.close()
  }
  const summary = keys.map((key) => {
    const rows = results.filter((r) => r.key === key)
    return { key, label: PERF_PAGES[key].label, first: quantiles(rows.map((r) => r.first)), again: quantiles(rows.map((r) => r.again)) }
  })
  for (const s of summary) console.log(`${s.label}: 首次 中位 ${s.first.median} / P75 ${s.first.p75}；再次 中位 ${s.again.median} / P75 ${s.again.p75}`)
  writeFileSync(join(out, 'switch.json'), JSON.stringify({ generatedAt: new Date().toISOString(), rounds, results, summary }, null, 2))
  console.log(`输出目录：${out}`)
}

if (process.argv[1] && import.meta.url === pathToFileURL(resolve(process.argv[1])).href) {
  main().catch((err) => { console.error(String(err?.message || err).split('\n')[0]); process.exit(1) })
}
