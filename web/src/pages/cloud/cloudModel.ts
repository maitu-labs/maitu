// v4 P6 云图页的纯函数模型（方案 7.1）：解析接口数据、面积兜底、颜色分档、三层布局、命中测试、成分排序、
// 快捷键状态机与各种给人看的文案。不碰 DOM，便于 node --test 直接单测（只用可擦除的类型语法，运行时导入写 .ts 扩展名）。
import { squarify } from '../today/squarify.ts'
import { OPENING_WARMUP_TEXT, OPENING_WARMUP_TITLE, openingWarmup } from '../today/todayModel.ts'
import type { CloudAmountCompare, CloudScopeKey, CloudScopeView, CloudSizeKey, CloudStockRow, MarketCloud, MarketCloudSector } from '../../api/types'

// ---------- 数据 ----------

export type CloudStock = {
  code: string
  /** 格子与列表里显示的简称：去掉交易所临时前缀（XD、XR、DR、N、C），能找回原简称时用原简称（复评 P2-9）。 */
  name: string
  /** 交易所的写法（带临时前缀时才有，例如“XD中国银”），浮窗里显示并解释。 */
  exName?: string
  /** 临时前缀（XD、XR、DR、N、C）；没有为空串。 */
  prefix?: string
  /** 涨跌（小数）；停牌或今天没成交为 null。 */
  pct: number | null
  price: number | null
  amount: number
  mv: number | null
  floatMv: number | null
  sharesPending?: boolean
  amp: number | null
  /** 画图用的面积权重（按所选口径；缺值时按成交额折算，见 approx）。 */
  weight: number
  /** true：这只股票缺所选口径的数值（例如北交所缺估值），面积按成交额折算。 */
  approx: boolean
  l1: string
  l2: string
}

export type CloudSector = {
  code: string
  name: string
  pct: number
  est: boolean
  amount: number
  count: number
  up: number
  flat: number
  down: number
  halted: number
  weight: number
  l1: string
  stocks: CloudStock[]
}

export type CloudGroup = Omit<CloudSector, 'l1' | 'stocks'> & { sectors: CloudSector[] }

export type CloudData = {
  groups: CloudGroup[]
  stocks: Map<string, CloudStock>
  sectors: Map<string, CloudSector>
  /** 面积按成交额折算的只数（缺所选口径）。 */
  approx: number
  /** 缺所选口径且没有成交额（停牌）、没法画出的只数。 */
  hidden: number
  pendingApprox: number
  pendingHidden: number
  size: CloudSizeKey
}

const DEFAULT_FIELDS = ['code', 'name', 'pct', 'price', 'amount', 'mv', 'floatMv', 'amp']

const numOrNull = (v: unknown): number | null => (typeof v === 'number' && Number.isFinite(v) ? v : null)

// ---------- 交易所临时前缀（复评 P2-9） ----------

/** 交易所在简称前临时加的标记，后面紧跟汉字才算（TCL科技、ST海王等不是）。 */
const EXCHANGE_PREFIX = /^(XD|XR|DR|N|C)(\p{Script=Han}.*)$/u

export const EXCHANGE_PREFIX_NOTE: Record<string, string> = {
  XD: '今天是除息日：公司分红派息，股价按每股红利往下扣，不是真跌；次日简称恢复',
  XR: '今天是除权日：公司送股或转增，股价按比例往下扣，不是真跌；次日简称恢复',
  DR: '今天是除权除息日：既分红又送转，股价按规则往下扣，不是真跌；次日简称恢复',
  N: '今天是上市首日',
  C: '上市初期（前 5 个交易日）',
}

/** “XD中国银” → { name: plain 或“中国银”, exName: “XD中国银”, prefix: “XD” }；没有临时前缀原样返回。 */
export function splitExchangeName(name: string, plain?: string): { name: string; exName?: string; prefix: string } {
  const m = EXCHANGE_PREFIX.exec(name)
  if (!m) return { name, prefix: '' }
  return { name: plain || m[2], exName: name, prefix: m[1] }
}

/** 浮窗里对临时前缀的一句解释。 */
export function exchangePrefixNote(st: { exName?: string; prefix?: string }): string {
  if (!st.prefix || !st.exName) return ''
  return `交易所简称「${st.exName}」：${st.prefix} 表示${EXCHANGE_PREFIX_NOTE[st.prefix] ?? '交易所临时加的标记'}`
}

/** 按 fields 列名取个股数组的列（接口改列顺序时不会读错）。plain 是接口给的“加前缀之前的简称”（plainNames）。 */
export function rowReader(fields: string[] | undefined, plain?: Record<string, string>) {
  const list = fields?.length ? fields : DEFAULT_FIELDS
  const at = (name: string) => list.indexOf(name)
  const idx = { code: at('code'), name: at('name'), pct: at('pct'), price: at('price'), amount: at('amount'), mv: at('mv'), floatMv: at('floatMv'), amp: at('amp'), sharesPending: at('sharesPending') }
  return (row: CloudStockRow) => {
    const code = String(row[idx.code] ?? '')
    const nm = splitExchangeName(String((idx.name >= 0 ? row[idx.name] : '') ?? ''), plain?.[code])
    return {
    code,
    // 没有临时前缀时只带 name（不多出空字段）。
    ...(nm.prefix ? nm : { name: nm.name }),
    pct: idx.pct >= 0 ? numOrNull(row[idx.pct]) : null,
    price: idx.price >= 0 ? numOrNull(row[idx.price]) : null,
    amount: (idx.amount >= 0 ? numOrNull(row[idx.amount]) : null) ?? 0,
    mv: idx.mv >= 0 ? numOrNull(row[idx.mv]) : null,
    floatMv: idx.floatMv >= 0 ? numOrNull(row[idx.floatMv]) : null,
    ...(row[idx.sharesPending] === 1 ? { sharesPending: true } : {}),
    amp: idx.amp >= 0 ? numOrNull(row[idx.amp]) : null,
    }
  }
}

function sizeValue(size: CloudSizeKey, s: { amount: number; mv: number | null; floatMv: number | null }): number | null {
  const v = size === 'amount' ? s.amount : size === 'float' ? s.floatMv : s.mv
  return v != null && v > 0 ? v : null
}

function median(values: number[]): number {
  if (!values.length) return 0
  const sorted = [...values].sort((a, b) => a - b)
  const mid = sorted.length >> 1
  return sorted.length % 2 ? sorted[mid] : (sorted[mid - 1] + sorted[mid]) / 2
}

/**
 * 把接口数据解析成可画的三层结构，并算每只股票的面积权重。
 * 缺所选口径数值的股票（P4 遗留：北交所约 359 只缺估值）不能悄悄消失：按“成交额 × 本范围市值 / 成交额的中位数”折算面积并标 approx；
 * 整个范围都缺时（例如北交所视图按市值）中位数取不到，直接按成交额画。停牌又缺值的没法画，计入 hidden 并在页面上说明。
 */
export function decodeCloud(data: Pick<MarketCloud, 'groups' | 'fields' | 'size' | 'plainNames'>): CloudData {
  const read = rowReader(data.fields, data.plainNames)
  const codeAt = Math.max(0, (data.fields?.length ? data.fields : DEFAULT_FIELDS).indexOf('code'))
  const size = data.size ?? 'mv'
  const raw: { s: ReturnType<typeof read>; l1: string; l2: string }[] = []
  for (const g of data.groups ?? []) {
    for (const c of g.children ?? []) {
      for (const row of c.stocks ?? []) raw.push({ s: read(row), l1: g.code, l2: c.code })
    }
  }
  const ratios: number[] = []
  if (size !== 'amount') {
    for (const { s } of raw) {
      const v = sizeValue(size, s)
      if (v != null && s.amount > 0) ratios.push(v / s.amount)
    }
  }
  const ratio = median(ratios) || 1
  const stocks = new Map<string, CloudStock>()
  let approx = 0
  let hidden = 0
  let pendingApprox = 0
  let pendingHidden = 0
  for (const { s, l1, l2 } of raw) {
    const v = sizeValue(size, s)
    let weight = v ?? 0
    let isApprox = false
    if (v == null) {
      if (s.amount > 0) {
        weight = s.amount * ratio
        isApprox = true
        approx++
        if (s.sharesPending) pendingApprox++
      } else {
        hidden++
        if (size !== 'amount' && s.sharesPending) pendingHidden++
      }
    }
    stocks.set(s.code, { ...s, weight, approx: isApprox, l1, l2 })
  }
  const sectors = new Map<string, CloudSector>()
  const groups: CloudGroup[] = []
  for (const g of data.groups ?? []) {
    const children: CloudSector[] = []
    for (const c of g.children ?? []) {
      const list: CloudStock[] = []
      for (const row of c.stocks ?? []) {
        const st = stocks.get(String(row[codeAt] ?? ''))
        if (st) list.push(st)
      }
      list.sort((a, b) => b.weight - a.weight || a.code.localeCompare(b.code))
      const sector: CloudSector = {
        code: c.code, name: c.name, pct: c.pct, est: c.est, amount: c.amount, count: c.count,
        up: c.up, flat: c.flat, down: c.down, halted: c.halted, l1: g.code, stocks: list,
        weight: list.reduce((sum, st) => sum + st.weight, 0),
      }
      sectors.set(sector.code, sector)
      children.push(sector)
    }
    children.sort((a, b) => b.weight - a.weight)
    groups.push({
      code: g.code, name: g.name, pct: g.pct, est: g.est, amount: g.amount, count: g.count,
      up: g.up, flat: g.flat, down: g.down, halted: g.halted, sectors: children,
      weight: children.reduce((sum, c) => sum + c.weight, 0),
    })
  }
  groups.sort((a, b) => (a.code === 'other') !== (b.code === 'other') ? (a.code === 'other' ? 1 : -1) : b.weight - a.weight)
  return { groups, stocks, sectors, approx, hidden, pendingApprox, pendingHidden, size }
}

// ---------- 颜色分档 ----------

/** 7 档（百分数）：≤−4、−4~−2、−2~−0.5、±0.5、0.5~2、2~4、≥4；停牌为 −1（中性灰）。与 styles.css 的 --cloud-b0…b6 对应。 */
export const BAND_LABELS = ['≤−4%', '−4~−2%', '−2~−0.5%', '±0.5%', '0.5~2%', '2~4%', '≥4%']

export function bandOf(pct: number | null | undefined): number {
  if (pct == null || !Number.isFinite(pct)) return -1
  const p = Math.round(pct * 1e6) / 1e4 // 小数 → 百分数，消掉浮点尾差
  if (p <= -4) return 0
  if (p <= -2) return 1
  if (p < -0.5) return 2
  if (p <= 0.5) return 3
  if (p < 2) return 4
  if (p < 4) return 5
  return 6
}

// ---------- 布局 ----------

export type Rect = { x: number; y: number; w: number; h: number }

export type CloudLayout = {
  width: number
  height: number
  groups: (Rect & { code: string; head: Rect | null; sectors: (Rect & { code: string; head: Rect | null; stocks: (Rect & { code: string })[] })[] })[]
  /** 画出的个股格数。 */
  cells: number
}

export type LayoutOptions = {
  /** 只画这个一级行业（放大）；空表示全图。 */
  zoom?: string | null
  /** 每个二级行业最多画几只（首页小图 12）；不限为 Infinity。 */
  maxPerSector?: number
  /** 一级 / 二级标题行高（px）。 */
  groupHead?: number
  sectorHead?: number
  /** 块与块之间的缝（px）。 */
  gap?: number
}

const inset = (r: Rect, d: number): Rect => ({ x: r.x + d, y: r.y + d, w: Math.max(0, r.w - 2 * d), h: Math.max(0, r.h - 2 * d) })

/** 标题行只在块足够大时出现（否则整块都给格子）。 */
function headOf(r: Rect, height: number): Rect | null {
  if (height <= 0 || r.h < height * 2.2 || r.w < 48) return null
  return { x: r.x, y: r.y, w: r.w, h: height }
}

/**
 * 三层 squarified 布局：一级行业 → 二级行业 → 个股。一级、二级块顶部留标题行（块太小时省略），块之间留 gap 的缝。
 * 面积只与权重成正比；权重 ≤0 的格子不画（decodeCloud 已给缺值股票折算了权重）。
 */
export function layoutCloud(data: CloudData, width: number, height: number, opts: LayoutOptions = {}): CloudLayout {
  const gap = opts.gap ?? 1
  const groupHead = opts.groupHead ?? 18
  const sectorHead = opts.sectorHead ?? 16
  const maxPer = opts.maxPerSector ?? Infinity
  const out: CloudLayout = { width, height, groups: [], cells: 0 }
  const groups = opts.zoom ? data.groups.filter((g) => g.code === opts.zoom) : data.groups
  const visible = (sector: CloudSector) => (Number.isFinite(maxPer) ? sector.stocks.slice(0, maxPer) : sector.stocks).filter((st) => st.weight > 0)
  const gTiles = squarify(groups.map((g) => ({ weight: g.sectors.reduce((s, c) => s + visible(c).reduce((a, st) => a + st.weight, 0), 0), item: g })), width, height)
  for (const gt of gTiles) {
    const box = inset(gt, gap)
    const head = headOf(box, groupHead)
    const body: Rect = head ? { x: box.x, y: box.y + head.h, w: box.w, h: box.h - head.h } : box
    const gOut: CloudLayout['groups'][number] = { x: box.x, y: box.y, w: box.w, h: box.h, code: gt.item.code, head, sectors: [] }
    const sTiles = squarify(gt.item.sectors.map((c) => ({ weight: visible(c).reduce((a, st) => a + st.weight, 0), item: c })), body.w, body.h)
    for (const st of sTiles) {
      const sbox = inset({ x: body.x + st.x, y: body.y + st.y, w: st.w, h: st.h }, gap)
      const shead = headOf(sbox, sectorHead)
      const sbody: Rect = shead ? { x: sbox.x, y: sbox.y + shead.h, w: sbox.w, h: sbox.h - shead.h } : sbox
      const cells = squarify(visible(st.item).map((s) => ({ weight: s.weight, item: s })), sbody.w, sbody.h)
      gOut.sectors.push({
        x: sbox.x, y: sbox.y, w: sbox.w, h: sbox.h, code: st.item.code, head: shead,
        stocks: cells.map((c) => ({ x: sbody.x + c.x, y: sbody.y + c.y, w: c.w, h: c.h, code: c.item.code })),
      })
      out.cells += cells.length
    }
    out.groups.push(gOut)
  }
  return out
}

const inside = (r: Rect, x: number, y: number) => x >= r.x && x < r.x + r.w && y >= r.y && y < r.y + r.h

export type CloudHit =
  | { kind: 'stock'; code: string; sector: string; group: string; rect: Rect }
  | { kind: 'sector-head'; code: string; group: string; rect: Rect }
  | { kind: 'group-head'; code: string; rect: Rect }

/**
 * 命中测试：按层级逐级缩小范围（一级 ≤30 块 → 该块的二级 → 该二级的个股），比逐格扫描 5,000 格快得多，
 * 也不需要额外的离屏画布。缝与空白处返回 null。
 */
export function hitTest(layout: CloudLayout, x: number, y: number): CloudHit | null {
  for (const g of layout.groups) {
    if (!inside(g, x, y)) continue
    if (g.head && inside(g.head, x, y)) return { kind: 'group-head', code: g.code, rect: g.head }
    for (const s of g.sectors) {
      if (!inside(s, x, y)) continue
      if (s.head && inside(s.head, x, y)) return { kind: 'sector-head', code: s.code, group: g.code, rect: s.head }
      for (const c of s.stocks) if (inside(c, x, y)) return { kind: 'stock', code: c.code, sector: s.code, group: g.code, rect: c }
      return null
    }
    return null
  }
  return null
}

/** 某只股票在布局里的格子（搜索定位、键盘焦点用）。 */
export function tileOf(layout: CloudLayout, code: string): (Rect & { sector: string; group: string }) | null {
  for (const g of layout.groups) {
    for (const s of g.sectors) {
      for (const c of s.stocks) if (c.code === code) return { ...c, sector: s.code, group: g.code }
    }
  }
  return null
}

// ---------- 格子上的文字 ----------

/**
 * lines 依次是：名称（nameLines 行，窄高格可折成两行）、涨跌、现价；名称行用 size（加粗），其余用 sub。
 * 只写完整名称或证券代码，不写截断的半截名字（“中国人寿”截成“中国”谁也认不出，复评：大格无名、半截名）。
 */
export type TileLabel = { lines: string[]; size: number; sub: number; nameLines: number }

export type TileLabelOptions = {
  /** 字号上限（默认 40；首页小图传小一些，但仍是越大的格子字越大）。 */
  maxSize?: number
  /** 名称放不下时退而写代码（6 位数字比名称窄）；不给就不写字。 */
  code?: string
}

export const TILE_FONT_MIN = 10
export const TILE_FONT_MAX = 40
/** 首页小图的字号上限。 */
export const COMPACT_FONT_MAX = 24

const WIDE_CHAR = /[⺀-鿿豈-﫿＀-￯]/u

/** 一段文字约占几个字号宽（汉字与全角约 1.05，数字、字母约 0.62，% 约 0.9）。估算不量字，省掉 5,000 次 measureText。 */
export function textEm(text: string): number {
  let em = 0
  for (const ch of text) em += WIDE_CHAR.test(ch) ? 1.05 : ch === '%' ? 0.9 : 0.62
  return em
}

/** 第二、三行（涨跌、现价）的字号。 */
export function subSize(size: number): number {
  return Math.max(TILE_FONT_MIN, Math.round(size * 0.82))
}

/** 名称折成两行（前半行多一个字）；一个字的名称不折。 */
export function splitName(name: string): [string, string] | null {
  const chars = [...name]
  if (chars.length < 2) return null
  const cut = Math.ceil(chars.length / 2)
  return [chars.slice(0, cut).join(''), chars.slice(cut).join('')]
}

/** 这组行在 w×h 里最大能用多大字号（名称行 nameLines 行用 size，其余用 subSize）；放不下 min 返回 0。 */
function bestSize(w: number, h: number, nameLines: string[], subLines: string[], max: number, min = TILE_FONT_MIN): number {
  const n = nameLines.length + subLines.length
  const nameEm = Math.max(...nameLines.map(textEm))
  const subEm = subLines.length ? Math.max(...subLines.map(textEm)) : 0
  // 行高 1.12 倍字号，上下再留 0.15 倍。
  let size = Math.floor(Math.min(max, (w - 4) / nameEm, h / (n * 1.12 + 0.3)))
  while (size >= min && subEm * subSize(size) > w - 4) size--
  return size >= min ? size : 0
}

/**
 * 个股格写什么，按顺序取第一个放得下的：大格“名称 / 涨跌 / 现价”（字号 ≥13），中格“名称 / 涨跌”，再小只写名称，
 * 窄高格把名称折成两行，名称怎么都放不下时写代码，再小只上色不写字。字号随格子大小变化（10 – maxSize），越大的格子字越大。
 */
export function tileLabel(w: number, h: number, name: string, pct: number | null, price: number | null, opts: TileLabelOptions = {}): TileLabel | null {
  if (w < 22 || h < 13) return null
  const max = Math.max(TILE_FONT_MIN, Math.min(TILE_FONT_MAX, opts.maxSize ?? TILE_FONT_MAX))
  const label = (nameLines: string[], subLines: string[], size: number): TileLabel =>
    ({ lines: [...nameLines, ...subLines], size, sub: subSize(size), nameLines: nameLines.length })
  const pctLine = pctText(pct)
  if (name) {
    if (price != null && w >= 56) {
      const s3 = bestSize(w, h, [name], [pctLine, priceText(price)], max, 13)
      if (s3) return label([name], [pctLine, priceText(price)], s3)
    }
    const s2 = bestSize(w, h, [name], [pctLine], max)
    if (s2) return label([name], [pctLine], s2)
    const s1 = bestSize(w, h, [name], [], max)
    if (s1) return label([name], [], s1)
    const halves = [...name].length >= 3 ? splitName(name) : null
    if (halves) {
      const sw2 = bestSize(w, h, halves, [pctLine], max)
      if (sw2) return label(halves, [pctLine], sw2)
      const sw = bestSize(w, h, halves, [], max)
      if (sw) return label(halves, [], sw)
    }
  }
  if (opts.code) {
    const sc = bestSize(w, h, [opts.code], [], max)
    if (sc) return label([opts.code], [], sc)
  }
  return null
}

// ---------- 格式化 ----------

/** +2.09% / −3.30% / 0.00%；null 为“停牌”。 */
export function pctText(pct: number | null | undefined, digits = 2): string {
  if (pct == null || !Number.isFinite(pct)) return '停牌'
  const v = pct * 100
  if (Math.abs(v) < 0.5 * 10 ** -digits) return `${(0).toFixed(digits)}%`
  return `${v > 0 ? '+' : '−'}${Math.abs(v).toFixed(digits)}%`
}

export function priceText(price: number | null | undefined): string {
  if (price == null || !Number.isFinite(price) || price <= 0) return '—'
  return price >= 1000 ? price.toFixed(1) : price.toFixed(2)
}

/** 1.72 万亿 / 461 亿 / 3,200 万。 */
export function moneyText(yuan: number | null | undefined): string {
  if (yuan == null || !Number.isFinite(yuan)) return '—'
  const abs = Math.abs(yuan)
  const sign = yuan < 0 ? '−' : ''
  if (abs >= 1e12) return `${sign}${(abs / 1e12).toFixed(2)} 万亿`
  if (abs >= 1e8) return `${sign}${abs >= 1e10 ? Math.round(abs / 1e8).toLocaleString('zh-CN') : (abs / 1e8).toFixed(1)} 亿`
  if (abs >= 1e4) return `${sign}${Math.round(abs / 1e4).toLocaleString('zh-CN')} 万`
  return `${sign}${Math.round(abs).toLocaleString('zh-CN')} 元`
}

export function countText(n: number): string {
  return Number.isFinite(n) ? Math.round(n).toLocaleString('zh-CN') : '—'
}

export function toneOf(pct: number | null | undefined): '' | 'up' | 'down' {
  if (pct == null || !Number.isFinite(pct) || Math.abs(pct) < 5e-5) return ''
  return pct > 0 ? 'up' : 'down'
}

/** 一级 / 二级标题行：“电子 涨102 跌405 −2.98%”（估算的涨跌加“≈”）。 */
export function headText(node: { name: string; up: number; down: number; pct: number; est: boolean }, withBreadth: boolean): string {
  const pct = `${node.est ? '≈' : ''}${pctText(node.pct)}`
  return withBreadth ? `${node.name} 涨${node.up} 跌${node.down} ${pct}` : `${node.name} ${pct}`
}

// ---------- 取数 ----------

/** 共享缓存（hooks/useQuery）的 key：云图页与首页小图同范围同口径共用一份。 */
export function cloudQueryKey(scope: CloudScopeKey, size: CloudSizeKey): string {
  return `market-cloud:${scope}:${size}`
}

/** v4 P18（复评 P2-5）：首页小图每个二级行业只画面积最大的 12 只，接口也只取这么多（top=12）。 */
export const COMPACT_TOP = 12

/** 首页小图的共享缓存 key（只有每个二级行业前 12 只，不能当全图用：云图页拿它只做先画出来的占位）。 */
export function cloudCompactKey(): string {
  return `market-cloud:all:mv:top${COMPACT_TOP}`
}

/**
 * 轮询间隔：交易时段 60 秒（与全市场扫描同频）；还在扫描（没有快照）时 10 秒；缺行业分类时同步中 10 秒、等重试或等人点 30 秒
 * （板块同步不是任务槽里的任务，没有结束事件，靠轮询自动出现）；图已画出、市值还在补时 60 秒
 * （新装当天收盘后，估值分批入库、由后端补算，补完或不再变多时 capsFilling 变回 false）；
 * 图已画出、现在不在交易时段：按 resumeDelay 等下一段开始，页面一直开着也会自己接上。其余不轮询。
 */
export function cloudPollMs(data: Pick<MarketCloud, 'phase' | 'available' | 'fix' | 'asOf' | 'boards' | 'capsFilling' | 'restored' | 'scanFailed'> | null | undefined, now: number = Date.now()): number | null {
  if (!data) return null
  if (cloudWaitsForScan(data)) return data.scanFailed ? 60_000 : 10_000
  if (data.phase === 'trading') return 60_000
  if (!data.available && data.fix && data.boards?.enabled) return data.boards.running ? 10_000 : 30_000
  if (data.available && data.capsFilling) return 60_000
  return data.available ? resumeDelay(now) : null
}

/** 暂用磁盘快照或还没有快照时都等首轮推送。缺行业分类时扫完也画不出。 */
export function cloudWaitsForScan(data: Pick<MarketCloud, 'available' | 'fix' | 'asOf' | 'restored'> | null | undefined): boolean {
  return !!data && !data.fix && (data.restored === true || (!data.available && !data.asOf))
}

type ScanHub = { subscribe(sub: { topics: string; handlers: Record<string, () => void>; onReconnect: () => void }): () => void }

/**
 * 每扫完一轮全市场，服务端向 home 主题推一次 home_breadth。没有订阅者时它不推、也不补发，
 * 所以订阅刚生效时也取一次：扫描可能正好在上一次请求和订阅之间完成。
 */
export function onScanDone(hub: ScanHub, refresh: () => void): () => void {
  return hub.subscribe({ topics: 'home', handlers: { home_breadth: refresh }, onReconnect: refresh })
}

const RESUME_MAX_MS = 600_000
/** 后端开始算交易时段的时刻（北京时间，分钟）：9:15、12:58。 */
const SESSION_STARTS = [9 * 60 + 15, 12 * 60 + 58]
/**
 * 不在交易时段时隔多久再看一次：离下一段开始不到 10 分钟就等到开始后 20 秒，否则 10 分钟
 * （请求失败、电脑睡眠也不会一直停在旧数据）。用固定的 +8 小时算北京时间，不看浏览器时区。
 */
export function resumeDelay(now: number): number {
  const bj = (now + 8 * 3600_000) % 86_400_000 // 北京时间当天过了多少毫秒
  const waits = SESSION_STARTS.map((m) => m * 60_000 + 20_000 - bj).filter((ms) => ms > 0)
  return Math.min(RESUME_MAX_MS, ...waits)
}

// ---------- 左栏与状态文案 ----------

export const SIZE_LABEL: Record<CloudSizeKey, string> = { mv: '总市值', float: '流通市值', amount: '成交额' }
export const SIZE_ORDER: CloudSizeKey[] = ['mv', 'float', 'amount']
export const SCOPE_ORDER: CloudScopeKey[] = ['all', 'sh', 'sz', 'hs300', 'a500', 'cyb', 'kcb', 'bj', 'mine']

/**
 * 左栏能用的实时指数涨跌。云图还是上一交易日的数据（quoteDay）、指数已经换到今天时（9:10–9:25）不用：
 * 标题写着“12-24 收盘”，旁边不能是今天的涨跌；这几分钟退回成分加权。没有 quoteDay 时不比日期。
 */
export function indexPctOf(indices: readonly { code: string; name: string; price: number; preClose: number; pct: number; time: string }[], quoteDay: string | undefined): Map<string, { pct: number; name: string }> {
  return new Map(indices.filter((q) => q.price > 0 && q.preClose > 0 && (!quoteDay || !q.time || q.time.slice(0, 10) === quoteDay)).map((q) => [q.code, { pct: q.pct, name: q.name }]))
}

/** 左栏每个范围的涨跌：有实时指数的用指数（标指数名），否则用成分按流通市值加权（标“成分加权”）。 */
export function scopeChange(view: CloudScopeView, indexPct: Map<string, { pct: number; name: string }>): { pct: number | null; basis: string } {
  if (!view.available) return { pct: null, basis: '' }
  const idx = view.indexCode ? indexPct.get(view.indexCode) : undefined
  if (idx && Number.isFinite(idx.pct)) return { pct: idx.pct, basis: idx.name }
  if (!view.count) return { pct: null, basis: '' }
  return { pct: view.pct, basis: '成分按流通市值加权' }
}

/** 范围不可用时给人看的原因（接口给了就用接口的，没给按范围补一句）。 */
export function scopeUnavailableText(view: Pick<CloudScopeView, 'key' | 'name' | 'available' | 'reason'>): string {
  if (view.available) return ''
  if (view.reason) return view.reason
  if (view.key === 'mine') return '还没有自选或持仓：先在看盘页加自选'
  if (view.key === 'hs300' || view.key === 'a500') return `${view.name}成分数据暂时取不到，其余范围照常`
  return `${view.name}暂时没有数据`
}

/**
 * “较昨日同时 +461 亿 放量”；没有同一时刻曲线时与今日页市场带同一口径：收盘后（final）比上一交易日全天，
 * 盘中只写上一交易日全天（不拿半天和全天比）；都没有时说明原因，不编数。
 */
export function amountCompareText(cmp: CloudAmountCompare | undefined, asOf?: string): { text: string; tone: '' | 'up' | 'down'; title?: string } {
  if (!cmp) return { text: '较昨日同时：只有全市场口径', tone: '' }
  // v7 W1：开盘头 5 分钟（9:30–9:35）与今日页市场带同一口径，写“开盘统计中”，不写放量缩量。
  if (cmp.comparable && openingWarmup(asOf)) return { text: `较昨日同时：${OPENING_WARMUP_TEXT}`, tone: '', title: OPENING_WARMUP_TITLE }
  if (!cmp.comparable || cmp.delta == null) {
    if (cmp.prevTotal && cmp.prevTotal > 0) {
      if (cmp.final && cmp.today > 0) {
        const delta = cmp.today - cmp.prevTotal
        return { text: `较上一交易日全天 ${delta >= 0 ? '+' : ''}${moneyText(delta)} ${delta >= 0 ? '放量' : '缩量'}`, tone: delta >= 0 ? 'up' : 'down' }
      }
      // v7 W1：括号里的原因收进悬停，左栏这一行不折成两行（900 高视口要给“云图一句话”留位置）。
      return { text: `上一交易日全天 ${moneyText(cmp.prevTotal)}`, tone: '', title: '同一时刻的数据还没攒够，先写上一交易日全天' }
    }
    if (cmp.prevFilling) return { text: '较上一交易日：日线补齐中，暂不比较', tone: '', title: '本地还没有上一交易日的全市场日线，补齐后才和它比放量、缩量' }
    return { text: cmp.prevDay ? '较昨日同时：上一交易日同一时刻的数据还没攒够' : '较昨日同时：暂无上一交易日数据', tone: '' }
  }
  const word = cmp.delta >= 0 ? '放量' : '缩量'
  return { text: `较昨日同时 ${cmp.delta >= 0 ? '+' : ''}${moneyText(cmp.delta)} ${word}`, tone: cmp.delta >= 0 ? 'up' : 'down' }
}

const hhmm = (iso: string | undefined) => (iso ? /T(\d{2}:\d{2})/.exec(iso)?.[1] ?? '' : '')

type CloudWhen = Pick<MarketCloud, 'phase' | 'asOf' | 'quoteDay' | 'stale' | 'note' | 'staleReason' | 'snapshotLabel'> | null | undefined

/**
 * 现在画的是哪种数据，悬停说明、左栏标签、首页小云图共用：
 *   settled 已收盘的一天：当天 15:00 起、非交易时段看上一交易日，或交易日 9:25 撮合前（note 非空）；
 *   midday 今天上午的（午间休市，不能写成“收盘”）；live 盘中。
 * asOf 是接口给的北京时间，直接取字面上的日期和时分，不经浏览器时区换算。
 */
function cloudMoment(data: NonNullable<CloudWhen>): 'live' | 'midday' | 'settled' {
  if (data.note) return 'settled'
  const t = hhmm(data.asOf)
  const today = !!data.quoteDay && data.asOf?.slice(0, 10) === data.quoteDay // 数据就是扫描那天的
  if (!today) return data.phase === 'trading' ? 'live' : 'settled'
  if (t >= '15:00') return 'settled'
  return data.phase !== 'trading' && t >= '11:30' && t < '13:00' ? 'midday' : 'live'
}

/** 数据所属交易日的收盘：“12-24 收盘”。过了零点、周末页面还开着也不会看错是哪天的。 */
const closeOf = (data: NonNullable<CloudWhen>) => (data.quoteDay ? `${data.quoteDay.slice(5)} 收盘` : '最近收盘')

/** 刷新状态（悬停里的完整说明）：盘中“最近刷新 14:32 · 每分钟一次”；午间“午间休市 · 上午收盘时的数据”；其余“12-24 收盘定格”，开盘前先说明还没开盘。 */
export function refreshText(data: CloudWhen): string {
  if (!data?.asOf) return ''
  const t = hhmm(data.asOf)
  if (data.stale) return data.staleReason || `最近刷新 ${t} · 最近一轮扫描失败，显示上一轮`
  const moment = cloudMoment(data)
  if (moment === 'midday') return '午间休市 · 上午收盘时的数据'
  if (moment === 'live') return data.phase === 'trading' ? `最近刷新 ${t} · 每分钟一次` : `最近刷新 ${t}`
  if (data.note) return `今天还没开盘 · ${closeOf(data)}定格`
  return `${data.phase === 'offhours' ? '非交易时段' : '已收盘'} · ${closeOf(data)}定格`
}

/** 首页小图面板头的“时间”（不超过 12 个字，完整的 refreshText 在悬停里）：盘中“14:32”，午间“午间休市”，其余“12-24 收盘”，最近一轮失败“14:32 未更新”。 */
export function compactAsOf(data: CloudWhen): string {
  if (!data?.asOf) return ''
  const t = hhmm(data.asOf)
  if (data.stale) return data.snapshotLabel || `${t} 未更新`
  const moment = cloudMoment(data)
  return moment === 'settled' ? closeOf(data) : moment === 'midday' ? '午间休市' : t
}

/** 云图左栏顶部的状态标签（完整说明 refreshText 在悬停里）：盘中“盘中 14:32”，午间“午间休市”，其余“12-24 收盘”；最近一轮扫描失败“14:32 未更新”（warn）；还没有快照时为空。 */
export function sideStatus(data: CloudWhen): { text: string; warn: boolean } {
  if (!data?.asOf) return { text: '', warn: false }
  const t = hhmm(data.asOf)
  if (data.stale) return { text: compactAsOf(data), warn: true }
  const moment = cloudMoment(data)
  return { text: moment === 'settled' ? closeOf(data) : moment === 'midday' ? '午间休市' : `盘中 ${t}`, warn: false }
}

/** 面积折算的短标签（“折算 361 只”），完整的 sizeNote 放在它的悬停里；没有折算或隐藏的股票时为空。 */
export function sizeNoteShort(data: Pick<CloudData, 'approx' | 'hidden'>): string {
  return [data.approx > 0 ? `折算 ${countText(data.approx)} 只` : '', data.hidden > 0 ? `未画 ${countText(data.hidden)} 只` : ''].filter(Boolean).join(' · ')
}

/**
 * 范围不可用时的一个动作（方案 6.9“写清原因并给一个动作”）：自选与持仓 → 去看盘页加自选；
 * 指数成分取不到 → 去数据健康；其余没有可做的事时返回 null（左栏只写原因）。
 */
export function scopeFixAction(view: Pick<CloudScopeView, 'key' | 'available'>): { label: string; page: 'quote' | 'data' } | null {
  if (view.available) return null
  if (view.key === 'mine') return { label: '去看盘页加自选', page: 'quote' }
  if (view.key === 'hs300' || view.key === 'a500') return { label: '去数据健康', page: 'data' }
  return null
}

export type CloudStatus =
  | { kind: 'ok' }
  | { kind: 'failed'; text: string }
  | { kind: 'scanning'; text: string }
  | { kind: 'fix'; text: string; fix: string; running: boolean; canSync: boolean }
  | { kind: 'unavailable'; text: string }

/** 页面主体显示什么：扫描中、缺行业分类（给修复动作）、范围不可用、正常。 */
export function cloudStatus(data: MarketCloud | null | undefined): CloudStatus {
  if (!data) return { kind: 'scanning', text: '正在加载云图…' }
  if (data.available && data.groups?.length) return { kind: 'ok' }
  if (data.scanFailed) return { kind: 'failed', text: data.reason || '行情读取失败' }
  if (data.fix) return { kind: 'fix', text: data.reason || '缺行业分类', fix: data.fix, running: data.boards?.running === true, canSync: data.boards?.enabled !== false && data.boards?.running !== true }
  if (!data.asOf) return { kind: 'scanning', text: data.reason || '正在扫描全市场，约 1 分钟' }
  return { kind: 'unavailable', text: data.reason || '这个范围暂时没有数据' }
}

/** 首页中栏：缺行业分类时显示的说明、能不能点“立即同步”、多久再看一次；画得出（或只是还在扫描）时为 null。 */
export type CloudFix = { text: string; canSync: boolean; pollMs: number | null }
export function cloudFixOf(data: MarketCloud | null | undefined): CloudFix | null {
  const status = cloudStatus(data)
  if (!data || status.kind !== 'fix') return null
  return { text: status.text, canSync: status.canSync, pollMs: data.boards?.enabled ? (data.boards.running ? 10_000 : 30_000) : null }
}

/** 面积口径的说明，股本待核与缺估值分别计数。 */
export function sizeNote(data: Pick<CloudData, 'approx' | 'hidden' | 'pendingApprox' | 'pendingHidden' | 'size'>): string {
  const parts: string[] = []
  const reasons = (all: number, pending: number, hidden: boolean) => {
    const missing = all - pending
    return [
      pending > 0 ? `${countText(pending)} 只股本待核` : '',
      missing > 0 ? `${countText(missing)} 只${hidden ? '停牌且' : ''}缺${SIZE_LABEL[data.size]}` : '',
    ].filter(Boolean).join('、')
  }
  if (data.approx > 0) parts.push(`${reasons(data.approx, data.pendingApprox, false)}，面积按成交额折算，格子带斜纹`)
  if (data.hidden > 0) parts.push(`${reasons(data.hidden, data.pendingHidden, true)}，没有画出`)
  return parts.join('；')
}

// ---------- 浮窗：子行业成分排序 ----------

export type SortKey = 'pct' | 'pctAsc' | 'amp' | 'amount' | 'mv' | 'float'
export const SORT_ORDER: SortKey[] = ['pct', 'pctAsc', 'amp', 'amount', 'mv', 'float']
export const SORT_LABEL: Record<SortKey, string> = { pct: '涨幅', pctAsc: '跌幅', amp: '振幅', amount: '成交额', mv: '总市值', float: '流通市值' }

type Sortable = { code: string; pct: number | null; amp: number | null; amount: number; mv: number | null; floatMv: number | null }

function sortValue(s: Sortable, key: SortKey): number | null {
  switch (key) {
    case 'pct':
    case 'pctAsc':
      return s.pct
    case 'amp':
      return s.amp
    case 'amount':
      return s.amount
    case 'mv':
      return s.mv
    case 'float':
      return s.floatMv
  }
}

/** 成分排行：按所选字段排序（跌幅为升序，其余降序），没有数值的（停牌、缺估值）排最后；当前个股置顶。 */
export function sortMembers<T extends Sortable>(rows: T[], key: SortKey, current?: string | null): T[] {
  const asc = key === 'pctAsc'
  const sorted = [...rows].sort((a, b) => {
    const va = sortValue(a, key)
    const vb = sortValue(b, key)
    if (va == null || vb == null) return va == null && vb == null ? a.code.localeCompare(b.code) : va == null ? 1 : -1
    return (asc ? va - vb : vb - va) || a.code.localeCompare(b.code)
  })
  if (!current) return sorted
  const i = sorted.findIndex((r) => r.code === current)
  if (i > 0) sorted.unshift(...sorted.splice(i, 1))
  return sorted
}

/** 子行业接口的成分（带迷你分时），解析成排行行。 */
export function sectorMembers(sector: MarketCloudSector): (Sortable & { name: string; price: number | null; spark: (number | null)[] })[] {
  const read = rowReader(sector.fields, sector.plainNames)
  return (sector.stocks ?? []).map((row, i) => ({ ...read(row), spark: sector.spark?.[i] ?? [] }))
}

/** 迷你分时：万分比序列 → 折线点（缺口断开）。返回若干段，每段是 [x, y] 点列。 */
export function sparkPaths(series: (number | null)[], slots: number, w: number, h: number): { segments: [number, number][][]; last: number | null } {
  let lo = 0
  let hi = 0
  let last: number | null = null
  for (const v of series) {
    if (v == null) continue
    lo = Math.min(lo, v)
    hi = Math.max(hi, v)
    last = v
  }
  const span = Math.max(hi - lo, 20) // 至少 ±0.1% 的纵向范围，平盘股不被放大成锯齿
  const mid = (hi + lo) / 2
  const y = (v: number) => h / 2 - ((v - mid) / span) * (h - 2)
  const step = slots > 1 ? w / (slots - 1) : w
  const segments: [number, number][][] = []
  let cur: [number, number][] = []
  series.forEach((v, i) => {
    if (v == null) {
      if (cur.length) segments.push(cur)
      cur = []
      return
    }
    cur.push([i * step, y(v)])
  })
  if (cur.length) segments.push(cur)
  return { segments, last }
}

// ---------- 快捷键状态机 ----------

export type KeyState = {
  pinned: boolean
  sort: SortKey
  size: CloudSizeKey
  scope: CloudScopeKey
  zoom: string | null
  searching: boolean
}

export type KeyEffect = 'open-watch' | 'focus-search' | 'close-tooltip' | null

export type KeyInput = { key: string; shift?: boolean; hasTarget: boolean; available?: CloudScopeKey[] }

function cycle<T>(list: T[], cur: T, dir: 1 | -1): T {
  if (!list.length) return cur
  const i = list.indexOf(cur)
  return list[(i < 0 ? 0 : i + dir + list.length) % list.length]
}

/**
 * 云图快捷键（方案 7.1）：Space 固定 / 取消固定浮窗；S / Shift+S 正反切换排序；A 切面积口径；[ ] 切左栏范围（跳过不可用的）；
 * Enter 进看盘；Esc 先关固定的浮窗、再退出放大；/ 搜索。返回新状态与副作用；不认识的键返回 null（不拦截，交给浏览器）。
 */
export function cloudKey(state: KeyState, input: KeyInput): { state: KeyState; effect: KeyEffect } | null {
  const k = input.key
  switch (k) {
    case ' ':
    case 'Spacebar':
      if (!input.hasTarget && !state.pinned) return null
      return { state: { ...state, pinned: !state.pinned }, effect: null }
    case 's':
    case 'S':
      if (!input.hasTarget) return null
      return { state: { ...state, sort: cycle(SORT_ORDER, state.sort, input.shift || k === 'S' ? -1 : 1) }, effect: null }
    case 'a':
    case 'A':
      return { state: { ...state, size: cycle(SIZE_ORDER, state.size, input.shift || k === 'A' ? -1 : 1) }, effect: null }
    case '[':
    case ']': {
      const list = input.available?.length ? SCOPE_ORDER.filter((s) => input.available!.includes(s) || s === state.scope) : SCOPE_ORDER
      return { state: { ...state, scope: cycle(list, state.scope, k === ']' ? 1 : -1), zoom: null, pinned: false }, effect: null }
    }
    case 'Enter':
      return input.hasTarget ? { state, effect: 'open-watch' } : null
    case 'Escape':
      if (state.searching) return { state: { ...state, searching: false }, effect: null }
      if (state.pinned) return { state: { ...state, pinned: false }, effect: 'close-tooltip' }
      if (state.zoom) return { state: { ...state, zoom: null }, effect: null }
      return null
    case '/':
      return { state: { ...state, searching: true }, effect: 'focus-search' }
  }
  return null
}

// ---------- 搜索定位 ----------

/** 按代码前缀、名称包含搜股票（代码精确命中排第一），最多 limit 条。 */
export function searchStocks(data: CloudData, query: string, limit = 8): CloudStock[] {
  const q = query.trim().toLowerCase()
  if (!q) return []
  const hits: { s: CloudStock; score: number }[] = []
  for (const s of data.stocks.values()) {
    const score = s.code === q ? 0 : s.code.startsWith(q) ? 1 : s.name.toLowerCase().startsWith(q) ? 2 : s.name.toLowerCase().includes(q) ? 3 : -1
    if (score >= 0) hits.push({ s, score })
  }
  return hits.sort((a, b) => a.score - b.score || b.s.weight - a.s.weight).slice(0, limit).map((h) => h.s)
}

/** 深链 #/cloud?code=600519（⌘K“在云图中定位”）：取查询串里的 6 位代码；没有或格式不对返回 null。 */
export function cloudCodeParam(query: string | null | undefined): string | null {
  const code = new URLSearchParams(query ?? '').get('code')?.trim() ?? ''
  return /^\d{6}$/.test(code) ? code : null
}

type CloudReturn = {
  scope: CloudScopeKey; size: CloudSizeKey; zoom: string | null; band: number | null
  sort: SortKey; pin: string | null; opened: string
}

/** 只在当前云图历史项记下选择。浏览器后退读过即清，不影响从顶栏新进来的云图。 */
export function rememberCloud(history: Pick<History, 'state' | 'replaceState'>, selection: CloudReturn | null) {
  try {
    const state = { ...history.state }
    if (selection) {
      const { scope, size, zoom, band, sort, pin, opened } = selection
      state.cloudReturn = { scope, size, zoom, band, sort, pin, opened }
    } else {
      if (!state.cloudReturn) return
      delete state.cloudReturn
    }
    history.replaceState(state, '')
  } catch { /* 嵌入环境禁用历史改写时仍可正常进看盘。 */ }
}

export function readCloudReturn(state: { cloudReturn?: CloudReturn } | null, query: string): CloudReturn | null {
  const s = state?.cloudReturn
  if (!s || cloudCodeParam(query) || !SCOPE_ORDER.includes(s.scope) || !SIZE_ORDER.includes(s.size) || !SORT_ORDER.includes(s.sort)) return null
  if (s.zoom !== null && typeof s.zoom !== 'string') return null
  if (s.band !== null && (!Number.isInteger(s.band) || !BAND_LABELS[s.band])) return null
  const valid = (code: string) => typeof code === 'string' && /^\d{6}$/.test(code)
  return valid(s.opened) && (s.pin === null || valid(s.pin)) ? s : null
}

/** full 只传全图接口的结果。首页前 12 只占位可能已画出来，仍不能据此判定股票消失。 */
export function cloudReturnTarget(s: CloudReturn, full: MarketCloud | undefined, map: CloudData | null) {
  if (!full?.available || full.scope !== s.scope || full.size !== s.size || !map) return null
  const zoom = map.groups.some((g) => g.code === s.zoom) ? s.zoom : null
  const pin = s.pin && map.stocks.has(s.pin) ? s.pin : null
  // 行业成分榜可能包含范围外的同行，是否还在前 40 由最终渲染的榜单判断。
  return { zoom, pin, row: pin ? s.opened : null, flash: !s.pin && map.stocks.has(s.opened) ? s.opened : null }
}

/**
 * 定位一只股票：在当前范围里找到就返回它所在的一级行业（放大到别的一级行业时要先退出放大）；
 * 找不到返回给人看的原因（不在当前范围、缺行业分类时它在“其他”里也算找到）。
 */
export function locateTarget(data: CloudData, code: string, zoom: string | null, scopeName: string):
  { found: true; group: string; leaveZoom: boolean } | { found: false; reason: string } {
  const st = data.stocks.get(code)
  if (!st) return { found: false, reason: `${code} 不在当前范围（${scopeName}）里，可以切到“A股全图”再找` }
  if (st.weight <= 0) return { found: false, reason: `${st.name} ${code} 停牌且缺${SIZE_LABEL[data.size]}，图上没有画出` }
  return { found: true, group: st.l1, leaveZoom: zoom != null && zoom !== st.l1 }
}

/** 深链定位要做什么：当前范围里没有这只股票、且不在全图时，先切到“A股全图”再定位；其余直接定位（找不到时由 locateTarget 说明原因）。 */
export function deepLinkAction(data: CloudData, code: string, scope: CloudScopeKey): 'locate' | 'switch-all' {
  return !data.stocks.has(code) && scope !== 'all' ? 'switch-all' : 'locate'
}

// ---------- 浮窗内容与位置 ----------

/**
 * 浮窗显示哪些部分。日 K 悬停就显示（v4 起的功能；v5 W6 曾收进“固定后”，v7 按 12-21 反馈恢复，别再收掉）；
 * 子行业排行、迷你分时与快捷键仍按方案 6.9 只在固定（Space / 触屏点一下）后展开，没固定时不取迷你分时。
 */
export function tooltipParts(pinned: boolean): { kline: boolean; sector: boolean } {
  return { kline: true, sector: pinned }
}

/** 浮窗跟随鼠标，靠近右 / 下边缘时翻到左 / 上，始终留 margin 在视口内。 */
export function tooltipPosition(mouse: { x: number; y: number }, size: { w: number; h: number }, viewport: { w: number; h: number }, offset = 16, margin = 8): { left: number; top: number } {
  let left = mouse.x + offset
  if (left + size.w > viewport.w - margin) left = mouse.x - offset - size.w
  let top = mouse.y + offset
  if (top + size.h > viewport.h - margin) top = mouse.y - offset - size.h
  left = Math.max(margin, Math.min(left, viewport.w - size.w - margin))
  top = Math.max(margin, Math.min(top, viewport.h - size.h - margin))
  return { left, top }
}

// ---------- 领涨 / 领跌（S11：10 秒答出钱往哪去） ----------

export function leaders(data: CloudData, n = 3): { up: CloudGroup[]; down: CloudGroup[]; busiest: CloudSector[] } {
  const groups = data.groups.filter((g) => g.code !== 'other' && g.count > 0)
  const byPct = [...groups].sort((a, b) => b.pct - a.pct)
  const sectors = [...data.sectors.values()].filter((s) => s.code !== 'other').sort((a, b) => b.amount - a.amount)
  return {
    up: byPct.filter((g) => g.pct > 0).slice(0, n),
    down: byPct.filter((g) => g.pct < 0).reverse().slice(0, n),
    busiest: sectors.slice(0, n),
  }
}

/** v7 W1：“自选与持仓”只含股票——场内基金（ETF 等）不在云图里，只数会比自选和持仓的总数少。 */
export const MINE_SCOPE_NOTE = '只含股票，场内基金（ETF 等）不在云图里'

/** 左栏一个范围的悬停：“沪深300：300 只 · 涨跌口径：指数实时涨跌”；“自选与持仓”加一句只含股票；不可用时写原因。 */
export function scopeRowTitle(view: Pick<CloudScopeView, 'key' | 'name' | 'available' | 'reason' | 'count'>, basis = ''): string {
  if (!view.available) return [scopeUnavailableText(view), view.key === 'mine' ? MINE_SCOPE_NOTE : ''].filter(Boolean).join('；')
  return `${view.name}：${view.count.toLocaleString('zh-CN')} 只${basis ? ` · 涨跌口径：${basis}` : ''}${view.reason ? `（${view.reason}）` : ''}${view.key === 'mine' ? `；${MINE_SCOPE_NOTE}` : ''}`
}
