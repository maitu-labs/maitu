import { triggersModel } from '../ux-review/checks.mjs'
import { pages } from './report.mjs'

export const contextOptions = {
  viewport: { width: 1440, height: 900 }, locale: 'zh-CN', timezoneId: 'Asia/Shanghai',
  colorScheme: 'dark', serviceWorkers: 'block',
}

export function checkAI(ai) {
  if (ai?.config?.enabled !== false || ai.effectiveConfigured !== false ||
      ai.apiKeySet !== false || ai.status?.envApiKeySet !== false) throw new Error()
}

// context.route 会禁用 HTTP 缓存。只让 Chromium 暂停 API，复用评审的判定，保留再开时的静态资源缓存。
async function newPage(ctx) {
  const page = await ctx.newPage()
  const cdp = await ctx.newCDPSession(page)
  cdp.on('Fetch.requestPaused', ({ requestId, request }) => {
    const blocked = triggersModel(request.url)
    const action = blocked
      ? cdp.send('Fetch.failRequest', { requestId, errorReason: 'BlockedByClient' })
      : cdp.send('Fetch.continueRequest', { requestId })
    action.catch(() => {}) // 关闭标签页时可能还有预取请求
  })
  await cdp.send('Fetch.enable', { patterns: [{ urlPattern: '*/api/*' }] })
  await page.addInitScript(() => {
    performance.setResourceTimingBufferSize(2000)
    localStorage.setItem('mt-onboarded-v1', '1')
    localStorage.setItem('mt-theme', 'dark')
  })
  return page
}

// 整段在浏览器的同一动画帧内取样。只带回 Performance 条目做过滤，输出里不写 URL。
export function visible({ selector, key, priceMin }) {
  const el = [...document.querySelectorAll(selector)].find(node => node.checkVisibility({ visibilityProperty: true }) &&
    node.getClientRects().length && (key !== 'watch' || Number(node.textContent) > 0))
  if (!el) return false
  const now = performance.now()
  const resources = performance.getEntriesByType('resource')
  let start = 0
  if (priceMin) {
    const query = resources.find(r => {
      const url = new URL(r.name)
      return url.pathname === '/api/screener' && url.searchParams.get('priceMin') === priceMin
    })
    if (!query) return false
    start = query.startTime
  } else if (key === 'backtest') {
    const click = performance.getEntriesByName('run-backtest')[0]
    if (!click) return false
    start = click.startTime
  }
  const entries = start ? resources.filter(r => r.startTime >= start) : [...performance.getEntriesByType('navigation'), ...resources]
  return { ms: Math.round((now - start) * 10) / 10, entries: entries.map(r => [r.name, r.transferSize]) }
}

async function measure(page, target) {
  try {
    const timeout = target.key === 'backtest' ? 360_000 : 60_000
    const handle = await page.waitForFunction(visible, target, { polling: 'raf', timeout })
    const { ms, entries } = await handle.jsonValue()
    const network = entries.filter(([url]) => /^https?:/.test(url) && !triggersModel(url))
    return { ms, requests: network.length, bytes: network.reduce((sum, [, bytes]) => sum + bytes, 0) }
  } catch (err) {
    return { error: err.name === 'TimeoutError' ? 'timeout' : 'browser' }
  }
}

async function visit(ctx, base, hash, read) {
  const page = await newPage(ctx)
  try {
    const res = await page.goto(base + '/' + hash, { waitUntil: 'commit', timeout: 60_000 })
    if (!res?.ok()) throw new Error()
    return await read(page)
  } finally {
    await page.close()
  }
}

async function pair(browser, options, record, keys, read) {
  const ctx = await browser.newContext(options)
  try {
    for (const key of keys) {
      const sample = await read(ctx).catch(() => ({ error: 'navigation' }))
      record(key, sample)
    }
  } finally {
    await ctx.close()
  }
}

// 报价和分时从同一次导航起分别计时，不能等报价出来才开始观察图表。
async function usOpen(ctx, base, code) {
  if (!code) return [{ error: 'unavailable' }, { error: 'unavailable' }]
  return visit(ctx, base, '#/us?code=' + code, async page => {
    const errors = {}
    page.on('response', response => {
      const path = new URL(response.url()).pathname
      const root = '/api/securities/us/' + code
      if (response.status() >= 400 && (path === root || path === root + '/intraday')) {
        errors[path === root ? 'quote' : 'minute'] = response.status()
      }
    })
    const root = `[data-ux-block="us-watch"]:has(.us-qhead [data-sec="us:${code}"])`
    const [quote, minute] = await Promise.all([
      measure(page, { selector: root + ' .us-qhead-px .us-price' }),
      measure(page, { selector: root + ' .us-chart canvas' }),
    ])
    return [errors.quote ? { error: 'http', status: errors.quote } : quote,
      errors.minute ? { error: 'http', status: errors.minute } : minute]
  })
}

export function usSymbols(watch) {
  if (!watch?.installed || !Array.isArray(watch.items)) return []
  const skip = new Set(watch.items.map(row => row.code))
  return ['ADP', 'ETN', 'MDT', 'WM', 'MMC', 'APH', 'EMR', 'ITW', 'ECL', 'CTAS'].filter(code => !skip.has(code))
}

export async function runRound({ browser, storageState, base, mode, round, code, record }) {
  const options = { ...contextOptions, storageState }
  for (const p of pages) {
    const keys = mode === 'restart' ? [p.key] : [p.key, p.key + '.again']
    await pair(browser, options, record, keys, ctx => visit(ctx, base, p.hash, page => measure(page, p)))
  }
  if (mode === 'restart') return

  const screen = pages.find(p => p.key === 'screener')
  const priceMin = (3 + round / 100).toFixed(2)
  await pair(browser, options, record, ['screen.first', 'screen.again'], ctx =>
    visit(ctx, base, screen.hash + '?priceMin=' + priceMin, page => measure(page, { ...screen, priceMin })))

  // 每次新建标签，避免上次结论尚在 DOM 中导致误报 0 ms。
  await pair(browser, options, record, ['backtest', 'backtest.again'], ctx =>
    visit(ctx, base, '#/strategy/edit?kind=multifactor', async page => {
      const root = '[data-workbench="multifactor"]'
      const button = page.locator(root).getByRole('button', { name: '运行回测', exact: true })
      await button.evaluate(el => el.addEventListener('click', () => performance.mark('run-backtest'), { once: true, capture: true }))
      await button.click()
      return measure(page, { key: 'backtest', selector: root + ' [data-ux-block="conclusion"]' })
    }))

  const ctx = await browser.newContext(options)
  try {
    const [quote, minute] = await usOpen(ctx, base, code).catch(() => [{ error: 'navigation' }, { error: 'navigation' }])
    record('us.quote', quote)
    record('us.minute', minute)
  } finally {
    await ctx.close()
  }
}
