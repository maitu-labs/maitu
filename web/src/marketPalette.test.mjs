import assert from 'node:assert/strict'
import test from 'node:test'
import { marketPalette } from './marketPalette.ts'

test('marketPalette maps CSS tokens to market-specific classes', () => {
  globalThis.document = { documentElement: {}, }
  globalThis.getComputedStyle = () => ({ getPropertyValue: (name) => name === '--us-up' ? '#0a0' : name === '--us-down' ? '#a00' : '' })
  assert.deepEqual(marketPalette('us'), { up: '#0a0', down: '#a00', upClass: 'us-up', downClass: 'us-down' })
})

test('美股配色：默认跟随全站红涨绿跌，只有明确选了绿涨红跌才切换，且与加密配色互不影响', async () => {
  const { readUSStockPalette, setUSStockPalette, setCryptoPalette } = await import('./marketPalette.ts')
  const values = new Map()
  globalThis.localStorage = { getItem: (k) => values.get(k) ?? null, setItem: (k, v) => values.set(k, v), removeItem: (k) => values.delete(k) }
  const events = []
  globalThis.window = { dispatchEvent: (e) => events.push(e.type), addEventListener() {}, removeEventListener() {} }
  assert.equal(readUSStockPalette(), 'cn', '默认红涨绿跌')
  values.set('mt-us-stock-palette', 'garbage')
  assert.equal(readUSStockPalette(), 'cn', '非法值按默认')
  setUSStockPalette('us')
  assert.equal(readUSStockPalette(), 'us')
  assert.deepEqual(events, ['mt-us-stock-palette-changed'])
  setCryptoPalette('cn')
  assert.equal(readUSStockPalette(), 'us', '加密配色不影响美股配色')
  setUSStockPalette('cn')
  assert.equal(readUSStockPalette(), 'cn')
  delete globalThis.window
  delete globalThis.localStorage
})
