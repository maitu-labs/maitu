#!/usr/bin/env node
// v4 P0：首屏性能测量（方案 10.1、10.4，场景 S18）。用法见 tools/ux-review/README.md 第 7 节。
//
// 口径（决策 D6）：公网域名、已登录、P75。冷上下文（每轮新建浏览器上下文，无 HTTP 缓存）与热上下文
// （同一上下文先把每页走一遍预热，再测）各 PERF_ROUNDS 轮，每轮按页面交替，减少时段偏差。
// 每个样本记录：DOMContentLoaded、关键区块可见、网络空闲、请求数、传输字节、外壳请求数、首屏 API 数、
// index.html TTFB、协议与 TLS 握手。输出中位数与 P75，并对照方案 10.4 的目标值。
//
// 环境变量：
//   PLAYWRIGHT_DIR   必填，playwright 的临时安装目录（不进仓库依赖）
//   MT_BASE_URL      必填，被测实例地址（按 D6 用公网域名；经 SSH 隧道是 HTTP/1.1，数字不可比）
//   MT_SESSION       已登录的会话（mt_session cookie 的值），与 MT_PASSWORD 二选一，给了它就不再登录。
//                    在共享主实例上测时用它：口令只经管道喂给 curl 换会话，不进本进程的环境变量（与 run.mjs 相同）
//   MT_PASSWORD      登录口令；只在内存中使用，不写入任何输出（没有 MT_SESSION 时必填）
//   PERF_ROUNDS      每种上下文的轮数，默认 5
//   PERF_PAGES       要测的页面，逗号分隔，默认 today,watch,screener,news,signals,cloud
//   PERF_MODES       cold,warm（默认两种都测）
//   PERF_LABEL       报告里写的访问方式，例如“公网域名”（默认）或“SSH 隧道”；不要写地址
//   UX_TARGET_LABEL  被测版本的说明（例如镜像标签）
//   UX_CODE          看盘页的证券代码，默认 600519
//   UX_OUT_DIR       输出目录（默认系统临时目录下的 mt-perf-<时间>），写 perf.json 与 perf.md
//
// 输出里不出现实例地址：样本只记页面键与落地 hash。
import { createRequire } from 'node:module'
import { mkdirSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { pathToFileURL } from 'node:url'
import { classifyApiRequests, evaluatePerfTargets, marketPhase, shanghaiParts, shanghaiStamp, summarizePerf } from './checks.mjs'
import { renderPerfReport } from './report.mjs'

const CODE = process.env.UX_CODE || '600519'

/**
 * 页面与关键区块。关键区块 = 能回答这一页问题的第一块数据（方案 10.1 的“关键区块可见”）：
 * 选择器命中的可见元素里出现数字，且不是加载中文案。optional 的页面在落点不对时整页跳过（云图在 P6 之前未上线）。
 */
export const PERF_PAGES = {
  today: { label: '今日', hash: '#/today', key: ['[data-ux-block="cloud-map"]', '[data-ux-block="market-strip"]'] },
  watch: { label: '看盘', hash: `#/watch/stock/${CODE}`, key: ['[data-ux-block="orderbook"]'] },
  screener: { label: '选股', hash: '#/screener', key: ['[data-ux-block="preset"]'] },
  news: { label: '资讯', hash: '#/news', key: ['[data-ux-block="news-item"]'] },
  signals: { label: '信号表现', hash: '#/strategy/signals', key: ['[data-ux-block="track-record"]', 'main table tbody tr'] },
  cloud: { label: '云图', hash: '#/cloud', key: ['[data-ux-block="cloud-map"]'], optional: true },
}

const STREAM = /\/api\/(stream|ai\/chat|ai\/stream)(?:[/?]|$)/

const sleep = (ms) => new Promise((r) => setTimeout(r, ms))

/** 缺哪些环境变量（perf.mjs、switch.mjs 共用）：登录用 MT_SESSION 或 MT_PASSWORD 其一。 */
export function missingAuthEnv(env) {
  const missing = ['PLAYWRIGHT_DIR', 'MT_BASE_URL'].filter((name) => !env[name])
  if (!env.MT_SESSION && !env.MT_PASSWORD) missing.push('MT_SESSION 或 MT_PASSWORD')
  return missing
}

/**
 * 只登录一次，返回已登录的 storageState（只在内存里复用，重复登录失败会触发 429）。perf.mjs、switch.mjs 共用。
 * 给了 MT_SESSION 就直接把它作为 mt_session cookie 放进上下文并核对 /api/auth/status，不发登录请求（同 run.mjs）。
 */
export async function loginState(browser, contextOptions, base, env = process.env) {
  const ctx = await browser.newContext(contextOptions)
  try {
    if (env.MT_SESSION) {
      const url = new URL(base)
      await ctx.addCookies([{ name: 'mt_session', value: env.MT_SESSION, domain: url.hostname, path: '/', secure: url.protocol === 'https:', httpOnly: true, sameSite: 'Lax' }])
      const res = await ctx.request.get(`${base}/api/auth/status`, { maxRedirects: 0 })
      const status = res.ok() ? await res.json() : {}
      if (status.authenticated !== true) throw new Error('MT_SESSION 无效或已过期，请重新用 curl 换一个会话')
    } else {
      const res = await ctx.request.post(`${base}/api/auth/login`, { data: { password: env.MT_PASSWORD }, maxRedirects: 0 })
      if (!res.ok()) throw new Error(`登录失败：HTTP ${res.status()}（429 表示失败次数过多，请稍后再试）`)
    }
    return await ctx.storageState()
  } finally {
    await ctx.close()
  }
}

// 在页面里轮询（requestAnimationFrame）关键区块，第一次可见时返回 performance.now()。必须自包含。
function keyVisibleAt(selectors) {
  for (const sel of selectors) {
    for (const el of Array.from(document.querySelectorAll(sel))) {
      if (!el.getClientRects().length) continue
      const text = el.innerText || ''
      if (/\d/.test(text) && !/加载中|正在加载|计算中/.test(text)) return performance.now()
    }
  }
  return false
}

function navMetrics() {
  const nav = performance.getEntriesByType('navigation')[0]
  const res = performance.getEntriesByType('resource')
  const protocols = new Set()
  if (nav?.nextHopProtocol) protocols.add(nav.nextHopProtocol)
  let bytes = nav ? nav.transferSize : 0
  for (const r of res) {
    bytes += r.transferSize || 0
    if (r.nextHopProtocol) protocols.add(r.nextHopProtocol)
  }
  return {
    hash: location.hash,
    dcl: nav ? Math.round(nav.domContentLoadedEventEnd) : null,
    ttfb: nav ? Math.round(nav.responseStart) : null,
    // TLS 握手：连接复用时 secureConnectionStart 为 0（热上下文通常如此），记 null 不计入统计。
    tls: nav && nav.secureConnectionStart > 0 ? Math.round(nav.connectEnd - nav.secureConnectionStart) : null,
    bytes,
    protocols: Array.from(protocols),
  }
}

async function measure(context, key, def, mode, round) {
  const page = await context.newPage()
  await page.addInitScript(() => {
    try { performance.setResourceTimingBufferSize(2000) } catch { /* 忽略 */ }
  })
  const urls = []
  const inflight = new Set()
  let lastActivity = Date.now()
  page.on('request', (req) => {
    urls.push(req.url())
    if (req.resourceType() === 'eventsource' || STREAM.test(req.url())) return
    inflight.add(req)
    lastActivity = Date.now()
  })
  const done = (req) => { if (inflight.delete(req)) lastActivity = Date.now() }
  page.on('requestfinished', done)
  page.on('requestfailed', done)
  const t0 = Date.now()
  const sample = { page: key, mode, round }
  try {
    await page.goto(`${process.env.MT_BASE_URL.replace(/\/+$/, '')}/${def.hash}`, { waitUntil: 'commit', timeout: 60000 })
    const handle = await page.waitForFunction(keyVisibleAt, def.key, { polling: 'raf', timeout: 30000 }).catch(() => null)
    sample.key = handle ? Math.round(await handle.jsonValue()) : null
    // 网络空闲：除 SSE 与 AI 流以外没有在途请求，且持续 500ms。最多等 40 秒。
    sample.idle = null
    while (Date.now() - t0 < 40000) {
      if (inflight.size === 0 && Date.now() - lastActivity >= 500) { sample.idle = lastActivity - t0; break }
      await sleep(100)
    }
    await page.waitForFunction(() => (performance.getEntriesByType('navigation')[0]?.domContentLoadedEventEnd ?? 0) > 0, null, { timeout: 10000 }).catch(() => {})
    const m = await page.evaluate(navMetrics)
    const api = classifyApiRequests(urls)
    Object.assign(sample, {
      landed: m.hash, dcl: m.dcl, ttfb: m.ttfb, tls: m.tls, kb: Math.round(m.bytes / 1024), protocols: m.protocols,
      requests: urls.filter((u) => !u.startsWith('data:')).length, shell: api.shell, pageOwn: api.pageOwn, api: api.api, stream: api.stream,
    })
    if (def.optional && m.hash.split('?')[0] !== def.hash) sample.skipped = `页面尚未上线（打开 ${def.hash} 落在 ${m.hash || '（空）'}）`
  } catch (err) {
    sample.error = String(err?.message || err).split('\n')[0].slice(0, 160)
  } finally {
    await page.close().catch(() => {})
  }
  return sample
}

async function main() {
  const env = process.env
  const missing = missingAuthEnv(env)
  if (missing.length) {
    console.error(`缺少环境变量 ${missing.join('、')}（见 tools/ux-review/README.md 第 7 节）`)
    process.exit(2)
  }
  const require = createRequire(join(resolve(env.PLAYWRIGHT_DIR), 'package.json'))
  const { chromium } = require('playwright')
  const BASE = env.MT_BASE_URL.replace(/\/+$/, '')
  const rounds = Math.max(1, Number(env.PERF_ROUNDS || 5))
  const pageKeys = (env.PERF_PAGES || Object.keys(PERF_PAGES).join(',')).split(',').map((s) => s.trim()).filter((k) => PERF_PAGES[k])
  const modes = (env.PERF_MODES || 'cold,warm').split(',').map((s) => s.trim()).filter((m) => m === 'cold' || m === 'warm')
  const out = resolve(env.UX_OUT_DIR || join(tmpdir(), `mt-perf-${shanghaiStamp()}`))
  mkdirSync(out, { recursive: true })
  const startedAt = new Date()
  const contextOptions = { viewport: { width: 1440, height: 900 }, locale: 'zh-CN', timezoneId: 'Asia/Shanghai', colorScheme: 'dark' }
  const browser = await chromium.launch()
  const samples = []
  const skipped = new Set()
  const write = () => {
    const summary = summarizePerf(samples)
    const p = shanghaiParts(startedAt)
    const run = {
      generatedAt: new Date().toISOString(), startedAtShanghai: `${p.year}-${p.month}-${p.day} ${p.hour}:${p.minute}`, marketPhase: marketPhase(startedAt),
      access: env.PERF_LABEL || '公网域名', target: env.UX_TARGET_LABEL || '', rounds, pages: pageKeys.map((k) => ({ key: k, label: PERF_PAGES[k].label })),
      samples, summary, targets: evaluatePerfTargets(summary),
    }
    writeFileSync(join(out, 'perf.json'), JSON.stringify(run, null, 2))
    writeFileSync(join(out, 'perf.md'), renderPerfReport(run))
  }
  try {
    // 只登录一次（或直接用 MT_SESSION），会话只在内存里复用。
    const storageState = await loginState(browser, contextOptions, BASE, env)
    const init = (ctx) => ctx.addInitScript(() => {
      try { localStorage.setItem('mt-theme', 'dark'); localStorage.setItem('mt-onboarded-v1', '1') } catch { /* 忽略 */ }
    })

    let warm = null
    if (modes.includes('warm')) {
      warm = await browser.newContext({ ...contextOptions, storageState })
      await init(warm)
      for (const key of pageKeys) await measure(warm, key, PERF_PAGES[key], 'warm', 0) // 预热，不计入
    }
    for (let round = 1; round <= rounds; round++) {
      for (const mode of modes) {
        for (const key of pageKeys) {
          if (skipped.has(key)) continue
          let ctx = warm
          if (mode === 'cold') {
            ctx = await browser.newContext({ ...contextOptions, storageState })
            await init(ctx)
          }
          const sample = await measure(ctx, key, PERF_PAGES[key], mode, round)
          if (mode === 'cold') await ctx.close()
          samples.push(sample)
          if (sample.skipped) skipped.add(key)
          console.log(`${mode} 第 ${round} 轮 ${PERF_PAGES[key].label}：${sample.skipped || sample.error || `DCL ${sample.dcl}ms，关键区块 ${sample.key ?? '—'}ms，空闲 ${sample.idle ?? '—'}ms，请求 ${sample.requests}，${sample.kb}KB`}`)
          write()
        }
      }
    }
    if (warm) await warm.close()
  } finally {
    await browser.close()
  }
  write()
  console.log(`输出目录：${out}`)
}

if (process.argv[1] && import.meta.url === pathToFileURL(resolve(process.argv[1])).href) {
  main().catch((err) => {
    console.error(String(err?.message || err).split('\n')[0])
    process.exit(1)
  })
}
