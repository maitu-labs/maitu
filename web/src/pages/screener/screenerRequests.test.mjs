import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'

test('改条件时取消上一个请求，离开页面时取消还没回来的', () => {
  const src = readFileSync(new URL('./Screener.tsx', import.meta.url), 'utf8')
  assert.match(src, /const run = useCallback\([\s\S]{0,200}?inFlight\.current\?\.abort\(\)[\s\S]*?\.screener\(params, signal\)/)
  assert.match(src, /useEffect\(\(\) => \(\) => \{ requestNumber\.current\+\+; inFlight\.current\?\.abort\(\) \}, \[\]\)/)
})
