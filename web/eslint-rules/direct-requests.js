// 直接请求守卫（v9 L9-b）：原生请求接口的每一处使用都要登记在 direct-request-sites.js，处数要正好。
//
// 按语法树和作用域数，不看文字：
//   - 数：调用、new、存成别的名字（const f = fetch）、window / globalThis / self 上取用（含解构和 ['fetch']）；
//   - 不数：typeof 判断、注释、字符串、别的对象上的同名方法（queryCache.fetch）、自己声明的同名变量或参数。
// 看不出来的：先把 window 存成别的变量再取用。
import { DIRECT_REQUEST_SITES } from './direct-request-sites.js'

const GLOBALS = ['fetch', 'EventSource', 'XMLHttpRequest', 'WebSocket']
const HOSTS = ['window', 'globalThis', 'self']

/** 对应 web/ 下的哪个文件；lint 看到的是编译产物 .lint-dist/src/x.js，登记里写源文件 src/x.ts。 */
function siteFile(filename) {
  const path = filename.replaceAll('\\', '/')
  const at = path.lastIndexOf('/src/')
  if (at >= 0) return path.slice(at + 1)
  return path.endsWith('/index.html') ? 'index.html' : null
}
const stripExt = (path) => path.replace(/\.[jt]sx?$/, '')

/** 属性名：a.b、a['b']、解构里的 { b }。 */
function keyName(key, computed) {
  if (!computed && key.type === 'Identifier') return key.name
  return key.type === 'Literal' && typeof key.value === 'string' ? key.value : null
}

export default {
  meta: {
    type: 'problem',
    docs: { description: '原生请求接口只能用在登记过的地方' },
    schema: [],
    messages: {
      direct: '不要直接用 {{api}}：普通接口用 api.*，流式响应这类 api.* 做不到的用 api/rawRequest.ts，推流用 hooks/streamHub.ts。确实需要时登记在 eslint-rules/direct-request-sites.js 并写明原因。',
      count: '{{file}} 登记了 {{want}} 处 {{api}}，实际 {{got}} 处：请同步改 eslint-rules/direct-request-sites.js。',
    },
  },
  create(context) {
    const file = siteFile(context.filename)
    if (!file) return {}
    const found = new Map() // 接口名 → 用到它的节点
    const add = (api, node) => {
      if (node.parent?.type === 'UnaryExpression' && node.parent.operator === 'typeof') return
      found.set(api, [...(found.get(api) ?? []), node])
    }
    const globalScope = context.sourceCode.scopeManager.globalScope
    /** 全局名字的所有引用：没有声明的，加上运行环境自带的（没有定义位置）。 */
    const globalRefs = (name) => {
      const known = globalScope.set.get(name)
      return [...globalScope.through.filter((r) => r.identifier.name === name), ...(known && !known.defs.length ? known.references : [])].map((r) => r.identifier)
    }
    const hosts = new Set(HOSTS.flatMap(globalRefs))

    return {
      MemberExpression(node) {
        const name = keyName(node.property, node.computed)
        if (name === 'sendBeacon') add(name, node)
        else if (GLOBALS.includes(name) && hosts.has(node.object)) add(name, node)
      },
      VariableDeclarator(node) {
        if (node.id.type !== 'ObjectPattern' || !node.init) return
        for (const p of node.id.properties) {
          const name = p.type === 'Property' ? keyName(p.key, p.computed) : null
          if (name === 'sendBeacon' || (GLOBALS.includes(name) && hosts.has(node.init))) add(name, p)
        }
      },
      'Program:exit'(program) {
        for (const name of GLOBALS) for (const id of new Set(globalRefs(name))) add(name, id)
        const sites = DIRECT_REQUEST_SITES.filter((s) => stripExt(s.file) === stripExt(file))
        for (const api of new Set([...found.keys(), ...sites.map((s) => s.api)])) {
          const nodes = found.get(api) ?? []
          const site = sites.find((s) => s.api === api)
          if (!site) for (const node of nodes) context.report({ node, messageId: 'direct', data: { api } })
          else if (nodes.length !== site.count) context.report({ node: nodes.at(-1) ?? program, messageId: 'count', data: { file: site.file, api, want: String(site.count), got: String(nodes.length) } })
        }
      },
    }
  },
}
