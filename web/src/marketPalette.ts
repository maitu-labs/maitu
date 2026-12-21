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

// 加密配色（v5 C1）：默认改为和全站一致的红涨绿跌（'cn'）。三个市场共用一套看盘骨架后，同一块屏幕上颜色含义不应该变。
// 已经存过偏好的用户不受影响：存了 'us'（关掉“加密货币也用红涨绿跌”）的照旧绿涨红跌，存了 'cn' 的照旧红涨绿跌。
// 想恢复 v4 的默认（加密绿涨红跌），把 CRYPTO_PALETTE_DEFAULT 改回 'us' 即可。
const storageKey = 'mt-crypto-palette'
const changed = 'mt-crypto-palette-changed'
export const CRYPTO_PALETTE_DEFAULT: Market = 'cn'

/** 读取加密配色偏好：只认明确存下的 'cn' / 'us'，缺失或非法值按默认（红涨绿跌）。 */
export const readCryptoPalette = (): Market => {
  const stored = readStorage(storageKey)
  return stored === 'cn' || stored === 'us' ? stored : CRYPTO_PALETTE_DEFAULT
}
const readPreference = readCryptoPalette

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
