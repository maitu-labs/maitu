import { useMemo, useState, type FormEvent } from 'react'
import { Ban, Check, Pencil, Search, Sparkles, X } from 'lucide-react'
import { api, type ScreenerNLResp } from '../api'
import type { ScreenerFilter } from '../screenerFilters'
import { Panel } from '../ui/Panel'
import { LoadingState } from '../ui/StateViews'
import {
  applyDraft, chipFromAI, chipNotes, conditionChips, draftFromNL, editChipValue, removeChip, understoodText,
  NUMBER_CHIPS, type ConditionChip, type ConditionKey,
} from './nlModel'

// v4 P11：选股页顶部的一句话选股（方案 7.5）。后端先用规则解析，解析不了的片段才交给模型（没配模型时提示已忽略）；
// 结果渲染成可删改的条件片 + “我理解的是……”，用户点“按这些条件筛选”才执行。条件片与要发出去的条件是同一份数据。
// 用户输入与模型输出都按纯文本渲染（不使用 dangerouslySetInnerHTML）。

const EXAMPLE = '市值 100 亿以上、股息率 3% 以上、近 20 天没怎么跌的银行股'

const editInputCls = 'h-7 w-20 rounded-md border border-[var(--line-strong)] bg-[var(--bg-subtle)] px-2 text-xs mono text-[var(--ink)] focus:border-[var(--accent)] focus:outline-none'

type Props = {
  /** 当前选股条件（套用时保留它的历史截面日期、排序与条数）。 */
  current: ScreenerFilter
  /** 用户确认后套用：next 是完整的选股条件。 */
  /** names：条件里行业 / 板块代码 → 名称（一级、三级行业可能不在选股页的下拉里）。 */
  onApply: (next: ScreenerFilter, chips: ConditionChip[], names: Record<string, string>) => void
}

function ChipEditor({ chip, draft, alternatives, names, onSave, onCancel }: {
  chip: ConditionChip; draft: ScreenerFilter; alternatives: { code: string; name: string }[]; names: Record<string, string>
  onSave: (next: ScreenerFilter) => void; onCancel: () => void
}) {
  const def = NUMBER_CHIPS.find((d) => d.id === chip.id)
  const [values, setValues] = useState<Record<string, string>>(() => Object.fromEntries(chip.keys.map((k) => [k, String(draft[k] ?? '')])))
  const [error, setError] = useState('')
  const save = (e?: FormEvent) => {
    e?.preventDefault()
    let next: ScreenerFilter | null = draft
    for (const [key, raw] of Object.entries(values)) {
      next = next && editChipValue(next, key as ConditionKey, raw)
    }
    if (!next) { setError('请填数字（不限就留空）'); return }
    onSave(next)
  }
  if (chip.id === 'industry' && alternatives.length > 0) {
    const options = [draft.industry, ...alternatives.map((a) => a.code)].filter((v, i, all) => v && all.indexOf(v) === i)
    return (
      <form className="inline-flex items-center gap-1" onSubmit={save}>
        <select className={editInputCls + ' w-36'} aria-label="换一个行业" value={values.industry} autoFocus
          onChange={(e) => setValues({ industry: e.target.value })}>
          {options.map((code) => <option key={code} value={code}>{names[code] ?? code}</option>)}
        </select>
        <button type="submit" className="btn btn-ghost h-7 px-1.5" aria-label="确定"><Check className="h-3.5 w-3.5" /></button>
        <button type="button" className="btn btn-ghost h-7 px-1.5" aria-label="取消" onClick={onCancel}><X className="h-3.5 w-3.5" /></button>
      </form>
    )
  }
  if (!def) return null
  return (
    <form className="inline-flex flex-wrap items-center gap-1 text-xs" onSubmit={save} onKeyDown={(e) => { if (e.key === 'Escape') onCancel() }}>
      <span className="text-[var(--ink-2)]">{def.name}</span>
      {def.lo && <label className="inline-flex items-center gap-1">≥<input className={editInputCls} inputMode="decimal" aria-label={`${def.name} 下限`} autoFocus
        value={values[def.lo] ?? ''} onChange={(e) => setValues((v) => ({ ...v, [def.lo!]: e.target.value }))} /></label>}
      {def.hi && <label className="inline-flex items-center gap-1">≤<input className={editInputCls} inputMode="decimal" aria-label={`${def.name} 上限`} autoFocus={!def.lo}
        value={values[def.hi] ?? ''} onChange={(e) => setValues((v) => ({ ...v, [def.hi!]: e.target.value }))} /></label>}
      <span className="text-[var(--ink-3)]">{def.unit.trim()}</span>
      <button type="submit" className="btn btn-ghost h-7 px-1.5" aria-label="确定"><Check className="h-3.5 w-3.5" /></button>
      <button type="button" className="btn btn-ghost h-7 px-1.5" aria-label="取消" onClick={onCancel}><X className="h-3.5 w-3.5" /></button>
      {error && <span className="text-[var(--bad)]" role="alert">{error}</span>}
    </form>
  )
}

export default function NLQuery({ current, onApply }: Props) {
  const [text, setText] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [resp, setResp] = useState<ScreenerNLResp | null>(null)
  const [draft, setDraft] = useState<ScreenerFilter | null>(null)
  const [editing, setEditing] = useState('')
  const names = useMemo(() => Object.fromEntries(Object.entries(resp?.boards ?? {}).map(([code, b]) => [code, b.name])), [resp])
  const chips = useMemo(() => (draft ? conditionChips(draft, names) : []), [draft, names])
  const notes = useMemo(() => chipNotes(chips, resp?.notes), [chips, resp])
  // 行业有多个候选时，切换器始终列出全部候选（含最初选中的那个）。
  const industryCandidates = useMemo(() => {
    const first = resp?.filters.industry
    const all = [...(first && resp?.boards[first] ? [resp.boards[first]] : []), ...(resp?.alternatives ?? [])]
    return all.filter((b, i) => all.findIndex((x) => x.code === b.code) === i)
  }, [resp])

  const parse = (e?: FormEvent, value = text) => {
    e?.preventDefault()
    const q = value.trim()
    if (!q || busy) return
    setBusy(true)
    setError('')
    setEditing('')
    api.screenerNL(q).then(
      (r) => { setResp(r); setDraft(draftFromNL(r)) },
      (err: Error) => { setError(err.message); setResp(null); setDraft(null) },
    ).finally(() => setBusy(false))
  }

  const clear = () => { setResp(null); setDraft(null); setEditing(''); setError('') }

  const apply = () => {
    if (!draft || !chips.length) return
    onApply(applyDraft(current, draft), chips, names)
    clear()
  }

  const badge = resp ? (resp.mode === 'ai' ? `AI 解析${resp.model ? ` · ${resp.model}` : ''}` : '规则解析') : ''

  return (
    <Panel title="一句话选股" helpKey="nl-screener" data-ux-block="nl-screener" aria-label="一句话选股">
      <form className="flex flex-wrap items-center gap-2 px-4 py-3" onSubmit={parse}>
        <label className="sr-only" htmlFor="screener-nl-input">用一句话描述你想找的股票</label>
        <input id="screener-nl-input" className="h-9 min-w-0 flex-1 rounded-lg border border-[var(--line-strong)] bg-[var(--bg-subtle)] px-3 text-sm text-[var(--ink)] placeholder:text-[var(--ink-3)] focus:border-[var(--accent)] focus:ring-2 focus:ring-[var(--accent-soft)] focus:outline-none"
          maxLength={200} value={text} onChange={(e) => setText(e.target.value)}
          placeholder={`用一句话描述你想找的股票，例如：${EXAMPLE}`} />
        <button type="submit" className="btn btn-primary h-9" disabled={busy || !text.trim()}>
          <Sparkles className="h-3.5 w-3.5" />{busy ? '正在理解…' : '变成条件'}
        </button>
        {!text && !resp && (
          <button type="button" className="btn btn-ghost h-9 text-xs" onClick={() => { setText(EXAMPLE); parse(undefined, EXAMPLE) }}>试试例句</button>
        )}
      </form>
      {busy && <LoadingState inline label="正在把这句话变成条件…" className="px-4 pb-3" />}
      {error && <p className="m-0 px-4 pb-3 text-xs text-[var(--bad)]" role="alert">{error}</p>}
      {resp && draft && !busy && (
        <div className="grid gap-2 border-t border-[var(--line)] px-4 py-3" data-ai-source={resp.mode} aria-live="polite">
          <div className="flex flex-wrap items-center gap-2">
            <span className={`tag ${resp.mode === 'ai' ? 'tag-cold' : 'tag-muted'}`} data-nl-mode={resp.mode}>{badge}</span>
            <p className="m-0 text-sm text-[var(--ink)]">{understoodText(chips)}</p>
          </div>
          {chips.length > 0 && (
            <ul className="m-0 flex list-none flex-wrap gap-1.5 p-0" aria-label="解析出的条件（可修改、可删除）">
              {chips.map((chip) => (
                <li key={chip.id} data-ux-block="condition-chip" data-help-key="condition-chip" className={`inline-flex items-center gap-1 rounded-full border py-0.5 pr-1 pl-2.5 text-xs text-[var(--ink)] ${chip.exclude ? 'condition-exclude' : 'border-[var(--line-strong)] bg-[var(--panel)]'}`}>
                  {editing === chip.id ? (
                    <ChipEditor chip={chip} draft={draft} names={names} alternatives={chip.id === 'industry' ? industryCandidates : []}
                      onSave={(next) => { setDraft(next); setEditing('') }} onCancel={() => setEditing('')} />
                  ) : (
                    <>
                      {chip.exclude && <Ban className="h-3 w-3 text-[var(--bad)]" aria-hidden />}
                      <span>{chip.label}</span>
                      {chipFromAI(chip, resp.sources) && <span className="tag tag-cold px-1 text-[10px]" title="这一项是 AI 理解的，请核对">AI</span>}
                      {(NUMBER_CHIPS.some((d) => d.id === chip.id) || (chip.id === 'industry' && industryCandidates.length > 1)) && (
                        <button type="button" className="rounded-full p-1 text-[var(--ink-3)] hover:text-[var(--accent)]" aria-label={`修改：${chip.label}`} title={chip.id === 'industry' ? '换一个行业' : '修改取值'} onClick={() => setEditing(chip.id)}>
                          <Pencil className="h-3 w-3" />
                        </button>
                      )}
                      <button type="button" className="rounded-full p-1 text-[var(--ink-3)] hover:text-[var(--bad)]" aria-label={`删除：${chip.label}`} title="删除这个条件"
                        onClick={() => { setDraft(removeChip(draft, chip)); setEditing('') }}>
                        <X className="h-3 w-3" />
                      </button>
                    </>
                  )}
                </li>
              ))}
            </ul>
          )}
          {notes.length > 0 && (
            <ul className="m-0 grid list-none gap-0.5 p-0 text-xs text-[var(--ink-2)]" aria-label="取值口径">
              {notes.map((n) => <li key={n}>· {n}</li>)}
            </ul>
          )}
          {resp.ignored.length > 0 && (
            <ul className="m-0 grid list-none gap-0.5 p-0 text-xs text-[var(--warn)]" aria-label="没有用上的说法" data-ux-block="nl-unsupported" data-help-key="nl-unsupported">
              {resp.ignored.map((ig, i) => <li key={`${ig.text}-${i}`}>“{ig.text}”{ig.reason.startsWith('暂不支持') ? '' : '：'}{ig.reason}</li>)}
            </ul>
          )}
          {resp.fallback && (
            <p className="m-0 text-xs text-[var(--ink-3)]">
              {resp.fallback}
              {!resp.configured && <>。<a href="#/system/settings?tab=ai" className="text-[var(--accent)] underline-offset-2 hover:underline">配置 AI 后能理解更多说法 →</a></>}
            </p>
          )}
          <div className="flex flex-wrap items-center gap-2 pt-1">
            <button type="button" className="btn btn-primary" disabled={!chips.length} onClick={apply}>
              <Search className="h-3.5 w-3.5" />按这些条件筛选
            </button>
            <button type="button" className="btn btn-ghost" onClick={clear}>取消</button>
            <span className="text-xs text-[var(--ink-3)]">会替换下方当前的筛选条件；只生成条件，不会替你买卖</span>
          </div>
        </div>
      )}
    </Panel>
  )
}
