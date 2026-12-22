// v7：悬停前后图表的几何不变。图例行的高度、价格轴的宽度都按“整份数据里最宽的内容”一次定好，和鼠标停在哪一根无关。
// 起因：图例随悬停换内容、折行，图表被推矮，分隔条 / 时间轴移到（移开）静止的鼠标下面，悬停状态又翻回去，来回跳；
// 价格轴随成交量标签变宽，K 线整体左移，同一个鼠标位置对应的日期也变。这里只放纯函数，测量文字宽度的部分在 axisWidth.ts。

type Values = readonly (number | null | undefined)[]

/** 有限值的最小、最大；没有有限值时为 null。 */
export function extent(...cols: (Values | null | undefined)[]): { min: number; max: number } | null {
  let min = Infinity, max = -Infinity
  for (const col of cols) {
    if (!col) continue
    for (const v of col) {
      if (typeof v !== 'number' || !Number.isFinite(v)) continue
      if (v < min) min = v
      if (v > max) max = v
    }
  }
  return min <= max ? { min, max } : null
}

const longest = (texts: string[]) => texts.reduce((a, b) => (b.length > a.length ? b : a), '')

/** 固定小数位的一列数里最长的显示文字：同号时绝对值越大位数越多，看两端就够（“-12.30”可能比“9.80”长）。 */
export function widestNumber(values: Values | null | undefined, digits: number, missing = '—'): string {
  const e = extent(values)
  return e ? longest([e.min.toFixed(digits), e.max.toFixed(digits)]) : missing
}

/**
 * 分档换单位的数（成交量：股 → 万股 → 亿股；小数币量保留有效数字）里最长的显示文字：每一档里仍是两端最长，
 * 换档处位数会突然变短，所以每档各取两端再比。steps 是各档的分界，升序。
 */
export function widestStepped(values: Values | null | undefined, format: (v: number) => string, steps: readonly number[]): string {
  if (!values) return ''
  const lo = new Array<number>(steps.length + 1).fill(Infinity), hi = new Array<number>(steps.length + 1).fill(-Infinity)
  for (const v of values) {
    if (typeof v !== 'number' || !Number.isFinite(v)) continue
    let k = 0
    while (k < steps.length && v >= steps[k]) k++
    if (v < lo[k]) lo[k] = v
    if (v > hi[k]) hi[k] = v
  }
  const texts: string[] = []
  for (let k = 0; k < lo.length; k++) if (lo[k] <= hi[k]) texts.push(format(lo[k]), format(hi[k]))
  return longest(texts)
}

/** 图表自动缩放在数据上下各留的边，折算成数据区间的比例；取各处 scaleMargins 里最大的一档（副图顶部 0.18 / 0.8）再留一点余量。 */
export const SCALE_PAD = 0.25

const zeros = (v: number) => '0'.repeat(String(Math.floor(Math.abs(v))).length)

/**
 * 价格轴上可能出现的最宽的价格标签（数字一律写成 0，位数决定宽度）：数据区间上下各留 pad 之后两端的位数，
 * 下端会到负数时带负号（光标停在图的底边）。
 */
export function priceAxisTexts(range: { min: number; max: number } | null, digits: number, pad = SCALE_PAD): string[] {
  if (!range) return []
  const margin = (range.max - range.min) * pad
  const tail = digits > 0 ? `.${'0'.repeat(digits)}` : ''
  return [range.min - margin, range.max + margin].map((v) => `${v < 0 ? '-' : ''}${zeros(v)}${tail}`)
}

/**
 * 成交量轴（Lightweight Charts 的 volume 格式：K / M / B，两位小数）上可能出现的最宽标签。
 * 光标在副图里从下往上移，会从低一档走到最高一档，低一档的“999.99K”可能比最高档的“1.20M”宽，所以两档都要；
 * 底边在 0 线下面一点，那里的标签还带负号（“-682.92K”），图表库算轴宽时也会量它。
 * pad 传 0 表示这条轴不标光标所在的量（分时图），只留刻度的宽度，不留负号。
 */
export function volumeAxisTexts(max: number, pad = SCALE_PAD): string[] {
  if (!(max > 0) || !Number.isFinite(max)) return []
  const top = max * (1 + pad)
  const units: [number, string][] = [[1, ''], [1e3, 'K'], [1e6, 'M'], [1e9, 'B']]
  let k = 0
  while (k < units.length - 1 && top >= units[k + 1][0] * 0.995) k++
  const texts = [`${zeros(Math.max(1, top / units[k][0]))}.00${units[k][1]}`]
  if (k > 0) texts.push(`${pad > 0 ? '-' : ''}000.00${units[k - 1][1]}`)
  return texts
}

/** 悬停键（日线为日期，日内为图表时间的秒数字符串）对应第几根；不在数据里时为 -1。从后往前找：多数时候看的是最近的。 */
export function barIndexByKey(d: { dates: readonly string[]; times?: readonly number[]; tz?: number }, key: string | null): number {
  if (key === null) return -1
  if (!d.times) return d.dates.lastIndexOf(key)
  return d.times.lastIndexOf(Number(key) - (d.tz ?? 28_800))
}
