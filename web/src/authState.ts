// 外壳的登录状态。独立成纯函数，便于 node --test（authState.test.mjs）。

/** checking 还不知道；setup 还没设过口令；in 已登录；out 要登录。 */
export type Auth = 'checking' | 'setup' | 'in' | 'out'

/**
 * 某个接口回了 401 之后该显示什么。
 * - 还没问清楚登录状态（known=false）：先等结果，不抢着切到登录页。以前登录过的浏览器会先按已登录渲染，这时的 401 也可能是口令被重设了；
 * - 正在设口令：留在原地。没设过口令时所有接口都回 401，切到登录页就没有地方设口令了；
 * - 其余：会话过期，回登录页。
 */
export function authAfterUnauthorized(current: Auth, known: boolean): Auth {
  if (!known) return 'checking'
  return current === 'setup' ? 'setup' : 'out'
}
