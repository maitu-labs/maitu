// v9 L9-b：api/ 以外要直接发请求时的唯一入口（lint 不许别处写 fetch，见 eslint-rules/direct-request-sites.js）。
// 只统一同源凭据和 JSON 请求体，原样返回 Response。普通接口请用 endpoints.ts 的 api.*，它们会做而这里都不做的事：
//   - 查、清首屏预置数据和预取结果；
//   - 加默认超时；
//   - 401 时退出登录；
//   - 把非 2xx 转成 ApiError。
// 需要其中哪一样，由调用方自己写明。

export type RawRequestOptions = {
  method?: 'GET' | 'POST'
  /** 以 JSON 发送的请求体。 */
  json?: unknown
  accept?: string
  /** 原样交给 fetch，不包超时。 */
  signal?: AbortSignal
}

/** 运行环境有没有 fetch（没有时推流改订阅退回断开重连）。 */
export const hasFetch = typeof fetch !== 'undefined'

export function rawRequest(path: string, { method = 'GET', json, accept, signal }: RawRequestOptions = {}): Promise<Response> {
  const headers: Record<string, string> = {}
  if (json !== undefined) headers['Content-Type'] = 'application/json'
  if (accept) headers.Accept = accept
  return fetch(path, {
    method,
    credentials: 'same-origin',
    ...(signal ? { signal } : {}),
    headers,
    ...(json === undefined ? {} : { body: JSON.stringify(json) }),
  })
}
