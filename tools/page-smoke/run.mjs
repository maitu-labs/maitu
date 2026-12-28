import { spawn } from 'node:child_process'
import { randomBytes } from 'node:crypto'
import { once } from 'node:events'
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { setTimeout as delay } from 'node:timers/promises'
import { contextOptions, checkAI } from '../perf/browser.mjs'
import { cases } from './cases.mjs'
import { now, seed, offline } from './fixture.mjs'

const { chromium } = createRequire(import.meta.url)('playwright-core')
const baseURL = 'http://127.0.0.1:8080'
const out = 'page-failures'

function inspect() {
  const errors = []
  const root = document.documentElement
  if (root.scrollWidth > root.clientWidth + 1) errors.push(`横向溢出 ${root.scrollWidth} > ${root.clientWidth}`)
  const bad = document.body.innerText.match(/\b(?:NaN|undefined|Infinity)\b|\[object Object\]/g)
  if (bad) errors.push('异常文本 ' + bad.join(', '))
  if (!document.querySelector('main')?.innerText.trim()) errors.push('主内容为空')
  if (innerWidth <= 390) {
    // 滚到可点击位置再做命中测试，避免把横滑标签栏、折叠内容和屏外按钮当成遮挡。
    for (const btn of document.querySelectorAll('button:enabled,[role=button],a.btn')) {
      if (!btn.checkVisibility({ visibilityProperty: true, opacityProperty: true })) continue
      const r = btn.getBoundingClientRect()
      if (!r.width || !r.height) continue
      btn.scrollIntoView({ block: 'center', inline: 'center', behavior: 'instant' })
      const { x, y, width, height } = btn.getBoundingClientRect()
      const top = document.elementFromPoint(x + width / 2, y + height / 2)
      if (!btn.contains(top)) {
        const label = btn.innerText || btn.ariaLabel || btn.title || btn.className
        errors.push(`按钮「${label.slice(0, 40)}」被挡，中心命中 ${top?.tagName}.${top?.className}`)
        break
      }
    }
  }
  return errors
}

// SSE 一直连接，不能直接用 networkidle。主内容出现后等本轮请求结束和后续渲染。
function trackLoading(page) {
  const pending = new Set()
  let lastActivity = Date.now()
  page.on('request', req => {
    if (new URL(req.url()).pathname !== '/api/stream') pending.add(req)
  })
  function done(req) {
    if (pending.delete(req)) lastActivity = Date.now()
  }
  page.on('requestfinished', done)
  page.on('requestfailed', done)
  return async () => {
    const until = Date.now() + 10000
    while (pending.size || Date.now() - lastActivity < 160) {
      if (Date.now() > until) throw new Error('仍在加载 ' + [...pending].map(r => new URL(r.url()).pathname))
      await delay(50)
    }
  }
}

async function visit(ctx, target, width) {
  const page = await ctx.newPage()
  page.setDefaultTimeout(10000)
  if (target.key === 'us' || target.key === 'us-retry') {
    // 合成的插件行情没有宿主推流订阅，单独为这个标签页提供空闲 SSE。
    await page.route('**/api/stream?*', route => route.fulfill({ contentType: 'text/event-stream', body: ': demo\n\n' }))
  }
  const settled = trackLoading(page)
  const errors = []
  const name = width + '-' + target.key
  page.on('pageerror', err => errors.push('脚本异常 ' + err.message))
  page.on('console', msg => {
    if (msg.type() === 'error') errors.push('console.error ' + msg.text())
  })
  page.on('response', res => {
    if (res.status() === 404 || res.status() >= 500) errors.push(`HTTP ${res.status()} ${new URL(res.url()).pathname}`)
  })
  try {
    if (target.setup) await target.setup(page)
    await page.goto('/' + target.hash, { waitUntil: 'domcontentloaded' })
    if (target.tab) await page.locator('.wbottom-tabs button').filter({ hasText: target.tab }).click()
    if (target.action) await target.action(page)
    const content = page.locator(target.selector).first()
    await content.waitFor({ state: 'visible' })
    await settled()
    if (!await content.isVisible()) errors.push('主内容消失')
    errors.push(...await page.evaluate(inspect))
  } catch (e) {
    errors.push(e.message.split('\n')[0])
  }
  if (errors.length) {
    mkdirSync(out, { recursive: true })
    console.error(name, ...errors)
    writeFileSync(`${out}/${name}.txt`, [target.hash, target.selector, ...errors].join('\n'))
    await page.screenshot({ path: `${out}/${name}.png`, fullPage: true }).catch(() => console.error(name, '截图失败'))
    process.exitCode = 1
  } else console.log(name, 'ok')
  await page.close()
}

async function run(browser) {
  const ctx = await browser.newContext({ ...contextOptions, baseURL })
  const res = await ctx.request.post('/api/auth/setup', { data: { password: randomBytes(24).toString('hex') } })
  if (!res.ok()) throw new Error('初始化 HTTP ' + res.status())
  checkAI(await (await ctx.request.get('/api/ai/config')).json())
  const storageState = await ctx.storageState()
  await Promise.all([1440, 390].map(async width => {
    const viewport = { width, height: width === 390 ? 844 : 900 }
    const c = await browser.newContext({ ...contextOptions, baseURL, storageState, viewport, hasTouch: width === 390 })
    await c.clock.setFixedTime(now)
    await c.route('**/*', r => offline(r, baseURL))
    await c.addInitScript(() => localStorage.setItem('mt-onboarded-v1', '1'))
    for (const p of cases) await visit(c, p, width)
    await c.close()
  }))
  await ctx.request.post('/api/auth/logout')
}

const cwd = mkdtempSync('smoke-')
try {
  seed(cwd)
  const mt = spawn('mt', ['serve', '-schedule=false', '-news=off', '-listen', new URL(baseURL).host], { cwd, stdio: 'ignore' })
  const stopped = once(mt, 'exit')
  try {
    const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN })
    try {
      const deadline = Date.now() + 5000
      while (!(await fetch(baseURL + '/healthz').catch(() => null))?.ok) {
        if (mt.exitCode !== null || Date.now() >= deadline) throw new Error('普通版实例未就绪')
        await delay(100)
      }
      await run(browser)
    } finally { await browser.close() }
  } finally {
    mt.kill()
    await stopped
  }
} finally { rmSync(cwd, { recursive: true }) }
