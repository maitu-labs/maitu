import { DatabaseSync } from 'node:sqlite'
import { execFileSync } from 'node:child_process'

// 只在新建的空目录里运行。由普通版自己建表，在服务启动（以及预热缓存）前写入合成数据。
export const now = new Date('2026-12-18T18:00:00+08:00')

export function seed(dir) {
  execFileSync('mt', ['config', 'show'], { cwd: dir })
  const db = new DatabaseSync(dir + '/data/mt.db')
  const market = new DatabaseSync(dir + '/data/market.duckdb')
  db.exec(`BEGIN;
    INSERT INTO meta VALUES ('ui.modules','{"portfolio":true,"sim":true,"notes":true,"crypto":true,"predict":true}');
    INSERT INTO sim_account(name,cash,start_date,params_json,created_at) VALUES ('合成模拟账户',100000,'2026-12-01','{}','2026-12-01');
    INSERT INTO board(code,name,kind,level,updated_at) VALUES ('S1','示例行业','industry',2,0);
    INSERT INTO stock_watch VALUES ('stock','600519','2026-12-01');
    INSERT INTO news_item(id,source,ts,title,content,url,codes,tags,importance,cluster_id,market,first_seen,category)
    VALUES ('demo','cls',${+now},'示例行业发布月报','合成快讯','','["600519"]','[]',2,'demo','CN',${+now},'market');`)
  market.exec('BEGIN')
  const bar = market.prepare("INSERT INTO stock_bar VALUES (?,?,?,1,'demo')")
  const ext = market.prepare('INSERT INTO stock_daily_ext VALUES (?,?,?,?,?,1000000,20000000,15,2,8000000000,6000000000)')
  const index = market.prepare("INSERT INTO index_bar(code,date,close,source,updated_at) VALUES (?,?,?,'demo',?)")
  const metric = market.prepare("INSERT INTO raw_metric VALUES (?,?,'demo',?,?)")
  const stocks = ['600519', '600000', '000002', '000333']
  for (const [i, code] of stocks.entries()) {
    db.prepare("INSERT INTO stock_list(code,last_date) VALUES (?,20261218)").run(code)
    db.prepare("INSERT INTO security_name(code,name,updated_at) VALUES (?,?,'2026-12-18')").run(code, '示例股份' + i)
    db.prepare("INSERT INTO board_member VALUES ('S1',?,0)").run(code)
  }
  for (let n = 0; n < 120; n++) {
    const date = new Date(+now - n * 86400000)
    if ([0, 6].includes(date.getUTCDay())) continue
    const day = date.toISOString().slice(0, 10)
    const d = Number(day.replaceAll('-', ''))
    for (const [i, code] of stocks.entries()) {
      const price = 20 + i - n * 0.02
      bar.run(code, d, price)
      ext.run(code, d, price, price + 1, price - 1)
    }
    for (const code of ['000001', '399001', '399006', '000300']) index.run(code, day, 4000 - n, day)
    metric.run('cn.hs300.close', day, 4000 - n, day)
    metric.run('cn.hs300.pe_ttm', day, 14, day)
    metric.run('cn.bond.y10', day, 2, day)
  }
  const crypto = market.prepare(`INSERT INTO crypto_bar(venue,market,symbol,interval,t,open,high,low,close,volume,quote,source)
    VALUES ('binance','spot','BTCUSDT','1h',?,100,105,95,102,100,10200,'binance')`)
  for (let n = 1; n <= 601; n++) crypto.run(+now - n * 3600000)
  for (const conn of [market, db]) {
    conn.exec('COMMIT')
    conn.close()
  }
}

// 断网没有实时报价、全市场扫描和美股插件。只替换这几个明确的上游入口。
const date = '2026-12-18'
const stock = { kind: 'stock', code: '600519', date, preClose: 19.98, trading: false, seq: 1 }
const index = { kind: 'index', code: 'sh000001', date, preClose: 3999, trading: false, seq: 1 }
const quote = { ...stock, price: 20, name: '示例股份0', change: 0.02, changePct: 0.1, time: date + ' 15:00:00',
  open: 20, high: 21, low: 19, volume: 1000000, amount: 20000000, source: 'demo' }
const sector = { count: 1, up: 1, down: 0, halted: 0, flat: 0, amount: quote.amount, pct: 0.001, size: 8e9, est: false }
const us = '/api/securities/us/QQQ'
const open = Date.parse('2026-12-18T14:30:00Z')
const bars = Array.from({ length: 30 }, (_, i) => ({ t: open + i * 60000, o: 50, h: 52, l: 49, c: 51, v: 100 }))
const responses = {
  '/api/securities/index/000001/quote': { ...index, name: '上证指数', price: 4000, time: '15:00:00', source: 'demo' },
  '/api/securities/index/sh000001/minute': { ...index, synthetic: false, points: [
    { i: 0, t: +now / 1000 - 30540, label: '09:31', price: 4000, avg: 3500, vol: 1e8 },
  ] },
  '/api/securities/stock/600519/quote': quote,
  '/api/securities/stock/600519/minute': { ...stock, synthetic: true, points: [
    { i: 0, t: +now / 1000 - 30540, label: '09:31', price: 20, avg: 20, vol: 100 },
    { i: 1, t: +now / 1000 - 30480, label: '09:32', price: 20.2, avg: 20.13, vol: 200 },
  ] },
  '/api/securities/stock/600519/ticks': { ...stock, available: true, ticks: [] },
  '/api/securities/index/sh000688/minute': { kind: 'index', code: 'sh000688', date, preClose: 999, trading: false, synthetic: false, seq: 1, points: [
    { i: 0, t: +now / 1000 - 30540, label: '09:31', price: 1000, avg: 0, vol: 1e7 },
    { i: 1, t: +now / 1000 - 30480, label: '09:32', price: 1005, avg: 0, vol: 1e7 },
  ] },
  '/api/news/quotes': { '600519': quote },
  '/api/crypto/symbols': { venue: 'binance', total: 0, symbolsAt: +now, tickersAt: +now, stale: false, items: [] },
  '/api/market/cloud': {
    scope: 'all', size: 'mv', available: true, day: date, quoteDay: date, phase: 'closed', summary: { ...sector, noSize: 0 },
    fields: ['code','name','pct','price','amount','mv','floatMv','amp'],
    groups: [{ ...sector, code: 'S0', name: '示例', children: [{ ...sector, code: 'S1', name: '示例行业',
      stocks: [[stock.code, quote.name, 0.001, 20, quote.amount, 8e9, 6e9, 0.1]] }] }],
  },
  [us + '/readbar']: { kind: 'us', code: 'QQQ', reading: null, lines: [], notes: [] },
  [us]: { kind: 'us', code: 'QQQ', market: 'US', state: 'ready', available: true, today: { date, open: true, trading: false },
    rules: { name: '美股', currency: 'USD', tz: 'America/New_York', lotSize: 1, priceLimit: false, sameDaySell: true },
    // 美东周一盘前收到当天时间戳的 closed 报价，仍须画出上周五的分钟线。
    quote: { symbol: 'QQQ', price: 51, prevClose: 50, change: 1, pct: 2, ts: Date.parse('2026-12-21T13:00:00Z'), date: '2026-12-21', delayed: false, session: 'closed' } },
  [us + '/intraday']: { code: 'QQQ', period: '1m', bars, sessions: [{ open, close: open + 390 * 60000 }], trading: false, date },
  [us + '/daily']: { code: 'QQQ', dates: [date], open: [50], high: [52], low: [49], close: [51], volume: [100], adjusted: 'split' },
}

export async function offline(route, base) {
  const url = new URL(route.request().url())
  if (url.origin !== base) return route.abort()
  if (url.pathname === '/api/securities/stock/600519/series') {
    // 浏览器固定在 12 月 18 日收盘，服务端跑在 CI 当天。只对齐这段无节假日的日历，日线仍读种子库。
    const response = await route.fetch()
    const series = await response.json()
    const dates = Array.from({ length: 28 }, (_, i) => new Date(+now - (27 - i) * 86400000))
      .filter(d => ![0, 6].includes(d.getUTCDay())).map(d => d.toISOString().slice(0, 10))
    const sessionWindow = { asOf: date, tradingDay: true, lastComplete: date, dates }
    return route.fulfill({ response, json: { ...series, sessionWindow } })
  }
  if (url.pathname === '/api/crypto/klines' && url.searchParams.get('to') === '0') {
    // 用固定截止日读取本地 K 线，避免触发向交易所补取最新一根。
    url.searchParams.set('to', +now)
    return route.continue({ url: url.href })
  }
  if (url.pathname === '/api/securities/stock/600519/research-ext') {
    const part = url.searchParams.get('parts')
    if (part === 'reports' || part === 'announcements') {
      const item = { date, title: '示例月报', org: '示例研究所', category: '月报', id: 'demo' }
      const data = part === 'reports' ? { source: 'eastmoney', items: [item] } : [item]
      return route.fulfill({ json: { code: stock.code, parts: { [part]: { available: true, data } } } })
    }
  }
  const json = responses[url.pathname]
  return json ? route.fulfill({ json }) : route.continue()
}
