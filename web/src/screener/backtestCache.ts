// v7 W4（方案 5.5、C2）：“这组条件过去 3 年回测”改成点了才跑。点过的条件记在本地：
// 离开页面时还在排队或在跑的，回来按任务 id 接着查，不重新发起。跑完的不再记（v11：键里没有股票清单和简称，
// 会显示过时的结果）；旧版本留下的带 result 的记录读到了也不用。
// node --test 见 backtestCache.test.mjs。只用可擦除的类型语法；storage 读写可注入。
import type { ScreenerConditionBacktest } from '../api'

/** 本地记住的一组条件的回测：id 是服务端任务 id；result 与 doneAt（北京日期 YYYY-MM-DD）在跑完后才有。 */
export type BacktestEntry = { id: string; result?: ScreenerConditionBacktest; doneAt?: string; at: number }

// a4 与历史选股截面同步换版，旧成交额口径的条件回测需重新发起。
export const BACKTEST_CACHE_KEY = 'mt-screener-backtests-a6'
/** 最多记多少组条件（服务端也只留 32 个已完成任务）。 */
export const BACKTEST_CACHE_MAX = 32
/** 命中多于这么多只时提示条件较宽（仍然可以回测）。 */
export const BACKTEST_WIDE_HITS = 500

type GetItem = (key: string) => string | null
type SetItem = (key: string, value: string) => void

export function readBacktestCache(getItem: GetItem): Record<string, BacktestEntry> {
  try {
    const raw = JSON.parse(getItem(BACKTEST_CACHE_KEY) || 'null')
    if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return {}
    const out: Record<string, BacktestEntry> = {}
    for (const [k, v] of Object.entries(raw as Record<string, unknown>)) {
      const e = v as Partial<BacktestEntry> | null
      if (e && typeof e.id === 'string' && e.id) out[k] = { id: e.id, result: e.result, doneAt: e.doneAt, at: typeof e.at === 'number' ? e.at : 0 }
    }
    return out
  } catch {
    return {}
  }
}

/** 写入（或删除，entry 为 null）一组条件的记录；超过上限时丢最旧的。 */
export function writeBacktestEntry(getItem: GetItem, setItem: SetItem, key: string, entry: BacktestEntry | null): void {
  try {
    const all = readBacktestCache(getItem)
    if (entry) all[key] = entry
    else delete all[key]
    const keys = Object.keys(all).sort((a, b) => all[b].at - all[a].at).slice(0, BACKTEST_CACHE_MAX)
    setItem(BACKTEST_CACHE_KEY, JSON.stringify(Object.fromEntries(keys.map((k) => [k, all[k]]))))
  } catch { /* 隐私模式等写不进去时只是下次不复用 */ }
}

const beijingDate = new Intl.DateTimeFormat('en-CA', { timeZone: 'Asia/Shanghai', year: 'numeric', month: '2-digit', day: '2-digit' })

/** 毫秒时间戳 → 北京日期 YYYY-MM-DD。 */
export function beijingDay(ms: number): string {
  return beijingDate.format(new Date(ms))
}

/** “回测于 12-21”。 */
export function backtestedOnText(doneAt: string | undefined): string {
  const m = /^\d{4}-(\d{2})-(\d{2})$/.exec(doneAt ?? '')
  return m ? `回测于 ${m[1]}-${m[2]}` : ''
}

/** 命中太多时按钮旁的提示；不阻止回测。 */
export function wideHint(total: number | undefined): string {
  return total != null && total > BACKTEST_WIDE_HITS ? '条件较宽，建议先收窄' : ''
}
