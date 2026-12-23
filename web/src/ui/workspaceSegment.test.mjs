import assert from 'node:assert/strict'
import test from 'node:test'
import { readFileSync } from 'node:fs'

const read = (path) => readFileSync(new URL(path, import.meta.url), 'utf8')

test('v5 W11b: the crypto workspace segment lives inside the pages, not as a shell row above the three columns', () => {
  const seg = read('./WorkspaceSegment.tsx')
  assert.match(seg, /segmentPages\(path, nav\)/, 'same pages and module gating as the top bar')
  assert.match(seg, /useNavModules\(/, 'Polymarket without a data source is not listed')
  assert.match(seg, /location\.hash = pageHref\(next\)/, 'switching keeps the canonical routes (#/markets/crypto, #/markets/predict)')
  assert.match(seg, /data-ux-block="workspace-segment"/)
  assert.doesNotMatch(seg, /data-subnav/, 'not a shell sub navigation')
  const crypto = read('../pages/crypto/Crypto.tsx')
  // 已配置时放在左栏最上面（交易对列表之前）；没配置时放在页头。
  assert.match(crypto, /left=\{state\?\.configured\s*\? <><WorkspaceSegment path="crypto" className="crypto-ws-seg" \/><CryptoMarketList/)
  assert.match(read('../pages/crypto/crypto.css'), /\.crypto-host \.term-left > \.crypto-list \{ flex: 1 1 0; height: auto; \}/, 'the list fills the rest of the column')
  assert.match(crypto, /<h1[^\n]*加密行情[^\n]*<\/h1>\s*<WorkspaceSegment path="crypto" \/>/)
  assert.match(read('../pages/predict/Predict.tsx'), /<WorkspaceSegment path="predict" className="mb-3" \/>/)
})
