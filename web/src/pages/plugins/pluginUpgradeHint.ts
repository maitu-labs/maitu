// v8-G3b（方案 4.1 第 2 条、C8）：美股插件还是 0.1.1（没声明 v8 的财报日、一致预期、资讯、季度财务能力）时，插件页卡片上的一行升级提示。
// 按能力判断，不比版本号字符串：清单里四个能力一个都没有才提示。测试见 pluginUpgradeHint.test.mjs。

const V8_US_CAPS = ['events', 'estimates', 'news', 'financials']

export function pluginUpgradeHint(p: { name?: string; kind?: string; installed?: boolean; capabilities?: string[] }): string {
  if (!p.installed || p.kind !== 'market_source' || p.name !== 'us-market') return ''
  const caps = p.capabilities ?? []
  if (V8_US_CAPS.some((c) => caps.includes(c))) return ''
  return '升级到 0.2 可看财报日、资讯和季度财务'
}
