// 方案 U2：首页“隔夜美股”小卡的一句话结论（纯函数，node --test 见 overnightModel.test.mjs）。
export type OvernightItem = { code: string; name: string; pct: number }
export type OvernightGroup = { key: string; label: string; items: OvernightItem[] }

const pct = (v: number) => `${v > 0 ? '+' : v < 0 ? '−' : ''}${Math.abs(v).toFixed(2)}%`

/**
 * 一句话：纳指 100 与费城半导体（A 股科技、半导体开盘情绪最相关）+ 中概股涨跌家数。
 * 缺哪项就不写哪项；什么都没有返回空串。
 */
export function overnightSummary(groups: OvernightGroup[]): string {
  const all = new Map(groups.flatMap((g) => g.items).map((it) => [it.code, it]))
  const parts: string[] = []
  for (const [code, label] of [['NDX', '纳指100'], ['SOX', '费城半导体'], ['SPX', '标普500']] as const) {
    const it = all.get(code)
    if (it && Number.isFinite(it.pct)) parts.push(`${label} ${pct(it.pct)}`)
    if (parts.length === 2) break
  }
  const china = groups.find((g) => g.key === 'china')?.items ?? []
  if (china.length) {
    const up = china.filter((it) => it.pct > 0).length, down = china.filter((it) => it.pct < 0).length
    const avg = china.reduce((s, it) => s + it.pct, 0) / china.length
    parts.push(`中概股 ${up} 涨 ${down} 跌（平均 ${pct(avg)}）`)
  }
  return parts.join('；')
}
