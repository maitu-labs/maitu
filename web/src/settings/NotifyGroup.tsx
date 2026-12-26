import { useCallback, useEffect, useState } from 'react'
import { Plus, Send, Trash2 } from 'lucide-react'
import { api, type AppConfig, type NotifyChannel, type NotifyKind, type NotifyState } from '../api'
import { bjDateTime } from '../fmt'
import { useConfigPatch } from '../hooks/useConfigPatch'
import { refreshNotifyStatus } from '../hooks/useNotifyStatus'
import { readNewsPush } from '../newsLogic'
import { EASIEST_KIND, FEISHU_STEPS, firstChannelKind } from '../notifyChannel'
import { deliveryView, rawTip } from '../notifyDelivery'
import { NotifySettings } from '../pages/news/NotifySettings'
import { ChannelHint } from '../ui/ChannelHint'
import { useConfirm, useToast } from '../ui/Feedback'
import { HelpTip } from '../ui/HelpTip'
import { SettingGroup } from '../ui/SettingGroup'
import { SettingRow, SwitchRow } from '../ui/SettingRow'
import { Switch } from '../ui/Switch'
import { EmptyState, ErrorState, LoadingState } from '../ui/StateViews'
import { settingText } from './settingsIndex'
import { errorText } from './instantChange'
import { useInstant } from './useInstant'
import { Desc } from './SettingInfo'

type AutoKey = 'signals' | 'daily' | 'dailyBrief' | 'dailyBriefModel' | 'weekly' | 'opsAlerts' | 'links'
type Draft = { id: number; kind: string; name: string; config: Record<string, string>; masked: Record<string, string>; enabled: boolean }

/** 通知：自动消息（推到机器人）、资讯弹出阈值与免打扰、资讯推送开关、机器人渠道（在这里直接添加和测试）、最近发送记录。 */
export function NotifyGroup({ config, onConfig, onAudit }: { config: AppConfig | null; onConfig: (c: AppConfig) => void; onAudit: () => void }) {
  const [state, setState] = useState<NotifyState | null>(null)
  const [loadError, setLoadError] = useState('')
  const [busy, setBusy] = useState('')
  const [draft, setDraft] = useState<Draft | null>(null)
  const [draftBusy, setDraftBusy] = useState(false)
  const [draftError, setDraftError] = useState('')
  const [tests, setTests] = useState<Record<number, { busy: boolean; error?: string; detail?: string; ok?: boolean }>>({})
  const [dailyBusy, setDailyBusy] = useState(false)
  const [pushOn, setPushOn] = useState(() => readNewsPush(config).enabled)
  const instant = useInstant()
  const toast = useToast()
  const confirm = useConfirm()

  const load = useCallback(() => {
    api.notify().then((s) => { setState(s); setLoadError('') }, (e) => setLoadError(errorText(e)))
  }, [])
  useEffect(load, [load])
  useEffect(() => { setPushOn(readNewsPush(config).enabled) }, [config])

  const patch = useConfigPatch((latest) => { onConfig(latest); onAudit(); refreshNotifyStatus() })

  if (!state) return loadError ? <ErrorState title="读取推送设置失败" error={loadError} onRetry={load} /> : <LoadingState inline label="正在读取推送设置" />

  const usableChannels = state.channels.filter((c) => c.usable).length // usable 由后端判断
  const autoOn = state.signals || state.daily || state.dailyBrief || state.weekly || state.opsAlerts
  const kindOf = (name: string) => state.kinds.find((k) => k.name === name)

  const toggleAuto = async (key: AutoKey, next: boolean) => {
    const text = settingText(`notify.${key}`)
    if (key === 'signals' && next) {
      const ok = await confirm({
        title: '开启信号推送总开关',
        message: '开启后可收到估值档切换提醒。要接收底部观察、顶部警戒和正式买卖信号，还需在“信号表现”中打开“择时信号”推送。确定开启？',
        confirmText: '确认开启',
      })
      if (!ok) return
    }
    const previous = state[key]
    setState({ ...state, [key]: next })
    setBusy(key)
    const ok = await instant({
      label: text.title, value: next, previous,
      apply: async (v) => { setState(await api.saveNotifySettings({ [key]: v })); onAudit(); refreshNotifyStatus() },
    })
    setBusy('')
    if (!ok) setState((s) => (s ? { ...s, [key]: previous } : s))
  }

  const togglePush = async (next: boolean) => {
    const previous = pushOn
    setPushOn(next)
    if (!await patch({ path: 'news.push.enabled', value: next, previous, label: settingText('news.push.enabled').title })) setPushOn(previous)
  }

  const sendDailyPreview = async () => {
    setDailyBusy(true)
    try {
      const res = await api.sendDailyTest()
      const failed = res.results.filter((r) => r.error)
      if (failed.length === 0) toast.success(`已向 ${res.results.length} 个机器人试发今日收盘简报`)
      else toast.error(failed.map((f) => `${f.name}：${f.error}`).join('；'))
    } catch (e) {
      toast.error(errorText(e))
    } finally {
      setDailyBusy(false)
      load()
    }
  }

  const startAdd = () => {
    const k = firstChannelKind(state.kinds)
    if (k) { setDraftError(''); setDraft({ id: 0, kind: k.name, name: '', config: {}, masked: {}, enabled: true }) }
  }
  const startEdit = (c: NotifyChannel) => {
    const config: Record<string, string> = {}
    for (const f of kindOf(c.kind)?.fields ?? []) if (!f.secret) config[f.key] = c.config[f.key] ?? ''
    setDraftError('')
    setDraft({ id: c.id, kind: c.kind, name: c.name, config, masked: c.config, enabled: c.enabled })
  }
  const submitDraft = async () => {
    if (!draft) return
    setDraftBusy(true)
    setDraftError('')
    try {
      await api.saveChannel(draft.id, { kind: draft.kind, name: draft.name, config: draft.config, enabled: draft.enabled })
      toast.success(draft.id ? '机器人已更新' : '机器人已添加，可以点“发测试消息”确认能收到')
      setDraft(null)
      load()
      refreshNotifyStatus()
      onAudit()
    } catch (e) {
      setDraftError(errorText(e))
    } finally {
      setDraftBusy(false)
    }
  }
  const remove = async (c: NotifyChannel) => {
    const ok = await confirm({ title: '删除推送机器人', message: `确认删除「${c.name}」吗？`, confirmText: '删除', danger: true })
    if (!ok) return
    try {
      await api.deleteChannel(c.id)
      toast.success(`已删除「${c.name}」`)
      load()
      refreshNotifyStatus()
      onAudit()
    } catch (e) {
      toast.error(errorText(e))
    }
  }
  const test = async (c: NotifyChannel) => {
    setTests((t) => ({ ...t, [c.id]: { busy: true } }))
    try {
      const r = await api.testChannel(c.id)
      setTests((t) => ({ ...t, [c.id]: { busy: false, ok: !r.error, error: r.error, detail: r.detail } }))
      load()
      refreshNotifyStatus()
    } catch (e) {
      setTests((t) => ({ ...t, [c.id]: { busy: false, error: errorText(e) } }))
    }
  }

  const auto = (key: AutoKey, extra?: Partial<Parameters<typeof SwitchRow>[0]>) => {
    const text = settingText(`notify.${key}`)
    return <SwitchRow settingKey={`notify.${key}`} title={text.title} description={<Desc text={text.desc} more={text.more} />} checked={!!state[key]} busy={busy === key}
      onChange={(next) => { void toggleAuto(key, next) }} {...extra} />
  }
  const editingKind = draft ? kindOf(draft.kind) : undefined
  const channelsText = settingText('notify.channels')
  const pushText = settingText('news.push.enabled')
  const logText = settingText('notify.log')

  return (
    <>
      {/* v7 N2：盘中最常调的“网页弹出与系统通知”放最上面（阈值、不限频、自动刷新、系统通知）；低频的机器人推送放在它下面。 */}
      <SettingGroup title={<span className="inline-flex items-center gap-1">网页弹出与系统通知<HelpTip helpKey="notify-settings" label="网页弹出与系统通知" /></span>} id="news-notify">
        <NotifySettings config={config} onConfig={(c) => { onConfig(c); onAudit() }} />
      </SettingGroup>

      {/* v5 W10（D2c）：分组标题下不写说明；没有机器人时给一个直达“添加机器人”的按钮，不用滚到页底找。 */}
      <SettingGroup title="收盘后自动推送"
        actions={usableChannels
          ? <span className="tag tag-muted">推到 {usableChannels} 个机器人</span>
          : state.channels.length === 0 && state.kinds.length > 0 && <button type="button" className="btn btn-ghost h-7 px-2.5 text-xs" onClick={() => { startAdd(); document.getElementById('notify-channels')?.scrollIntoView({ behavior: 'smooth', block: 'start' }) }}>
            <Plus className="h-3.5 w-3.5" aria-hidden />先添加机器人
          </button>}>
        <ChannelHint feature="auto" active={autoOn} className="px-4 py-2.5" />
        {auto('signals', state.signals ? { description: <Desc text={`自 ${state.since || '开启后'} 起推送新信号`} more={settingText('notify.signals').more} /> } : undefined)}
        {auto('daily')}
        <SettingRow title="试发一份收盘简报" description={<Desc text="发一份最新简报确认能收到" more="立即向已启用的机器人发送最新的收盘简报，确认格式和渠道都正常。" />}
          control={<button type="button" className="btn h-8 px-3 text-xs" disabled={dailyBusy || usableChannels === 0} onClick={() => { void sendDailyPreview() }}>
            <Send className="h-3.5 w-3.5" aria-hidden />{dailyBusy ? '发送中…' : '立即试发'}
          </button>} />
        {auto('dailyBrief')}
        {auto('dailyBriefModel', { disabled: !state.dailyBrief, badge: state.dailyBrief ? undefined : '先打开上一项' })}
        {auto('weekly')}
        {auto('opsAlerts')}
      </SettingGroup>

      <SettingGroup title="资讯推送到机器人">
        <SwitchRow settingKey="news.push.enabled" title={pushText.title} description={<Desc text={pushText.desc} more={pushText.more} />}
          badge="出厂默认：关" checked={pushOn} disabled={!config} busy={!config} onChange={(next) => { void togglePush(next) }} />
        <ChannelHint feature="news" active={pushOn} className="px-4 py-2.5" />
      </SettingGroup>

      <SettingGroup title={channelsText.title} description={<Desc text={channelsText.desc} more={channelsText.more} />} id="notify-channels"
        actions={state.kinds.length > 0 && <button type="button" className="btn btn-primary h-8 px-3 text-xs" onClick={startAdd} disabled={!!draft}><Plus className="h-3.5 w-3.5" aria-hidden />添加机器人</button>}>
        <div data-setting-key="notify.channels">
          {state.kinds.length === 0 && <p className="setting-note">当前版本没有可用的推送渠道类型。</p>}
          {state.channels.length === 0 && !draft && state.kinds.length > 0 && (
            <EmptyState title="还没有添加机器人" hint={kindOf(EASIEST_KIND) ? '最省事的是飞书群机器人：只要粘一个 Webhook 地址，加好后点“发测试消息”。' : '选平台、填 Webhook 地址就能收到推送。'}
              action={{ label: '添加机器人', onClick: startAdd }} />
          )}
          {state.channels.map((c) => {
            const t = tests[c.id]
            const summary = (kindOf(c.kind)?.fields ?? []).map((f) => `${f.label}：${c.config[f.key] || '—'}`).join(' · ')
            return (
              <SettingRow key={c.id} title={c.name} badge={!c.enabled ? '已停用' : c.usable === false ? '发不出去' : '已启用'}
                description={<>{summary ? <Desc text={c.kindLabel} more={summary} /> : c.kindLabel}{t && !t.busy && (t.ok ? <span className="ok-text"> · 测试消息已发出</span> : <span className="bad-text"> · <Desc text={`发送失败：${t.error}`} more={rawTip(t.detail)} /></span>)}</>}
                control={<>
                  <button type="button" className="btn btn-ghost h-8 px-2.5 text-xs" disabled={t?.busy} onClick={() => { void test(c) }}><Send className="h-3.5 w-3.5" aria-hidden />{t?.busy ? '发送中…' : '发测试消息'}</button>
                  <button type="button" className="btn btn-ghost h-8 px-2.5 text-xs" disabled={!!draft} onClick={() => startEdit(c)}>编辑</button>
                  <button type="button" className="btn btn-ghost h-8 px-2 text-xs text-[var(--bad)]" aria-label={`删除机器人「${c.name}」`} title="删除机器人" onClick={() => { void remove(c) }}><Trash2 className="h-3.5 w-3.5" /></button>
                </>} />
            )
          })}
          {draft && (
            <form className="channel-form" onSubmit={(e) => { e.preventDefault(); void submitDraft() }}>
              {draft.id === 0 && draft.kind === EASIEST_KIND && (
                <ol className="m-0 mb-3 grid list-decimal gap-1 pl-5 text-xs text-[var(--ink-2)]" data-channel-guide>
                  {FEISHU_STEPS.map((step) => <li key={step}>{step}</li>)}
                </ol>
              )}
              <div className="form-grid">
                <label className="field">
                  <span>平台</span>
                  <select value={draft.kind} disabled={draft.id !== 0} onChange={(e) => setDraft({ ...draft, kind: e.target.value, config: {}, masked: {} })}>
                    {state.kinds.map((k) => <option key={k.name} value={k.name}>{k.label}</option>)}
                  </select>
                </label>
                <label className="field">
                  <span>备注名称</span>
                  <input value={draft.name} placeholder={editingKind?.label} onChange={(e) => setDraft({ ...draft, name: e.target.value })} />
                </label>
                {editingKind?.fields.map((f) => (
                  <ChannelField key={f.key} field={f} value={draft.config[f.key] ?? ''} masked={draft.masked[f.key]}
                    onChange={(v) => setDraft({ ...draft, config: { ...draft.config, [f.key]: v } })} />
                ))}
              </div>
              {draftError && <p className="setting-error" role="alert">{draftError}</p>}
              <div className="form-foot">
                <span className="setting-inline text-xs">
                  <Switch checked={draft.enabled} onChange={(v) => setDraft({ ...draft, enabled: v })} aria-label="启用这个机器人" size="sm" />
                  启用这个机器人
                </span>
                <span style={{ flex: 1 }} />
                <button type="button" className="btn" onClick={() => setDraft(null)}>取消</button>
                <button type="submit" className="btn btn-primary" disabled={draftBusy}>{draftBusy ? '提交中…' : draft.id ? '确定修改' : '确定添加'}</button>
              </div>
            </form>
          )}
        </div>
      </SettingGroup>

      <SettingGroup title="消息内容">{auto('links')}</SettingGroup>

      {state.deliveries.length > 0 && (
        <SettingGroup title={logText.title} description={<Desc text={logText.desc} more={logText.more} />}>
          <div className="table-scroll" data-setting-key="notify.log">
            <table className="table static">
              <thead><tr><th>时间</th><th>消息</th><th>渠道</th><th>结果</th></tr></thead>
              <tbody>
                {state.deliveries.map((d) => {
                  const v = deliveryView(d)
                  return (
                    <tr key={d.id} data-status={d.status}>
                      <td className="mono nowrap">{bjDateTime(d.createdAt)}</td>
                      <td>{d.title}</td>
                      <td>{d.channel}</td>
                      <td className="small"><span className={v.tone === 'bad' ? 'bad-text font-semibold' : v.tone === 'ok' ? 'ok-text' : 'text-[var(--warn)]'}>{v.text}</span>{v.detail && <span className="muted"> · <Desc text={v.detail} more={v.raw} /></span>}</td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </div>
        </SettingGroup>
      )}
    </>
  )
}

function ChannelField({ field, value, masked, onChange }: { field: NotifyKind['fields'][number]; value: string; masked?: string; onChange: (v: string) => void }) {
  const placeholder = field.secret && masked ? `已填写（${masked}），留空保持不变` : ''
  return (
    <label className={`field ${field.key === 'webhook' ? 'span-2' : ''}`}>
      <span>{field.label}{field.required && <span className="bad-text"> *</span>}</span>
      <input type={field.secret ? 'password' : 'text'} autoComplete="off" value={value} placeholder={placeholder} onChange={(e) => onChange(e.target.value)} />
      {field.help && !(field.secret && masked) && <small className="muted">{field.help}</small>}
    </label>
  )
}
