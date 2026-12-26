import { median } from '../ux-review/checks.mjs'
import { CENSUS_PAGES } from '../ux-review/scenarios.mjs'

// 每页只认一处已出数据的元素。看盘的“取价中”、今日的旧快照、云图的空画布都不算。
const selectors = {
  today: '[data-ux-block="market-strip"]:not([data-snapshot]) .idx-val[data-live-price]',
  watch: '[data-ux-block="last-price"]',
  cloud: '[data-ux-block="cloud-map"] .cloud-canvas[data-cells]:not([data-cells="0"])',
  screener: '[data-ux-block="screener-result"] [data-sec]',
  news: 'article[data-news-id]',
  library: '[data-strategy-card] [data-strategy-name] a',
  signals: '[data-ux-block="signal-table"] tr[data-row]',
  // 有异常时认计数徽标；全部正常时页面不显示徽标，改认正常项汇总。两者都在检查结果到了以后才出现。
  data: '[data-anomaly-count], [data-health-summary]',
}

export const pages = Object.entries(selectors).map(([key, selector]) => {
  const { hash, label } = CENSUS_PAGES.find(p => p.key === key)
  return { key, label, hash, selector }
})

export const rounds = 3
export const engines = ['duckdb', 'sqlite-fallback']
export const modes = ['normal', 'restart']

export function items(mode) {
  const first = pages.map(p => [p.key, p.label + '首开'])
  if (mode === 'restart') return first
  return [
    ...first, ...pages.map(p => [p.key + '.again', p.label + '再开']),
    ['screen.first', '新条件选股'], ['screen.again', '同条件再选'],
    ['backtest', '默认多因子回测'], ['backtest.again', '同参数再回测'],
    ['us.quote', '美股首开报价'], ['us.minute', '美股首开分时'],
  ]
}

// 缺样本不降级为只统计成功的几次，否则超时反而能“提速”。
export function summarize(samples) {
  const ok = samples.filter(s => Number.isFinite(s.ms) && s.ms >= 0)
  if (samples.length !== rounds || ok.length !== rounds) return { count: ok.length }
  const times = ok.map(s => s.ms)
  return {
    count: ok.length, medianMs: median(times), worstMs: Math.max(...times),
    requests: median(ok.map(s => s.requests)), bytes: median(ok.map(s => s.bytes)),
  }
}

export function render(run) {
  const lines = [
    '# 浏览器测速', '',
    `${run.started}（北京时间） · ${run.engine} · ${run.mode === 'restart' ? '重启第 30 秒起' : '常规'} · 3 轮`,
    '', '| 项目 | 成功 | 中位数 ms | 最慢 ms | 请求数中位数 | 传输字节中位数 |',
    '|---|---:|---:|---:|---:|---:|',
  ]
  for (const [key, label] of items(run.mode)) {
    const r = run.results[key]
    lines.push(`| ${label} | ${r.count}/3 | ${r.medianMs ?? '—'} | ${r.worstMs ?? '—'} | ${r.requests ?? '—'} | ${r.bytes ?? '—'} |`)
  }
  lines.push('', '请求数和字节统计到主要内容出现的那一帧。缺样本的项目不参与比较，失败类型见 JSON。', '')
  return lines.join('\n')
}

export function compare(before, after) {
  if (before.schema !== 1 || after.schema !== 1 || !modes.includes(before.mode) ||
      !engines.includes(before.engine) || before.engine !== after.engine || before.mode !== after.mode) throw new Error()
  const lines = ['| 项目 | 原中位数 ms | 新中位数 ms | 变化 | 标记 |', '|---|---:|---:|---:|---|']
  let incomplete = false
  let slower = false
  for (const [key, label] of items(before.mode)) {
    const get = run => {
      const row = run.results?.[key]
      return row?.count === rounds && Number.isFinite(row.medianMs) && row.medianMs > 0 ? row.medianMs : null
    }
    const a = get(before), b = get(after)
    if (a == null || b == null) {
      incomplete = true
      lines.push(`| ${label} | ${a ?? '—'} | ${b ?? '—'} | — | 缺样本 |`)
      continue
    }
    const regression = b * 5 > a * 6
    slower ||= regression
    lines.push(`| ${label} | ${a} | ${b} | ${b > a ? '+' : ''}${((b - a) / a * 100).toFixed(2)}% | ${regression ? '**变慢超过 20%**' : ''} |`)
  }
  return { table: lines.join('\n'), exitCode: incomplete ? 2 : slower ? 1 : 0 }
}
