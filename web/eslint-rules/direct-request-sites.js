// 直接用浏览器原生请求接口（fetch、EventSource、XMLHttpRequest、WebSocket、navigator.sendBeacon）的地方（v9 L9-b）。
// 普通请求走 api.*；流式响应这类做不到的走 src/api/rawRequest.ts。剩下的逐处登记在这里，写明为什么不走 api.*。
// 实际处数与登记不一致（多了、少了、没登记）就失败：src/ 下的由 lint 规则 local/direct-requests 报；
// index.html 和已经删掉的文件由 src/eslintGuards.test.mjs 报。
// fetch 只能登记在 src/api/ 和 index.html。file 相对 web/。
export const DIRECT_REQUEST_SITES = [
  { file: 'src/api/endpoints.ts', api: 'fetch', count: 2, why: '统一客户端 request() 本身；另一处是下载数据库备份，要拿文件内容和文件名，不是 JSON，自己做了同样的超时、401 和错误处理' },
  { file: 'src/api/rawRequest.ts', api: 'fetch', count: 1, why: 'api/ 以外的直接请求入口：AI 流式提问、推流连接内改订阅' },
  { file: 'src/api/bootstrap.ts', api: 'fetch', count: 1, why: '首屏聚合。登录前就会发，失败和 401 都要静默；request() 会先等它的结果，走 request() 就成了自己等自己' },
  { file: 'src/api/prefetch.ts', api: 'fetch', count: 1, why: '悬停预取。失败和 401 都要静默，超时更短；request() 会先取它的结果，不能反过来走 request()' },
  { file: 'index.html', api: 'fetch', count: 2, why: '入口脚本下载之前就发首屏聚合请求和本页的首个数据请求，那时还没有任何模块可用' },
  { file: 'src/hooks/streamHub.ts', api: 'EventSource', count: 1, why: '全站唯一的推流连接，所有实时订阅合并到这一条' },
]
