import type { JobStatus } from './api'
import { percentOf } from './initModel.ts'
import { plainError } from './ui/stateViewsModel.ts'

export const JOB_TEXT: Record<string, string> = {
  'sync-core': '极速同步今日核心指标', 'sync-fast': '同步今日数据',
  'daily-maintenance': '证券名称与基金净值维护', sync: '增量同步核心与全市场', backfill: '全量历史回填',
  breadth: '更新市场广度', 'breadth-backfill': '回填全市场日线与广度', funds: '场外基金净值同步',
  crosscheck: '多源交叉核对', gapfill: '补齐个股日线缺口', names: '更新股票与基金名称',
  'ext-backfill': '回填 K 线与估值指标', 'ohlc-backfill': '补齐日线开高低与成交量', 'ohlc-fill': '按日期补开高低（参考源）', valuation: '补齐个股估值', 'valuation-history': '订正历史估值', fundamentals: '同步财报与现金分红',
  'cn-index-warmup': '补齐境内宽基与估值雷达', 'global-index-warmup': '补齐海外与宏观指数', derived: '重算市场广度与温度', 'follow-recheck': '启动时补评策略',
  'init-core': '初始化：核心指标', 'init-names': '初始化：证券清单与名称', 'init-watchlist': '初始化：自选与持仓', 'init-indices': '初始化：指数日线',
  'init-stocks': '初始化：全市场日线', 'init-history': '初始化：更早的历史日线', 'init-valuation': '初始化：个股估值', 'init-fundamentals': '初始化：财报与分红', 'init-derived': '初始化：广度与因子快照',
}

export function jobPhaseLabel(job: JobStatus) {
  switch (job.phase) {
    case 'core': return job.current === 'score' ? '重算市场温度' : '同步核心指标'
    case 'watchlist': return '同步自选与持仓'
    case 'indices': return '同步指数日线'
    case 'stocks': return '后台个股同步'
    case 'valuation': return '计算个股估值'
    case 'fundamentals': return '同步财报与分红'
    case 'derived': return job.current === 'score' ? '重算市场温度' : '计算本地派生指标'
    default: return JOB_TEXT[job.kind] ?? job.kind
  }
}

/**
 * 顶栏显示的进度。首次初始化的全市场日线用整体百分比（与首页清单、选股页同一个数）；
 * 个股估值分片执行、每片重新计数，数字会倒退，不显示。其余任务写“已做 / 总数”。
 */
export function jobProgress(job: Pick<JobStatus, 'kind' | 'done' | 'total'>): string {
  if (job.total <= 0 || job.kind === 'init-valuation') return ''
  if (job.kind === 'init-stocks' || job.kind === 'init-history') return `${percentOf(job.done, job.total)}%`
  return `${job.done}/${job.total}`
}

export function jobETA(job: JobStatus) {
  const seconds = job.etaSec ?? 0
  if (seconds <= 0 || job.cancelRequested || job.state !== 'running') return ''
  if (seconds >= 3600) return `约 ${Math.floor(seconds / 3600)} 小时 ${Math.floor((seconds % 3600) / 60)} 分`
  if (seconds >= 60) return `约 ${Math.floor(seconds / 60)} 分 ${seconds % 60} 秒`
  return `约 ${seconds} 秒`
}

/** 任务日志的一行：白话摘要；能识别的原始错误串（英文）放进 raw，界面上折叠显示。 */
export type JobLogLine = { text: string; raw?: string }

// 任务日志里常见的原始错误（Go 网络错误、HTTP 状态）：stateViewsModel.plainError 的映射之外再补几种，
// 识别到就整行换成“前缀 + 白话”，原文留给折叠的“原始日志”。
const LOG_ERRORS: { test: RegExp; text: string }[] = [
  { test: /no such host|server misbehaving|lookup [^ ]+ on /i, text: '找不到数据源服务器（域名解析失败），请检查网络或代理设置' },
  { test: /connection reset|broken pipe|unexpected EOF|\bEOF\b/i, text: '数据源连接被中途断开，稍后会自动重试' },
  { test: /\btls\b|x509|certificate/i, text: '和数据源的加密连接没建立起来（证书或代理问题），请检查网络或代理设置' },
  { test: /context canceled/i, text: '任务被取消或服务正在重启，这一步没有完成' },
]

// 行内的“英文错误尾巴”：冒号或 ✗ 之后、第一个出现英文错误关键字的位置。
const RAW_TAIL = /(context deadline exceeded|deadline exceeded|context canceled|connection refused|connection reset|no such host|unexpected EOF|\bEOF\b|i\/o timeout|\btimeout\b|timed? ?out|dial tcp|Get "|Post "|x509|tls:|status [45]\d{2}|HTTP [45]\d{2}|too many requests|forbidden|unauthorized)/i

/**
 * 把任务日志的一行换成白话（方案 2.7：数据健康页不显示 context deadline exceeded 原文）。
 * 识别不到英文错误的行（已经是中文业务文案）原样返回；识别到时保留行首的时间、✗ 与对象（例如“✗ 600519：”），
 * 后面换成白话，原文放进 raw。
 */
export function jobLogLine(line: string): JobLogLine {
  const text = String(line ?? '')
  const at = text.search(RAW_TAIL)
  if (at < 0) return { text }
  const tail = text.slice(at)
  const hit = LOG_ERRORS.find((item) => item.test.test(tail))
  let plain = hit?.text
  if (!plain) {
    const p = plainError(tail)
    plain = p.detail ? p.message : '数据源返回了错误，稍后会自动重试'
  }
  // 前缀：保留到英文尾巴之前最后一个“：”或“✗”为止（时间、✗ 与中文对象），中间的英文片段（Get "…"、read tcp …）一并折叠。
  const cut = Math.max(text.lastIndexOf('：', at), text.lastIndexOf('✗', at))
  const prefix = cut >= 0 ? text.slice(0, cut + 1) : (/^\s*\d{1,2}:\d{2}(?::\d{2})?\s*/.exec(text)?.[0] ?? '').trim()
  const sep = !prefix || prefix.endsWith('：') ? '' : ' '
  return { text: `${prefix}${sep}${plain}`, raw: text }
}

/** 整段任务日志转白话；raw 只在至少一行被改写时非空（界面上折叠成“原始日志”）。 */
export function jobLogView(lines: readonly string[] | null | undefined): { lines: string[]; raw: string } {
  const out: string[] = []
  let changed = false
  for (const line of lines ?? []) {
    const v = jobLogLine(line)
    if (v.raw !== undefined) changed = true
    out.push(v.text)
  }
  return { lines: out, raw: changed ? (lines ?? []).join('\n') : '' }
}
