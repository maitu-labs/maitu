// 登录被限制时的倒计时文案。纯函数，可被 node --test 直接导入。

/** 新设口令的最少字符数，与服务端一致（按字符算，一个汉字算一位）。 */
export const MIN_PASSWORD_CHARS = 10

export function passwordTooShort(password: string): boolean {
  return Array.from(password.trim()).length < MIN_PASSWORD_CHARS
}

/** 登录被刷时服务端会让请求排队，没轮到就回 busy 并保留排队位置：这里自动接着排，直到轮到或 giveUpMs。 */
export const QUEUE_GIVE_UP_MS = 5 * 60 * 1000

export async function loginInQueue(
  attempt: () => Promise<unknown>,
  { onQueued, sleep, now = Date.now, active = () => true }: { onQueued: () => void; sleep: (ms: number) => Promise<void>; now?: () => number; active?: () => boolean },
): Promise<void> {
  const start = now()
  for (;;) {
    try {
      await attempt()
      return
    } catch (err) {
      const { reason, retryAfterSec } = err as { reason?: string; retryAfterSec?: number }
      if (reason !== 'busy' || !active() || now() - start > QUEUE_GIVE_UP_MS) throw err
      onQueued()
      await sleep((retryAfterSec || 2) * 1000)
      if (!active()) throw err
    }
  }
}

/** 距离截止时刻还有几秒（向上取整，不为负）。 */
export function secondsLeft(until: number, now: number): number {
  return Math.max(0, Math.ceil((until - now) / 1000))
}

/** 把服务端提示里的“请 N 秒后再试”换成当前剩余秒数；倒计时结束后改成“现在可以再试”。其他提示原样返回。 */
export function loginWaitText(message: string, left: number): string {
  return message.replace(/请 \d+ 秒后再试/, left > 0 ? `请 ${left} 秒后再试` : '现在可以再试')
}
