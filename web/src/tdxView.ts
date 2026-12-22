// T2/T1：通达信资金流 / 盘中异动 / 涨跌排行 / 板块标签展示的纯函数。
// 无 DOM / 网络依赖，node --test 行为测试见 tdxView.test.mjs。

// 金额缩写（单位元）：≥1e8 → 亿、≥1e4 → 万（1 位小数），其余整数元；保留符号，无效值 → '—'。
export function flowAmount(value: number | null | undefined): string {
  if (value == null || !Number.isFinite(value)) return '—'
  const abs = Math.abs(value)
  if (abs >= 1e8) return `${(value / 1e8).toFixed(1)} 亿`
  if (abs >= 1e4) return `${(value / 1e4).toFixed(1)} 万`
  return String(Math.round(value))
}

// 正负着色沿用项目涨跌配色（up/down 类，CSS 变量 --cn-up/--cn-down）；0 与无效值不着色。
export function flowSignClass(value: number | null | undefined): '' | 'up' | 'down' {
  if (value == null || !Number.isFinite(value) || value === 0) return ''
  return value > 0 ? 'up' : 'down'
}

// asOf（Unix 毫秒）→ 北京时间 HH:mm:ss；无效或非正数 → '—'。
export function beijingTimeLabel(ms: number | null | undefined): string {
  if (ms == null || !Number.isFinite(ms) || ms <= 0) return '—'
  return new Date(ms + 8 * 3600 * 1000).toISOString().slice(11, 19)
}

// A 股交易时段（北京时间工作日 09:30–11:30、13:00–15:00，含起点不含终点）。
// 前端无交易日历，节假日按工作日保守判断；后端非交易时段缓存 30 分钟，轮询只命中缓存。
export function inCnTradingSession(nowMs: number | null | undefined): boolean {
  if (nowMs == null || !Number.isFinite(nowMs)) return false
  const d = new Date(nowMs + 8 * 3600 * 1000)
  const day = d.getUTCDay()
  if (day === 0 || day === 6) return false
  const minutes = d.getUTCHours() * 60 + d.getUTCMinutes()
  return (minutes >= 570 && minutes < 690) || (minutes >= 780 && minutes < 900)
}

// 只在交易时段且页面可见时自动刷新。
export function shouldAutoRefresh(nowMs: number | null | undefined, hidden: boolean): boolean {
  return !hidden && inCnTradingSession(nowMs)
}

// 涨跌排行数值：量比为比值（2 位小数），其余榜单为百分比（2 位小数 + %）。
export function topBoardValueText(type: string, value: number | null | undefined): string {
  if (value == null || !Number.isFinite(value)) return '—'
  return type === 'volumeRatio' ? value.toFixed(2) : `${value.toFixed(2)}%`
}

// 概念标签「+N」截断：最多显示 max 个，超出部分汇总为 +N（悬停列出全部）。
export function splitBoardTags(names: string[], max = 5): { visible: string[]; extraCount: number; extraLabel: string; extraTitle: string } {
  const list: string[] = Array.isArray(names) ? names : []
  const visible = list.slice(0, max)
  const extra = list.slice(max)
  return { visible, extraCount: extra.length, extraLabel: extra.length > 0 ? `+${extra.length}` : '', extraTitle: extra.join('、') }
}

/** 标签后面要不要写“概念 N”：概念全都露出来时是重复的，不写；有没列进来的、或因为放不下被收起的才写总数。 */
export function showConceptTotal(total: number, listed: number, clipped: boolean): boolean {
  return total > listed || (total > 0 && clipped)
}

// 行业来源中文映射（holdings[].industrySource）。
export function industrySourceLabel(source: string | undefined): string {
  const labels: Record<string, string> = { tdx: '通达信', etf: '行业 ETF', none: '未映射' }
  return labels[source as string] ?? '—'
}

// 基准收益来源中文映射（items[].benchmarkReturnSource）。
export function benchmarkSourceLabel(source: string | undefined): string {
  const labels: Record<string, string> = { etf: '行业 ETF', tdx_members: '成分等权', benchmark: '整体基准' }
  return labels[source as string] ?? '—'
}
// ---- V2：盘中异动（后台采集器）----

// 异动方向着色：1 偏多 → up（红），-1 偏空 → down（绿），其余不着色。
export function unusualDirClass(dir: number | null | undefined): '' | 'up' | 'down' {
  if (dir === 1) return 'up'
  if (dir === -1) return 'down'
  return ''
}

// 北京时间日期 YYYY-MM-DD。
export function beijingDate(ms: number): string {
  return new Date(ms + 8 * 3600 * 1000).toISOString().slice(0, 10)
}

// 数据时间说明：盘中写“HH:mm:ss（N 秒前）”；今天收盘后（15:00 起）写“今日收盘数据”；不是今天的写“MM-DD 收盘数据”。
export function unusualFreshness(asOfMs: number | null | undefined, day: string | null | undefined, nowMs: number): string {
  if (day && /^\d{4}-\d{2}-\d{2}$/.test(day) && day !== beijingDate(nowMs)) return `${day.slice(5)} 收盘数据`
  if (asOfMs == null || !Number.isFinite(asOfMs) || asOfMs <= 0) return '—'
  const bj = new Date(nowMs + 8 * 3600 * 1000)
  if (bj.getUTCHours() >= 15 && !inCnTradingSession(nowMs)) return '今日收盘数据'
  const ago = Math.max(0, Math.round((nowMs - asOfMs) / 1000))
  const agoText = ago < 60 ? `${ago} 秒前` : ago < 3600 ? `${Math.floor(ago / 60)} 分钟前` : `${Math.floor(ago / 3600)} 小时前`
  return `${beijingTimeLabel(asOfMs)}（${agoText}）`
}

export type UnusualCardState =
  | { kind: 'warming'; label: string }
  | { kind: 'unavailable'; title: string; hint: string; detail: string }
  | { kind: 'empty'; title: string; hint: string }
  | { kind: 'ok'; staleNote: string; staleDetail: string }

type UnusualRespLike = { available: boolean; reason?: string; items: unknown[]; warming?: boolean; elapsedSec?: number; stale?: boolean; asOf: number; mineCount?: number }

// 把接口结果折成卡片状态：原始错误串只进 detail（悬停），界面显示白话。
export function unusualCardState(resp: UnusualRespLike, mineOnly: boolean): UnusualCardState {
  if (resp.available && resp.warming) {
    const sec = Math.max(0, Math.round(resp.elapsedSec ?? 0))
    return { kind: 'warming', label: `正在采集今日异动（已用 ${sec} 秒）…` }
  }
  if (!resp.available) {
    return { kind: 'unavailable', title: '盘中异动暂时取不到', hint: '通达信行情服务器没有响应，系统会自动重试，稍后再看。', detail: resp.reason ?? '' }
  }
  if (resp.items.length === 0) {
    if (mineOnly) {
      return (resp.mineCount ?? 0) === 0
        ? { kind: 'empty', title: '还没有自选或持仓', hint: '在看盘页把股票加入自选后，这里会只显示与你有关的异动。' }
        : { kind: 'empty', title: '你的自选和持仓今天没有异动', hint: '切到“全部”查看全市场最新异动。' }
    }
    return { kind: 'empty', title: '今天还没有异动', hint: '异动从 9:15 集合竞价开始出现。' }
  }
  if (resp.stale) {
    return { kind: 'ok', staleNote: `最近一次更新失败，下面是 ${beijingTimeLabel(resp.asOf)} 的数据，正在自动重试。`, staleDetail: resp.reason ?? '' }
  }
  return { kind: 'ok', staleNote: '', staleDetail: '' }
}

// 下次刷新间隔（毫秒）：采集中 2 秒；交易时段且页面可见 10 秒（后台每 20 秒采集，屏幕上的数据最旧约 30 秒）；其余不自动刷新。
export function unusualRefreshMs(resp: { available: boolean; warming?: boolean } | null, nowMs: number, hidden: boolean): number | null {
  if (hidden) return null
  if (resp?.available && resp.warming) return 2_000
  return inCnTradingSession(nowMs) ? 10_000 : null
}
