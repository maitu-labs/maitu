// 小内存部署里吃内存的计算（因子研究、多因子回测、选股回测）一次只算一份，页面排队时都用这一句说明在等什么。

/** 等了多久：不到 5 秒不写。 */
export function waitedText(sec: number): string {
  if (sec >= 60) return `已等 ${Math.floor(sec / 60)} 分 ${sec % 60} 秒`
  return sec >= 5 ? `已等 ${sec} 秒` : ''
}

/** “前面还有一份多因子回测在算，这一份在排队，已等 17 秒”；没有在排队时为空。 */
export function queueWaitText(queuedBehind: string | undefined, sec: number): string {
  if (!queuedBehind) return ''
  const waited = waitedText(sec)
  return `前面还有一份${queuedBehind}在算，这一份在排队${waited && `，${waited}`}`
}
