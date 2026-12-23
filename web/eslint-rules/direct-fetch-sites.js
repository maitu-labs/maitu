// 直接调用浏览器 fetch 的地方（v9 L9-b）。lint 不许 src/api/ 以外写 fetch；这里登记剩下的每一处和不走 request() 的原因。
// eslintGuards.test.mjs 会数一遍：多一处、少一处都失败，请同步改这里。file 相对 web/。
export const DIRECT_FETCH_SITES = [
  { file: 'src/api/endpoints.ts', count: 2, why: '统一客户端 request() 本身；另一处是下载数据库备份，要拿文件内容和文件名，不是 JSON，自己做了同样的超时、401 和错误处理' },
  { file: 'src/api/rawRequest.ts', count: 1, why: 'api/ 以外的直接请求入口：AI 流式提问、推流连接内改订阅' },
  { file: 'src/api/bootstrap.ts', count: 1, why: '首屏聚合。登录前就会发，失败和 401 都要静默；request() 会先等它的结果，走 request() 就成了自己等自己' },
  { file: 'src/api/prefetch.ts', count: 1, why: '悬停预取。失败和 401 都要静默，超时更短；request() 会先取它的结果，不能反过来走 request()' },
  { file: 'index.html', count: 1, why: '入口脚本下载之前就发首屏聚合请求，那时还没有任何模块可用' },
]
