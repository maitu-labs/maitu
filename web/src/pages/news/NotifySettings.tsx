import { useEffect, useRef, useState } from 'react'
import { api, type AppConfig, type AppConfigSaveResp } from '../../api'
import { useConfigPatch } from '../../hooks/useConfigPatch'
import { useNews } from '../../newsStore'
import { CATEGORY_HINT, CATEGORY_LABEL, NOTIFY_ROWS, THRESHOLD_OPTIONS, readNewsNotify, type NewsNotifyConfig, type NotifyRowKey } from '../../notifyRules'
import { settingText } from '../../settings/settingsIndex'
import { Desc } from '../../settings/SettingInfo'
import { Segmented } from '../../ui/Segmented'
import { TimeField } from '../../ui/TimeDateField'
import { SettingRow, SwitchRow } from '../../ui/SettingRow'
import '../../settings/controls.css'

const PER_MINUTE = [1, 2, 3, 4, 5, 6, 8, 10]
const THRESHOLD_SEG = THRESHOLD_OPTIONS.map((o) => ({ value: String(o.value), label: o.label }))
const thresholdLabel = (v: number) => THRESHOLD_OPTIONS.find((o) => o.value === v)?.label ?? String(v)
/**
 * 级别说明（v5 W11，方案 D2c）：原来常驻在设置下面的一段小字收进“资讯弹出阈值”的 ⓘ；
 * 弹出位置按 v5 外壳改写（顶栏下方一行，收起后在消息中心的“资讯”标签里），不再用 v4 的弹出位置描述。
 */
const LEVEL_NOTE = '级别：紧急 = 可能当天大幅影响价格（降准、停牌、重大事故），在顶栏下方弹出一行，随后收进消息中心；重要 = 值得当天看（回购、业绩预告）；一般 = 只进资讯页和消息中心。同一事件只弹一次；页面在后台时不弹，回到前台后汇总成一条。'

/**
 * V11 资讯通知设置（方案 9.2），v4 P7 改为即时生效（方案 7.10、决策 D5）：每类资讯一行分段选择，开关与选项改了就保存，
 * 提示里 5 秒内可撤销；免打扰起止两项都填好（或都清空）时一起保存。网页弹出通知与机器人推送共用这一套阈值。
 * 设置页传入共享配置（config / onConfig）；资讯页弹窗里单独使用时自己读一次配置。
 */
export function NotifySettings({ config, onConfig }: {
  config?: AppConfig | null
  /** 每次即时保存（含撤销）后收到服务端最新配置。 */
  onConfig?: (config: AppConfig) => void
  /** @deprecated 即时生效后没有“保存”这一步，不再调用；保留只为兼容旧调用方。 */
  onSaved?: (r: AppConfigSaveResp) => void
}) {
  const { notify, setNotify } = useNews()
  const [value, setValue] = useState<NewsNotifyConfig>(() => (config ? readNewsNotify(config) : notify))
  const [quiet, setQuiet] = useState({ start: value.quietStart, end: value.quietEnd })
  const [busy, setBusy] = useState('')
  const fetched = useRef(false)

  useEffect(() => {
    if (config) {
      const next = readNewsNotify(config)
      setValue(next)
      setQuiet({ start: next.quietStart, end: next.quietEnd })
      return
    }
    // 设置页传了 config（加载中为 null）就等它，不再自己多发一次 /api/config。
    if (config === null || fetched.current) return
    fetched.current = true
    let alive = true
    // 资讯页弹窗里单独打开时以服务端为准（别的标签页可能改过）。
    api.appConfig().then((r) => {
      if (!alive) return
      const next = readNewsNotify(r.config)
      setValue(next)
      setQuiet({ start: next.quietStart, end: next.quietEnd })
    }, () => { /* 读不到时用当前值 */ })
    return () => { alive = false }
  }, [config])

  const apply = useConfigPatch((latest) => {
    const next = readNewsNotify(latest)
    setValue(next)
    setQuiet({ start: next.quietStart, end: next.quietEnd })
    setNotify(next)
    onConfig?.(latest)
  })

  const run = async (key: string, optimistic: NewsNotifyConfig, change: Parameters<typeof apply>[0]) => {
    const before = value
    setValue(optimistic)
    setBusy(key)
    const ok = await apply(change)
    setBusy('')
    if (!ok) setValue(before)
  }

  const setThreshold = (key: NotifyRowKey, next: number) => run(`t.${key}`, { ...value, thresholds: { ...value.thresholds, [key]: next } }, {
    path: `news.notify.thresholds.${key}`, value: next, previous: value.thresholds[key],
    label: `「${CATEGORY_LABEL[key]}」资讯的弹出阈值`, valueText: `“${thresholdLabel(next)}”`,
  })

  // 免打扰：两项都填好或都清空才保存；只填了一项时提示，不保存。
  const quietInvalid = Boolean(quiet.start) !== Boolean(quiet.end)
  const commitQuiet = (start: string, end: string) => {
    setQuiet({ start, end })
    if (Boolean(start) !== Boolean(end)) return
    if (start === value.quietStart && end === value.quietEnd) return
    void run('quiet', { ...value, quietStart: start, quietEnd: end }, {
      path: 'news.notify', value: { quietStart: start, quietEnd: end }, previous: { quietStart: value.quietStart, quietEnd: value.quietEnd },
      label: '免打扰时段', valueText: start ? `${start}–${end}` : '不设置',
    })
  }

  const thresholds = settingText('news.notify.thresholds')
  const mineBoost = settingText('news.notify.mineBoost')
  const perMinute = settingText('news.notify.perMinute')
  const quietText = settingText('news.notify.quiet')

  return (
    <div data-ux-block="notify-settings" data-help-key="notify-settings">
      <SettingRow settingKey="news.notify.thresholds" title={thresholds.title} description={<Desc text={thresholds.desc} more={`${thresholds.more ?? ''}${LEVEL_NOTE}`} />}>
        <div className="setting-sublist">
          {NOTIFY_ROWS.map((key) => (
            <SettingRow key={key} settingKey={`news.notify.thresholds.${key}`} title={CATEGORY_LABEL[key]}
              description={<Desc text={CATEGORY_HINT[key]} more={`达到所选级别的“${CATEGORY_LABEL[key]}”资讯才弹出；选“不弹”只进资讯页和消息中心。`} />}
              control={<Segmented size="sm" aria-label={`${CATEGORY_LABEL[key]}资讯的弹出阈值`} value={String(value.thresholds[key])}
                disabled={busy === `t.${key}`} options={THRESHOLD_SEG} onChange={(v) => { void setThreshold(key, Number(v)) }} />} />
          ))}
        </div>
      </SettingRow>
      <SwitchRow settingKey="news.notify.mineBoost" title={mineBoost.title} description={<Desc text={mineBoost.desc} more={mineBoost.more} />} checked={value.mineBoost} busy={busy === 'mine'}
        onChange={(next) => { void run('mine', { ...value, mineBoost: next }, { path: 'news.notify.mineBoost', value: next, previous: value.mineBoost, label: mineBoost.title }) }} />
      <SettingRow settingKey="news.notify.perMinute" title={perMinute.title} description={<Desc text={perMinute.desc} more={perMinute.more} />} htmlFor="notify-per-minute"
        control={<select id="notify-per-minute" className="setting-input" value={value.perMinute} disabled={busy === 'rate'}
          onChange={(e) => { const next = Number(e.target.value); void run('rate', { ...value, perMinute: next }, { path: 'news.notify.perMinute', value: next, previous: value.perMinute, label: perMinute.title, valueText: `${next} 条` }) }}>
          {PER_MINUTE.map((n) => <option key={n} value={n}>{n} 条</option>)}
        </select>} />
      <SettingRow settingKey="news.notify.quiet" title={quietText.title} description={quietInvalid ? '开始和结束都填好才会保存；两项都清空表示不设免打扰。' : <Desc text={quietText.desc} more={quietText.more} />}
        control={<span className="setting-inline">
          <TimeField allowEmpty className="setting-input" aria-label="免打扰开始时间" aria-invalid={quietInvalid && !quiet.start ? true : undefined} value={quiet.start} disabled={busy === 'quiet'}
            onCommit={(v) => commitQuiet(v, quiet.end)} />
          <span className="text-xs text-[var(--ink-2)]">至</span>
          <TimeField allowEmpty className="setting-input" aria-label="免打扰结束时间" aria-invalid={quietInvalid && !quiet.end ? true : undefined} value={quiet.end} disabled={busy === 'quiet'}
            onCommit={(v) => commitQuiet(quiet.start, v)} />
        </span>} />
    </div>
  )
}
