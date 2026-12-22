// v7：K 线 / 分时图悬停稳定性的采样与判断（场景 X20 用；也可单独引用，对任意实例录修复前后的数据）。
// 页面内函数（installHoverSampler、chartGeometry）经 page.evaluate 执行，不能引用模块作用域；判断是纯函数，有单测。

/**
 * 图表几何（视口坐标）。root 是图表所在区块的选择器；取其中第一张可见的 Lightweight Charts。
 * 行依次是主图、分隔条、副图、时间轴（没有副图时只有主图和时间轴）。
 */
export function chartGeometry(root) {
  const chart = Array.from(document.querySelectorAll(`${root} .tv-lightweight-charts`)).find((el) => el.getClientRects().length > 0)
  if (!chart) return null
  const rect = (el) => { const r = el.getBoundingClientRect(); return { left: r.left, top: r.top, width: r.width, height: r.height, bottom: r.bottom, right: r.right } }
  const rows = Array.from(chart.querySelectorAll('table > tr, table > tbody > tr')).map((tr) => ({ ...rect(tr), cells: Array.from(tr.children).map((td) => rect(td)) }))
  return { chart: rect(chart), rows }
}

/**
 * 逐帧采样。采样时机：ResizeObserver 的回调在这一帧所有 rAF 回调之后、绘制之前触发，读到的就是这一帧要画出来的画面
 * （在 rAF 里直接读，会读到图表画布和 React 各更新了一半的状态）。用一个不参与布局的探针元素每帧改一次宽度来触发。
 * 画布上的十字线日期来自 installCanvasTextHook（extract.mjs）记下的时间轴文字。
 */
export function installHoverSampler(root) {
  window.__uxHoverSampler?.stop()
  const probe = document.createElement('div')
  probe.style.cssText = 'position:fixed;left:-10px;top:0;width:1px;height:1px;visibility:hidden;contain:strict'
  document.body.appendChild(probe)
  const samples = []
  let raf = 0
  const read = () => {
    const chart = Array.from(document.querySelectorAll(`${root} .tv-lightweight-charts`)).find((el) => el.getClientRects().length > 0)
    if (!chart) return
    const r = chart.getBoundingClientRect()
    const rows = Array.from(chart.querySelectorAll('table > tr, table > tbody > tr'))
    const first = rows[0]?.children
    const cellW = (k) => (first?.[k] ? first[k].getBoundingClientRect().width : 0)
    const area = chart.closest('[data-kline-area]') ?? chart.closest('.wchart-box')?.parentElement ?? chart.parentElement.parentElement.parentElement
    const legend = area.querySelector('[data-testid="kline-legend"]') ?? area.querySelector('.wchart-legend') ?? area.firstElementChild
    const timeRow = rows[rows.length - 1]
    // 十字线标签画在上层画布（z-index 2），刻度画在下层：只读上层的文字，不会把刻度当成十字线。
    const label = (window.__uxCanvasText?.() ?? []).filter((x) => timeRow?.contains(x.canvas) && x.canvas.style.zIndex === '2').flatMap((x) => x.texts.map((t) => t.text))
    samples.push({
      t: Math.round(performance.now()), top: r.top, height: r.height, width: r.width, leftAxis: cellW(0), rightAxis: cellW(2), legendH: legend?.getBoundingClientRect().height ?? 0,
      legend: (legend?.querySelector('[data-legend-date]') ?? legend?.querySelector('span,b'))?.textContent?.trim() ?? '',
      box: area.querySelector('[data-testid="kline-hoverbox"] .kline-hoverbox-title')?.textContent?.trim() ?? '',
      cross: label[0] ?? '',
    })
  }
  const ro = new ResizeObserver(read)
  ro.observe(probe)
  let wide = false
  const loop = () => { wide = !wide; probe.style.width = wide ? '2px' : '1px'; raf = requestAnimationFrame(loop) }
  raf = requestAnimationFrame(loop)
  window.__uxHoverSampler = { take: () => samples.splice(0), stop: () => { cancelAnimationFrame(raf); ro.disconnect(); probe.remove() } }
}

/**
 * 采样点（视口坐标）：主图中部；分隔条上下；副图中部；时间轴交界上下；图表底边上方 4px、下方 2px。
 * xRatio 是主图宽度里的横向位置。悬停状态翻转只在“图例高度一变、这一点就换了区域”的几个像素里出现，所以交界两侧各取几处。
 */
export function hoverPoints(geo, xRatio = 0.6) {
  const rows = geo?.rows ?? []
  if (rows.length < 2) return []
  const cell = rows[0].cells[1] ?? rows[0]
  const x = Math.round(cell.left + cell.width * xRatio)
  const time = rows[rows.length - 1]
  const at = (name, y) => ({ name, x, y })
  const out = [at('主图中部', rows[0].top + rows[0].height / 2)]
  if (rows.length >= 4) {
    const sep = rows[1]
    out.push(at('分隔条上方 8px', sep.top - 8), at('分隔条上方 4px', sep.top - 4), at('分隔条', sep.top), at('分隔条下方 2px', sep.bottom + 2), at('分隔条下方 8px', sep.bottom + 8),
      at('副图中部', rows[2].top + rows[2].height / 2))
  }
  out.push(at('时间轴上方 4px', time.top - 4), at('时间轴上方 1px', time.top - 1), at('时间轴下方 2px', time.top + 2), at('时间轴下方 8px', time.top + 8),
    at('图表底边上方 4px', time.bottom - 4), at('图表底边下方 2px', time.bottom + 2))
  return out
}

const distinct = (xs) => [...new Set(xs)]
const px = (v) => Math.round(v * 10) / 10

/** 日期 / 时刻是不是同一根：画布标签与图例写法可能不同（“2026-12-18”与“12-18 10:30”），按“月-日”和“时:分”逐项比。 */
export function sameBar(a, b) {
  const tokens = (s) => {
    const full = [...s.matchAll(/(?<!\d)\d{4}-(\d{2}-\d{2})(?!\d)/g)].map((m) => m[1])
    return [...(full.length ? full : s.match(/(?<![\d-])\d{2}-\d{2}(?![\d-])/g) ?? []), ...(s.match(/\d{2}:\d{2}/g) ?? [])]
  }
  const x = tokens(a), y = tokens(b)
  if (!x.length || !y.length) return false
  const [short, long] = x.length <= y.length ? [x, y] : [y, x]
  return short.every((t) => long.includes(t))
}

/**
 * 一段采样的汇总：几何量各有几种取值、浮窗 / 十字线出现与消失切换了几次、三处日期有几帧不一致。
 * 几何允许 0.5px 以内的取整差；日期不一致只看画出来的那一帧（没有悬停时图例显示最新一根，不参与比较）。
 */
export function summarizeHover(samples) {
  const flips = (f) => samples.reduce((n, s, i) => (i > 0 && f(s) !== f(samples[i - 1]) ? n + 1 : n), 0)
  const spread = (key) => { const v = samples.map((s) => s[key]); return v.length ? px(Math.max(...v) - Math.min(...v)) : 0 }
  const mismatch = samples.filter((s) => (s.box && s.cross && !sameBar(s.box, s.cross)) || (s.box && !sameBar(s.box, s.legend)) || (s.cross && !sameBar(s.cross, s.legend)))
  return {
    frames: samples.length,
    heights: distinct(samples.map((s) => px(s.height))), tops: distinct(samples.map((s) => px(s.top))), axes: distinct(samples.map((s) => px(s.rightAxis))), leftAxes: distinct(samples.map((s) => px(s.leftAxis))), legendHeights: distinct(samples.map((s) => px(s.legendH))),
    spread: { height: spread('height'), top: spread('top'), width: spread('width'), rightAxis: spread('rightAxis'), leftAxis: spread('leftAxis'), legendH: spread('legendH') },
    dates: distinct(samples.map((s) => s.box || s.cross || '')), flips: flips((s) => `${s.box}|${s.cross}`), mismatch: mismatch.length,
    mismatchSample: mismatch[0] ? `浮窗 ${mismatch[0].box || '无'} / 图例 ${mismatch[0].legend} / 十字线 ${mismatch[0].cross || '无'}` : '',
  }
}

/**
 * 一处采样是否稳定，返回问题列表（空为通过）。
 * full 是“没悬停 → 移进来 → 停住”的全程：几何量全程不许变；settled 是停住以后：悬停状态、日期不许变。三处日期全程都要是同一根。
 */
export function hoverProblems(full, settled) {
  if (!full.frames || !settled.frames) return ['没有采到帧']
  const out = []
  const names = { height: '图表高度', top: '图表位置', width: '图表宽度', rightAxis: '右轴宽度', leftAxis: '左轴宽度', legendH: '图例高度' }
  for (const [key, label] of Object.entries(names)) if (full.spread[key] > 0.5) out.push(`${label}变了 ${full.spread[key]}px`)
  if (settled.flips > 0) out.push(`悬停状态切换 ${settled.flips} 次（${settled.dates.map((d) => d || '无').join('、')}）`)
  if (full.mismatch > 0) out.push(`${full.mismatch} 帧日期不一致（${full.mismatchSample}）`)
  return out
}

// ---- 下面两个在 Node 端驱动 Playwright 的 page ----

const wait = (page, ms) => page.evaluate((t) => new Promise((r) => setTimeout(() => r(window.__uxHoverSampler.take()), t)), ms)

/** 依次停在 points 上各采 ms 毫秒（先移到图外采一小段作对照）。返回 [{ point, full, settled, problems }]。 */
export async function sampleHoverPoints(page, points, ms = 2000) {
  const out = []
  for (const point of points) {
    await page.mouse.move(2, 2)
    await wait(page, 150)
    const idle = await wait(page, 120)
    await page.mouse.move(point.x, point.y)
    const samples = await wait(page, ms)
    const full = summarizeHover([...idle, ...samples])
    const settled = summarizeHover(samples.filter((s) => s.t - (samples[0]?.t ?? 0) > 120))
    out.push({ point: point.name, full, settled, problems: hoverProblems(full, settled) })
  }
  return out
}

/** 横扫主图与副图：位数不同的根、不同的浮窗位置都经过一遍，全程几何不变、三处日期每一帧都是同一根。 */
export async function sweepHover(page, geo, steps = 24) {
  const cell = geo.rows[0].cells[1] ?? geo.rows[0]
  const ys = [geo.rows[0].top + geo.rows[0].height / 2, ...(geo.rows.length >= 4 ? [geo.rows[2].top + geo.rows[2].height / 2] : [])]
  await page.mouse.move(2, 2)
  await wait(page, 150)
  const samples = await wait(page, 60)
  for (const y of ys) for (let i = 0; i <= steps; i++) {
    await page.mouse.move(cell.left + 4 + ((cell.width - 8) * i) / steps, y)
    samples.push(...await wait(page, 40))
  }
  const full = summarizeHover(samples)
  return { full, problems: hoverProblems(full, { ...full, flips: 0 }) }
}

/**
 * 逐个窗口宽度比较“没悬停”和“停在副图上”的几何。图例折不折行取决于宽度，循环只在刚好一边一行、一边两行的宽度出现
 * （修复前：默认均线在 1280，BOLL 加“当前这根实时”在 1600），只测几个固定宽度会漏掉。
 */
export async function sweepWidths(page, root, widths, height) {
  const problems = []
  for (const width of widths) {
    await page.mouse.move(2, 2)
    await page.setViewportSize({ width, height })
    await wait(page, 300)
    const samples = await wait(page, 60)
    const point = hoverPoints(await page.evaluate(chartGeometry, root)).findLast((p) => p.name === '副图中部' || p.name === '主图中部')
    if (!point) { problems.push(`${width} 宽没有图表`); continue }
    await page.mouse.move(point.x, point.y)
    samples.push(...await wait(page, 150))
    const full = summarizeHover(samples)
    const bad = hoverProblems(full, { ...full, flips: 0 })
    if (bad.length) problems.push(`${width} 宽：${bad.join('，')}`)
  }
  return problems
}
