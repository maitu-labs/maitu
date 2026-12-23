// 左栏的推送名额与低频取价（v7 终审 P2-16）。单条推流连接最多 80 只证券，左栏最多用 LIST_TOPIC_CAP 只：
// 列表更长时名额先给看得见的行，其余的行约 30 秒批量取一次价，不留空。纯函数，便于 node --test。

/** 没有推送名额的行多久取一次价。 */
export const POLL_MS = 30_000
/** 一次批量请求的只数（服务端上限 160）。 */
export const POLL_BATCH = 100

/**
 * 选出要订阅推送的行：看得见的 → 已打开的标签 → 上一轮已订阅的（少换订阅）→ 其余按列表顺序，最多 cap 只。
 * 返回按 items 原来的顺序，集合没变时订阅字符串也不变，不会白白改一次订阅。
 */
export function pickFeed<T>(items: readonly T[], keyOf: (item: T) => string, o: { visible: ReadonlySet<string>; pinned: ReadonlySet<string>; prev: ReadonlySet<string>; cap: number }): T[] {
  if (items.length <= o.cap) return [...items]
  const picked = new Set<string>()
  for (const group of [o.visible, o.pinned, o.prev, null]) {
    for (const it of items) {
      if (picked.size >= o.cap) break
      const k = keyOf(it)
      if (!group || group.has(k)) picked.add(k)
    }
  }
  return items.filter((it) => picked.has(keyOf(it)))
}

/** 这一轮要取价的行：没有快照，或快照已经超过大半个周期没更新（滚动换名额时刚取过的不重复取）。 */
export function duePolls<T>(items: readonly T[], arrivedAt: (item: T) => number | undefined, now: number, maxAge: number = POLL_MS - 5_000): T[] {
  return items.filter((it) => { const at = arrivedAt(it); return !at || now - at >= maxAge })
}

export function chunk<T>(items: readonly T[], size: number): T[][] {
  const out: T[][] = []
  for (let i = 0; i < items.length; i += size) out.push(items.slice(i, i + size))
  return out
}
