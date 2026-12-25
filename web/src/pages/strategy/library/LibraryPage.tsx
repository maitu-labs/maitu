import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent } from 'react'
import { ChevronDown, ChevronRight, Plus, Wand2 } from 'lucide-react'
import { strategyApi, strategyStatApi } from '../../../api/endpoints'
import type { StrategyItem, StrategyListResp } from '../../../api/types'
import { pageHref } from '../../../navigationModel'
import { useAIConfigState } from '../../../ui/useAIConfig'
import { useConfirm, useToast } from '../../../ui/Feedback'
import { PageHeader } from '../../../ui/PageHeader'
import { ErrorState } from '../../../ui/StateViews'
import BindStrategyDialog from '../../../ui/BindStrategyDialog'
import { ActivateDialog } from '../edit/ActivateDialog'
import { Menu } from './Menu'
import { StrategyCard, type CardActions } from './StrategyCard'
import {
  FILTER_LABEL, SORT_LABEL, STAT_NOW_AFTER_MS, filterCounts, filterItems, hiddenLabel, foldText, showStatNow, sortItems, splitFolded, type LibraryFilter, type LibrarySort,
} from './libraryModel'
import { noFollowText, strategyVerdict, VERDICT_CAVEAT } from './strategyVerdict'
import './library.css'

// v6-W6（方案 6.1、附录 C）：#/strategy/library 策略库。首屏只有三样：一句话输入框、筛选行、策略卡；没有说明段落。
// 数字全部来自 GET /api/strategies；摘要还在后台计算时卡片写“正在后台计算”，并每隔几秒重取一次。
// v7-W5：数据更新后先显示上一个数据日期的摘要（“数据截至 mm-dd · 正在更新”）；排队超过 30 秒或轮询停了，卡片上给“立即计算”。

/** 句式示例：点一下填进输入框（AI 建策略页由 W4b 承接 #/strategy/new?text=…）。 */
const EXAMPLES = ['站上 120 日均线买入，跌破卖出', '大盘温度低于 30 买入，高于 70 卖出', '每月持有涨幅最高的 1 只 ETF']
const POLL_MS = 5000
const POLL_MAX = 24

function NlBox() {
  const [text, setText] = useState('')
  const ai = useAIConfigState()
  const go = (value: string) => {
    const q = value.trim()
    location.hash = pageHref('strategy-new', q ? { text: q } : undefined).slice(1)
  }
  const submit = (e: FormEvent) => { e.preventDefault(); go(text) }
  return (
    <form className="panel strat-nl" data-ux-block="strategy-nl" onSubmit={submit}>
      <div className="strat-nl-row">
        <input aria-label="用一句话描述你的策略" placeholder="用一句话描述你的策略，例如：沪深300 站上 120 日均线买入，跌破卖出，止损 8%"
          value={text} maxLength={500} onChange={(e) => setText(e.target.value)} />
        <button type="submit" className="btn btn-primary"><Wand2 className="h-4 w-4" />生成并回测</button>
      </div>
      <div className="strat-nl-foot">
        <span>试试：</span>
        {EXAMPLES.map((ex) => <button key={ex} type="button" className="strat-chip" onClick={() => setText(ex)}>{ex}</button>)}
        <span className="strat-nl-mode">
          {ai === 'yes' ? '由模型生成，服务端校验' : ai === 'no' ? <>本地规则解析（未配置模型）· <a href="#/system/settings?tab=ai">去配置</a></> : null}
        </span>
      </div>
    </form>
  )
}

export default function LibraryPage() {
  const [data, setData] = useState<StrategyListResp | null>(null)
  const [error, setError] = useState('')
  const [filter, setFilter] = useState<LibraryFilter>('all')
  const [sort, setSort] = useState<LibrarySort>('default')
  const [expanded, setExpanded] = useState(false)
  const [showHidden, setShowHidden] = useState(false)
  const [activating, setActivating] = useState<StrategyItem | null>(null)
  const [binding, setBinding] = useState<{ item: StrategyItem; trackOnly: boolean } | null>(null)
  const [polls, setPolls] = useState(0)
  const [statBusy, setStatBusy] = useState<Record<string, boolean>>({})
  const pendingSince = useRef(0)
  const [pendingForMs, setPendingForMs] = useState(0)
  const toast = useToast()
  const confirm = useConfirm()

  const load = useCallback(() => strategyApi.list(true).then(
    (r) => { setData(r); setError('') },
    (e: Error) => setError(e.message),
  ), [])
  useEffect(() => { void load() }, [load])

  const all = useMemo(() => data?.items ?? [], [data])
  const pending = all.some((it) => it.pending)
  // 记下这一轮排队从什么时候开始；到 30 秒时刷新一次，让卡片出现“立即计算”。
  useEffect(() => {
    if (!pending) { pendingSince.current = 0; setPendingForMs(0); return }
    if (!pendingSince.current) pendingSince.current = Date.now()
    const left = STAT_NOW_AFTER_MS - (Date.now() - pendingSince.current)
    if (left <= 0) { setPendingForMs(Date.now() - pendingSince.current); return }
    const t = window.setTimeout(() => setPendingForMs(Date.now() - pendingSince.current), left)
    return () => window.clearTimeout(t)
  }, [pending, data])
  const pollGaveUp = polls >= POLL_MAX
  // 摘要在后台排队计算：有 pending 的就隔几秒重取（最多约 2 分钟），新装用户不会一直看到空卡。
  useEffect(() => {
    if (!pending || polls >= POLL_MAX) return
    const t = window.setTimeout(() => { setPolls((n) => n + 1); void load() }, POLL_MS)
    return () => window.clearTimeout(t)
  }, [pending, polls, load])

  const visible = useMemo(() => all.filter((it) => !it.hidden), [all])
  const hidden = useMemo(() => all.filter((it) => it.hidden), [all])
  const counts = filterCounts(visible)
  const sorted = sortItems(filterItems(visible, filter), sort)
  const { shown, folded } = splitFolded(sorted, filter, expanded)
  const noFollow = noFollowText(sorted.map(strategyVerdict))

  const actions: CardActions = {
    onCopy: async (item) => {
      try {
        const r = await strategyApi.copy(item.key)
        location.hash = pageHref('strategy-edit', { key: r.key }).slice(1)
      } catch (e) { toast.error(e instanceof Error ? e.message : String(e)) }
    },
    onHide: async (item, next) => {
      try {
        await strategyApi.setHidden(item.key, next)
        toast.success(next ? `已隐藏「${item.name}」，可在“已隐藏”里恢复` : `已恢复「${item.name}」`)
        await load()
      } catch (e) { toast.error(e instanceof Error ? e.message : String(e)) }
    },
    onDelete: async (item) => {
      if (!await confirm({ title: `删除策略「${item.name}」`, message: '删除后不可恢复。开着跟随、还有名下持仓或待成交委托的策略不能删。', confirmText: '确认删除', danger: true })) return
      try {
        await strategyApi.remove(item.key)
        toast.success(`已删除「${item.name}」`)
        await load()
      } catch (e) { toast.error(e instanceof Error ? e.message : String(e)) } // 409 的白话原因原样显示
    },
    onActivate: (item) => setActivating(item),
    onBind: (item, trackOnly = false) => setBinding({ item, trackOnly }),
    onStatNow: async (item) => {
      setStatBusy((m) => ({ ...m, [item.key]: true }))
      try {
        const r = await strategyStatApi.computeNow(item.key)
        if (r.running) toast.info(`「${item.name}」要算几分钟，算完卡片自动换上`)
        setPolls(0)
        await load()
      } catch (e) { toast.error(e instanceof Error ? e.message : String(e)) } finally {
        setStatBusy((m) => ({ ...m, [item.key]: false }))
      }
    },
  }
  const cardProps = (it: StrategyItem) => ({ statNow: showStatNow(it, pendingForMs, pollGaveUp), statBusy: !!statBusy[it.key] })

  return (
    <div className="page" data-ux-block="strategy-library">
      <PageHeader title="策略库" page="library" actions={<div className="flex items-center gap-2">
        <Menu label={<>高级工具<ChevronDown className="h-3.5 w-3.5" /></>} className="btn h-8 px-2.5"
          items={[
            { key: 'lab', label: '参数网格', title: '批量试多组温度计参数，按样本外成绩排序', href: pageHref('strategy-tools', { tool: 'lab' }) },
            { key: 'combo', label: '母组合', title: '把几个策略按权重拼成一个组合一起回测', href: pageHref('strategy-tools', { tool: 'combo' }) },
          ]} />
        <Menu label={<><Plus className="h-4 w-4" />新建<ChevronDown className="h-3.5 w-3.5" /></>} className="btn btn-primary h-8 px-2.5"
          items={[
            { key: 'rule', label: '条件择时', title: '单只指数、股票或 ETF 的买卖条件', href: pageHref('strategy-new', { kind: 'rule' }) },
            { key: 'rotation', label: '轮动', title: '在几只 ETF 或指数之间按动量轮换', href: pageHref('strategy-new', { kind: 'rotation' }) },
            { key: 'multifactor', label: '多因子', title: '全市场多因子打分选股、定期调仓', href: pageHref('strategy-edit', { kind: 'multifactor' }) },
          ]} />
      </div>} />
      <NlBox />
      <div className="strat-filters" data-ux-block="strategy-filters">
        <div className="seg" role="group" aria-label="按来源筛选">
          {(Object.keys(FILTER_LABEL) as LibraryFilter[]).map((key) => (
            <button key={key} type="button" className={filter === key ? 'on' : ''} aria-pressed={filter === key} onClick={() => setFilter(key)}>
              {FILTER_LABEL[key]} <span className="mono">{counts[key]}</span>
            </button>
          ))}
        </div>
        <label className="strat-sort">
          <span className="sr-only">排序</span>
          <select value={sort} onChange={(e) => setSort(e.target.value as LibrarySort)} aria-label="排序">
            {(Object.keys(SORT_LABEL) as LibrarySort[]).map((key) => <option key={key} value={key}>{SORT_LABEL[key]}</option>)}
          </select>
        </label>
      </div>
      {data && sorted.length > 0 && (
        <p className="strat-note" role="note" data-ux-block="strategy-verdict-note">{noFollow && <b>{noFollow}</b>}{VERDICT_CAVEAT}</p>
      )}
      {error && <ErrorState error={error} onRetry={() => void load()} />}
      {!data && !error && <div className="panel p-5 text-sm text-[var(--ink-2)]" aria-live="polite">正在读取策略库…</div>}
      {data && shown.length === 0 && folded.length === 0 && (
        <div className="panel p-5 text-sm text-[var(--ink-2)]">
          {filter === 'ai' ? '还没有 AI 生成的策略：在上面的输入框里用一句话描述一个。' : filter === 'user' ? '还没有你自己的策略：复制一条内置策略改参数，或用上面的输入框生成一条。' : '这个分组里没有策略。'}
        </div>
      )}
      <div className="strat-grid">
        {shown.map((it) => <StrategyCard key={it.key} item={it} actions={actions} {...cardProps(it)} />)}
      </div>
      {folded.length > 0 && (
        <button type="button" className="strat-fold" aria-expanded={false} onClick={() => setExpanded(true)}>
          <ChevronRight className="h-4 w-4" />{foldText(folded)}· 展开
        </button>
      )}
      {expanded && splitFolded(sorted, filter, false).folded.length > 0 && (
        <button type="button" className="strat-fold" aria-expanded onClick={() => setExpanded(false)}>
          <ChevronDown className="h-4 w-4" />收起这些内置策略
        </button>
      )}
      {hidden.length > 0 && (
        <div className="grid gap-3">
          <button type="button" className="strat-fold" data-ux-block="strategy-hidden" aria-expanded={showHidden} onClick={() => setShowHidden((v) => !v)}>
            {showHidden ? <ChevronDown className="h-4 w-4" /> : <ChevronRight className="h-4 w-4" />}{hiddenLabel(hidden.length)} · {showHidden ? '收起' : '查看'}
          </button>
          {showHidden && <div className="strat-grid">{hidden.map((it) => <StrategyCard key={it.key} item={it} actions={actions} {...cardProps(it)} />)}</div>}
        </div>
      )}
      {binding && <BindStrategyDialog strategyKey={binding.item.key} initialMode={binding.trackOnly ? 'track' : undefined} onClose={() => setBinding(null)} onSaved={() => void load()} />}
      {activating && <ActivateDialog strategyKey={activating.key} name={activating.name} onClose={() => setActivating(null)}
        onDone={() => { setActivating(null); void load() }} />}
    </div>
  )
}
