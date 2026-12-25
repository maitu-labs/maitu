// 数据健康单项修复的确认框文案（v8 G7 P2-9）。纯函数，测试见 dataFixConfirm.test.mjs。
// 只有走后台任务的修复才在本页下方的任务面板里看得到进度；其余的写清楚完成后哪里会变。动作码见 internal/web/data_health.go 的 runHealthFix。

/** 在后台任务面板里有进度的动作。 */
const IN_JOB_PANEL = new Set([
  'sync.core', 'sync.stocks', 'sync.breadth', 'sync.names', 'sync.ohlc', 'sync.valuation', 'sync.fundamentals',
  'sync.cn-indices', 'sync.global-indices', 'crosscheck', 'gapfill',
])

const OWN_TEXT: Record<string, string> = {
  'sync.us-earnings': '在后台重新取一次，取到后这一行自动恢复正常；还取不到时，约半小时内会再试几次。期间可以离开本页面。',
  'repair.multipliers': '后台限速向通达信核对，只修复收盘价一致且能确认漏记的除权乘数。成交量和成交额保持不变。修复后会刷新派生数据，不触发模拟跟单。进度见下方任务面板。',
  'repair.index-offdays': '立即执行：删掉指数日线里落在非交易日的行，删掉的内容记在操作记录里。',
}

export function fixConfirmText(fix: { action: string; estimate?: string }): string {
  const body = OWN_TEXT[fix.action]
    ?? (IN_JOB_PANEL.has(fix.action) ? '在后台进行，进度见本页下方的任务面板；期间可以离开本页面。' : '在后台进行，完成后这一行自动更新；期间可以离开本页面。')
  return `${fix.estimate ? `预计${fix.estimate}。` : ''}${body}确定开始？`
}
