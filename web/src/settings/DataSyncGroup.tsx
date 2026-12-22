import { useEffect, useRef, useState } from 'react'
import { api, type AppConfig } from '../api'
import { DataMaintenance } from '../DataMaintenance'
import { useConfigPatch } from '../hooks/useConfigPatch'
import { SettingGroup } from '../ui/SettingGroup'
import { SettingRow, SwitchRow } from '../ui/SettingRow'
import { LoadingState } from '../ui/StateViews'
import { CryptoSettings } from './CryptoSettings'
import { errorText } from './instantChange'
import { effectiveNewsSources, NEWS_SOURCE_CHOICES, newsSourceLabel, toggleNewsSource } from './newsSources'
import { settingText } from './settingsIndex'
import { useInstant } from './useInstant'
import { DateField, TimeField } from '../ui/TimeDateField'
import { Desc } from './SettingInfo'

const HHMM = /^([01]\d|2[0-3]):[0-5]\d$/

/** 数据与同步：每日同步时间、资讯源、历史回填起点、数据维护、加密行情。全部即时生效，提示里可撤销。 */
export function DataSyncGroup({ config, onConfig, onAudit }: { config: AppConfig | null; onConfig: (c: AppConfig) => void; onAudit: () => void }) {
  const [schedule, setSchedule] = useState<{ start: string; deadline: string } | null>(null)
  const [scheduleDraft, setScheduleDraft] = useState({ start: '', deadline: '' })
  const [scheduleError, setScheduleError] = useState('')
  const [busy, setBusy] = useState('')
  const [backfill, setBackfill] = useState(config?.backfillStart ?? '')
  const instant = useInstant()
  // 撤销回调在 5 秒后执行，要读那时的资讯源列表。
  const latestSources = useRef<string[] | null>(config?.news.sources ?? null)
  // 乐观显示：点了立刻变位（保存要 1–3 秒，后端热重建采集源）；失败时回到服务端的值。
  const [optimistic, setOptimistic] = useState<string[] | null>(null)
  const patch = useConfigPatch((latest) => { onConfig(latest); onAudit() })

  useEffect(() => {
    api.notify().then((s) => {
      const v = { start: s.scheduleStart || '17:30', deadline: s.scheduleDeadline || '22:00' }
      setSchedule(v)
      setScheduleDraft(v)
    }, (e) => setScheduleError(errorText(e)))
  }, [])
  useEffect(() => { setBackfill(config?.backfillStart ?? ''); latestSources.current = config?.news.sources ?? null }, [config])

  const commitSchedule = async (next: { start: string; deadline: string }) => {
    setScheduleDraft(next)
    if (!schedule || (next.start === schedule.start && next.deadline === schedule.deadline)) return
    if (!HHMM.test(next.start) || !HHMM.test(next.deadline)) return setScheduleError('时间格式应为 时:分，例如 17:30')
    if (next.deadline <= next.start) return setScheduleError('最晚重试时间要晚于开始时间')
    setScheduleError('')
    const previous = schedule
    setBusy('schedule')
    const ok = await instant({
      label: '每日自动同步时间', value: next, previous, valueText: `${next.start} 开始、最晚 ${next.deadline}`,
      message: `每日自动同步时间已改为 ${next.start} 开始、最晚 ${next.deadline}`,
      apply: async (v) => {
        const s = await api.saveNotifySettings({ scheduleStart: v.start, scheduleDeadline: v.deadline })
        const saved = { start: s.scheduleStart, deadline: s.scheduleDeadline }
        setSchedule(saved)
        setScheduleDraft(saved)
        onAudit()
      },
    })
    setBusy('')
    if (!ok) setScheduleDraft(previous)
  }

  const sources = optimistic ?? config?.news.sources ?? null
  const enabled = new Set(effectiveNewsSources(sources))
  // 一个资讯源在保存时整组开关都先挡住：下一次切换要基于这次保存后的列表，否则连点两个源会互相覆盖。
  const sourceBusy = busy.startsWith('src.')
  const toggleSource = (key: string, on: boolean) => {
    if (sourceBusy) return
    const label = newsSourceLabel(key)
    const next = toggleNewsSource(sources, key, on)
    setOptimistic(next)
    setBusy(`src.${key}`)
    void patch({
      path: 'news.sources', value: next, previous: effectiveNewsSources(sources),
      // 撤销只恢复这一个源：5 秒内又改了别的源时，按当时的最新列表计算。
      undoValue: () => toggleNewsSource(latestSources.current, key, !on),
      label: `资讯源「${label}」`, valueText: on ? '打开' : '关闭',
    }).finally(() => { setOptimistic(null); setBusy('') })
  }

  const commitBackfill = (next: string) => {
    const previous = config?.backfillStart ?? ''
    if (!config || next === previous) return
    if (!/^\d{4}-\d{2}-\d{2}$/.test(next)) { setBackfill(previous); return }
    setBackfill(next)
    setBusy('backfill')
    void patch({ path: 'backfillStart', value: next, previous, label: '历史数据回填起点', valueText: next }).then((ok) => { if (!ok) setBackfill(previous) }).finally(() => setBusy(''))
  }

  const sched = settingText('sync.schedule')
  const src = settingText('news.sources')
  const back = settingText('backfillStart')

  return (
    <>
      <SettingGroup title="自动同步">
        <SettingRow settingKey="sync.schedule" title={sched.title} description={scheduleError || <Desc text={sched.desc} more={sched.more} />}
          control={<span className="setting-inline">
            <label className="sr-only" htmlFor="sync-start">开始时间</label>
            <TimeField id="sync-start" className="setting-input" value={scheduleDraft.start} disabled={!schedule || busy === 'schedule'} aria-invalid={scheduleError ? true : undefined}
              onCommit={(v) => { void commitSchedule({ ...scheduleDraft, start: v }) }} />
            <span className="text-xs text-[var(--ink-2)]">开始，最晚</span>
            <label className="sr-only" htmlFor="sync-deadline">最晚重试时间</label>
            <TimeField id="sync-deadline" className="setting-input" value={scheduleDraft.deadline} disabled={!schedule || busy === 'schedule'} aria-invalid={scheduleError ? true : undefined}
              onCommit={(v) => { void commitSchedule({ ...scheduleDraft, deadline: v }) }} />
          </span>} />
        <SettingRow settingKey="backfillStart" title={back.title} description={<Desc text={back.desc} more={back.more} />} htmlFor="backfill-start"
          control={<DateField id="backfill-start" className="setting-input" value={backfill} disabled={!config || busy === 'backfill'} onCommit={commitBackfill} />} />
      </SettingGroup>

      <SettingGroup title="资讯采集">
        <SettingRow settingKey="news.sources" title={src.title} description={<Desc text={config ? `现在打开 ${enabled.size} 个来源` : src.desc} more={`${src.desc}；${src.more ?? ''}`} />}>
          {/* 配置读回来之前不画开关：否则会先显示默认集合，看起来像“关掉的源又开了”。 */}
          {!config ? <LoadingState inline label="正在读取资讯源" /> : <div className="setting-sublist">
            {NEWS_SOURCE_CHOICES.map((s) => (
              <SwitchRow key={s.key} settingKey={`news.sources.${s.key}`} title={s.label} description={s.desc ? <Desc text={s.desc} more={s.more} /> : undefined}
                badge={s.defaultOn ? undefined : <span className="setting-factory">出厂默认：关</span>}
                checked={enabled.has(s.key)} busy={sourceBusy} onChange={(on) => toggleSource(s.key, on)} />
            ))}
          </div>}
        </SettingRow>
      </SettingGroup>

      <SettingGroup title="数据维护">
        <DataMaintenance onChanged={onAudit} />
      </SettingGroup>

      <CryptoSettings collect config={config} onConfig={(c) => { onConfig(c); onAudit() }} />
    </>
  )
}

