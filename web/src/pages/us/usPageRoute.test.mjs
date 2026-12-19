import assert from 'node:assert/strict'
import test from 'node:test'
import { usPageCode, usPageHref } from './usPageRoute.ts'

const last = () => 'QQQ'

test('v5 W2: the US page reads its code from #/us and from the old watch bookmarks', () => {
  assert.equal(usPageCode('#/us?code=AAPL', last), 'AAPL')
  assert.equal(usPageCode('#/us?code=brk-b', last), 'BRK.B', 'codes are normalised like the watch page')
  assert.equal(usPageCode('#/watch?kind=us&code=NVDA', last), 'NVDA', 'old bookmark')
  assert.equal(usPageCode('#/watch/us/TSLA', last), 'TSLA', 'old path bookmark')
  assert.equal(usPageCode('#/quote?kind=us&code=MSFT', last), 'MSFT', 'pre-V7 bookmark')
})

test('v5 W2: no code opens the last US security; an invalid code is reported, not replaced', () => {
  assert.equal(usPageCode('#/us', last), 'QQQ')
  assert.equal(usPageCode('#/us?code=', last), 'QQQ')
  assert.equal(usPageCode('#/watch?kind=us', last), 'QQQ')
  assert.equal(usPageCode('#/us?code=600519', last), '', 'A-share codes are not US codes: the page says the code is wrong')
  assert.equal(usPageCode('#/today', last), 'QQQ', 'late calls from another page keep the fallback')
})

test('v5 W2: US page links', () => {
  assert.equal(usPageHref('QQQ'), '#/us?code=QQQ')
  assert.equal(usPageHref(), '#/us')
})
