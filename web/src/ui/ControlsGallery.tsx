import { useState } from 'react'
import type { AIInsightFact, DataHealth, TrackRecord } from '../api/types'
import { HELP, PAGE_HELP, GLOBAL_SHORTCUTS } from '../help/registry'
import { DataBannerView } from './DataBanner'
import { EmptyQuickStart } from './EmptyQuickStart'
import { EvidenceText } from './EvidenceText'
import { FlashCell } from './FlashCell'
import { HelpDrawer } from './HelpDrawer'
import { MarketList, type MarketListRow } from './MarketList'
import { PageHeader } from './PageHeader'
import { SecName } from './SecName'
import { EmptyState, MissingBlock, MissingValue } from './StateViews'
import { TerminalLayout } from './TerminalLayout'
import { Term } from './Term'
import { TrackRecordChipView } from './TrackRecordChip'
import { FilePicker } from './FilePicker'
import { HelpCard } from './HelpTip'
import { PageHelpContent, ShortcutList } from './PageHelp'
import { Panel } from './Panel'
import { Segmented } from './Segmented'
import { SettingGroup } from './SettingGroup'
import { SettingRow, SwitchRow } from './SettingRow'

/**
 * v4 P3 交互组件样例：设置页（P7）怎么拼这些组件的参考，也是组件截图与 SSR 冒烟测试的来源（controls.test.mjs）。
 * 不挂在任何路由上，不进入应用分块。帮助浮层与“这页怎么用”在这里静态展开展示。
 * v5 W1：下半部分是全部 v5 共享组件的样例（深浅色截图验收用）。样例里的数字是写死的演示值，只在这里出现，页面一律取自接口。
 */
export function ControlsGallery({ withPopover = true }: { withPopover?: boolean }) {
  const [llmTags, setLlmTags] = useState(true)
  const [push, setPush] = useState(false)
  const [perMinute, setPerMinute] = useState<'1' | '3' | '5' | '10'>('3')
  const [primary, setPrimary] = useState<'auto' | 'okx' | 'binance'>('auto')
  const overview = PAGE_HELP.overview
  return (
    <div className="grid gap-6 p-4" data-gallery="controls">
      <SettingGroup title="通知" description="开关和选项改了立即生效，提示里可以撤销。">
        <SwitchRow title="资讯自动打标" description="用 AI 给新进来的资讯打分类与重要度；没配置模型时不生效。" checked={llmTags} onChange={setLlmTags} settingKey="news.llmTags" />
        <SwitchRow title="推送到机器人" description="达到阈值的资讯同时推送到已添加的机器人渠道。" badge="出厂默认：关" checked={push} onChange={setPush} settingKey="news.push.enabled" />
        <SettingRow title="每分钟最多弹几条" description="超出的合并成一条“另有 N 条”。" settingKey="news.notify.perMinute"
          control={<Segmented aria-label="每分钟最多弹几条" value={perMinute} onChange={setPerMinute}
            options={[{ value: '1', label: '1 条' }, { value: '3', label: '3 条' }, { value: '5', label: '5 条' }, { value: '10', label: '10 条' }]} />} />
        <SettingRow title="加密行情主交易所" description="两个交易所都能连时优先用哪个。" settingKey="crypto.primary"
          control={<Segmented aria-label="加密行情主交易所" size="sm" value={primary} onChange={setPrimary}
            options={[{ value: 'auto', label: '自动' }, { value: 'okx', label: 'OKX' }, { value: 'binance', label: '币安', disabled: true }]} />} />
      </SettingGroup>

      <SettingGroup title="网络" description="访问地址与端口、允许的主机名。" save={{ onSave() {}, reason: '改了监听地址或主机名要重启才生效，改错会打不开页面，所以需要点保存。', disabled: true }}>
        <SettingRow title="监听地址" description="例如 127.0.0.1:8080；对外开放前请先设置登录口令。" badge="需重启" htmlFor="gallery-listen"
          control={<input id="gallery-listen" className="input w-48" defaultValue="127.0.0.1:8080" />} />
      </SettingGroup>

      <SettingGroup title="导入与导出" description="把自选、笔记、组合与设置打包带到另一台机器。">
        <SettingRow title="导入工作区" description="选择之前导出的 .json 文件。" control={<FilePicker accept=".json" onFiles={() => {}} />} />
        <SettingRow title="已选文件" description="选好后显示文件名与大小。" control={<FilePicker accept=".json" onFiles={() => {}} files={[{ name: 'mt-workspace-20261211.json', size: 48_213 }]} />} />
      </SettingGroup>

      <SettingGroup title="危险操作" danger description="会删除数据，操作前会再确认一次。">
        <SettingRow title="清空高频盘口库" description="删除全部 Polymarket 盘口快照，行情与持仓不受影响。" control={<button type="button" className="btn border-[var(--bad)] text-[var(--bad)]">清空…</button>} />
      </SettingGroup>

      <div className="grid gap-4 lg:grid-cols-2">
        <div className="relative">
          <Panel title="仓位建议" data-ux-block="position" helpKey="position" bodyClassName="p-4 text-sm text-[var(--ink-2)]">面板标题旁的 ⓘ：点开看这块是什么、怎么帮你买卖、数据从哪来、战绩在哪看。</Panel>
          {withPopover && <div className="help-pop" style={{ position: 'relative', marginTop: 8, marginLeft: 'auto' }} role="note"><HelpCard entry={HELP.position} /></div>}
        </div>
        <section className="panel overflow-hidden" aria-label="这页怎么用（样例）">
          <div className="panel-head border-b border-[var(--line)]"><strong>{overview.title} · 这页怎么用</strong></div>
          <div className="max-h-[420px] overflow-auto px-4 py-3">
            <p className="m-0 mb-2 text-xs text-[var(--ink-2)]">{overview.summary}</p>
            <PageHelpContent page={overview} blocks={overview.blocks.slice(0, 2).map((key) => ({ key, entry: HELP[key] }))} />
          </div>
        </section>
      </div>

      <section className="panel max-w-[560px] overflow-hidden" aria-label="快捷键（样例）">
        <div className="panel-head border-b border-[var(--line)]"><strong>快捷键与帮助（按 ?）</strong></div>
        <div className="px-4 py-3"><ShortcutList items={[...GLOBAL_SHORTCUTS, ...(PAGE_HELP.news.shortcuts ?? [])]} /></div>
      </section>

      <V5Gallery />
    </div>
  )
}

// ---- v5 共享组件样例（演示数据，只在样例页出现）----

const DEMO_FACTS: AIInsightFact[] = [
  { id: 'F1', label: '上涨家数', value: 3120, unit: '家', asOf: '2026-12-18 15:00', source: '全市场扫描' },
  { id: 'F2', label: '沪深成交额', value: 1.71e12, unit: '元', asOf: '2026-12-18 15:00', source: '交易所' },
  { id: 'F3', label: '上证指数涨跌', value: -0.52, unit: '%', asOf: '2026-12-18 15:00', source: '指数行情' },
]

const DEMO_TRACK: TrackRecord = {
  kind: 'screener', subject: 'demo', horizon: 20,
  backtest: { kind: 'screener', from: '2019-01-02', to: '2026-12-17', excess: 0.105, strategy: { name: 's', label: '方案', cagr: 0.142, totalRet: 1.8, maxDD: -0.21 }, baseline: { name: 'hs300', label: '沪深300', cagr: 0.037, totalRet: 0.3, maxDD: -0.4 } },
  live: { count: 7, n: 0, since: '2026-11-20', horizon: 20, hitRate: null, avgRet: null, avgExcess: null, maxDD: null },
  sufficient: false, verdict: 'insufficient', minSamples: 30,
}

const DEMO_HEALTH: DataHealth = {
  generatedAt: '2026-12-18T16:00:00+08:00', status: 'stale', problems: 2, critical: false, initializing: false, expected: '2026-12-18',
  domains: [
    { domain: 'float_mv', label: '全市场流通市值', group: '核心指标', status: 'stale', coverage: null, affects: [], detail: '停在 12-16', fix: { action: 'float', label: '补齐' } },
    { domain: 'north', label: '北向资金', group: '资讯与行情', status: 'missing', coverage: null, affects: [], fix: { action: 'north', label: '补齐' } },
  ],
}

const DEMO_ROWS: MarketListRow[] = [
  { id: '600519', code: '600519', name: 'XD贵州茅台', price: '1516.44', change: 2.02, flag: { reason: '演示：放量 · 有公告' } },
  { id: '601398', code: '601398', name: '工商银行', price: '8.73', change: 0.46 },
  { id: '002594', code: '002594', name: '比亚迪', price: '74.45', change: -0.19, starred: true },
  { id: '300750', code: '300750', name: '宁德时代', price: '205.30', change: -0.69 },
]

function V5Gallery() {
  const [tab, setTab] = useState('watch')
  const [active, setActive] = useState('600519')
  const [query, setQuery] = useState('')
  const [rows, setRows] = useState(DEMO_ROWS)
  const [price, setPrice] = useState(1516.44)
  const [drawer, setDrawer] = useState(false)
  const reorder = (id: string, target: string) => setRows((list) => {
    const from = list.findIndex((r) => r.id === id)
    const to = list.findIndex((r) => r.id === target)
    if (from < 0 || to < 0) return list
    const next = [...list]
    const [row] = next.splice(from, 1)
    next.splice(to, 0, row)
    return next
  })
  return (
    <div className="grid gap-4" data-gallery="v5">
      <PageHeader title="v5 共享组件" page="overview" actions={<button type="button" className="btn btn-ghost h-7 px-2 text-xs" onClick={() => setDrawer(true)}>打开帮助抽屉</button>} />
      {drawer && <HelpDrawer page="overview" onClose={() => setDrawer(false)} />}
      <DataBannerView health={DEMO_HEALTH} detailsHref="#/system/data" onFixAll={() => {}} />

      <div className="grid gap-4 lg:grid-cols-2">
        <Panel title="摘要（EvidenceText）" meta="12-18 收盘" helpKey="today-brief" bodyClassName="p-3">
          <EvidenceText headline="上涨 3,120 家[F1]，沪深成交额 1.71 万亿元[F2]。" points={['上证指数 −0.52%[F3]，涨多跌少。']} facts={DEMO_FACTS}
            basis={{ cites: ['F1', 'F2', 'F3'], mode: 'rule' }} />
        </Panel>
        <Panel title="术语与出处（Term）" meta="L1 悬停" bodyClassName="grid gap-2 p-3 text-[13px]">
          <p className="m-0">术语：<Term k="peTTM">PE(TTM)</Term> 23.1 · <Term k="volumeRatio">量比</Term> 1.01 · <Term k="luld">LULD</Term></p>
          <p className="m-0">出处：成交额 <Term kind="source" label="沪深成交额" value="1.71 万亿元" asOf="2026-12-18 15:00" source="交易所">1.71 万亿元</Term></p>
          <p className="m-0">单格缺失：股息率 <MissingValue reason="财报未披露分红" /></p>
          <p className="m-0">跳价闪烁：<FlashCell value={price} className="mono px-1">{price.toFixed(2)}</FlashCell>{' '}
            <button type="button" className="btn btn-ghost h-6 px-2 text-xs" onClick={() => setPrice((p) => +(p + 0.5).toFixed(2))}>涨</button>
            <button type="button" className="btn btn-ghost h-6 px-2 text-xs" onClick={() => setPrice((p) => +(p - 0.5).toFixed(2))}>跌</button></p>
        </Panel>
        <Panel title="名称 + 代码（SecName）" meta="前缀拆标签" bodyClassName="grid gap-2 p-3 text-[13px]">
          <SecName code="600519" name="XD贵州茅台" href="#/watch/stock/600519" />
          <SecName code="688981" name="N中芯" />
          <SecName code="AAPL" name="Apple Inc. - Common Stock" kind="us" />
          <div className="w-28"><SecName code="600519" name="贵州茅台" layout="stack" /></div>
        </Panel>
        <Panel title="战绩徽章（TrackRecordChip）" meta="紧凑 / 完整" bodyClassName="grid justify-items-start gap-2 p-3">
          <TrackRecordChipView data={DEMO_TRACK} compact />
          <TrackRecordChipView data={DEMO_TRACK} />
        </Panel>
        <Panel title="缺数据与空状态" meta="MissingBlock / EmptyState" bodyClassName="grid gap-2">
          <MissingBlock reason="东财超时，资金流停在 12-16" action={{ label: '去修复', href: '#/system/data' }} />
          <EmptyState title="还没有美股自选" action={{ label: '搜索美股', onClick: () => {} }} />
          <EmptyQuickStart items={[{ key: 'QQQ', label: 'QQQ', onClick: () => {} }, { key: 'NVDA', label: 'NVDA', onClick: () => {} }]} label="演示候选" />
        </Panel>
        <Panel title="副标题超长（开发环境控制台告警）" subtitle="这是一句故意写长的副标题，用来演示开发环境下控制台里的告警" bodyClassName="p-3 text-xs text-[var(--ink-2)]">
          subtitle 是 meta 的旧名，照常显示；超过 12 个字时开发环境在控制台告警。
        </Panel>
      </div>

      <div className="h-[680px] overflow-hidden rounded-lg border border-[var(--line)]">
        <TerminalLayout storageKey="gallery"
          left={<MarketList rows={rows} activeId={active} onSelect={(r) => setActive(r.id)} onStar={() => {}} onReorder={reorder}
            tabs={[{ key: 'watch', label: '自选', count: rows.length }, { key: 'hold', label: '持仓' }, { key: 'recent', label: '最近' }]} tab={tab} onTabChange={setTab}
            search={{ value: query, onChange: setQuery, placeholder: '筛选自选或输入代码添加' }} footer="演示：自选等权 +0.41%" aria-label="自选" />}
          main={<div className="grid h-full place-items-center text-xs text-[var(--ink-3)]">中间：报价头 + 图表（{active}）</div>}
          right={<div className="p-3 text-xs text-[var(--ink-3)]">右栏 268：五档 / 逐笔 / 实况卡片</div>}
          bottomBar={<div className="flex gap-3 text-xs"><strong>概况</strong><span className="text-[var(--ink-2)]">财务估值</span><span className="text-[var(--ink-2)]">资讯事件</span></div>}
          bottom={<p className="m-0 p-3 text-xs text-[var(--ink-2)]">下方面板：拖动上边的分隔条，或聚焦后按 ↑↓ / 回车，在 216 ↔ 440 之间切换。</p>} />
      </div>
    </div>
  )
}
