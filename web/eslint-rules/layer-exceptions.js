// 前端目录边界的现有例外（规则见 layer-boundaries.js，说明见 docs/architecture.md）。
// 恰好等于现状：没登记的越界 import 会让 lint 失败；登记了但已经不存在的条目也会失败，删掉那一行即可。
// 不要为了让 lint 通过往这里加新条目；确实需要时在 PR 说明里写清理由。
//
// 把根目录的页面搬进 pages/（方案 v9 L9-a）时注意：ui/MessageCenter 用了根目录的 PriceAlerts，ui/StatusCapsule 用了
// 根目录的 JobStatusPill。这两个文件一旦搬进 pages/，就成了 ui/ → pages/ 越界，要先把共用的部分移到 ui/ 或 hooks/，不要加例外。
//
// from 是 src 下的源文件；to 是它 import 的模块（代码文件不写扩展名，样式写全名）。
export const LAYER_EXCEPTIONS = [
  // ---- ui/ → api：自带取数的组件，多处共用，暂不拆成“容器 + 纯展示” ----
  { from: 'ui/AIChatView.tsx', to: 'api', why: '会话列表、删除会话、把回答存成笔记' },
  { from: 'ui/AIInsight.tsx', to: 'api', why: '各页共用的 AI 解读块，自己取解读和重新生成' },
  { from: 'ui/AIWorkflowModal.tsx', to: 'api', why: 'AI 选股工作流请求选股方案' },
  { from: 'ui/BindStrategyDialog.tsx', to: 'api', why: '绑定策略弹窗自己取账户、可绑策略，并预览和保存绑定' },
  { from: 'ui/DataBanner.tsx', to: 'api', why: '数据异常横幅取数据健康并触发修复' },
  { from: 'ui/HealthDot.tsx', to: 'api', why: '数据健康圆点取数据健康并触发修复' },
  { from: 'ui/MarketStatus.tsx', to: 'api', why: '全站共用的开收盘状态和服务端时钟' },
  { from: 'ui/NewsBell.tsx', to: 'api', why: '顶栏新闻铃铛取最新新闻' },
  { from: 'ui/NotificationCenter.tsx', to: 'api', why: '通知中心取最新新闻' },
  { from: 'ui/OverviewPanel.tsx', to: 'api/endpoints', why: '美股和加密共用的“概况”面板自己取数' },
  { from: 'ui/TopNav.tsx', to: 'api', why: '顶栏取预测市场状态' },
  { from: 'ui/TopNav.tsx', to: 'api/endpoints', why: '顶栏取程序版本' },
  { from: 'ui/TrackRecordChip.tsx', to: 'api', why: '各页共用的历史表现标签自己取数' },
  { from: 'ui/useAIChat.ts', to: 'api', why: 'AI 对话 hook 取会话内容' },
  { from: 'ui/useAIConfig.ts', to: 'api', why: 'AI 是否已配置的共享状态' },

  // ---- pages/A → pages/B：跨页面区复用，以后把被复用的部分移到公共目录再删 ----
  { from: 'pages/cloud/cloudModel.ts', to: 'pages/today/squarify', why: '矩形树图布局算法放在 today 下，云图复用' },
  { from: 'pages/cloud/cloudModel.ts', to: 'pages/today/todayModel', why: '开盘预热的判断和文案与首页一致' },
  { from: 'pages/today/OvernightUSCard.tsx', to: 'pages/watch/usWatchModel', why: '隔夜美股卡复用美股名称写法' },
  { from: 'pages/today/TodayPage.tsx', to: 'pages/cloud/CloudCompact', why: '首页嵌入缩略云图' },
  { from: 'pages/today/TodayPage.tsx', to: 'pages/cloud/cloudModel', why: '缩略云图的查询键和只数上限' },
  { from: 'pages/us/USCharts.tsx', to: 'pages/watch/usWatchModel', why: '美股价格位数、时间标签和报价并入 K 线' },
  { from: 'pages/us/USPage.tsx', to: 'pages/watch/usTarget', why: '读上次看的美股代码' },
  { from: 'pages/us/USPage.tsx', to: 'pages/watch/watch.css', why: '风险地图的样式只在这份文件里' },
  { from: 'pages/us/USReadbar.tsx', to: 'pages/watch/readbarModel', why: '读盘评分和截止时间的写法与 A 股一致' },
  { from: 'pages/us/USReadbar.tsx', to: 'pages/watch/RiskMapCard', why: '美股读盘复用 A 股看盘的风险地图' },
  { from: 'pages/us/USRightRail.tsx', to: 'pages/watch/usWatchModel', why: '美股指数和中概股名单' },
  { from: 'pages/us/USTerminal.tsx', to: 'pages/watch/usWatchModel', why: '美股名单、报价状态和来源文案' },
  { from: 'pages/us/USTerminal.tsx', to: 'pages/watch/usTarget', why: '记住上次看的美股代码' },
  { from: 'pages/us/usPageModel.ts', to: 'pages/watch/readbarModel', why: 'K 线形态的中文名' },
  { from: 'pages/us/usPageModel.ts', to: 'pages/watch/usWatchModel', why: '美股价格、涨跌幅格式和名单' },
  { from: 'pages/watch/ChartPanel.tsx', to: 'pages/today/situationsModel', why: '看盘图上标首页同一套“情况”' },
  { from: 'pages/watch/QuickOrder.tsx', to: 'pages/portfolio/portfolioModel', why: '快捷下单的撮合说明与组合页同一句话' },
  { from: 'pages/watch/RightCards.tsx', to: 'pages/cloud/cloudModel', why: '右栏板块卡复用云图的刷新节奏和涨跌写法' },
  { from: 'pages/watch/StockToday.tsx', to: 'pages/today/situationsModel', why: '个股“今天”页签列首页同一套“情况”' },
  { from: 'pages/watch/USSecurityPage.tsx', to: 'pages/us/USPage', why: '看盘里打开美股时直接渲染美股页' },
  { from: 'pages/watch/watchTerminalModel.ts', to: 'pages/cloud/cloudModel', why: '看盘左栏解码云图的压缩数据' },
]
