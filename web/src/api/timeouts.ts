// P9-B4：前端请求默认超时。普通请求 30s；回测、实验室、同步、因子研究、选股冷启动、AI、存储治理等
// 长耗时接口放宽到 180s，避免误杀（后端仍有各自的超时与取消）。

export const DEFAULT_TIMEOUT_MS: number = 30_000
export const LONG_TIMEOUT_MS: number = 180_000

/**
 * 小内存部署上要排队的多因子计算：后端排队和计算分开计时（internal/web/multifactor.go 的 multiFactorQueueLimit、multiFactorRunLimit），
 * 前端从点击算起，要大于两者之和。改一处就要改另一处，后端 TestQueuedTimeoutsMatchFrontend 会核对。
 */
export const COMPUTE_QUEUE_LIMIT_MS: number = 300_000
export const COMPUTE_RUN_LIMIT_MS: number = 170_000
export const QUEUED_TIMEOUT_MS: number = COMPUTE_QUEUE_LIMIT_MS + COMPUTE_RUN_LIMIT_MS + 30_000
export const QUEUED_REQUEST_PATHS: string[] = ['/api/multifactor/backtest', '/api/strategies/compare']

export const LONG_REQUEST_PREFIXES: string[] = [
  '/api/backtest', // 含 temperature-lab / custom / scan / rotation / combo / robust / ablation
  '/api/multifactor/', // P9-C4 多因子截面回测（逐期截面在 DuckDB 中聚合）
  '/api/screener', // 选股冷启动预热与 factor-research
  '/api/jobs/', // 同步 / 回填任务
  '/api/crypto/sync',
  '/api/crypto/backfill',
  '/api/pm/sync',
  '/api/pm/eval',
  '/api/ai/',
  '/api/storage',
  '/api/workspace/',
  '/api/plugins/install',
  '/api/model/health',
  '/api/industry/attribution',
  '/api/quality',
  '/api/radar',
  '/api/notify/daily-test',
  // 可能按需在线拉取上游或做重计算的接口（对照 internal/web/routes.go 逐条核对）
  '/api/erp/history',
  '/api/indices/history',
  '/api/markets/history',
  '/api/market/', // breadth-detail / style-compass 冷启动扫描
  '/api/data/freshness/', // 一键补齐同步
  '/api/calendar/import',
  '/api/macro/', // P10-A3 宏观利率快照（社融四跳 + PMI + 中债 + LPR，首次可能较慢）
  '/api/events/sync', // P10-A2 事件日历联网同步（东财串行限速，十余次请求）
  '/api/securities/', // series / intraday 首次在线拉取
  '/api/tdx/',
  '/api/portfolios/', // 组合分析、优化与进阶归因
  '/api/sim/accounts/', // 按策略建仓、再平衡、归因
  '/api/crypto/klines',
  '/api/crypto/perp/',
  '/api/pm/arb',
  '/api/pm/whales',
  '/api/plugins/', // 插件连通性测试、插件源刷新
  '/api/notify/channels/', // 推送渠道测试（可能经代理）
]

/** 按路径（忽略查询串）决定超时。 */
export function requestTimeoutMs(path: string): number {
  const pathname = String(path).split('?')[0]
  if (QUEUED_REQUEST_PATHS.includes(pathname)) return QUEUED_TIMEOUT_MS
  return LONG_REQUEST_PREFIXES.some(prefix => pathname.startsWith(prefix)) ? LONG_TIMEOUT_MS : DEFAULT_TIMEOUT_MS
}

/**
 * 组合调用方的取消信号与超时：返回 { signal, timedOut(), dispose() }。
 * 调用方取消时原样传播（AbortError），超时时 timedOut() 为 true，供上层转成明确的超时错误。
 */
export type TimerEnv = { setTimeout(fn: () => void, ms: number): unknown; clearTimeout(id: unknown): void }

export function withTimeout(callerSignal: AbortSignal | undefined, ms: number, env: TimerEnv = globalThis): { signal: AbortSignal; timedOut: () => boolean; dispose: () => void } {
  const controller = new AbortController()
  let timedOut = false
  const onAbort = () => controller.abort(callerSignal?.reason)
  if (callerSignal) {
    if (callerSignal.aborted) controller.abort(callerSignal.reason)
    else callerSignal.addEventListener('abort', onAbort, { once: true })
  }
  const timer = env.setTimeout(() => { timedOut = true; controller.abort() }, ms)
  return {
    signal: controller.signal,
    timedOut: () => timedOut,
    dispose() {
      env.clearTimeout(timer)
      callerSignal?.removeEventListener?.('abort', onAbort)
    },
  }
}
