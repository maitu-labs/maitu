// 登录被限制时的倒计时文案。纯函数，可被 node --test 直接导入。

/** 距离截止时刻还有几秒（向上取整，不为负）。 */
export function secondsLeft(until: number, now: number): number {
  return Math.max(0, Math.ceil((until - now) / 1000))
}

/** 把服务端提示里的“请 N 秒后再试”换成当前剩余秒数；倒计时结束后改成“现在可以再试”。其他提示原样返回。 */
export function loginWaitText(message: string, left: number): string {
  return message.replace(/请 \d+ 秒后再试/, left > 0 ? `请 ${left} 秒后再试` : '现在可以再试')
}
