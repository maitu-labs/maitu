// v7 N2：告警触发提示上按钮的文字。去处统一用 W3 的 alertTargetHref（alertTargetModel.ts）：A 股、场内 ETF 进看盘页，
// 加密交易对进加密行情页；代码不合法时没有去处（Fable 评审 #151 第 2 条：只留一个函数）。可被 node --test 直接导入。

/** 触发提示上按钮的文字：A 股、ETF 是“去看盘”，加密是“去现货”，美股是“去美股页”（v8-G4）。 */
export function alertJumpLabel(kind: string): string {
  if (kind === 'us') return '去美股页'
  return kind === 'crypto' ? '去现货' : '去看盘'
}
