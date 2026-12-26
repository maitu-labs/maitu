import { lazy, Suspense, useCallback, useEffect, useRef, useState } from 'react'
import { ArrowLeft, Copy, MoreHorizontal, Pencil, Save, Wand2 } from 'lucide-react'
import { draftApi, strategyApi, strategySpecBody } from '../../../api/endpoints'
import type { SimBindingMode } from '../../../api'
import type { CustomSpec, FullParams, MultiFactorSpec, RotationSpec, StrategyItem, StrategyKind } from '../../../api/types'
import type { BacktestTarget } from '../backtest/backtestRoute'
import { pageHref } from '../../../navigationModel'
import { useConfirm, useToast } from '../../../ui/Feedback'
import { HelpTip } from '../../../ui/HelpTip'
import { SecName } from '../../../ui/SecName'
import { ErrorState } from '../../../ui/StateViews'
import BindStrategyDialog from '../../../ui/BindStrategyDialog'
import StrategyCheckCard, { normalizeCheck } from '../../../ui/StrategyCheckCard'
import { Menu, type MenuItem } from '../library/Menu'
import { liveText } from '../library/libraryModel'
import { ActivateDialog } from './ActivateDialog'
import { ComparePanel } from './ComparePanel'
import { NEW_NAME, SOURCE_TAG, shortVersion, specChanged, type WorkbenchEdit } from './editModel'
import { findPreset } from '../../../screenerPresets'
import '../library/library.css'

// v6-W6（方案 6.2）：策略编辑页。四种 kind 共用一个页头（名称、类型、来源、版本、首页在用、复制并修改、保存、设为首页在用、
// 上模拟盘跟踪），下面是各自原有的工作台；工作台只去掉了模板区、已保存下拉和自己的保存按钮，回测请求的参数和默认值不动。
const ThermoWorkbench = lazy(() => import('../backtest/Backtest').then((m) => ({ default: m.ThermoWorkbench })))
const CustomStrategy = lazy(() => import('../backtest/CustomStrategy'))
const RotationStrategy = lazy(() => import('../backtest/RotationStrategy'))
const MultiFactorBacktest = lazy(() => import('../backtest/MultiFactorBacktest'))

/** 旧地址带进来的预填（只给新建用）：自定义回测的标的、轮动池、选股带来的多因子条件。 */
export type EditorPrefill = { target?: BacktestTarget; pool?: string[]; mf?: Partial<MultiFactorSpec> }

/**
 * 体检卡的挂载位置（方案 6.2“体检”）：W4b 的 ui/StrategyCheckCard，显示 strategy_stat 里落库的结果（随卡片摘要每个数据日重算）。
 * 条件择时、轮动可以“重新体检”（按库里这一版重算并落库）；温度计不做体检，卡片写明原因；多因子体检在后台算，缺少结论时可以再次请求。
 */
function CheckSection({ item, dirty, onChecked }: { item: StrategyItem; dirty: boolean; onChecked: () => void }) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState(!item.pending && !item.check ? item.backtest?.checkError ?? '' : '')
  const [fresh, setFresh] = useState<ReturnType<typeof normalizeCheck>>()
  const check = fresh ?? normalizeCheck(item.check)
  const [waiting, setWaiting] = useState(item.kind === 'multifactor' && !!item.pending && !item.check)
  const [progress, setProgress] = useState('')
  useEffect(() => {
    if (!waiting) return
    const controller = new AbortController()
    let timer: ReturnType<typeof setTimeout>
    const timeout = setTimeout(() => {
      controller.abort()
      setWaiting(false)
      setError('后台仍在处理，请稍后再查看')
    }, 300_000)
    const poll = async () => {
      try {
        const r = await strategyApi.checkState(item.key, controller.signal)
        if (controller.signal.aborted) return
        if (r.specVersion !== item.specVersion) throw new Error('策略已修改，请重新打开')
        if (r.state === 'failed') throw new Error(r.reason)
        if (r.state === 'done') {
          setFresh(normalizeCheck(r.check))
          setWaiting(false)
          return
        }
        setProgress(r.reason)
        timer = setTimeout(poll, 3000)
      } catch (e) {
        if (controller.signal.aborted) return
        setWaiting(false)
        setError(e instanceof Error ? e.message : String(e))
      }
    }
    timer = setTimeout(poll, 1500)
    return () => { controller.abort(); clearTimeout(timer); clearTimeout(timeout) }
  }, [waiting, item.key, item.specVersion])
  const checkable = item.kind === 'rule' || item.kind === 'rotation' || (item.kind === 'multifactor' && !check)
  const recheck = async () => {
    setBusy(true)
    setError('')
    try {
      const result = await draftApi.check({ key: item.key })
      if (result.pending) {
        setProgress(result.reason ?? '体检已排队')
        setWaiting(true)
      } else if (item.kind === 'multifactor') {
        setFresh(normalizeCheck(result))
      } else onChecked()
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }
  // 体检按库里保存的这一版算：有未保存改动时不让点，免得以为体检的是屏幕上正在改的参数（Fable 评审建议）。
  const action = checkable && !busy && !waiting && !error
    ? (dirty
      ? <button type="button" className="btn btn-sm" data-action="recheck" disabled title="体检按保存后的这一版算，先保存再体检">先保存再体检</button>
      : <button type="button" className="btn btn-sm" data-action="recheck" onClick={() => void recheck()}>重新体检</button>)
    : undefined
  return (
    <StrategyCheckCard help check={check} loading={busy || waiting} progress={waiting ? progress : undefined} error={error} onRetry={checkable && !dirty ? () => void recheck() : undefined}
      note={[check?.dataTo && '体检截至 ' + check.dataTo, dirty && check && '仅适用于已保存的版本'].filter(Boolean).join(' · ')}
      action={action} />
  )
}

function LiveSection({ item, onBind }: { item: StrategyItem; onBind?: (mode: SimBindingMode) => void }) {
  const live = item.live
  const text = liveText(live)
  return (
    <section className="panel p-3 text-sm" data-ux-block="strategy-live" aria-label="上线记录">
      <div className="flex flex-wrap items-center gap-2">
        <strong>上线记录</strong>
        <HelpTip helpKey="strategy-live" label="上线记录" />
        {item.bindings?.length && !live?.tracking ? <span>已在跟踪</span> : !live?.tracking
          ? <span className="text-[var(--ink-2)]">还没有开始记录 · <button type="button" className="text-[var(--accent)] underline-offset-2 hover:underline" data-action="track-only" disabled={!onBind} onClick={() => onBind?.('track')}>{onBind ? '开始只记录' : '先保存再记录'}</button></span>
          : <span className="text-[var(--ink-2)]" data-evidence="live">
            {live.since ? `上线以来（${live.since} 起）` : '上线以来'} · 已记录 {live.recorded ?? 0} · 到期 {live.matured ?? 0}/{live.minSamples || 30}
            {live.firstDue && (live.matured ?? 0) < (live.minSamples || 30) ? ` · 首批约 ${live.firstDue.slice(5)} 到期` : ''}
            {text === '跑赢' || text === '跑输' ? ` · ${text}` : ''}
          </span>}
      </div>
    </section>
  )
}

export default function StrategyEditor({ strategyKey, newKind, prefill, embedded = false }: {
  strategyKey?: string
  newKind?: StrategyKind
  prefill?: EditorPrefill
  /** 嵌在旧的“策略回测”页里时，名称用 h2（页面已有 h1）。 */
  embedded?: boolean
}) {
  const [item, setItem] = useState<StrategyItem | null>(null)
  const [error, setError] = useState('')
  const [name, setName] = useState(() => newKind ? findPreset(prefill?.mf?.presetId ?? '')?.name ?? NEW_NAME[newKind] : '')
  const [editingName, setEditingName] = useState(!strategyKey)
  const [dirty, setDirty] = useState(false)
  const [saving, setSaving] = useState(false)
  const [activating, setActivating] = useState(false)
  // v6-W7：“上模拟盘跟踪”“开始只记录”打开 W1b 的绑定对话框（在对话框里选账户、资金上限和方式）。
  const [binding, setBinding] = useState<SimBindingMode | null>(null)
  // 工作台第一次回测回来以后才放对比面板去算（两边不并行，省内存；Fable 评审第 6 条）。多因子不自动回测，直接放行。
  const [benchSettled, setBenchSettled] = useState(false)
  const onSettled = useCallback(() => setBenchSettled(true), [])
  const baseline = useRef<unknown>(undefined)
  const current = useRef<unknown>(undefined)
  const toast = useToast()
  const confirm = useConfirm()

  const load = useCallback(async (key: string) => {
    try {
      const r = await strategyApi.get(key)
      setItem(r)
      setName(r.name)
      setError('')
      return r
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
      return null
    }
  }, [])
  useEffect(() => { if (strategyKey) void load(strategyKey) }, [strategyKey, load])

  const kind: StrategyKind | undefined = item?.kind ?? (strategyKey ? undefined : newKind)
  const readOnly = item ? !item.editable : false
  const isNew = !strategyKey
  const nameDirty = !!item && name.trim() !== item.name
  const canSave = isNew || (!!item?.editable && (dirty || nameDirty))

  const onSpec = useCallback((spec: unknown) => {
    current.current = spec
    if (baseline.current === undefined) baseline.current = spec
    setDirty(specChanged(baseline.current, spec))
  }, [])

  const specBody = (spec: unknown) => strategySpecBody(kind!, spec)
  const go = (key: string) => { location.hash = pageHref('strategy-edit', { key }).slice(1) }

  const save = async () => {
    const nm = name.trim()
    if (!nm) { toast.error('请先填写策略名称'); setEditingName(true); return }
    if (!kind || current.current === undefined) return
    setSaving(true)
    try {
      if (isNew) {
        const r = await strategyApi.create({ kind, name: nm, spec: specBody(current.current) })
        toast.success(`已保存「${nm}」，在策略库的“我的”里`)
        go(r.key)
        return
      }
      const r = await strategyApi.update(item!.key, { name: nm, ...(dirty ? { spec: specBody(current.current) } : {}) })
      baseline.current = current.current
      setDirty(false)
      setItem(r.strategy)
      setName(r.strategy.name)
      setEditingName(false)
      toast.success(`已保存「${nm}」`)
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e))
    } finally {
      setSaving(false)
    }
  }

  const saveAs = async () => {
    if (!kind || current.current === undefined || !item) return
    const nm = `${name.trim() || item.name}（另存）`.slice(0, 40)
    setSaving(true)
    try {
      // 先走服务端的复制（AI 来源的副本仍记为 AI，来历链不断），再把当前改动写进副本。
      const r = await strategyApi.copy(item.key, nm)
      if (dirty) await strategyApi.update(r.key, { spec: specBody(current.current) })
      toast.success(`已另存为「${nm}」`)
      go(r.key)
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e))
    } finally {
      setSaving(false)
    }
  }

  const copy = async () => {
    if (!item) return
    try {
      const r = await strategyApi.copy(item.key)
      toast.success(`已复制为「${r.strategy.name}」，现在可以改参数`)
      go(r.key)
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e))
    }
  }

  const setHidden = async (hidden: boolean) => {
    if (!item) return
    try {
      await strategyApi.setHidden(item.key, hidden)
      toast.success(hidden ? '已隐藏：不再出现在策略库和对比候选里，可在“已隐藏”里恢复' : '已取消隐藏')
      await load(item.key)
    } catch (e) { toast.error(e instanceof Error ? e.message : String(e)) }
  }

  const remove = async () => {
    if (!item) return
    if (!await confirm({ title: `删除策略「${item.name}」`, message: '删除后不可恢复。开着跟随、还有名下持仓或待成交委托的策略不能删。', confirmText: '确认删除', danger: true })) return
    try {
      await strategyApi.remove(item.key)
      toast.success(`已删除「${item.name}」`)
      location.hash = pageHref('library').slice(1)
    } catch (e) { toast.error(e instanceof Error ? e.message : String(e)) } // 409 的白话原因原样显示
  }

  if (strategyKey && error && !item) {
    return (
      <div className="grid gap-3" data-ux-block="strategy-edit">
        <a className="inline-flex items-center gap-1 text-sm" href={pageHref('library')}><ArrowLeft className="h-4 w-4" />策略库</a>
        <ErrorState error={error} onRetry={() => void load(strategyKey)} />
      </div>
    )
  }
  if (strategyKey && !item) return <div className="panel p-5 text-sm text-[var(--ink-2)]" data-ux-block="strategy-edit" aria-live="polite">正在打开策略…</div>
  if (!kind) return null

  const menu: MenuItem[] = []
  if (item && item.copyable && item.editable) menu.push({ key: 'copy', label: '复制一份', onSelect: () => void copy() })
  if (item) menu.push(item.hidden
    ? { key: 'unhide', action: 'unhide', label: '取消隐藏', onSelect: () => void setHidden(false) }
    : { key: 'hide', action: 'hide', label: '隐藏', onSelect: () => void setHidden(true) })
  if (item && item.source !== 'builtin') menu.push({ key: 'delete', action: 'delete', label: '删除', danger: true, onSelect: () => void remove() })
  // v11 P5：高级工具从策略库右上角收到这里，新建策略时也有。
  menu.push(
    { key: 'lab', action: 'tool-lab', divided: true, label: '参数网格', title: '批量试多组温度计参数，按样本外成绩排序', href: pageHref('strategy-tools', { tool: 'lab' }) },
    { key: 'combo', action: 'tool-combo', label: '母组合', title: '把几个策略按权重拼成一个组合一起回测', href: pageHref('strategy-tools', { tool: 'combo' }) },
  )

  const subject = `「${name.trim() || item?.name || NEW_NAME[kind]}」`
  const Heading = embedded ? 'h2' : 'h1'
  const canActivate = !!item && item.kind === 'thermo' && item.homeable && !item.home
  // 一句话建策略只生成条件择时和轮动；外部插件策略不走规则解析（方案 4.1）。
  const canRefine = !!item && (item.kind === 'rule' || item.kind === 'rotation') && !(item.spec as { plugin?: string } | undefined)?.plugin

  const edit = <T,>(): WorkbenchEdit<T> => ({
    spec: item?.spec as T | undefined,
    readOnly,
    onSpec: onSpec as (spec: T) => void,
    subject,
    onSettled,
    compare: item ? <ComparePanel self={item} dirty={dirty} enabled={benchSettled || kind === 'multifactor'} /> : undefined,
  })
  const workbenchKey = item?.key ?? `new:${kind}`
  const customId = item?.key.startsWith('cs:') ? Number(item.key.slice(3)) : undefined

  return (
    <div className="grid gap-3" data-ux-block="strategy-edit">
      <header className="panel strat-edit-head">
        <div className="strat-edit-title">
          <a className="inline-flex items-center gap-1 text-sm no-underline" href={pageHref('library')}><ArrowLeft className="h-4 w-4" />策略库</a>
          {editingName && (isNew || item?.editable)
            ? <input aria-label="策略名称" value={name} maxLength={40} placeholder="策略名称" onChange={(e) => setName(e.target.value)} autoFocus={!isNew} />
            : <Heading data-strategy-name>{name || item?.name}</Heading>}
          {!editingName && item?.editable && (
            <button type="button" className="btn btn-ghost h-7 px-1.5" aria-label="改名称" title="改名称" onClick={() => setEditingName(true)}><Pencil className="h-3.5 w-3.5" /></button>
          )}
          <span className="tag tag-muted">{item?.kindLabel ?? { thermo: '大盘择时', rule: '条件择时', rotation: '轮动', multifactor: '多因子' }[kind]}</span>
          <span className={`tag ${item?.source === 'builtin' ? 'tag-muted' : 'tag-cold'}`}>{isNew ? '新建 · 未保存' : SOURCE_TAG[item!.source] ?? item!.source}</span>
          {item && <span className="text-xs text-[var(--ink-3)] mono" title={`版本 ${item.specVersion}`}>版本 {shortVersion(item.specVersion)}</span>}
          <HelpTip helpKey="strategy-edit" label="策略编辑页" />
          {item?.home && <span className="tag tag-ok">● 首页在用</span>}
          <div className="strat-edit-actions">
            {(dirty || nameDirty) && <span className="text-xs text-[var(--warn)]">有未保存的改动</span>}
            {item && !item.editable && item.copyable && (
              <button type="button" className="btn btn-primary h-8 px-3" data-action="copy" onClick={() => void copy()}><Copy className="h-4 w-4" />复制并修改</button>
            )}
            {(isNew || item?.editable) && (
              <button type="button" className="btn btn-primary h-8 px-3" data-action="save" disabled={saving || !canSave} onClick={() => void save()}>
                <Save className="h-4 w-4" />{saving ? '正在保存…' : '保存'}
              </button>
            )}
            {item?.editable && <button type="button" className="btn h-8 px-3" disabled={saving} onClick={() => void saveAs()}>另存为</button>}
            {canActivate && (
              <button type="button" className="btn h-8 px-3" data-action="activate" disabled={dirty}
                title={dirty ? '先保存，再设为首页在用（首页用的是保存后的这一版）' : '首页仓位建议、持仓页按首页建议调仓、收盘推送都会按这套参数算'}
                onClick={() => setActivating(true)}>设为首页在用</button>
            )}
            {/* 方案 6.2：“用一句话修改”打开一句话建策略页并带上这条策略（?base=<key>）；有未保存改动时先保存，免得带过去的是旧版本。 */}
            {canRefine && (dirty
              ? <button type="button" className="btn h-8 px-3" data-action="refine" disabled title="先保存，再用一句话修改（带过去的是保存后的这一版）"><Wand2 className="h-4 w-4" />用一句话修改</button>
              : <a className="btn h-8 px-3 no-underline" data-action="refine" href={pageHref('strategy-new', { base: item!.key })} title="在这条策略上用一句话修改，生成新版本并和原来的比较"><Wand2 className="h-4 w-4" />用一句话修改</a>)}
            {item && <button type="button" className="btn h-8 px-3" data-action="bind" disabled={dirty} onClick={() => setBinding('proposal')} title={dirty ? '先保存修改，再按这一版试算或跟踪' : '选模拟账户、资金上限和方式（只记录 / 提案审批 / 自动模拟）'}>{dirty ? '先保存再跟踪' : item.bindings?.length ? '修改跟踪' : '上模拟盘跟踪'}</button>}
            <Menu label={<MoreHorizontal className="h-4 w-4" aria-label="更多操作" />} title="更多操作" items={menu} />
          </div>
        </div>
        {item && (
          <dl className="strat-edit-facts">
            <div data-ux-block="strategy-rule"><dt>规则</dt><dd>{item.summary}</dd></div>
            {item.formula && <div data-ux-block="strategy-formula"><dt>公式</dt><dd><code>{item.formula}</code></dd></div>}
            {item.target?.code && <div><dt>标的</dt><dd><SecName code={item.target.code} name={item.target.name} /></dd></div>}
            {item.execution && <div><dt>成交</dt><dd>{item.execution}</dd></div>}
            {item.origin?.type === 'ai' || item.origin?.text
              ? <div><dt>来历</dt><dd className="break-words">
                {item.origin?.text && <>原话：“{item.origin.text}”</>}
                {item.origin?.model && <> · 模型 {item.origin.model}</>}
                {item.origin?.generatedAt && <> · 生成于 {item.origin.generatedAt.slice(0, 10)}</>}
                {item.origin?.dataTo && <> · 数据截至 {item.origin.dataTo}</>}
              </dd></div>
              : null}
          </dl>
        )}
        {item?.homeStale && (
          <p className="strat-edit-note">首页在用的是这条策略的上一版{canActivate && !dirty ? <> · <button type="button" className="text-[var(--accent)] underline-offset-2 hover:underline" onClick={() => setActivating(true)}>把这一版设为首页在用</button></> : ''}</p>
        )}
      </header>
      <Suspense fallback={<div className="panel muted p-5">正在加载工作台…</div>}>
        {kind === 'thermo' ? <ThermoWorkbench key={workbenchKey} edit={edit<FullParams>()} signalLine={item?.key === 'builtin:thermo-signal'} />
          : kind === 'rule' ? <CustomStrategy key={workbenchKey} edit={edit<CustomSpec>()} initialTarget={isNew ? prefill?.target : undefined} customId={customId} />
            : kind === 'rotation' ? <RotationStrategy key={workbenchKey} edit={edit<RotationSpec>()} initialPool={isNew ? prefill?.pool : undefined} customId={customId} />
              : <MultiFactorBacktest key={workbenchKey} edit={edit<MultiFactorSpec>()} prefill={isNew ? prefill?.mf : undefined} />}
      </Suspense>
      {item && <CheckSection key={item.key + item.specVersion} item={item} dirty={dirty || nameDirty} onChecked={() => void load(item.key)} />}
      {item && <LiveSection item={item} onBind={dirty ? undefined : setBinding} />}
      {binding && item && !dirty && <BindStrategyDialog strategyKey={item.key} preferredAccountId={item.bindings?.[0]?.accountId}
        specVersion={item.specVersion} initialMode={binding} onClose={() => setBinding(null)} onSaved={() => void load(item.key)} />}
      {activating && item && <ActivateDialog strategyKey={item.key} name={item.name} onClose={() => setActivating(false)}
        onDone={() => { setActivating(false); void load(item.key) }} />}
    </div>
  )
}
