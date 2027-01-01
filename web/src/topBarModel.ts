// V7 顶栏的纯逻辑（可被 node --test 直接导入）：市场状态时钟、键盘精灵按键过滤（数据状态点见 dataHealthModel.ts）。

/** 服务端时间换算出的北京时间 HH:MM:SS（与本机时区无关）。 */
export function beijingClock(epochMs: number): string {
  if (!Number.isFinite(epochMs)) return '--:--:--'
  return new Date(epochMs + 8 * 3600_000).toISOString().slice(11, 19)
}

/** 下一次重新拉取市场状态的等待时长：到状态切换点（多等 1 秒），最短 1 秒、最长 5 分钟。 */
export function marketStatusRefreshDelay(nextChange: string, serverNow: string): number {
  const next = Date.parse(nextChange)
  const now = Date.parse(serverNow)
  const fallback = 5 * 60_000
  if (!Number.isFinite(next) || !Number.isFinite(now)) return fallback
  return Math.min(fallback, Math.max(1_000, next - now + 1_000))
}

/** 带收发时刻的取数结果：时钟对时只用这次请求自己的时刻（H4 P1-1）。 */
export type Timed<T> = { data: T; sentAt: number; receivedAt: number }

/** 包一层取数函数，记下请求发出与收到的本地时刻。 */
export function timed<T>(fetcher: () => Promise<T>, now: () => number = Date.now): () => Promise<Timed<T>> {
  return async () => {
    const sentAt = now()
    const data = await fetcher()
    return { data, sentAt, receivedAt: now() }
  }
}

/**
 * 服务端时钟与本地时钟之差：服务端时间减去这次请求收发的中点。
 * 不能用共享缓存的 updatedAt：多个调用方同时强制重取时，先回来的那次被后发的顶掉、不更新 updatedAt，
 * 拿旧的 updatedAt 去减，顶栏时钟就快一个重取间隔（最多约 5 分钟）。服务端时间读不出时返回 null。
 */
export function serverClockOffset(serverNow: string, sentAt: number, receivedAt: number): number | null {
  const server = Date.parse(serverNow)
  if (!Number.isFinite(server) || !Number.isFinite(sentAt) || !Number.isFinite(receivedAt)) return null
  return server - (sentAt + receivedAt) / 2
}

export type SpriteKeyEvent = {
  key: string
  ctrlKey?: boolean
  metaKey?: boolean
  altKey?: boolean
  isComposing?: boolean
  defaultPrevented?: boolean
  /** 焦点在输入框、文本域、下拉框或可编辑区域里。 */
  editable?: boolean
  /** 页面上有打开的对话框（命令面板、确认框、抽屉等）。 */
  dialogOpen?: boolean
  /** 当前页面声明了自己的字母快捷键（data-letter-hotkeys），字母键让给页面，数字仍打开键盘精灵。 */
  pageOwnsLetters?: boolean
}

/**
 * 键盘精灵：在页面任意位置（不在输入框里）直接敲代码或拼音首字母，打开全局搜索并带上这个字符。
 * 返回要写进搜索框的字符；不该触发时返回 null。
 */
export function spriteKey(event: SpriteKeyEvent): string | null {
  if (event.ctrlKey || event.metaKey || event.altKey || event.isComposing || event.defaultPrevented) return null
  if (event.editable || event.dialogOpen) return null
  if (event.key.length !== 1) return null
  if (/^[0-9]$/.test(event.key)) return event.key
  if (/^[a-zA-Z]$/.test(event.key) && !event.pageOwnsLetters) return event.key.toLowerCase()
  return null
}

// ---------- v5 W2：顶栏右侧（方案 5.2） ----------

/** 状态胶囊上的北京时间 HH:MM（浮层里再给到秒）。 */
export function beijingHM(epochMs: number): string {
  return beijingClock(epochMs).slice(0, 5)
}

/** 系统菜单顶部的上手进度：还没读到、清单没准备好或全部完成时不显示（返回 null）。 */
export function systemMenuProgress(
  state: { ready?: boolean } | undefined,
  progress: { done: number; total: number; complete: boolean },
): { done: number; total: number; percent: number } | null {
  if (!state || state.ready === false || progress.complete || progress.total <= 0) return null
  const done = Math.max(0, Math.min(progress.total, progress.done))
  return { done, total: progress.total, percent: Math.round((done / progress.total) * 100) }
}

export type StatusCapsuleInput = {
  /** 市场状态文字（交易中 / 午间休市 / 已收盘 / 休市）；还没读到时为空。 */
  marketLabel?: string
  /** 行情是否在实时更新。 */
  live?: boolean
  /** 北京时间 HH:MM。 */
  clock: string
  /** 数据健康：需要处理的数据域个数（与数据健康页、系统菜单同一口径 groupDomains().problems）。 */
  problems: number
  minor?: boolean
  /** 有仓位建议依赖的数据缺失（红）。 */
  critical?: boolean
  /** 数据健康读取失败。 */
  healthFailed?: boolean
  /** 首次初始化中。 */
  initializing?: boolean
  /** 正在运行的后台任务（阶段文字与进度 a/b）。 */
  job?: { phase: string; progress: string } | null
}

export type StatusCapsuleView = {
  /** 胶囊正文：“休市”，还没读到市场状态时为空。 */
  text: string
  /** 正文后面的时刻：“10:39”；手机宽度不显示（shell.css）。 */
  clock: string
  /** 异常小标签：“4 异常”；没有异常时为空。 */
  warn: string
  warnTone: 'warn' | 'bad' | ''
  /** 读屏与悬停用的完整描述。 */
  label: string
}

/**
 * v5 W2：状态胶囊（市场时钟 + 数据异常数 + 后台任务进度点，合并原来的市场状态、“● 数据”与任务胶囊）。
 * 数字全部来自接口：市场状态 /api/market/status，异常数 /api/data/health，任务 /api/jobs。
 */
export function statusCapsuleView(input: StatusCapsuleInput): StatusCapsuleView {
  const warn = input.problems > 0 ? `${input.problems} 异常` : input.healthFailed ? '状态未知' : ''
  const warnTone: StatusCapsuleView['warnTone'] = input.problems > 0 ? (input.critical ? 'bad' : 'warn') : input.healthFailed ? 'warn' : ''
  const parts = [input.marketLabel ? `A 股${input.marketLabel}，北京时间 ${input.clock}` : `北京时间 ${input.clock}`]
  if (input.problems > 0) parts.push(`${input.problems} 项数据需要处理${input.critical ? '（仓位建议依赖的数据缺失）' : ''}`)
  else if (input.healthFailed) parts.push('暂时读不到数据状态')
  else if (input.initializing) parts.push('数据首次初始化中')
  else parts.push(input.minor ? '核心数据正常' : '数据正常')
  if (input.job) parts.push(`后台任务：${input.job.phase}${input.job.progress ? ` ${input.job.progress}` : ''}`)
  return { text: input.marketLabel ? `A 股${input.marketLabel}` : '', clock: input.clock, warn, warnTone, label: `${parts.join('；')}。点开看详情与修复` }
}

export type MessageTab = 'news' | 'alerts'

/** 消息中心角标：资讯未读加告警未读，只显示一个数字；超过 99 写 99+，都为 0 时不显示（返回空串）。 */
export function messageBadge(newsUnread: number, alertUnread: number): string {
  const total = Math.max(0, newsUnread || 0) + Math.max(0, alertUnread || 0)
  if (total <= 0) return ''
  return total > 99 ? '99+' : String(total)
}

/** 打开消息中心时先看哪个标签：只有告警有新消息（且没有收起的紧急资讯）时先看告警，其余先看资讯。 */
export function messageCenterTab(newsUnread: number, alertUnread: number, urgentFolded = 0): MessageTab {
  return alertUnread > 0 && newsUnread <= 0 && urgentFolded <= 0 ? 'alerts' : 'news'
}

/** v5 W2（方案 5.2）：顶栏下方的资讯条展开多久后收进消息中心（悬停、聚焦或标签页在后台时暂停计时）。 */
export const NOTIFY_BAR_MS = 3_000
