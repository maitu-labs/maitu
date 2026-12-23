import assert from 'node:assert/strict'
import test from 'node:test'
import { readFileSync } from 'node:fs'

const read = (path) => readFileSync(new URL(path, import.meta.url), 'utf8')

test('v5 W11: A股, 美股 and 加密 size their three columns with the one shared useTerminalHost', () => {
  const hook = read('./useTerminalHost.ts')
  assert.match(hook, /el\.closest\('main'\)/, 'bottom padding comes from the real main element')
  assert.match(hook, /new ResizeObserver\(set\)/)
  assert.match(hook, /previousElementSibling/, 'watches everything above the page (top bar, notice bar, sub navigation)')
  // v5 W11b：紧急资讯条是条件渲染的新节点，出现或收起时要靠祖先的 childList 变化重算（ResizeObserver 看不到新节点）。
  assert.match(hook, /new MutationObserver\(\(\) => \{ set\(\); watchSiblings\(\) \}\)/)
  assert.match(hook, /observe\(node, \{ childList: true \}\)/, 'only direct children of ancestors, not the whole subtree')
  assert.match(hook, /mutations\?\.disconnect\(\)/)
  for (const [file, host] of [['../pages/watch/WatchPage.tsx', 'wterm-host'], ['../pages/us/USPage.tsx', 'us-host'], ['../pages/crypto/Crypto.tsx', 'crypto-host']]) {
    const src = read(file)
    assert.match(src, /import \{ useTerminalHost \} from '[./]+(?:ui\/)?useTerminalHost'/, file)
    assert.doesNotMatch(src, /function useTerminalHost/, `${file} keeps no private copy`)
    assert.doesNotMatch(src, /\+ 16\}px/, `${file} no hard-coded 16px padding`)
    assert.match(src, new RegExp(`className="${host}"`), file)
  }
  for (const css of ['../pages/watch/watch.css', '../pages/us/us.css', '../pages/crypto/crypto.css']) {
    assert.match(read(css), /height: max\(560px, calc\(100vh - var\(--term-host-top, 120px\)\)\)/, css)
  }
})
