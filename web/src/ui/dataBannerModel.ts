// v5 DataBanner（方案 4.6、原则 15“一处异常，一处修复”）的纯函数：横幅显示什么、“修复全部”按什么顺序修。
// 数据与顶栏状态胶囊同源（GET /api/data/health 的问题列表）。本文件需能被 node --test 直接导入。单测见 dataBannerModel.test.mjs。
import type { DataHealth, DataHealthDomain } from '../api/types'
import { groupDomains } from '../dataHealthModel.ts'

export type BannerWhen = 'any' | 'critical'

/** 需要处理的问题（排序同数据健康页：核心指标在前）；when='critical' 时只在仓位建议依赖的数据有问题时出现。 */
export function bannerProblems(health: DataHealth | null | undefined, when: BannerWhen = 'any'): DataHealthDomain[] {
  if (!health) return []
  if (when === 'critical' && !health.critical) return []
  return groupDomains(health.domains).problems
}

/** 横幅文字：“3 项数据待修复：全市场日线、北向资金、行业分类 等”（最多列 3 项名字）。 */
export function bannerText(problems: DataHealthDomain[], maxNames = 3): string {
  if (problems.length === 0) return ''
  const names = problems.slice(0, maxNames).map((d) => d.label).join('、')
  return `${problems.length} 项数据待修复：${names}${problems.length > maxNames ? ' 等' : ''}`
}

/** “修复全部”要修的数据域：有修复动作的问题，按显示顺序；同一个动作只发一次（几个数据域常共用一次补数）。 */
export function fixQueue(problems: DataHealthDomain[]): DataHealthDomain[] {
  const seen = new Set<string>()
  const out: DataHealthDomain[] = []
  for (const d of problems) {
    if (!d.fix || d.syncing) continue
    const key = d.fix.action || d.domain
    if (seen.has(key)) continue
    seen.add(key)
    out.push(d)
  }
  return out
}

export type FixResult = { domain: string; label: string; ok: boolean; text: string }

/**
 * 按顺序一个一个调用修复接口（等上一个返回再发下一个），以遵守东财等数据源的进程级限速与冷却；
 * 某一项失败不影响后面的项。onStep 在每一项结束后回调（已完成数，结果）。
 */
export async function runFixQueue(
  queue: DataHealthDomain[],
  fix: (domain: DataHealthDomain) => Promise<string>,
  onStep?: (done: number, result: FixResult) => void,
): Promise<FixResult[]> {
  const results: FixResult[] = []
  for (const d of queue) {
    let result: FixResult
    try {
      result = { domain: d.domain, label: d.label, ok: true, text: await fix(d) }
    } catch (error) {
      result = { domain: d.domain, label: d.label, ok: false, text: error instanceof Error ? error.message : String(error) }
    }
    results.push(result)
    onStep?.(results.length, result)
  }
  return results
}

/** 修完后的一句总结：“已开始修复 3 项”或“已开始修复 2 项，1 项没有启动：北向资金”。 */
export function fixSummary(results: FixResult[]): string {
  const ok = results.filter((r) => r.ok).length
  const failed = results.filter((r) => !r.ok)
  if (results.length === 0) return '没有可以自动修复的项，请看详情'
  if (failed.length === 0) return `已开始修复 ${ok} 项，完成后横幅自动消失`
  return `已开始修复 ${ok} 项，${failed.length} 项没有启动：${failed.map((r) => r.label).join('、')}`
}
