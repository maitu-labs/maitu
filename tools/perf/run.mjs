#!/usr/bin/env node
import { readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { join, resolve } from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'
import { loginState } from '../ux-review/perf.mjs'
import { shanghaiStamp } from '../ux-review/checks.mjs'
import { checkAI, contextOptions, runRound, usSymbols } from './browser.mjs'
import { compare, engines, items, render, rounds, summarize } from './report.mjs'
import { checkCopy, prepareReports, reviewTarget } from './review.mjs'

let stage = '参数检查'

async function get(request, path) {
  const response = await request.get(path, { maxRedirects: 0 })
  if (!response.ok()) throw new Error()
  return response.json()
}

// 只观察运行秒数。由评审容器的操作者在另一终端重启，不让脚本拥有主机控制权限。
async function awaitRestart(probe, request, round) {
  stage = '等待重启'
  console.error(`第 ${round} 轮，请在另一终端重启评审容器。`)
  const deadline = Date.now() + 300_000
  let checked = false
  while (Date.now() < deadline) {
    const health = await get(probe, '/healthz').catch(() => null)
    const age = health?.uptimeSec
    if (health?.ok && Number.isInteger(age) && age >= 0) {
      if (!checked && age < 30) {
        stage = '重启后核对评审副本标记'
        await checkCopy(probe)
        stage = '重启后核对 AI 已关闭且无密钥'
        checkAI(await get(request, '/api/ai/config'))
        checked = true
        stage = '等待启动第 30 秒'
      } else if (checked && age >= 30) {
        if (age !== 30) throw new Error()
        return
      }
    }
    await delay(250)
  }
  throw new Error()
}

async function collect(browser, storageState, { base, mode, probe, started, write }) {
  const ctx = await browser.newContext({ baseURL: base, storageState })
  try {
    stage = '核对 AI 已关闭且无密钥'
    checkAI(await get(ctx.request, '/api/ai/config'))
    stage = '读取分析引擎'
    const { engine } = await get(ctx.request, '/api/version')
    if (!engines.includes(engine)) throw new Error()
    const samples = Object.fromEntries(items(mode).map(([key]) => [key, []]))
    const codes = mode === 'normal' ? usSymbols(await get(ctx.request, '/api/us/watch').catch(() => null)) : []
    for (let round = 1; round <= rounds; round++) {
      if (mode === 'restart') await awaitRestart(probe, ctx.request, round)
      stage = '浏览器测速'
      await runRound({
        browser, storageState, base, mode, round, code: codes[round - 1],
        record(key, sample) {
          samples[key].push(sample)
          console.error(`第 ${round} 轮 ${key} ${sample.error ?? sample.ms + ' ms'}`)
        },
      })
    }
    const results = Object.fromEntries(Object.entries(samples).map(([key, rows]) => [key, summarize(rows)]))
    const run = { schema: 1, mode, engine, started, results, samples }
    stage = '写入报告'
    const md = render(run)
    write(run, md)
    console.log(md)
    if (Object.values(results).some(row => row.count !== rounds)) process.exitCode = 2
  } finally {
    const logout = await ctx.request.post('/api/auth/logout', { maxRedirects: 0 }).catch(() => null)
    await ctx.close()
    if (!logout?.ok()) {
      console.error('未能确认会话已注销。')
      process.exitCode = 2
    }
  }
}

async function main(args) {
  if (args[0] === 'compare' && args.length === 3) {
    stage = '比较报告，请核对文件、格式、引擎和模式'
    const read = path => JSON.parse(readFileSync(path, 'utf8'))
    const result = compare(read(args[1]), read(args[2]))
    console.log(result.table)
    process.exitCode = result.exitCode
    return
  }
  stage = '请核对 MT_PERF_REVIEW_URL 回环地址和 --confirm-copy 参数'
  const { base, mode } = reviewTarget(args, process.env)
  const started = shanghaiStamp()
  stage = '输出目录不可用或报告已存在，请换一个 UX_OUT_DIR'
  const write = prepareReports(resolve(process.env.UX_OUT_DIR || `perf-${mode}-${started}`))
  delete process.env.DEBUG
  delete process.env.PWDEBUG
  stage = '加载 PLAYWRIGHT_DIR 中的 Playwright'
  const require = createRequire(join(resolve(process.env.PLAYWRIGHT_DIR), 'package.json'))
  const { chromium, request } = require('playwright')
  const probe = await request.newContext({ baseURL: base })
  let browser
  try {
    stage = '核对评审副本标记，请检查隧道和副本的 MT_ALLOWED_HOSTS'
    await checkCopy(probe)
    stage = '读取口令，请设置 MT_PASSWORD 或通过管道输入'
    const password = process.env.MT_PASSWORD || (!process.stdin.isTTY && readFileSync(0, 'utf8').replace(/\r?\n$/, ''))
    if (!password) throw new Error()
    delete process.env.MT_PASSWORD
    stage = '启动评审用 Chromium'
    browser = await chromium.launch()
    stage = '登录评审容器'
    const storageState = await loginState(browser, contextOptions, base, { MT_PASSWORD: password })
    await collect(browser, storageState, { base, mode, probe, started, write })
  } finally {
    await probe.dispose()
    await browser?.close()
  }
}

main(process.argv.slice(2)).catch(() => {
  // Playwright 的异常可能包含请求地址、请求体或 Cookie。只输出自己定义的阶段。
  console.error(`测速失败（${stage}）。用法见 tools/perf/README.md。`)
  process.exitCode = 2
})
