import { Fragment, lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { ArrowLeft, Sparkles } from 'lucide-react'
import { api, draftApi, strategyApi } from '../../../api/endpoints'
import type { CustomSpec, RotationSpec, SimBindingMode, StrategyIndex } from '../../../api/types'
import { pageHref } from '../../../navigationModel'
import { useToast } from '../../../ui/Feedback'
import { PageHeader } from '../../../ui/PageHeader'
import StrategyCheckCard from '../../../ui/StrategyCheckCard'
import BindStrategyDialog from '../../../ui/BindStrategyDialog'
import { compareDraft, periodText } from './draftComparison'
import type { DraftReviewRequest } from './DraftReviewModal'
import { RotationEditor, RuleEditor } from './DraftRules'
import {
  baseSaveState, defaultDraftName, draftUnsupported, type DraftUnsupported, busyText, conclusionParts, editorCollapsed, nextSeq, saveLabel, saveRequest, DRAFT_CHIPS, EDIT_DEBOUNCE_MS, isRotation, MAX_TEXT, modeText, parseDraftQuery,
  pct, pushVersion, specDiff, versionFromEdit, versionCells, versionFromDraft, versionFromStrategy, versionVia, type DraftSpec, type DraftVersion,
} from './draftModel'
import './draft.css'

// v6-W4b（方案 6.3）：#/strategy/new 一句话建策略。一页完成：左边描述 + 规则片，右边回测 + 体检 + 版本对比，底部保存。
// 生成走 W4a 的 /api/ai/strategy-draft（规则解析优先，识别不全且配了模型才问模型）；回测用现有引擎；体检只在回测成功后跑。
// AI 说明和原话一律按纯文本显示。页面不显示模型密钥和接口地址。

const DraftChart = lazy(() => import('./DraftChart'))
// v7-W5：挑刺弹窗（按需加载）；写完后每条修改建议一个“按这条改”。
const DraftReviewModal = lazy(() => import('./DraftReviewModal'))

function readQuery() {
  return parseDraftQuery(location.hash.split('?')[1] ?? '')
}

type Usage = { configured: boolean; model?: string; used: number; limit: number }
type Busy = 'generating' | 'refining' | null
const errText = (e: unknown) => (e instanceof Error ? e.message : String(e))

export default function DraftPage() {
  const [query, setQuery] = useState(readQuery)
  const [text, setText] = useState(() => query.text || (query.kind === 'rotation' ? DRAFT_CHIPS[5] : ''))
  const [originText, setOriginText] = useState('')
  const [refine, setRefine] = useState('')
  const [versions, setVersions] = useState<DraftVersion[]>([])
  const [currentId, setCurrentId] = useState<number | null>(null)
  const [busy, setBusy] = useState<Busy>(null)
  const [genError, setGenError] = useState('')
  // v6.1 P2-1：模型判定这句话转不成规则时的白话和 AI 说明（不建版本、不回测；修改时保留当前版本）。
  const [unsupported, setUnsupported] = useState<DraftUnsupported | null>(null)
  const [editSpec, setEditSpec] = useState<DraftSpec | null>(null)
  const [usage, setUsage] = useState<Usage | null>(null)
  const [indices, setIndices] = useState<StrategyIndex[]>([{ code: '000300', name: '沪深300' }])
  const [name, setName] = useState('')
  const [nameTouched, setNameTouched] = useState(false)
  // 本条草稿第一次保存后记下 key，之后再存是给同一条策略加一版；重新“生成”才清掉。
  const [savedKey, setSavedKey] = useState<string | null>(null)
  const [savedSeq, setSavedSeq] = useState<number | null>(null)
  // 库里那条（savedKey）是不是 AI 来源：走过模型的一版只能存进 AI 来源的策略，否则新建（saveRequest）。
  const [savedAI, setSavedAI] = useState(false)
  const [saving, setSaving] = useState(false)
  // v6-W7：保存后打开的绑定对话框（“保存并只记录”预选只记录，“保存并上模拟盘跟踪”预选提案审批）。
  const [binding, setBinding] = useState<{ key: string; mode: SimBindingMode } | null>(null)
  // v6-W7：“用一句话修改”（?base=<key>）带来的那条策略：名称和读不出来时的原因。
  const [baseInfo, setBaseInfo] = useState<{ key: string; name: string; error?: string } | null>(null)
  const nextId = useRef(1)
  const timer = useRef(0)
  const handled = useRef('')
  const inputRef = useRef<HTMLTextAreaElement>(null)
  const toast = useToast()
  const [reviewReq, setReviewReq] = useState<DraftReviewRequest | null>(null)

  const current = versions.find((v) => v.id === currentId)
  const shownSpec = editSpec ?? current?.spec ?? null

  useEffect(() => {
    const onHash = () => setQuery(readQuery())
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [])

  const loadUsage = useCallback(() => {
    api.aiUsage().then((u) => {
      const k = u.kinds.find((x) => x.kind === 'strategy_draft')
      setUsage({ configured: u.configured, model: u.model, used: k?.used ?? 0, limit: k?.limit ?? 0 })
    }).catch(() => setUsage(null))
  }, [])
  useEffect(() => {
    const ctrl = new AbortController()
    loadUsage()
    api.customStrategies(ctrl.signal).then((r) => { if (r.indices?.length) setIndices(r.indices) }).catch(() => {})
    return () => ctrl.abort()
  }, [loadUsage])
  useEffect(() => () => window.clearTimeout(timer.current), [])

  const patchVersion = useCallback((id: number, patch: Partial<DraftVersion>) => {
    setVersions((list) => list.map((v) => (v.id === id ? { ...v, ...patch } : v)))
  }, [])

  /** 回测（现有引擎）→ 成功后体检。 */
  const evaluate = useCallback(async (v: DraftVersion) => {
    patchVersion(v.id, { stage: 'running', error: undefined })
    try {
      if (isRotation(v.spec)) {
        const r = await api.rotationBacktest(v.spec)
        patchVersion(v.id, { curve: { dates: r.dates, equity: r.equity, benchEquity: r.benchEquity, split: (v.spec as RotationSpec).split, benchLabel: '基准：标的池等权买入持有' } })
      } else {
        const spec = v.spec as CustomSpec
        const r = await api.runCustomBacktest(spec)
        patchVersion(v.id, { curve: { dates: r.result.dates, equity: r.result.equity, benchEquity: r.result.benchEquity, split: spec.split, benchLabel: `基准：${spec.benchmark || [spec.target.name, spec.target.code].filter(Boolean).join(' ')} 买入持有` } })
      }
    } catch (e) {
      patchVersion(v.id, { stage: 'error', error: `回测没有算出来：${errText(e)}` })
      return
    }
    patchVersion(v.id, { stage: 'checking' })
    try {
      const check = await draftApi.check({ kind: v.kind, spec: v.spec, attempt: v.seq, ...(v.ai ? { origin: { type: 'ai' as const, dataTo: v.dataTo } } : {}) })
      patchVersion(v.id, { stage: 'done', check, ...(check.name ? { name: check.name } : {}) })
    } catch (e) {
      patchVersion(v.id, { stage: 'error', error: `体检没有算出来：${errText(e)}` })
    }
  }, [patchVersion])

  /** 生成或修改：问 W4a 的接口，新建一版并自动回测、体检。 */
  const generate = useCallback(async (input: string, base: DraftVersion | null) => {
    const t = input.trim()
    if (!t || busy) return
    window.clearTimeout(timer.current)
    setEditSpec(null)
    setBusy(base ? 'refining' : 'generating')
    setGenError('')
    setUnsupported(null)
    try {
      const resp = await draftApi.draft({ text: t, mode: 'auto', ...(base ? { base: base.spec } : {}) })
      if (!base) setOriginText(t)
      // v6.1 P2-1：转不成规则——只显示白话、AI 说明和句式示例；新生成时清掉旧草稿，修改时保留当前版本。
      const un = draftUnsupported(resp)
      if (un) {
        setUnsupported(un)
        if (!base) { setVersions([]); setCurrentId(null); setNameTouched(false); setSavedKey(null); setSavedSeq(null); setSavedAI(false) }
        setBusy(null)
        if (resp.via !== 'rules') loadUsage()
        return
      }
      const v = versionFromDraft(nextId.current++, resp, base, base ? nextSeq(versions) : 1)
      setVersions((list) => (base ? pushVersion(list, v) : [v]))
      setCurrentId(v.id)
      if (!base) { setNameTouched(false); setSavedKey(null); setSavedSeq(null); setSavedAI(false) }
      if (base) setRefine('')
      setBusy(null)
      if (resp.via !== 'rules') loadUsage()
      if (resp.complete) await evaluate(v)
    } catch (e) {
      setGenError(errText(e))
      setBusy(null)
    }
  }, [busy, evaluate, loadUsage, versions])

  // v6-W7：编辑页“用一句话修改”（#/strategy/new?base=<key>）：以库里这条策略为 v1，自动回测、体检；
  // 能改的（我的、AI）之后保存就是给它加一版，内置的保存成一条新策略。同一个 key 只载入一次。
  const loadedBase = useRef('')
  useEffect(() => {
    const key = query.base
    if (!key || loadedBase.current === key) return
    loadedBase.current = key
    strategyApi.get(key).then((item) => {
      const v = versionFromStrategy(nextId.current++, item)
      if (!v) { setBaseInfo({ key, name: item.name, error: '这条策略不是条件择时或轮动（或用了外部插件），不能用一句话修改' }); return }
      setBaseInfo({ key, name: item.name })
      setVersions([v])
      setCurrentId(v.id)
      setOriginText(item.origin?.text ?? '')
      setName(item.editable ? item.name : `${item.name}（改）`.slice(0, 40))
      setNameTouched(true)
      const st = baseSaveState(key, item, v)
      setSavedKey(st.savedKey)
      setSavedSeq(st.savedSeq)
      setSavedAI(st.savedAI)
      void evaluate(v)
    }, (e: unknown) => setBaseInfo({ key, name: key, error: errText(e) }))
  }, [query.base, evaluate])

  // 从策略库带着原话进来（#/strategy/new?text=…）：自动生成、回测、体检。同一句话只自动跑一次。
  const generateRef = useRef(generate)
  useEffect(() => { generateRef.current = generate }, [generate])
  useEffect(() => {
    if (!query.text || handled.current === query.text) return
    handled.current = query.text
    setText(query.text)
    void generateRef.current(query.text, null)
  }, [query.text])

  /** 手动改规则片：停 600ms 再生成新版本并回测。 */
  const commitEdit = useCallback((spec: DraftSpec) => {
    const base = versions.find((v) => v.id === currentId)
    setEditSpec(null)
    if (!base) return
    const diff = specDiff(base.spec, spec)
    if (!diff.length) return
    const v = versionFromEdit(nextId.current++, nextSeq(versions), base, spec, diff)
    setVersions((list) => pushVersion(list, v))
    setCurrentId(v.id)
    void evaluate(v)
  }, [versions, currentId, evaluate])
  const onEdit = (spec: DraftSpec) => {
    setEditSpec(spec)
    window.clearTimeout(timer.current)
    timer.current = window.setTimeout(() => commitEdit(spec), EDIT_DEBOUNCE_MS)
  }

  // 默认名称是服务端给的短名称（标的 + 主要条件，P2-2），跟着当前版本走；用户改过就不动。
  const defaultName = defaultDraftName(current)
  const shownName = nameTouched ? name : defaultName

  const save = async (): Promise<string | null> => {
    if (!current || current.stage === 'incomplete') return null
    if (savedKey && savedSeq === current.seq) return savedKey
    const nm = shownName.trim()
    if (!nm) { toast.error('请先填写策略名称'); return null }
    setSaving(true)
    try {
      const req = saveRequest(current, nm, originText || text, savedKey, savedAI)
      const key = req.method === 'POST' ? (await draftApi.save(req.body)).key : (await draftApi.saveVersion(req.key, req.body), req.key)
      setSavedKey(key)
      setSavedSeq(current.seq)
      if (req.method === 'POST') setSavedAI(current.ai)
      // 按库里的版本再体检一次并落库，策略库卡片马上能看到体检结果；绑定对话框要按这次结果判断能不能“自动模拟”，所以等它回来。
      await draftApi.check({ key }).catch(() => {})
      toast.success(req.method === 'POST'
        ? `已保存「${nm}」，在策略库的${current.ai ? '“AI”' : '“我的”'}里`
        : `已把 v${current.seq} 存为「${nm}」的新一版`)
      return key
    } catch (e) {
      toast.error(`保存没有成功：${errText(e)}`)
      return null
    } finally {
      setSaving(false)
    }
  }
  const saveAndGo = async (where: SimBindingMode | 'edit') => {
    const key = await save()
    if (!key) return
    if (where === 'edit') { location.hash = pageHref('strategy-edit', { key }).slice(1); return }
    // v6-W7（方案 6.3、6.5）：保存后打开绑定对话框选账户和资金上限；AI 来源、体检未通过时“自动模拟”不可选，原因写在选项旁。
    setBinding({ key, mode: where })
  }

  const comparison = useMemo(() => current?.stage === 'done' && !editSpec ? compareDraft(current, versions) : null, [current, versions, editSpec])
  const original = versions.find(v => v.id === current?.baseId)
  const historyNote = current?.ai ? `生成前历史${current.dataTo ? `截至 ${current.dataTo}` : ''}，上线后才有独立记录。` : ''
  const selectVersion = (id: number) => {
    window.clearTimeout(timer.current)
    setEditSpec(null)
    setCurrentId(id)
  }
  const review = () => {
    if (!current?.check?.backtest) return
    const c = conclusionParts(current.check)!
    setReviewReq({
      body: {
        kind: current.kind,
        summary: `${current.summary}\n回测 ${c.range}：年化 ${c.cagr}，基准 ${c.bench}；最大回撤 ${c.maxDD}；交易 ${c.trades}。${current.check.headline ? `体检：${current.check.headline}` : ''}`,
        metrics: {
          ...current.check.backtest,
          ...(comparison && 'periods' in comparison ? { comparison: { ...comparison, version: current.seq, original: current.baseSeq, change: current.change } } : {}),
        },
        warnings: [historyNote, comparison && ('reason' in comparison ? `不能比较：${comparison.reason}` : '两版使用同一段历史，反复试参可能过拟合。')].filter(Boolean),
      },
      prompt: '请对这条草稿策略的回测做一次「过拟合挑刺」评审，最后给出最多 3 条修改建议。',
    })
  }
  // v7-W5：“按这条改”= 把建议填进“再改一句”并在当前这一版上提交。
  const applySuggestion = (suggestion: string) => {
    setReviewReq(null)
    setRefine(suggestion)
    if (current) void generate(suggestion, current)
  }

  const mode = modeText(versionVia(current), current?.model, !!usage?.configured, usage?.model)
  const resp = current?.resp
  const status = busyText(busy, current, !!editSpec)
  const concl = conclusionParts(current?.check)
  const curve = current?.curve
  const doneVersions = versions.filter((v) => v.stage === 'done' && v.check?.backtest)
  const canSave = !!current && current.stage !== 'incomplete' && !busy && !editSpec && !saving

  return (
    <div className="page draft-page" data-ux-block="strategy-draft">
      <a className="draft-back" href={pageHref('library')}><ArrowLeft size={14} aria-hidden="true" />策略库</a>
      <PageHeader title={baseInfo && !baseInfo.error ? `用一句话修改「${baseInfo.name}」` : '新策略（草稿）'} page="strategy-new"
        actions={
          <span className="draft-head-meta">
            <span data-ux-block="draft-mode" className="draft-mode">{mode}</span>
            {usage?.configured && usage.limit > 0 && <span className="text-[var(--ink-2)]">今日剩余 {Math.max(0, usage.limit - usage.used)} 次</span>}
          </span>
        } />

      <div className="draft-grid">
        <div className="draft-left">
          <form className="panel p-3 draft-input" data-ux-block="draft-input" onSubmit={(e) => { e.preventDefault(); void generate(text, null) }}>
            <textarea ref={inputRef} aria-label="用一句话描述策略" rows={3} autoFocus={!query.text && !query.base} maxLength={MAX_TEXT} value={text} onChange={(e) => setText(e.target.value)}
              placeholder="例如：沪深300 站上 120 日均线买入，跌破卖出，止损 8%" />
            <div className="draft-input-row">
              <span className="text-xs text-[var(--ink-3)] mono">{[...text].length}/{MAX_TEXT}</span>
              <button type="submit" className="btn btn-primary" disabled={!!busy || !text.trim()}>生成</button>
            </div>
          </form>
          <div className={current ? 'draft-chips draft-chips-compact' : 'draft-chips'} aria-label="句式示例">
            {current && <span className="draft-chips-label">句式示例</span>}
            {DRAFT_CHIPS.map((c) => (
              <button key={c} type="button" className="mt-chip" data-ux-block="draft-chip" onClick={() => { setText(c); inputRef.current?.focus() }}>{c}</button>
            ))}
          </div>

          {genError && <p className="m-0 text-sm text-[var(--warn)]" role="alert">没有生成出来：{genError}</p>}
          {baseInfo?.error && <p className="m-0 text-sm text-[var(--warn)]" role="alert">没能载入要修改的策略：{baseInfo.error}</p>}
          {resp && resp.fallback && <p className="m-0 text-sm text-[var(--ink-2)]" data-ux-block="draft-fallback">{resp.fallback}</p>}
          {unsupported && (
            <section className="panel p-3 grid gap-2" data-ux-block="draft-unsupported" role="status" aria-label="没有生成规则">
              <p className="m-0 text-sm">{unsupported.text}</p>
              {unsupported.recognized && <>
                <p className="m-0 text-sm" data-draft-recognized><span className="text-[var(--ink-2)]">已识别：</span>{unsupported.recognized}</p>
                {unsupported.ignored.length > 0 && (
                  <p className="m-0 text-sm" data-draft-unrecognized><span className="text-[var(--ink-2)]">没识别：</span>{unsupported.ignored.map((t) => `「${t}」`).join('')}</p>
                )}
              </>}
              {unsupported.note && <div className="draft-ai-note" data-ux-block="ai-note"><span className="draft-ai-tag">AI 说明</span><span>{unsupported.note}</span></div>}
            </section>
          )}

          {current && shownSpec && (
            <section className="panel p-3 draft-rules" data-ux-block="draft-rules" aria-label="规则">
              <header className="flex flex-wrap items-baseline gap-2">
                <strong>规则</strong>
                <span className="text-xs text-[var(--ink-3)]">v{current.seq}</span>
              </header>
              <p className="m-0 text-sm">{current.summary}</p>
              {current.via === 'edit' && <p className="m-0 text-sm text-[var(--ink-2)]">之后改了：{current.change}</p>}
              {resp && resp.ignored.length > 0 && (
                <div className="draft-unrecognized" data-ux-block="draft-unrecognized" role="status">
                  <span>这几处没识别：</span>
                  {resp.ignored.map((ig) => (
                    <span key={ig.text} className="draft-unrec-item">
                      「{ig.text}」{ig.reason && ig.reason !== '没识别' ? `（${ig.reason}）` : ''}
                      {text.includes(ig.text) && <>
                        <button type="button" className="btn btn-sm" onClick={() => setText(text.replace(ig.text, '').replace(/^[，,；;\s]+|[，,；;\s]+$/g, ''))}>删掉这句</button>
                        <button type="button" className="btn btn-sm" onClick={() => {
                          const at = text.indexOf(ig.text)
                          inputRef.current?.focus()
                          if (at >= 0) inputRef.current?.setSelectionRange(at, at + ig.text.length)
                        }}>改写</button>
                      </>}
                    </span>
                  ))}
                </div>
              )}
              {resp && !resp.complete && resp.missing && <p className="m-0 text-sm text-[var(--warn)]">还不能回测：{resp.missing}</p>}
              {resp && resp.warnings.length > 0 && (
                <ul className="draft-warnings">{resp.warnings.map((w) => <li key={w}>{w}</li>)}</ul>
              )}
              {editorCollapsed(current) && !editSpec ? (
                <details className="draft-manual">
                  <summary className="cursor-pointer text-sm">可以点上面的句式示例重新生成，或者在这里手动加条件</summary>
                  <div className="mt-2"><RuleEditor spec={shownSpec as CustomSpec} indices={indices} onChange={onEdit} /></div>
                </details>
              ) : isRotation(shownSpec)
                ? <RotationEditor spec={shownSpec} names={{}} onChange={onEdit} />
                : <RuleEditor spec={shownSpec as CustomSpec} indices={indices} onChange={onEdit} />}
              {resp && resp.note && (
                <div className="draft-ai-note" data-ux-block="ai-note"><span className="draft-ai-tag">AI 说明</span><span>{resp.note}</span></div>
              )}
            </section>
          )}

          {current && (
            <form className="panel p-3 draft-refine" data-ux-block="draft-refine" onSubmit={(e) => { e.preventDefault(); void generate(refine, current) }}>
              <input aria-label="再改一句" maxLength={MAX_TEXT} value={refine} onChange={(e) => setRefine(e.target.value)} placeholder="再改一句：例如 止损放宽到 10%" />
              <button type="submit" className="btn" disabled={!!busy || !refine.trim()}>修改</button>
            </form>
          )}
        </div>

        <div className="draft-right">
          {status && <p className="m-0 text-sm text-[var(--ink-2)]" role="status" aria-live="polite">{status}</p>}
          {!current && !busy && (
            <section className="panel p-4 text-sm text-[var(--ink-2)]">
              在左边用一句话描述买卖条件，或点一个句式示例再点“生成”。生成后这里显示回测、体检和版本对比。
            </section>
          )}
          {current && current.stage === 'error' && <p className="m-0 text-sm text-[var(--warn)]" role="alert">{current.error}</p>}
          {current && current.stage === 'incomplete' && (
            <section className="panel p-4 text-sm text-[var(--ink-2)]">规则还不完整，回测和体检要等左边至少有一条买入条件，以及卖出条件或止损止盈。</section>
          )}
          {concl && (
            <section className="panel p-3 draft-conclusion" data-ux-block="conclusion" data-evidence="backtest" aria-label="回测结论">
              <span className="draft-evidence">回测 {concl.range}</span>
              {historyNote && <span className="draft-evidence">{historyNote}</span>}
              <span>年化 <b className="mono">{concl.cagr}</b>（基准 {concl.bench}{concl.excessPP != null && <>，{concl.beat ? '多' : '少'} {concl.excessPP} 个百分点</>}）</span>
              {concl.oos && <span>样本外（{concl.oos.split} 起）<b className="mono">{concl.oos.cagr}</b> / 基准 {concl.oos.bench}</span>}
              <span>最大回撤 <b className="mono">{concl.maxDD}</b>（基准 {concl.benchMaxDD}）</span>
              <span>交易 <b className="mono">{concl.trades}</b></span>
            </section>
          )}
          {curve && curve.dates.length > 1 && (
            <section className="panel p-2" aria-label="回测净值">
              <Suspense fallback={<div className="draft-chart-ph" />}><DraftChart curve={curve} /></Suspense>
            </section>
          )}
          {current && current.stage !== 'incomplete' && (
            <StrategyCheckCard check={current.check ?? null} loading={current.stage === 'checking'}
              error={current.stage === 'error' && current.error?.startsWith('体检') ? current.error.replace(/^体检没有算出来：/, '') : ''}
              onRetry={() => void evaluate(current)} />
          )}
          {doneVersions.length > 0 && (
            <section className="panel p-3 min-w-0" data-ux-block="draft-versions" aria-label="版本对比">
              <div className="flex flex-wrap items-center gap-2">
                <strong>版本对比</strong>
                {comparison && current && <span className="text-sm">v{current.seq} 从 v{current.baseSeq} 修改</span>}
                {comparison && original && (
                  <button type="button" className="btn btn-sm" onClick={() => selectVersion(original.id)}>回到 v{original.seq}</button>
                )}
                {usage?.configured && current?.check?.backtest && !editSpec && (
                  <button type="button" className="btn btn-sm inline-flex items-center gap-1 ml-auto" onClick={review}><Sparkles size={13} aria-hidden="true" />AI 挑刺</button>
                )}
              </div>
              {comparison && ('reason' in comparison
                ? <p className="m-0 text-sm text-[var(--ink-2)]">{comparison.reason}，不能比较。</p>
                : <div className="draft-delta">
                    <strong>{comparison.summary}</strong>
                    <details key={currentId}>
                      <summary>近 12 个月　{periodText(comparison.periods[0])}</summary>
                      {comparison.periods.map(p => <div key={p.from}><span>{p.from} 至 {p.to}</span>　{periodText(p)}</div>)}
                    </details>
                  </div>)}
              <div className="overflow-x-auto">
                <table className="table draft-versions">
                  <thead>
                    <tr><th>版本</th><th>改了什么</th><th data-evidence="backtest">回测年化</th><th>样本外年化</th><th>最大回撤</th><th>交易</th><th>体检</th></tr>
                  </thead>
                  <tbody>
                    {[...doneVersions].reverse().map((v) => {
                      const cells = versionCells(v)!
                      const bt = v.check!.backtest!
                      return (
                        <Fragment key={v.id}>
                          <tr data-version={v.id} aria-current={v.id === currentId || undefined}>
                            <td>{v.id === currentId ? `v${v.seq}` : <button type="button" className="btn btn-sm" onClick={() => selectVersion(v.id)}>回到 v{v.seq}</button>}</td>
                            <td className="draft-change">{v.baseSeq && `从 v${v.baseSeq} · `}{v.change}</td>
                            <td className="mono" data-evidence="backtest">{cells.cagr}</td>
                            <td className="mono">{cells.oos}</td>
                            <td className="mono">{cells.maxDD}</td>
                            <td className="mono">{cells.trades}</td>
                            <td><span className={`check-chip check-${v.check?.status ?? 'none'}`}>{cells.check}</span></td>
                          </tr>
                          <tr className="draft-bench-row">
                            <td>基准</td><td className="draft-change">{v.curve?.benchLabel.replace('基准：', '')}</td>
                            <td className="mono">{pct(bt.benchCagr)}</td>
                            <td className="mono">{pct(bt.oosBenchCagr)}</td>
                            <td className="mono">{pct(bt.benchMaxDD)}</td>
                            <td /><td />
                          </tr>
                        </Fragment>
                      )
                    })}
                  </tbody>
                </table>
              </div>
              {nextSeq(versions) - 1 > 5 && <p className="m-0 text-sm text-[var(--warn)]">试得越多，越容易碰巧好看。现在是第 {nextSeq(versions) - 1} 版。</p>}
            </section>
          )}
        </div>
      </div>

      {current && (
        <section className="panel p-3 draft-actions" data-ux-block="draft-actions" aria-label="保存">
          <label className="draft-name">名称
            <input value={shownName} maxLength={40} onChange={(e) => { setName(e.target.value); setNameTouched(true) }} />
          </label>
          <button type="button" className="btn btn-primary" disabled={!canSave} onClick={() => void save()}>{saveLabel(savedKey, savedSeq, current, savedAI)}</button>
          <button type="button" className="btn" data-action="save-track" disabled={!canSave} onClick={() => void saveAndGo('track')}>保存并只记录</button>
          <button type="button" className="btn" data-action="save-bind" disabled={!canSave} onClick={() => void saveAndGo('proposal')}>保存并上模拟盘跟踪…</button>
          <button type="button" className="btn" disabled={!canSave} onClick={() => void saveAndGo('edit')}>在完整编辑页打开</button>
          {current.check?.status === 'fail' && <span className="text-sm text-[var(--warn)]">没通过体检也能保存，但不能开自动模拟</span>}
          {current.ai && <span className="text-sm text-[var(--ink-2)]">来源：AI</span>}
        </section>
      )}
      {binding && <BindStrategyDialog strategyKey={binding.key} initialMode={binding.mode} onClose={() => setBinding(null)} />}
      {reviewReq && (
        <Suspense fallback={null}>
          <DraftReviewModal request={reviewReq} onClose={() => setReviewReq(null)} onApply={applySuggestion} />
        </Suspense>
      )}
    </div>
  )
}
