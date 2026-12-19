// v5 W8（方案 6.6、评审 2.3）：ETF 轮动标的池从“一串代码文本框”改成“名称 + 代码”的芯片。纯函数，node --test 见 backtestPool.test.mjs。
// 只改界面：请求里的 universe 仍是代码数组，拆分规则与原来的文本框一致。
import type { SecurityHit } from './api/types'

/** 把输入框里的一串代码拆开（逗号、顿号、空白都算分隔），与原文本框的拆法一致。 */
export function splitCodes(text: string): string[] {
  return text.split(/[,，、\s]+/).map((x) => x.trim()).filter(Boolean)
}

/** 往标的池里加代码：去重、保持原顺序，新加的排在后面。 */
export function addToPool(pool: readonly string[], codes: readonly string[]): string[] {
  const out = [...pool]
  for (const code of codes) if (code && !out.includes(code)) out.push(code)
  return out
}

export function removeFromPool(pool: readonly string[], code: string): string[] {
  return pool.filter((x) => x !== code)
}

/** 名称查询结果里取这只代码的名称（只认场内的股票、基金；查不到返回空串，界面写“名称未知”，不在前端编名字）。 */
export function pickSecurityName(items: readonly SecurityHit[] | undefined, code: string): string {
  const hit = (items ?? []).find((x) => x.code === code && (x.kind === 'fund' || x.kind === 'stock'))
  return hit?.name?.trim() ?? ''
}

/** 图表图例与持仓表里的标的名：有名称写“名称 代码”，没有只写代码；cash 写“现金”。 */
export function poolLabel(code: string, names: Readonly<Record<string, string>>): string {
  if (code === 'cash') return '现金'
  const name = names[code]
  return name ? `${name} ${code}` : code
}
