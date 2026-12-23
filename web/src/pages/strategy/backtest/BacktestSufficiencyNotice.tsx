import type { Sufficiency } from '../../../api'
import type { StateAction } from '../../../ui/StateViews'
import { InsufficientState } from '../../../ui/StateViews'
import { isInsufficient } from '../../../ui/stateViewsModel'

/**
 * 回测结果上方的“数据不足”提示（方案 11.4）：后端返回 sufficient:false 时显示，结果照常在下方，
 * 但明确告诉用户这些收益、回撤不能当结论。默认引导去数据同步，可按页面覆盖怎么补与一键操作。
 */
export function BacktestSufficiencyNotice({ value, remedy, eta, action }: {
  value: Sufficiency | null | undefined
  remedy?: string
  eta?: string
  action?: StateAction
}) {
  if (!isInsufficient(value)) return null
  return <InsufficientState compact
    title="数据不全，下面的统计不能当结论"
    missing={value?.reason}
    impact="收益、回撤会显示成 0 或明显失真，不能据此判断策略好坏"
    remedy={remedy ?? '在「数据同步」补齐相关标的的历史日线（或把回测起点往前调），再重新运行'}
    eta={eta}
    action={action ?? { label: '去数据同步', href: '#/data' }} />
}
