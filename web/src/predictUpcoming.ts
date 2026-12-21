// v7-W2（方案 8.3 W2）：Polymarket“进行中 / 即将开始”默认只显示进行中的和下一场，其余折成“还有 n 场未开始”。
// 12-21 实测：列表里 4 行还没开始的场次全是 $0 成交额、49.5¢，把进行中的那一场挤在一堆空行里。纯函数，node --test 见 predictUpcoming.test.mjs。

type Ev = { start: string; markets: { start: string }[] }

/** 一场的开始时间（毫秒）：优先用第一个盘口的计价开始时间（列表“计价区间”写的就是它），没有时用事件的开始时间。 */
const startMs = (e: Ev) => Date.parse(e.markets[0]?.start || e.start)

/**
 * 拆成默认显示的（已经开始的全部 + 下一场未开始的）和折起来的（再往后的未开始场次），各自保持原来的顺序。
 * 开始时间解析不了的当成已开始（宁可多显示，不藏起来）。
 * 待办（Fable 评审 #145 第 7 条）：同一时刻开始的未开始场次现在只露一场，其余在折叠里；数据里出现同时开场的系列时改成“下一个开始时间的全部场次”。
 */
export function splitUpcoming<T extends Ev>(events: readonly T[], now: number): { shown: T[]; folded: T[] } {
  const future = events.filter((e) => { const t = startMs(e); return Number.isFinite(t) && t > now })
  const next = future.reduce<T | null>((best, e) => (best === null || startMs(e) < startMs(best) ? e : best), null)
  const shown: T[] = []
  const folded: T[] = []
  for (const e of events) (future.includes(e) && e !== next ? folded : shown).push(e)
  return { shown, folded }
}
