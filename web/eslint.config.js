import reactHooks from 'eslint-plugin-react-hooks'
import safeExternalLink from './eslint-rules/safe-external-link.js'
import emptyStateAction from './eslint-rules/empty-state-action.js'
import layerBoundaries from './eslint-rules/layer-boundaries.js'

// 说明：lint 脚本（scripts/lint-hooks.mjs）先用 tsc 把 src 编译到 .lint-dist，再对产出的 .js 跑 ESLint。
// 因此下面的规则匹配的是编译后的 JS：JSX 已变成 jsx() 调用（属性是对象字面量的键），
// `import type` 已被擦除，文件按 `**/src/<路径>.js` 匹配。
// 架构守卫的回归用例见 src/eslintGuards.test.mjs。

// ---- 全局 no-restricted-syntax 守卫 ----
const NO_HTML_INJECTION = [
  {
    selector: "Property[key.name='dangerouslySetInnerHTML'], Property[key.value='dangerouslySetInnerHTML']",
    message: '新闻、公告、AI 回复等一律视为不可信内容：禁止 dangerouslySetInnerHTML，Markdown 用 SafeMarkdown，其余按纯文本渲染（AGENTS.md 安全红线）。',
  },
  {
    selector: "MemberExpression[property.name=/^(innerHTML|outerHTML)$/], CallExpression[callee.property.name='insertAdjacentHTML']",
    message: '禁止直接写入 HTML（innerHTML / outerHTML / insertAdjacentHTML），按纯文本渲染（AGENTS.md 安全红线）。',
  },
]
const NO_RAW_INTERVAL = [
  {
    selector: "CallExpression[callee.name='setInterval'], CallExpression[callee.object.name=/^(window|globalThis|self)$/][callee.property.name='setInterval']",
    message: '后台轮询请用 useVisibilityPoll（标签页隐藏时暂停、防重入），不要直接 setInterval。',
  },
]
const GLOBAL_SYNTAX = [...NO_HTML_INJECTION, ...NO_RAW_INTERVAL]

// AI 副驾与 AI 工作流界面严格只读（AGENTS.md 交易安全红线）：不得调用模拟盘下单 / 处理提案 / 撤单接口。
const AI_READ_ONLY = [
  {
    selector: "MemberExpression[property.name=/^(placeSimOrders|resolveSimProposal|cancelSimOrder)$/], MemberExpression[object.name='api'][property.name=/^place/]",
    message: 'AI 界面严格只读：不得调用模拟盘下单、提案处理或撤单接口（AGENTS.md 交易安全红线）。',
  },
]
// 这两个面板的配色必须取自主题 token（useChartTheme / cssVar），不能写死十六进制色值。
const NO_HEX_COLORS = [
  {
    selector: 'Literal[value=/^#([0-9a-fA-F]{3,4}|[0-9a-fA-F]{6}|[0-9a-fA-F]{8})$/]',
    message: '颜色请取主题 token（useChartTheme / cssVar），不要写死十六进制色值。',
  },
]

// ---- no-restricted-imports 守卫（只拦静态 import；lazy(() => import(...)) 的动态导入不受影响）----
// 用 regex 而不是 group：gitignore 风格的 group 'echarts' 会误伤相对路径 './echarts'（注册模块本身）。
const ECHARTS_ONLY_VIA_REGISTRY = {
  regex: '^echarts(/.*)?$',
  caseSensitive: true,
  message: 'ECharts 只能经 src/echarts.ts 按需注册后使用（页面用 ./EChart 组件），避免破坏单分块与构造顺序。',
}
// 这些模块只能被 lazy() 动态加载，静态 import 会把它们拉进主包或父页面分块。
const LAZY_ONLY_MODULES = ['CommandPalette', 'OnboardingPanel', 'HelpCenter', 'PasteWatchDialog', 'AIDrawer', 'AIWorkflowModal', 'MultiFactorBacktest', 'PredictHome', 'PredictEventDetail', 'PMEval', 'PMArbQueue']
const LAZY_ONLY = {
  regex: `(^|/)(${LAZY_ONLY_MODULES.join('|')})(\\.[jt]sx?)?$`,
  caseSensitive: true,
  message: '该模块必须用 lazy(() => import(...)) 按需加载，不能静态 import（只用类型请写 import type）。',
}
const GLOBAL_IMPORT_PATTERNS = [ECHARTS_ONLY_VIA_REGISTRY, LAZY_ONLY]

// ---- 直接 fetch 守卫（v9 L9-b）：api/ 以外不许写 fetch，免得漏掉 401、超时和错误处理 ----
// 单独用这两条规则，不放进 no-restricted-syntax：下面的块会整体覆盖那条规则，容易漏。
const FETCH_MESSAGE = '请求统一走 api 层：普通接口用 api.*；流式响应这类 api.* 做不到的用 api/rawRequest.ts。api/ 内的直接调用登记在 eslint-rules/direct-fetch-sites.js。'
const NO_DIRECT_FETCH = {
  'no-restricted-globals': ['error', { name: 'fetch', message: FETCH_MESSAGE }],
  'no-restricted-properties': ['error', ...['window', 'globalThis', 'self'].map((object) => ({ object, property: 'fetch', message: FETCH_MESSAGE }))],
}

const syntax = (...extra) => ['error', ...GLOBAL_SYNTAX, ...extra]
const imports = (...extra) => ['error', { patterns: [...GLOBAL_IMPORT_PATTERNS, ...extra] }]

export default [
  {
    files: ['**/*.js'],
    plugins: { 'react-hooks': reactHooks, local: { rules: { 'safe-external-link': safeExternalLink, 'empty-state-action': emptyStateAction, 'layer-boundaries': layerBoundaries } } },
    rules: {
      'react-hooks/rules-of-hooks': 'error',
      'react-hooks/exhaustive-deps': 'warn',
      // 外链 href 必须经 safeExternalURL / safeHref 且 rel 含 noopener；"#/…" 等站内链接放行（见 eslint-rules/safe-external-link.js）。
      'local/safe-external-link': 'error',
      // v4 P14：每个 EmptyState 都要写 action（下一步）；没有下一步时写 action={null}（见 eslint-rules/empty-state-action.js）。
      'local/empty-state-action': 'error',
      // v9 L4：ui/ 不依赖 api 和 pages/，页面区之间互不依赖；现有例外见 eslint-rules/layer-exceptions.js。
      'local/layer-boundaries': 'error',
      'no-restricted-syntax': syntax(),
      'no-restricted-imports': imports(),
      ...NO_DIRECT_FETCH,
    },
  },
  {
    // api 层自己要发请求；每一处登记在 eslint-rules/direct-fetch-sites.js。
    files: ['**/src/api/**/*.js'],
    rules: { 'no-restricted-globals': 'off', 'no-restricted-properties': 'off' },
  },
  {
    // 唯一允许直接引入 echarts 的注册模块。
    files: ['**/src/echarts.js'],
    rules: { 'no-restricted-imports': ['error', { patterns: [LAZY_ONLY] }] },
  },
  {
    // 存量例外：盘中资金流卡片自带「交易时段且页面可见」判断（shouldAutoRefresh），行为另行验证，暂不迁移。
    files: ['**/src/TdxMonitorCards.js'],
    rules: { 'no-restricted-syntax': ['error', ...NO_HTML_INJECTION] },
  },
  {
    files: ['**/src/pages/crypto/CryptoPerpPanel.js', '**/src/pages/predict/PredictEventDetail.js'],
    rules: { 'no-restricted-syntax': syntax(...NO_HEX_COLORS) },
  },
  {
    // v4 P13：⌘K 的动作同样不得直接下单（“按建议调仓”只打开模拟盘调仓预览，下单在模拟盘页面经风控）。
    files: ['**/src/aiChatClient.js', '**/src/ui/AI*.js', '**/src/ui/useAIChat.js', '**/src/CommandPalette.js', '**/src/paletteActions.js'],
    rules: { 'no-restricted-syntax': syntax(...AI_READ_ONLY) },
  },
  {
    // 预测市场首页与路由只能懒加载 PMSim（事件详情页内的下单票据除外，它本身已懒加载）。
    files: ['**/src/pages/predict/Predict.js', '**/src/pages/predict/PredictHome.js'],
    rules: { 'no-restricted-imports': imports({ regex: '^\\./PMSim(\\.[jt]sx?)?$', caseSensitive: true, message: 'PMSim 必须懒加载。' }) },
  },
  {
    // 主题 hook 会进入主包，不能把 ECharts 组件一并拉进来。
    files: ['**/src/hooks/**/*.js'],
    rules: { 'no-restricted-imports': imports({ regex: '(^|/)EChart(\\.[jt]sx?)?$', caseSensitive: true, message: 'hooks 会进入主包，不能依赖 EChart（会把 echarts 拉进主包）。' }) },
  },
]
