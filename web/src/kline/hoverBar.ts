// v7 K1：悬停某根 K 线时的“这根的完整数据”（对标同花顺的信息框）与价格轴上的高低价标签。
// 这里只放与图表库无关的纯函数：涨跌 / 涨跌幅 / 振幅（相对前一根收盘）、轴标签取舍与合并、信息框放哪一角、量与额的格式。

/** 悬停这一根的数据；缺的项为 null（第一根没有前收、只有收盘价的根没有开高低）。 */
export type HoverBar = {
  date: string
  open: number | null
  high: number | null
  low: number | null
  close: number
  /** 前一根收盘（涨跌、涨跌幅、振幅的基准）；第一根为 null，不拿开盘价顶替。 */
  prevClose: number | null
  change: number | null
  /** 涨跌幅，小数（0.0123 = 1.23%）。 */
  pct: number | null
  /** 振幅 =（最高 − 最低）÷ 前收，小数。 */
  amplitude: number | null
  volume: number | null
  amount: number | null
}

type Col = readonly (number | null | undefined)[] | null | undefined

const finite = (x: number | null | undefined): x is number => typeof x === 'number' && Number.isFinite(x)
const at = (xs: Col, i: number): number | null => { const v = xs?.[i]; return finite(v) ? v : null }

/**
 * 第 i 根的悬停数据。closeOnly 的根（本地只有收盘价）不给开高低与振幅，免得把收盘价冒充成开高低。
 * 前收：数据给了前收列（prevClose，与 dates 对齐）就用它——不复权日 K 的除权除息日，上一根收盘是未除权的价，
 * 拿它算会得出一个不存在的跌幅；前收列按复权因子折算过，和报价头的昨收一致。列里这一根为 null 表示算不出，
 * 涨跌、涨跌幅、振幅显示“—”，不给错数。没有前收列时取上一根的收盘价（分钟 K 是上一分钟，复权日 K 本身连续）。
 */
export function hoverBarAt(d: {
  dates: string[]; close: Col; open?: Col; high?: Col; low?: Col; volume?: Col; amount?: Col; closeOnly?: readonly boolean[]; prevClose?: Col
}, i: number): HoverBar | null {
  const close = at(d.close, i)
  if (i < 0 || i >= d.dates.length || close === null) return null
  const closeOnly = !!d.closeOnly?.[i]
  const open = closeOnly ? null : at(d.open, i)
  const high = closeOnly ? null : at(d.high, i)
  const low = closeOnly ? null : at(d.low, i)
  const prev = d.prevClose ? at(d.prevClose, i) : i > 0 ? at(d.close, i - 1) : null
  const prevClose = prev !== null && prev > 0 ? prev : null
  return {
    date: d.dates[i], open, high, low, close, prevClose,
    change: prevClose === null ? null : close - prevClose,
    pct: prevClose === null ? null : close / prevClose - 1,
    amplitude: prevClose === null || high === null || low === null ? null : (high - low) / prevClose,
    volume: closeOnly ? null : at(d.volume, i),
    amount: closeOnly ? null : at(d.amount, i),
  }
}

/** 价格相对前收的方向（信息框里各价格涨红跌绿）。 */
export function direction(price: number | null, prevClose: number | null): 'up' | 'down' | 'flat' {
  if (price === null || prevClose === null || price === prevClose) return 'flat'
  return price > prevClose ? 'up' : 'down'
}

export type AxisMark = { key: string; price: number; tag: string }

/**
 * 悬停时要在价格轴上标的价位：有开高低时标最高、最低（K 线的上下沿）；开盘、收盘不上轴（信息框里有，轴上不挤）。
 * 两者按显示精度相同（一字线）时合并成一个“高=低”标签；只是靠得近时两个都标，由图表库的标签对齐上下错开（两个价都看得到）。
 * 只有收盘价（折线、closeOnly 的根）时只标收盘。
 */
export function axisMarks(bar: Pick<HoverBar, 'high' | 'low' | 'close'>, digits: number): AxisMark[] {
  const { high, low, close } = bar
  if (high === null || low === null) return [{ key: 'close', price: close, tag: '收' }]
  if (high.toFixed(digits) === low.toFixed(digits)) return [{ key: 'high', price: high, tag: '高=低' }]
  return [{ key: 'high', price: high, tag: '高' }, { key: 'low', price: low, tag: '低' }]
}

/**
 * 信息框放在图的哪个上角：鼠标在左半边就放右上，在右半边放左上，始终和鼠标、悬停的那根分在两边。
 * 图太窄（放不下信息框加一根的余量）时仍按左右分边，由样式限制宽度。
 */
export function infoBoxSide(mouseX: number, chartWidth: number): 'left' | 'right' {
  if (!(chartWidth > 0)) return 'left'
  return mouseX < chartWidth / 2 ? 'right' : 'left'
}

/** 小数形式的带符号百分比：0.0123 → “+1.23%”，−0.004 → “−0.40%”。 */
export function signedPctText(x: number | null, digits = 2): string {
  if (x === null || !Number.isFinite(x)) return '—'
  const v = x * 100
  const s = v.toFixed(digits)
  if (Number(s) === 0) return `${(0).toFixed(digits)}%`
  return `${v > 0 ? '+' : '−'}${Math.abs(v).toFixed(digits)}%`
}

/** 带符号的涨跌额：按价格精度。 */
export function signedPriceText(x: number | null, digits: number): string {
  if (x === null || !Number.isFinite(x)) return '—'
  const s = Math.abs(x).toFixed(digits)
  if (Number(s) === 0) return (0).toFixed(digits)
  return `${x > 0 ? '+' : '−'}${s}`
}

/** 成交量：给了单位（加密的币种）按原值加单位；没有单位按股折成万 / 亿股。 */
export function volumeText(v: number | null, unit?: string): string {
  if (v === null || !Number.isFinite(v)) return '—'
  if (unit) return `${v >= 1e4 ? v.toFixed(0) : v.toPrecision(4)} ${unit}`
  if (v >= 1e8) return `${(v / 1e8).toFixed(2)} 亿股`
  if (v >= 1e4) return `${(v / 1e4).toFixed(v >= 1e6 ? 0 : 2)} 万股`
  return `${v.toFixed(0)} 股`
}

/** 成交额：按币种（元 / 美元）折成万 / 亿；没有币种时只给数。 */
export function amountText(a: number | null, currency?: string): string {
  if (a === null || !Number.isFinite(a)) return '—'
  const cur = currency ?? ''
  if (Math.abs(a) >= 1e8) return `${(a / 1e8).toFixed(2)} 亿${cur}`
  if (Math.abs(a) >= 1e4) return `${(a / 1e4).toFixed(2)} 万${cur}`
  return `${a.toFixed(0)} ${cur}`.trim()
}

const WEEK = ['日', '一', '二', '三', '四', '五', '六']

/** 日期标签补星期（只认“YYYY-MM-DD”开头的标签；分钟 K 的标签原样返回）。 */
export function dateLabel(date: string): string {
  if (!/^\d{4}-\d{2}-\d{2}$/.test(date)) return date
  const [y, m, d] = date.split('-').map(Number)
  const w = new Date(Date.UTC(y, m - 1, d)).getUTCDay()
  return Number.isFinite(w) ? `${date} 周${WEEK[w]}` : date
}

export type HoverRow = { label: string; value: string; tone?: 'up' | 'down' | 'flat' }

/**
 * 信息框各行（同花顺顺序）：开 高 低 收、涨跌、涨跌幅、振幅、成交量、成交额。
 * 价格相对前收着色；缺的项不显示（只有收盘价的根只有收盘与涨跌），成交额只在数据给了时显示，不按收盘 × 量估算。
 */
export function hoverRows(bar: HoverBar, digits: number, opts: { volUnit?: string; currency?: string; showVolume?: boolean; live?: boolean } = {}): HoverRow[] {
  const px = (x: number | null) => (x === null ? '—' : x.toFixed(digits))
  const pc = bar.prevClose
  const rows: HoverRow[] = []
  if (bar.open !== null) rows.push({ label: '开盘', value: px(bar.open), tone: direction(bar.open, pc) })
  if (bar.high !== null) rows.push({ label: '最高', value: px(bar.high), tone: direction(bar.high, pc) })
  if (bar.low !== null) rows.push({ label: '最低', value: px(bar.low), tone: direction(bar.low, pc) })
  // 盘中还在变的最后一根没有收盘价，叫“现价”。
  rows.push({ label: opts.live ? '现价' : '收盘', value: px(bar.close), tone: direction(bar.close, pc) })
  const tone = direction(bar.close, pc)
  rows.push({ label: '涨跌', value: signedPriceText(bar.change, digits), tone })
  rows.push({ label: '涨跌幅', value: signedPctText(bar.pct), tone })
  if (bar.high !== null && bar.low !== null) rows.push({ label: '振幅', value: bar.amplitude === null ? '—' : `${(bar.amplitude * 100).toFixed(2)}%` })
  if (opts.showVolume !== false && bar.volume !== null) rows.push({ label: '成交量', value: volumeText(bar.volume, opts.volUnit) })
  if (bar.amount !== null) rows.push({ label: '成交额', value: amountText(bar.amount, opts.currency) })
  return rows
}

/** 成交量读数：整数（A 股的手）按千分位取整，小数（加密的币数）保留 3 位有效数字。 */
export function volText(x: number): string {
  if (!Number.isFinite(x)) return '—'
  if (Math.abs(x) >= 100 || Math.abs(x - Math.round(x)) < 1e-6) return Math.round(x).toLocaleString('zh-CN')
  return x.toPrecision(3)
}

/**
 * 分时信息框：时间、价格、涨跌与涨跌幅（相对昨收 / 五日基准）、均价、成交量（手）。
 * volume 给出时按它显示量（读数 = vol × scale，单位 unit；label 为“成交额”时这一行写成交额），用于指数（成交额）与加密（币数）。
 */
export function timeShareRows(p: { price: number; avg?: number; vol?: number; base: number }, digits: number, volume?: { scale: number; unit: string; label: string }, priceLabel = '价格'): HoverRow[] {
  const change = p.base > 0 ? p.price - p.base : null
  const pct = p.base > 0 ? p.price / p.base - 1 : null
  const tone = direction(p.price, p.base > 0 ? p.base : null)
  const rows: HoverRow[] = [
    { label: priceLabel, value: p.price.toFixed(digits), tone },
    { label: '涨跌', value: signedPriceText(change, digits), tone },
    { label: '涨跌幅', value: signedPctText(pct), tone },
  ]
  if (p.avg !== undefined && p.avg > 0) rows.push({ label: '均价', value: p.avg.toFixed(digits), tone: direction(p.avg, p.base > 0 ? p.base : null) })
  if (p.vol !== undefined && Number.isFinite(p.vol)) {
    if (volume) rows.push({ label: volume.label === '成交额' ? '成交额' : '成交量', value: `${volText(p.vol * volume.scale)} ${volume.unit}` })
    else rows.push({ label: '成交量', value: `${Math.round(p.vol / 100).toLocaleString('zh-CN')} 手` })
  }
  return rows
}
