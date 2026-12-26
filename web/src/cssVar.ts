/** 读当前主题的 CSS 变量。单独成文件：只要取色的模块不必连带加载 ECharts。 */
export function cssVar(name: string) {
  return getComputedStyle(document.documentElement).getPropertyValue(name).trim()
}
