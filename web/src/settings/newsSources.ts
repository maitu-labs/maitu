// 资讯采集源（news.sources）的清单与即时开关的纯逻辑。可被 node --test 直接导入。
// news.sources 为 null 表示“按后端默认集合”（internal/config 的默认值，与下面 defaultOn 一致）：
// 切换任何一个源之前必须先把 null 物化成当前生效的显式列表，否则“关掉一个源”会变成“关掉全部源”。

export type NewsSourceChoice = { key: string; label: string; defaultOn: boolean; desc?: string; more?: string }

export const NEWS_SOURCE_CHOICES: readonly NewsSourceChoice[] = [
  { key: 'eastmoney_101', label: '东方财富 7×24（宏观）', defaultOn: true },
  { key: 'eastmoney_102', label: '东方财富 7×24（个股与板块）', defaultOn: true },
  { key: 'sina_724', label: '新浪 7×24', defaultOn: true },
  { key: 'wallstreetcn', label: '华尔街见闻', defaultOn: true },
  { key: 'ths_724', label: '同花顺', defaultOn: true },
  { key: 'eastmoney_notice', label: '东方财富公告', defaultOn: true },
  { key: 'cls_telegraph', label: '财联社电报', defaultOn: true, desc: '每 60 秒拉一次，不需要账号' },
  { key: 'cninfo_notice', label: '巨潮公告（沪深北）', defaultOn: false, desc: '东方财富公告的补充', more: '每 2 分钟拉取一次。' },
  { key: 'okx_announce', label: 'OKX 公告', defaultOn: true },
  { key: 'coindesk_rss', label: 'CoinDesk', defaultOn: false, desc: '部分网络需人机验证，无法自动采集' },
  { key: 'cointelegraph_rss', label: 'Cointelegraph', defaultOn: true },
  { key: 'jin10', label: '金十', defaultOn: false, desc: '对方接口可能随时失效', more: '会员专享的条目会被过滤。' },
  { key: 'tdx_unusual', label: '通达信盘中异动', defaultOn: false, desc: '只进资讯页，不弹出不推送', more: '交易时段每分钟采集一次。' },
]

const LABEL = new Map(NEWS_SOURCE_CHOICES.map((s) => [s.key, s.label]))

export function newsSourceLabel(key: string): string {
  return LABEL.get(key) ?? key
}

/** 当前生效的源列表：显式列表原样返回（含页面不认识的源，不能丢）；null 时取默认集合。 */
export function effectiveNewsSources(sources: readonly string[] | null | undefined): string[] {
  if (sources) return [...sources]
  return NEWS_SOURCE_CHOICES.filter((s) => s.defaultOn).map((s) => s.key)
}

/** 打开或关闭一个源，返回新的显式列表（保持原顺序、不重复）。 */
export function toggleNewsSource(sources: readonly string[] | null | undefined, key: string, on: boolean): string[] {
  const base = effectiveNewsSources(sources).filter((s) => s !== key)
  return on ? [...base, key] : base
}

/** 审计与提示用：列表里关掉了哪些已知源。 */
export function disabledNewsSources(sources: readonly string[] | null | undefined): string[] {
  const on = new Set(effectiveNewsSources(sources))
  return NEWS_SOURCE_CHOICES.filter((s) => !on.has(s.key)).map((s) => s.label)
}
