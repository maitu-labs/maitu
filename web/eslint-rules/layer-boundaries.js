// 前端目录边界（方案 v9 L4-b，说明见 docs/architecture.md）：
//   1. ui/ 不 import api（src/api.ts 和 src/api/）和 pages/——公共组件的数据由页面传入；
//   2. pages/A/ 不 import pages/B/——要共用的部分移到 ui/、hooks/ 或 src 下的公共模块。
// 静态 import、export … from 和 import('…') 都查；样式文件也算。`import type` 编译后已擦除，不受限制。
// 现有例外登记在 layer-exceptions.js；某个文件的例外没有用上时，在该文件上报错，免得例外只增不减。
//
// 只认相对路径：以后引入 '@/…' 这类路径别名时，必须同时扩这条规则，否则它会整体失效而不报错。
//
// 不用 no-restricted-imports：它只看 import 里写的相对路径，分不清 pages/watch/tabs/ 下的 '../x'（区内）
// 和 '../../x'（跨区），也查不了 import('…') 和失效的例外。
import { posix } from 'node:path'
import { LAYER_EXCEPTIONS } from './layer-exceptions.js'

const stripExt = (path) => path.replace(/\.[jt]sx?$/, '')

/** 返回 src 下的相对路径（去掉代码扩展名）；不在 src 下时为 null。 */
function srcPath(filename) {
  const path = filename.replaceAll('\\', '/')
  const at = path.lastIndexOf('/src/')
  return at < 0 ? null : stripExt(path.slice(at + '/src/'.length))
}

/** 越界时返回原因，否则为 null。from、to 都是 src 下的相对路径。 */
function violation(from, to) {
  const [fromDir, fromArea] = from.split('/')
  const [toDir, toArea] = to.split('/')
  if (fromDir === 'ui' && toDir === 'api') return 'ui/ 是公共组件，不直接取数：由页面取好数据再传进来'
  if (fromDir === 'ui' && toDir === 'pages') return 'ui/ 是公共组件，不能依赖具体页面'
  if (fromDir === 'pages' && toDir === 'pages' && fromArea !== toArea) {
    return `pages/${fromArea} 和 pages/${toArea} 是两个页面区，不能互相依赖：把共用的部分移到 ui/、hooks/ 或 src 下的公共模块`
  }
  return null
}

export default {
  meta: {
    type: 'problem',
    docs: { description: '前端目录边界：ui/ 不依赖 api 和 pages/，页面区之间互不依赖' },
    schema: [],
    messages: {
      crossed: '{{from}} 不能 import {{to}}：{{why}}。',
      stale: '例外 {{from}} → {{to}} 已经失效（这个 import 不存在或已不越界），请从 eslint-rules/layer-exceptions.js 删掉。',
    },
  },
  create(context) {
    const from = srcPath(context.filename)
    if (!from) return {}
    const unused = new Set(LAYER_EXCEPTIONS.filter((e) => stripExt(e.from) === from))

    function check(node) {
      const spec = node.source?.value
      if (typeof spec !== 'string' || !spec.startsWith('.')) return
      const to = stripExt(posix.join(posix.dirname(from), spec))
      const why = violation(from, to)
      if (!why) return
      const allowed = LAYER_EXCEPTIONS.find((e) => stripExt(e.from) === from && e.to === to)
      if (allowed) unused.delete(allowed)
      else context.report({ node, messageId: 'crossed', data: { from, to, why } })
    }

    return {
      ImportDeclaration: check,
      ExportNamedDeclaration: check,
      ExportAllDeclaration: check,
      ImportExpression: check,
      'Program:exit'(node) {
        for (const e of unused) context.report({ node, messageId: 'stale', data: { from: e.from, to: e.to } })
      },
    }
  },
}
