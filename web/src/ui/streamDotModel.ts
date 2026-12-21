// v7 N3：顶栏铃铛上的推送连接状态点（主人 12-21：“加个状态信号点显示和服务器连接状态”）。可被 node --test 直接导入。
// 资讯、告警与行情走同一条 SSE 连接（GET /api/stream?mux=1，见 hooks/streamHub.ts），所以只有一个状态；
// 悬停里分行写最近一次收到资讯、行情的时间，以及断开多久。

export type StreamDotTone = 'ok' | 'warn' | 'bad' | 'idle'
export type StreamDotStats = { status: string; since: number; downSince?: number; lastAt: Record<string, number>; failures: number }

const STATUS_LABEL: Record<string, string> = {
  connected: '已连接', connecting: '连接中', reconnecting: '重连中', offline: '已断开', idle: '未连接',
}

/** 行情类推送的主题类别（看盘快照、首页指数、我的、分时、逐笔、K 线、加密、美股）。 */
export const MARKET_FAMILIES = ['quote', 'home', 'myday', 'minute', 'tick', 'bar', 'crypto', 'us']

function bjTime(ms: number): string {
  return new Date(ms + 8 * 3600_000).toISOString().slice(11, 19)
}

/** “N 秒前 / N 分钟前 / N 小时前”。 */
export function agoText(ms: number, now: number): string {
  const s = Math.max(0, Math.round((now - ms) / 1000))
  if (s < 60) return `${s} 秒前`
  const m = Math.floor(s / 60)
  if (m < 60) return `${m} 分钟前`
  return `${Math.floor(m / 60)} 小时 ${m % 60} 分钟前`
}

/** “N 秒 / N 分 N 秒 / N 小时 N 分”（断开时长）。 */
export function spanText(ms: number): string {
  const s = Math.max(0, Math.round(ms / 1000))
  if (s < 60) return `${s} 秒`
  const m = Math.floor(s / 60)
  if (m < 60) return `${m} 分 ${s % 60} 秒`
  return `${Math.floor(m / 60)} 小时 ${m % 60} 分`
}

/**
 * 状态点：已连接绿、连接中或重连中黄、断开红、未连接（还没有任何订阅）灰。
 * lines 是悬停说明：方式、最近一次收到资讯与行情推送的时间、断开多久。
 */
/**
 * 网络半断（代理挂住、休眠唤醒后）时浏览器可以很久不报错，总线一直以为“已连接”（Fable 评审 #158 建议 2）。
 * 交易时段（连续竞价）订了行情、却超过 STALL_MS 没收到任何行情事件，就当作“已连接，但行情停了”：点变黄。
 * 没收到过行情时从连上那一刻算起。
 */
export const STALL_MS = 30_000
export type StreamDotContext = { trading: boolean; marketTopics: boolean }

/** 当前订阅里有没有行情类主题（topic 冒号前那段属于 MARKET_FAMILIES）。 */
export function hasMarketTopic(topics: readonly string[]): boolean {
  return topics.some(t => MARKET_FAMILIES.includes(t.split(':')[0]))
}

export function marketStalledMs(stats: StreamDotStats, now: number, ctx: StreamDotContext | undefined): number {
  if (!ctx?.trading || !ctx.marketTopics || stats.status !== 'connected') return 0
  const last = Math.max(stats.since, ...MARKET_FAMILIES.map(f => stats.lastAt[f] ?? 0))
  const gap = now - last
  return gap > STALL_MS ? gap : 0
}

export function streamDotView(stats: StreamDotStats, now: number, ctx?: StreamDotContext): { tone: StreamDotTone; label: string; lines: string[] } {
  const stalled = marketStalledMs(stats, now, ctx)
  const tone: StreamDotTone = stats.status === 'connected' ? (stalled ? 'warn' : 'ok') : stats.status === 'offline' ? 'bad' : stats.status === 'idle' ? 'idle' : 'warn'
  const label = stalled ? '已连接，但行情没有更新' : STATUS_LABEL[stats.status] ?? stats.status
  const lines = [`推送连接：${label}（SSE 服务器推送，资讯、告警和行情共用这一条连接）`]
  const last = (family: string, what: string) => {
    const at = stats.lastAt[family]
    return at ? `最近一次收到${what}：${bjTime(at)}（${agoText(at, now)}）` : `还没有收到${what}`
  }
  const market = Math.max(0, ...MARKET_FAMILIES.map(f => stats.lastAt[f] ?? 0))
  lines.push(last('news', '资讯推送'), market ? `最近一次收到行情推送：${bjTime(market)}（${agoText(market, now)}）` : '这一页还没有收到行情推送')
  if (stats.status === 'reconnecting' || stats.status === 'connecting') {
    lines.push(stats.failures > 0 ? `已断开 ${spanText(now - (stats.downSince || stats.since))}，正在自动重连（第 ${stats.failures} 次失败后）` : `正在连接，已等 ${spanText(now - stats.since)}`)
  } else if (stats.status === 'offline') {
    lines.push(`已断开 ${spanText(now - (stats.downSince || stats.since))}：新资讯暂停弹出，铃铛数字每 2 分钟刷新一次，行情改为每 12 秒取一次；连上后自动恢复`)
  } else if (stalled) {
    lines.push(`行情 ${Math.round(stalled / 1000)} 秒未更新：连接可能半断（代理、休眠唤醒后常见），浏览器还没报错；刷新页面会重新连接`)
  } else if (stats.status === 'connected') {
    lines.push(`已连上 ${spanText(now - stats.since)}`)
  }
  return { tone, label, lines }
}
