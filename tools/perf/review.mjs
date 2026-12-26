import { existsSync, mkdirSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'

// 不继承体验评审的 MT_BASE_URL。只接受回环 IP 字面量，不解析主机名。
export function reviewTarget(args, env) {
  const restart = args.includes('--restart')
  if (!args.includes('--confirm-copy') || args.length !== (restart ? 2 : 1)) throw new Error()
  const raw = env.MT_PERF_REVIEW_URL
  const url = new URL(raw)
  if (!['http:', 'https:'].includes(url.protocol) || !['127.0.0.1', '[::1]'].includes(url.hostname) ||
      (raw !== url.origin && raw !== url.origin + '/')) throw new Error()
  return { base: url.origin, mode: restart ? 'restart' : 'normal' }
}

// 隧道可能指向主实例。用服务端已有的 Host 白名单核对副本，另发对照请求排除代理统一改写 Host。
export async function checkCopy(request) {
  const probe = host => request.get('/healthz', { headers: { Host: host }, maxRedirects: 0 })
  if ((await probe('mt-perf-control')).status() !== 403) throw new Error()
  const marker = await probe('mt-perf-copy')
  if (marker.status() !== 200 || (await marker.json()).ok !== true) throw new Error()
}

export function prepareReports(dir) {
  mkdirSync(dir, { recursive: true })
  const json = join(dir, 'perf.json')
  const markdown = join(dir, 'perf.md')
  if (existsSync(json) || existsSync(markdown)) throw new Error()
  return (run, md) => {
    // 预检与落盘之间可能有另一轮测速结束，写入时也必须排他创建。
    writeFileSync(json, JSON.stringify(run, null, 2) + '\n', { flag: 'wx' })
    writeFileSync(markdown, md, { flag: 'wx' })
  }
}
