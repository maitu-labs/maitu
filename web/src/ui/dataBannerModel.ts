// v5 DataBanner（方案 4.6、原则 15“一处异常，一处修复”）的纯函数：横幅显示什么、“修复全部”按什么顺序修。
// 数据与顶栏状态胶囊同源（GET /api/data/health 的问题列表）。本文件需能被 node --test 直接导入。单测见 dataBannerModel.test.mjs。
import type { DataHealth, DataHealthDomain } from '../api/types'
import { groupDomains } from '../dataHealthModel.ts'

export type BannerWhen = 'any' | 'critical'

/** 需要处理的问题（排序同数据健康页：核心指标在前）；when='critical' 时只在仓位建议依赖的数据有问题时出现；首次初始化期间为空。 */
export function bannerProblems(health: DataHealth | null | undefined, when: BannerWhen = 'any'): DataHealthDomain[] {
  if (!health) return []
  // 首次初始化期间由初始化进度横幅交代进度，不再同时提示“N 项待修复 · 修复全部”（复评 P2-7）；
  // 顶栏状态胶囊仍然显示异常数。初始化结束后（initializing=false）这里照常列出还没好的项。
  if (health.initializing) return []
  if (when === 'critical' && !health.critical) return []
  return groupDomains(health.domains).problems
}

/** 横幅文字：“3 项数据待修复：全市场日线、北向资金、行业分类 等”（最多列 3 项名字）。 */
export function bannerText(problems: DataHealthDomain[], maxNames = 3): string {
  if (problems.length === 0) return ''
  const names = problems.slice(0, maxNames).map((d) => d.label).join('、')
  return `${problems.length} 项数据待修复：${names}${problems.length > maxNames ? ' 等' : ''}`
}

/** 只能单独点的修复：会删数据的（清理指数日线非交易日行），不跟着“修复全部”一起执行，用户先看清要删什么再点。 */
export const MANUAL_ONLY_FIXES = new Set(['repair.index-offdays'])

/** “修复全部”要修的数据域：有修复动作的问题，按显示顺序；同一个动作只发一次（几个数据域常共用一次补数）；会删数据的修复不在里面。 */
export function fixQueue(problems: DataHealthDomain[]): DataHealthDomain[] {
  const seen = new Set<string>()
  const out: DataHealthDomain[] = []
  for (const d of problems) {
    if (!d.fix || d.syncing || MANUAL_ONLY_FIXES.has(d.fix.action)) continue
    const key = d.fix.action || d.domain
    if (seen.has(key)) continue
    seen.add(key)
    out.push(d)
  }
  return out
}

/**
 * 一项修复的结果。没有启动时 text 是后端给的白话原因（例如“后台正在运行其他同步任务，等它结束后再点一次‘补齐指数’”），
 * status 是 HTTP 状态码（网络失败时没有），用来决定横幅上给哪个下一步按钮（fixNext）。
 */
export type FixResult = { domain: string; label: string; ok: boolean; text: string; status?: number }

/** 修复函数抛出的错误可以带上 HTTP 状态码（ApiError 的 status），runFixQueue 原样记进结果。 */
export type FixError = Error & { status?: number }

/**
 * 没有启动的那一项，下一步做什么（复评 P2-5：不能只写“没有启动”）：
 * - retry：后台正被别的同步任务占用（409）、请求太频繁（429）、网络没通，或服务正在重启（503 且原因写“正在关闭”），等一会儿再点“重试”；
 * - setting：能在设置页直接打开的功能没开（目前只有加密行情模块），去设置页对应那一行（key 为设置项键）；
 * - plugins：插件提供的数据，去插件页启用或填 Key；
 * - details：其余情况（启动参数关掉的功能、没配置数据源、运行模式不支持等，设置页里改不了），看数据健康页的详情。
 * 原因文字一律用后端给的 text，这里只按状态码和数据域决定按钮。
 */
export type FixNext = { kind: 'retry' } | { kind: 'setting'; key: string } | { kind: 'plugins' } | { kind: 'details' }

/** 数据域 → 它的开关在设置页的哪一行（只列能从横幅直接去开的几项）。 */
const SETTING_OF_DOMAIN: Record<string, string> = {
  'crypto.klines': 'module.crypto',
}

export function fixNext(result: FixResult): FixNext | null {
  if (result.ok) return null
  if (result.domain.startsWith('plugin:')) return { kind: 'plugins' }
  if (result.status === 409 || result.status == null || result.status === 0 || result.status === 429) return { kind: 'retry' }
  if (result.status === 503) {
    if (/正在关闭|正在重启/.test(result.text)) return { kind: 'retry' }
    const key = SETTING_OF_DOMAIN[result.domain]
    if (key) return { kind: 'setting', key }
  }
  return { kind: 'details' }
}

/** 没有启动的项（横幅里逐项写“名称：原因”加一个下一步按钮）。 */
export function failedFixes(results: FixResult[] | null | undefined): { result: FixResult; next: FixNext }[] {
  return (results ?? []).filter((r) => !r.ok).map((result) => ({ result, next: fixNext(result) ?? { kind: 'details' } }))
}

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
      const status = (error as FixError | null)?.status
      result = { domain: d.domain, label: d.label, ok: false, text: error instanceof Error ? error.message : String(error), ...(typeof status === 'number' ? { status } : {}) }
    }
    results.push(result)
    onStep?.(results.length, result)
  }
  return results
}

/**
 * 修完后的一句总结：“已开始修复 3 项”或“已开始修复 2 项，1 项没有启动（原因和下一步见下）”。
 * 没有启动的项不在这句里列名字：横幅下面逐项写“名称：原因”和下一步按钮（failedFixes）。
 */
export function fixSummary(results: FixResult[]): string {
  const ok = results.filter((r) => r.ok).length
  const failed = results.filter((r) => !r.ok)
  if (results.length === 0) return '没有可以自动修复的项，请看详情'
  if (failed.length === 0) return `已开始修复 ${ok} 项，完成后横幅自动消失`
  return `已开始修复 ${ok} 项，${failed.length} 项没有启动`
}
