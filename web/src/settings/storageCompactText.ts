import type { StorageCompact } from '../api'
import { fmtNumber } from '../fmt'

export function formatBytes(n?: number) {
  if (!n || n <= 0) return '0 MB'
  if (n >= 1024 * 1024 * 1024) return `${fmtNumber(n / (1024 * 1024 * 1024), 2)} GB`
  if (n >= 1024 * 1024) return `${fmtNumber(n / (1024 * 1024), 1)} MB`
  return `${fmtNumber(n / 1024, 0)} KB`
}

const duration = (ms: number) => ms >= 60_000 ? `${Math.floor(ms / 60_000)} 分 ${Math.round(ms % 60_000 / 1000)} 秒` : `${Math.max(1, Math.round(ms / 1000))} 秒`

/** “整理空间”按钮下面的一行：正在做、这次做了什么、或没做成的原因；没整理过时为 null。 */
export function compactSummary(st: StorageCompact | null, now = Date.now()): { text: string; failed: boolean } | null {
  if (st?.state === 'running') {
    const used = st.startedAt ? now - Date.parse(st.startedAt) : 0
    return { failed: false, text: `正在后台整理${used >= 5000 ? `，已用 ${duration(used)}` : ''}。数据多时要十几分钟到半小时（看机器忙不忙），页面照常能看，新行情等整理完再写入。` }
  }
  if (st?.state === 'failed') return { failed: true, text: st.error || '整理没有做完，数据没有丢，可以再试一次。' }
  if (st?.state !== 'done' || !st.report) return null
  const { savedBytes, elapsedMs, market } = st.report
  const freed = savedBytes > 100 * 1024 ? `释放 ${formatBytes(savedBytes)}` : '没有多出可用空间'
  const did = market === 'clustered' ? '行情库已换成更省空间的存法，'
    : market === 'vacuumed' ? '行情库的空闲空间已收回，'
      : market === 'skipped' ? '行情库没有值得收回的空间，没有重写；其他库已整理，' : ''
  return { failed: false, text: `整理完成：${did}${freed}，用时 ${duration(elapsedMs)}。` }
}
