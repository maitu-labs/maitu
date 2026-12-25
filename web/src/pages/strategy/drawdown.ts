import type { CustomRule, CustomRuleOp } from '../../api/types'

// 引擎比较带符号的跌幅，编辑器、版本差异和备注都展示正数幅度。
const directions: Record<CustomRuleOp, string> = {
  lte: '≥', gte: '≤', lt: '>', gt: '<', cross_up: '下穿', cross_down: '上穿',
}

export const drawdownOps = (Object.keys(directions) as CustomRuleOp[]).map(id => ({ id, label: `回撤 ${directions[id]}` }))

export function describeDrawdown(rule: CustomRule) {
  return `距${rule.param1 || 60}日高点回撤 ${directions[rule.op]} ${Math.abs(rule.value ?? 0)}%`
}
