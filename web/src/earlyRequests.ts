// 首屏早取：index.html 的 boot 脚本按地址先发本页的首个数据请求，不等页面代码下载完（看盘页原来等到 11–14 秒才发日线请求）。
// 结果记在 window.__MT_EARLY__，页面照常调用 api.xxx()，请求层（api/prefetch.ts）从那里取走，不再发第二次。
//
// 固定地址写在 STATIC_REQUESTS，构建时随预加载表注入；看盘和资讯的地址要看当前标的、上次停留的分类，在 boot 脚本里算，
// 规则与 pages/watch/watchTarget.ts、newsStore.newsDefaultCategory 一致（earlyRequests.test.mjs 逐项校验）。
// 地址对不上只是白发一次，页面仍会自己请求。

import { PAGE_FIRST_API } from './hooks/prefetchCore.ts'
import { BOOTSTRAP_COVERED } from './api/bootstrap.ts'
import { SCREENER_INIT, screenerQuery } from './screenerFilters.ts'

/** 页面 → 固定的首个请求。已在启动包里的不重复发。{键|默认值} 由 boot 脚本换成 localStorage 里的值。 */
export const STATIC_REQUESTS: Record<string, string[]> = {
  ...Object.fromEntries(Object.entries(PAGE_FIRST_API)
    .map(([page, paths]): [string, string[]] => [page, paths.filter((path) => !BOOTSTRAP_COVERED.includes(path))])
    .filter(([, paths]) => paths.length > 0)),
  cloud: ['/api/market/cloud?scope={mt-cloud-scope|all}&size={mt-cloud-size|mv}'],
  library: ['/api/strategies?hidden=1'],
  screener: [`/api/screener?${new URLSearchParams(screenerQuery(SCREENER_INIT)).toString()}`],
}
