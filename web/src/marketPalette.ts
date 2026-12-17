import { useSyncExternalStore } from 'react'
import { readStorage, writeStorage } from './safeStorage.ts'

export type Market = 'cn' | 'us'

export function marketPalette(market: Market) {
  const style = getComputedStyle(document.documentElement)
  return {
    up: style.getPropertyValue(`--${market}-up`).trim(),
    down: style.getPropertyValue(`--${market}-down`).trim(),
    upClass: market === 'cn' ? 'up' : 'us-up',
    downClass: market === 'cn' ? 'down' : 'us-down',
  }
}

const storageKey = 'mt-crypto-palette'
const changed = 'mt-crypto-palette-changed'
const readPreference = (): Market => readStorage(storageKey) === 'cn' ? 'cn' : 'us'

function subscribe(listener: () => void) {
  window.addEventListener(changed, listener)
  window.addEventListener('storage', listener)
  return () => {
    window.removeEventListener(changed, listener)
    window.removeEventListener('storage', listener)
  }
}

export function useCryptoPalette() {
  return useSyncExternalStore(subscribe, readPreference)
}

export function setCryptoPalette(market: Market) {
  writeStorage(storageKey, market)
  window.dispatchEvent(new Event(changed))
}

// 美股配色（方案 8.6）：单独一个设置，默认跟随全站“红涨绿跌”（返回 'cn' 配色），可切到“绿涨红跌”（'us' 配色）。
// 与加密配色互不影响；美股页面用 marketPalette(useUSStockPalette()) 取颜色与类名。
const usStockKey = 'mt-us-stock-palette'
const usStockChanged = 'mt-us-stock-palette-changed'

/** 读取美股配色偏好：只有明确存了 'us'（绿涨红跌）才用欧美配色，其余一律红涨绿跌。 */
export const readUSStockPalette = (): Market => readStorage(usStockKey) === 'us' ? 'us' : 'cn'

function subscribeUSStock(listener: () => void) {
  window.addEventListener(usStockChanged, listener)
  window.addEventListener('storage', listener)
  return () => {
    window.removeEventListener(usStockChanged, listener)
    window.removeEventListener('storage', listener)
  }
}

export function useUSStockPalette() {
  return useSyncExternalStore(subscribeUSStock, readUSStockPalette)
}

export function setUSStockPalette(market: Market) {
  writeStorage(usStockKey, market)
  window.dispatchEvent(new Event(usStockChanged))
}
