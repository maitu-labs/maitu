import { signedPct } from './fmt'
import { findPreset } from './screenerPresets'
import { benchmarkGapNote, portfolioBenchmark } from './pages/portfolio/portfolioView'
import type { BtResult, ComboMetrics, ComboResult, CustomMetrics, MultiFactorResult, PortfolioAnalysis, ResearchBrief, YearlyStat } from './api'
import type { ReportSection, ResearchDocument } from './ResearchReport'

const fmt = (value?: number | null, digits = 2) => value == null || !Number.isFinite(value) ? '—' : value.toFixed(digits)
const range = (from: string, to: string) => `${from} 至 ${to}`

function yearlySection(yearly: YearlyStat[], benchmark = '基准'): ReportSection[] {
  return yearly?.length ? [{ title: '分年度收益', table: {
    columns: ['年度', '收益', benchmark, '超额', '最大回撤'],
    rows: yearly.map(row => [row.year, signedPct(row.return), signedPct(row.benchmark), signedPct(row.excess), signedPct(row.maxDD)]),
  } }] : []
}

export function marketBriefDocument(brief: ResearchBrief): ResearchDocument {
  return {
    title: '盘后投研简报', filename: `盘后投研简报-${brief.date}`,
    meta: [`行情日期 ${brief.date} · ${brief.modelUsed ? '模型整理' : '规则简报'}`],
    sections: [
      ...(brief.narrative ? [{ title: '市场解读', paragraphs: brief.narrative.split(/\r?\n/).filter(Boolean) }] : []),
      ...brief.sections.map(section => ({ title: section.title, bullets: section.lines })),
    ],
  }
}

export function temperatureReport(result: BtResult, visible: string[], paramsVersion: string): ResearchDocument {
  return {
    title: '大盘温度回测报告', filename: `大盘温度回测-${result.to}`,
    meta: [`回测区间 ${range(result.from, result.to)} · ${result.days} 个交易日`, `参数版本 ${paramsVersion}${result.config?.split ? ` · 样本外起始日 ${result.config.split}` : ''}`],
    sections: [{ title: '策略表现', table: {
      columns: ['策略', '累计收益', '年化收益', '最大回撤', '持仓比例', '换仓次数'],
      rows: result.strategies.filter(strategy => !visible.length || visible.includes(strategy.name)).map(strategy => [strategy.label, signedPct(strategy.totalRet), signedPct(strategy.cagr), signedPct(strategy.maxDD), signedPct(strategy.exposure), String(strategy.switches)]),
    } }],
  }
}

export function strategyReport(title: string, name: string, result: { summary: CustomMetrics; inSample?: CustomMetrics; outSample?: CustomMetrics; yearly: YearlyStat[] }): ResearchDocument {
  const metrics = (['全区间', '样本内', '样本外'] as const).map((label, i) => ({ label, data: [result.summary, result.inSample, result.outSample][i] }))
  return {
    title, filename: `${title}-${result.summary.to}`,
    meta: [name || '未命名策略', `回测区间 ${range(result.summary.from, result.summary.to)} · ${result.summary.days} 个交易日`],
    sections: [{ title: '样本表现', table: {
      columns: ['样本', '区间', '累计收益', '年化收益', '最大回撤', '夏普', '基准收益'],
      rows: metrics.flatMap(({ label, data }) => data ? [[label, range(data.from, data.to), signedPct(data.totalRet), signedPct(data.cagr), signedPct(data.maxDD), fmt(data.sharpe), signedPct(data.benchRet)]] : []),
    } }, ...yearlySection(result.yearly)],
  }
}

export function comboReport(result: ComboResult): ResearchDocument {
  const members = result.members.map(member => member.name)
  const metrics: [string, ComboMetrics | undefined][] = [['全区间', result.summary], ['样本内', result.inSample], ['样本外', result.outSample]]
  return {
    title: '多策略组合回测报告', filename: `多策略组合回测-${result.summary.to}`,
    meta: [`回测区间 ${range(result.summary.from, result.summary.to)} · ${result.dates.length} 个共同交易日`, `样本外起始日 ${result.split} · 再平衡 ${result.rebalances} 次`],
    sections: [{ title: '样本表现', table: {
      columns: ['样本', '区间', '累计收益', '年化收益', '最大回撤', '夏普'],
      rows: metrics.flatMap(([label, data]) => data ? [[label, range(data.from, data.to), signedPct(data.totalRet), signedPct(data.cagr), signedPct(data.maxDD), fmt(data.sharpe)]] : []),
    } }, { title: '子策略日收益相关性', table: {
      columns: ['子策略', ...members], rows: members.map((member, i) => [member, ...result.correlation[i].map(value => fmt(value))]),
    } }, ...yearlySection(result.yearly, `对照 ${result.comparison.benchmarkMember}`)],
  }
}

export function portfolioReport(analysis: PortfolioAnalysis, trialName?: string): ResearchDocument {
  const { portfolio, result } = analysis
  const rebalance = { none: '买入持有', monthly: '按月', quarterly: '按季', yearly: '按年', threshold: '阈值再平衡' }[result.rebalance ?? 'none'] ?? '买入持有'
  const sections: ReportSection[] = [{ title: '组合与基准', table: {
    columns: ['对象', '累计收益', '年化收益', '年化波动', '最大回撤', '夏普'],
    rows: [{ label: '组合', data: result.stats }, { label: portfolioBenchmark, data: result.bench }].map(({ label, data }) => [label, signedPct(data?.totalRet), signedPct(data?.cagr), signedPct(data?.vol), signedPct(data?.maxDD), fmt(data?.sharpe)]),
  } }, { title: '持仓与贡献', table: {
    columns: ['标的', '目标权重', '期末权重', '收益贡献', '本地行情区间'],
    rows: result.assets.map(asset => [asset.label, signedPct(asset.weight), signedPct(asset.endWeight), signedPct(asset.contribution), range(asset.first, asset.last)]),
  } }]
  if (result.years?.length) sections.push({ title: '分年度收益', table: {
    columns: ['年度', '组合', portfolioBenchmark, '超额'], rows: result.years.map(y => [y.year, signedPct(y.ret), signedPct(y.bench), signedPct(y.excess)]),
  } })
  if (result.dca) sections.push({ title: '定投分析', table: {
    columns: ['月投入（元）', '期数', '累计本金（元）', '期末价值（元）', '定投收益', portfolioBenchmark],
    rows: [[fmt(result.dca.monthly), String(result.dca.months), fmt(result.dca.invested), fmt(result.dca.finalValue), signedPct(result.dca.totalRet), signedPct(result.dca.benchRet)]],
  } })
  if (result.benchGap) sections.push({ title: '对照数据', bullets: [benchmarkGapNote(result.benchGap)] })
  if (result.missing?.length || result.note) sections.push({ title: '数据说明', bullets: [...(result.missing?.length ? [`缺少行情 ${result.missing.join('、')}`] : []), ...(result.note ? [result.note] : [])] })
  return {
    title: '组合分析报告', filename: `组合分析-${result.to}`,
    meta: [`${portfolio.name}${trialName ? ` · ${trialName}权重试算` : ''}`, `分析区间 ${range(result.from, result.to)} · ${rebalance}${result.rebalances ? ` · 再平衡 ${result.rebalances} 次` : ''}`],
    sections,
  }
}

// P10-C2：多因子截面回测摘要（供 AI 挑刺评审）。
export function multiFactorReport(result: MultiFactorResult): ResearchDocument {
  const s = result.summary
  const spec = result.spec
  const preset = spec.presetId && findPreset(spec.presetId)
  const weights = Object.entries(spec.weights ?? {}).map(([key, weight]) => `${key}×${weight}`).join('、')
  return {
    title: '多因子截面回测报告', filename: `多因子回测-${spec.to}`,
    meta: [`回测区间 ${range(spec.from, spec.to)} · ${spec.rebalance} 调仓 ${result.rebalances.length} 次 · Top${spec.topN} ${spec.weighting === 'inv_vol' ? '逆波动加权' : '等权'}`,
      `${preset ? `「${preset.name}」原排序 · ${preset.desc}` : `因子权重 ${weights || '—'}`} · 剔除 ST ${spec.excludeST ? '是' : '否'} · 行业上限 ${spec.maxPerIndustry || '不限'} · 成本 ${spec.costBps}bp + 印花税 ${spec.stampDutyBps}bp`],
    sections: [{ title: '组合表现', table: {
      columns: ['累计收益', '年化收益', '年化波动', '最大回撤', '夏普', '信息比率', '年化换手', '累计成本', '沪深300 全收益（含分红）年化', '超额年化'],
      rows: [[signedPct(s.totalRet), signedPct(s.cagr), signedPct(s.vol), signedPct(s.maxDD), fmt(s.sharpe), fmt(s.infoRatio), fmt(s.annualTurnover), signedPct(s.totalCost), signedPct(s.benchCAGR), signedPct(s.excessCAGR)]],
    } }, ...yearlySection(result.yearly, '沪深300 全收益（含分红）')],
  }
}
