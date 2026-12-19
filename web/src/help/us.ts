// 美股页（v5 #/us）的帮助条目与“这页怎么用”。W1 只建空壳并在 ./registry.ts 注册，内容由 W4 填写：
// 美股交易时段、LULD、PDT、熔断等规则放在这里，在 L3 帮助抽屉里显示（不再写在右栏）。键与 data-ux-block 一致。
import type { HelpEntry, PageHelpEntry } from './registry'

export const US_HELP: Record<string, HelpEntry> = {}

/** 页面键 us 的“这页怎么用”由 W4 补上（registry.test.mjs 的 CURRENT_PAGES 加上 us 时一并补）。 */
export const US_PAGES: Record<string, PageHelpEntry> = {}
