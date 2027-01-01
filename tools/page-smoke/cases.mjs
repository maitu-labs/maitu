import { pages } from '../perf/report.mjs'
import { CENSUS_PAGES } from '../ux-review/scenarios.mjs'
import { PAGE_META, resolveHash } from '../../web/src/navigationModel.ts'
import { SETTINGS_TABS, SETTINGS_TAB_LABEL } from '../../web/src/settingsTab.ts'
import { bottomTabsFor } from '../../web/src/pages/watch/watchTerminalModel.ts'

const targets = {
  ...Object.fromEntries(pages.map(p => [p.key, p.selector])),
  today: '[data-ux-block="my-day"] .myday-kpis',
  us: '[data-ux-block="us-watch"] .us-chart canvas',
  crypto: '.crypto-chart canvas',
  predict: '[data-ux-block="predict-events"] tbody tr',
  calendar: '[data-ux-block="calendar-events"] [data-empty]',
  portfolio: '[data-ux-block="holdings"]',
  follow: '[data-ux-block="strategy-bindings"] p:has-text("还没有跟踪")',
  plans: 'main [data-empty]:has-text("还没有组合")',
  valuation: '[data-ux-block="valuation-summary"]',
  history: '[data-ux-block="history-chart"]',
  factors: 'section[aria-label="因子研究"]',
  notes: 'main [data-empty]:has-text("还没有研究笔记")',
  plugins: '[data-ux-block="plugin-market"] :is([data-empty],[data-ux-block="plugin-card"])',
}

// 页面标题和标签栏会先到。等选中的标签真正画出对应内容才算打开。
const watchContent = {
  overview: '.wkv',
  readbar: '[data-ux-block="readbar"]',
  finval: '.wtools',
  flowchips: '[aria-label="筹码分布"]',
  newsev: 'text=示例月报',
  research: 'text=示例月报',
  notes: '[data-empty]',
  track: '[data-ux-block="track-record"]',
}

async function selectRange(page) {
  const tools = page.locator('.wtools')
  await tools.getByRole('button', { name: '量区间', exact: true, pressed: false }).click()
  await tools.getByRole('button', { name: '量区间', exact: true, pressed: true }).waitFor()
  const plot = page.locator('.w-range-plot')
  await plot.press('Enter')
  await plot.press('Enter')
}

export const cases = []
for (const p of CENSUS_PAGES) {
  if (p.legacy) continue
  if (p.key === 'watch') {
    for (const { key, label } of bottomTabsFor('stock')) {
      cases.push({ key: 'watch-' + key, hash: p.hash, tab: label,
        selector: `.wbottom-body[aria-label="${label}"] >> ${watchContent[key]}` })
    }
  } else if (p.key === 'settings') {
    for (const key of SETTINGS_TABS) {
      cases.push({ key: 'settings-' + key, hash: p.hash + '?tab=' + key,
        selector: `#settings-panel[aria-label="${SETTINGS_TAB_LABEL[key]}"] [data-setting-key]` })
    }
  } else if (p.key === 'crypto') {
    cases.push({ ...p, selector: targets.crypto,
      async setup(page) {
        await page.route('**/api/crypto/klines?*interval=1d&*', route => route.fulfill({ json: {
          venue: 'binance', source: 'binance', more: false,
          klines: [{ t: Date.UTC(2026, 11, 17), o: 100, h: 106, l: 95, c: 105, v: 100, q: 10500 }],
        } }))
      },
      async action(page) {
        await page.locator(targets.crypto).first().waitFor()
        await page.getByRole('group', { name: '周期', exact: true }).getByRole('button', { name: '日线' }).click()
        await page.locator('.crypto-qhead .crypto-price').filter({ hasText: '105' }).waitFor()
        await page.locator('.crypto-live').filter({ hasText: '仅有收盘价' }).waitFor()
        if (await page.locator('.crypto-live .is-ok').count()) throw new Error('无实时报价不能亮绿点')
      },
    })
  } else if (p.key === 'us') {
    cases.push({ ...p, key: 'us-missing', hash: '#/us?code=SPY', selector: '[data-ux-block="us-unavailable"] [data-empty]' })
    cases.push({ ...p, hash: '#/us?code=QQQ', selector: targets.us,
      async setup(page) {
        // 图表脚本尚未到达时应先看到报价。
        await page.route('**/assets/lwc-*.js', async route => {
          const preview = page.getByText(/QQQ \$51\.00/)
          if (!await preview.waitFor({ timeout: 5000 }).then(() => true, () => false)) return route.abort()
          await route.fallback()
        })
      },
      async action(page) {
        await page.locator('.us-qhead .us-price').waitFor()
      },
    })
    cases.push({ ...p, key: 'us-retry', hash: '#/us?code=QQQ', selector: targets.us,
      async setup(page) {
        let calls = 0
        await page.route('**/api/securities/us/QQQ/intraday?period=1m', async route => {
          const n = ++calls
          if (n === 2) {
            // 第二次请求挂起，确保等待文字在拿到结果之前切换。
            const pending = page.getByText('正在重试', { exact: true })
            if (!await pending.waitFor({ timeout: 3000 }).then(() => true, () => false)) return route.abort()
          }
          if (n <= 6) return route.fulfill({
            status: 202, json: { code: 'QQQ', period: '1m', bars: [], sessions: [], trading: false, retryAfterSec: 1 },
          })
          if (n === 7) await page.getByRole('tab', { name: '日 K', selected: true }).waitFor({ timeout: 3000 }).catch(() => {})
          return route.fallback()
        })
      },
      async action(page) {
        await page.getByText('分时正在排队，1 秒后自动重试').waitFor()
        const retry = page.getByRole('button', { name: '重试分时' })
        await retry.waitFor()
        await Promise.all([page.waitForRequest('**/QQQ/intraday?period=1m'), retry.click()])
        await page.getByText('正在重试', { exact: true }).waitFor()
        await Promise.all([
          page.waitForEvent('requestfailed', r => r.url().includes('/QQQ/intraday') && r.failure()?.errorText.includes('ABORTED')),
          page.getByRole('tab', { name: '日 K' }).click(),
        ])
        await page.getByRole('tab', { name: '分时（1 分）' }).click()
      },
    })
  } else {
    cases.push({ ...p, selector: targets[p.key] ?? p.root })
  }
}
cases.push(
  { key: 'calendar-reminder-help', hash: '#/news?tab=calendar', selector: '.news-cal-actions [role=switch]',
    async setup(page) {
      await page.route('**/api/calendar/events', r => r.fulfill({ json: { items: [], syncAvailable: true } }))
      await page.route('**/api/calendar/reminders', r => r.fulfill({ json: { enabled: false } }))
    },
    async action(page) {
      const help = page.getByRole('button', { name: '提前提醒说明' })
      const toggle = page.getByRole('switch', { name: '提前提醒' })
      await page.locator('.news-cal-actions [role=switch]:enabled').waitFor()
      if (page.viewportSize().width === 390) await help.tap()
      else await help.hover()
      await page.getByRole('tooltip').filter({ hasText: /提前 3 个交易日.*收盘后同步.*消息中心.*推送渠道/ }).waitFor()
      if (await toggle.isChecked()) throw new Error('查看说明不应开启提醒')
      await page.keyboard.press('Escape')
    } },
  { key: 'signals-updating', hash: '#/strategy/signals?preset=big-value',
    selector: '[data-row="screener:big-value"] td:has-text("37 期 · 正在更新"):has-text("截至 2026-12-25")',
    async setup(page) {
      await page.route('**/api/track-record/overview?*', async route => {
        const response = await route.fetch()
        const data = await response.json()
        const row = data.rows.find(r => r.key === 'screener:big-value')
        row.backtest = { available: true, updating: true, from: '2023-12-25', to: '2026-12-25', n: 37, unit: '期',
          annual: true, avgExcess: 0.02, verdict: 'win', baseline: '沪深300 全收益（含分红）' }
        return route.fulfill({ response, json: data })
      })
    },
    async action(page) {
      const row = page.locator('.track-target[data-row="screener:big-value"]')
      if (!await row.evaluate(el => el === document.activeElement)) throw new Error('候选跳转应聚焦方案行')
      await row.getByText(/选股截面/).waitFor()
      if (await page.getByRole('tooltip').count()) throw new Error('自动定位不应打开说明')
      await page.keyboard.press('Tab')
      const id = await row.locator('a:focus').getAttribute('aria-describedby')
      await page.getByRole('tooltip').and(page.locator('[id="' + id + '"]')).waitFor()
      await page.keyboard.press('Escape')
    } },
  { key: 'data-waiting', hash: '#/system/data',
    selector: '[data-domain="news.sources"] [data-recover]:has-text("关闭该来源")',
    async setup(page) {
      const health = { initializing: false, domains: [
        { domain: 'news.sources', label: '资讯源', group: '资讯与行情', status: 'partial', minor: true,
          detail: 'CoinDesk，来源限流，01-02 18:00 重试', fix: { action: 'news.fetch', label: '手动重试' },
          recover: '已自动放慢重试，可在设置 → 数据与同步 → 资讯源关闭该来源' },
        { domain: 'core.hs300_tr', label: '沪深300 全收益指数', group: '核心指标', status: 'partial', syncing: true,
          detail: '缺当日实值', note: '等待中证公布当日全收益实值，17:35 自动再试' },
      ] }
      await page.route('**/api/bootstrap*', async route => {
        const response = await route.fetch()
        const data = await response.json()
        data.items.health.data = health
        return route.fulfill({ response, json: data })
      })
      await page.route('**/api/data/health', route => route.fulfill({ json: health }))
    },
    async action(page) {
      await page.getByText(/等待中证公布当日全收益实值/).first().waitFor()
      const row = page.locator('[data-domain="news.sources"]')
      await row.getByText(/来源限流/).waitFor()
      await row.getByRole('button', { name: '手动重试' }).waitFor()
    } },
  { key: 'today-restore', hash: '#/today', selector: '[aria-label="初始化进度"] button:has-text("暂停")',
    async setup(page) {
      // 只模拟缺失指标和操作回执，避免在共享的巡检库中启动全量联网取数。
      const idle = { state: 'idle', needed: true, phases: [{ key: 'core', label: '核心指标', state: 'pending', unlocks: '仓位建议' }] }
      await page.route('**/api/init', r => r.fulfill({ json: idle }))
      await page.route('**/api/init/start', r => r.fulfill({ json: { ...idle, state: 'running', needed: false } }))
      await page.route('**/api/home/bundle', async route => {
        const response = await route.fetch()
        const bundle = await response.json()
        bundle.items.myday.data.holdings = { pending: true, accounts: 1, count: 0, available: false }
        Object.assign(bundle.items.health.data, { initializing: false, domains: [
          { domain: 'close', group: '核心指标', label: '沪深300 收盘价', status: 'missing', affects: [], fix: { action: 'sync-core', label: '补齐' } },
        ] })
        return route.fulfill({ response, json: bundle })
      })
    },
    async action(page) {
      const kpis = page.locator('.myday-kpis')
      await kpis.getByText('1 个模拟账户').waitFor()
      await kpis.getByText('待补齐数据').waitFor()
      const start = page.getByRole('button', { name: '开始初始化', exact: true })
      await start.waitFor()
      if (await page.getByText('修复全部', { exact: true }).count()) throw new Error('待初始化时同时出现修复全部')
      const request = page.waitForRequest('**/api/init/start')
      await start.click()
      if ((await request).method() !== 'POST') throw new Error('没有提交启动初始化')
    } },
  { key: 'watch-index', hash: '#/watch?kind=index&code=000001',
    selector: '.legend-stable-live.wchart-legend:has-text("点位"):has-text("成交额"):not(:has(span:has-text("均价") > b))' },
  { key: 'edit', hash: '#/strategy/edit?kind=multifactor', selector: '[data-workbench="multifactor"]' },
  { key: 'new', hash: '#/strategy/new', selector: '[data-ux-block="draft-input"]' },
  { key: 'tools', hash: '#/strategy/tools', selector: '[data-ux-block="lab-empty"]' },
  { key: 'watch-minute-range', hash: '#/watch/stock/600519', selector: '.w-range-result:has-text("+1.00%"):has-text("2 手")', action: selectRange },
  { key: 'watch-order-estimate', hash: '#/watch/stock/600519',
    selector: '.qo:has-text("预计 20,000 元 · 占20日均额 0.10%"):has-text("若本单成交 0 → 20.00%")',
    async action(page) {
      // 使用真实模拟账户及回放版本，把空仓估值时点对齐到浏览器和报价夹具的收盘日。
      await page.route('**/api/sim/accounts/*/live', async route => {
        const response = await route.fetch()
        const live = await response.json()
        await route.fulfill({ response, json: { ...live, phase: 'closed', day: '2026-12-18', basis: 'close', equity: live.cash } })
      })
      const panel = page.locator('[data-ux-block="quick-order"]')
      const security = panel.locator('.panel-head [data-sec="a:600519"]')
      await security.getByText('600519', { exact: true }).waitFor()
      await panel.locator('.qo-toggle').click()
      await panel.locator('[data-match-date]').waitFor()
      await security.locator('.sec-name').filter({ hasText: '示例股份' }).waitFor()
      if (!await security.getByText('600519', { exact: true }).isVisible()) throw new Error('快捷下单展开后缺少代码')
      // 空仓卖出时只保留按参考价算的金额，切回买入后再检查两项推算。
      await panel.getByRole('button', { name: '卖出', exact: true }).click()
      await panel.getByRole('textbox').fill('1000')
      await panel.getByText('预计 20,000 元', { exact: true }).waitFor()
      if (await panel.getByText(/占20日均额|若本单成交/).count()) throw new Error('可卖不足仍显示推算')
      await panel.getByRole('button', { name: '买入', exact: true }).click()
      const requests = []
      page.on('request', req => {
        const path = new URL(req.url()).pathname
        if (path.startsWith('/api/sim/') || path.endsWith('/series')) requests.push(path)
      })
      for (let i = 1; i <= 10; i++) await panel.getByRole('textbox').fill(String(i * 100))
      if (requests.length) throw new Error('连续输入数量时额外请求模拟盘或日线')
    } },
  { key: 'watch-minute-compare', hash: '#/watch/stock/600519', selector: '.w-compare:has-text("科创50"):has-text("+0.50 个百分点")',
    async action(page) {
      await selectRange(page)
      await page.getByRole('button', { name: '＋对比' }).click()
      await page.getByRole('button', { name: '科创50 000688' }).click()
    } },
)

for (const { path, route } of PAGE_META) {
  if (!cases.some(p => resolveHash(p.hash).page === path)) throw new Error('缺少浏览器用例 ' + route)
}
