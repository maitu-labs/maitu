import { useEffect, useRef, useState } from 'react'
import { api, type AppConfig, type AppConfigSaveResp } from '../../api'
import { useConfigPatch } from '../../hooks/useConfigPatch'
import { useNews } from '../../newsStore'
import { CATEGORY_HINT, CATEGORY_LABEL, NOTIFY_ROWS, PER_MINUTE_OPTIONS, THRESHOLD_OPTIONS, perMinuteLabel, readNewsNotify, type NewsNotifyConfig, type NotifyRowKey } from '../../notifyRules'
import { useNewsPrefs } from '../../hooks/useNewsPrefs'
import { TOAST_MAX_MAX, TOAST_MAX_MIN, TOAST_POSITIONS, type ToastPosition } from '../../newsPrefs'
import { currentSystemNotifyState, permissionOutcome, systemNotifyAvailable, systemNotifyHint, type SystemNotifyState } from '../../systemNotify'
import { useToast } from '../../ui/Feedback'
import { settingText } from '../../settings/settingsIndex'
import { Desc } from '../../settings/SettingInfo'
import { ChannelHint } from '../../ui/ChannelHint'
import { Segmented } from '../../ui/Segmented'
import { TimeField } from '../../ui/TimeDateField'
import { SettingRow, SwitchRow } from '../../ui/SettingRow'
import '../../settings/controls.css'

const TOAST_MAX_SEG = Array.from({ length: TOAST_MAX_MAX - TOAST_MAX_MIN + 1 }, (_, i) => ({ value: String(TOAST_MAX_MIN + i), label: `${TOAST_MAX_MIN + i} 条` }))
const TOAST_POSITION_SEG = TOAST_POSITIONS.map((p) => ({ value: p.value, label: p.label }))
const THRESHOLD_SEG = THRESHOLD_OPTIONS.map((o) => ({ value: String(o.value), label: o.label }))
const thresholdLabel = (v: number) => THRESHOLD_OPTIONS.find((o) => o.value === v)?.label ?? String(v)
/**
 * 级别说明（v5 W11，方案 D2c）：原来常驻在设置下面的一段小字收进“资讯弹出阈值”的 ⓘ；
 * 弹出位置按 v7 外壳改写（默认视口底部居中，可在设置里换到右上、右下或左下；收起后在消息中心的“资讯”标签里），不再用 v4 的弹出位置描述。
 */
const LEVEL_NOTE = '级别：紧急 = 可能当天大幅影响价格（降准、停牌、重大事故），在页面上弹出一行（默认底部居中，可设置位置和同时显示条数），随后收进消息中心；重要 = 值得当天看（回购、业绩预告）；一般 = 只进资讯页和消息中心。同一事件只弹一次；页面在后台时不在网页里弹，回到前台后汇总成一条（打开“系统通知”后由浏览器的系统通知弹出）。'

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
  const autoText = settingText('news.autoRefresh')
  const systemText = settingText('news.systemNotify')
  const foregroundText = settingText('news.systemForeground')

  return (
    <div data-ux-block="notify-settings" data-help-key="notify-settings">
      <ChannelHint feature="news" active={NOTIFY_ROWS.some((key) => value.thresholds[key] > 0)} className="px-4 py-2.5" />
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
          onChange={(e) => { const next = Number(e.target.value); void run('rate', { ...value, perMinute: next }, { path: 'news.notify.perMinute', value: next, previous: value.perMinute, label: perMinute.title, valueText: perMinuteLabel(next) }) }}>
          {PER_MINUTE_OPTIONS.map((n) => <option key={n} value={n}>{perMinuteLabel(n)}</option>)}
        </select>} />
      <LocalNewsPrefs autoText={autoText} systemText={systemText} foregroundText={foregroundText} />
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

type SettingCopy = ReturnType<typeof settingText>

/**
 * v7 N1：只保存在这个浏览器的三项——资讯页自动并入新资讯、浏览器系统通知、前台时也弹系统通知。
 * 打开系统通知时在点击里直接请求权限（浏览器要求由用户操作触发）；被拒绝时提示怎么在浏览器里改回“允许”。
 * 不可用（非 HTTPS/localhost、浏览器不支持）时开关置灰，原因放在 ⓘ 里。
 */
function LocalNewsPrefs({ autoText, systemText, foregroundText }: { autoText: SettingCopy; systemText: SettingCopy; foregroundText: SettingCopy }) {
  const [prefs, setPrefs] = useNewsPrefs()
  const maxText = settingText('news.toastMax')
  const posText = settingText('news.toastPosition')
  const toast = useToast()
  const [state, setState] = useState<SystemNotifyState>(() => currentSystemNotifyState())
  const [asking, setAsking] = useState(false)
  // 权限可能在浏览器的站点设置里改过：回到这个页面时重新读一次。
  useEffect(() => {
    const sync = () => { if (document.visibilityState === 'visible') setState(currentSystemNotifyState()) }
    document.addEventListener('visibilitychange', sync)
    return () => document.removeEventListener('visibilitychange', sync)
  }, [])
  const available = systemNotifyAvailable(state)
  const systemOn = available && prefs.systemNotify && state === 'granted'
  const toggleSystem = (next: boolean) => {
    if (!next) { setPrefs({ systemNotify: false }); return }
    if (state === 'granted') { setPrefs({ systemNotify: true }); toast.success('已打开系统通知'); return }
    setAsking(true)
    let request: Promise<string>
    try {
      request = Promise.resolve(Notification.requestPermission())
    } catch {
      request = Promise.resolve(currentSystemNotifyState())
    }
    void request.then((result) => {
      const outcome = permissionOutcome(result)
      setState(currentSystemNotifyState())
      setPrefs({ systemNotify: outcome.on })
      toast[outcome.kind](outcome.message, outcome.kind === 'error' ? { durationMs: 12_000 } : undefined)
    }, () => toast.error('请求通知权限失败')).finally(() => setAsking(false))
  }
  return (
    <>
      {/* v7 N3：同时显示条数与弹出位置（本机），紧跟“每分钟最多弹出”。 */}
      <SettingRow settingKey="news.toastMax" title={maxText.title} description={<Desc text={maxText.desc} more={maxText.more} />}
        control={<Segmented size="sm" aria-label="同时显示几条资讯弹出" value={String(prefs.toastMax)} options={TOAST_MAX_SEG}
          onChange={(v) => { setPrefs({ toastMax: Number(v) }) }} />} />
      <SettingRow settingKey="news.toastPosition" title={posText.title} description={<Desc text={posText.desc} more={posText.more} />}
        control={<Segmented size="sm" aria-label="资讯弹出的位置" value={prefs.toastPosition} options={TOAST_POSITION_SEG}
          onChange={(v) => { setPrefs({ toastPosition: v as ToastPosition }) }} />} />
      <SwitchRow settingKey="news.autoRefresh" title={autoText.title} description={<Desc text={autoText.desc} more={autoText.more} />}
        checked={prefs.autoRefresh} onChange={(next) => { setPrefs({ autoRefresh: next }) }} />
      <SwitchRow settingKey="news.systemNotify" title={systemText.title}
        description={<Desc text={systemText.desc} more={`${systemText.more ?? ''}${systemNotifyHint(state)}`} />}
        checked={systemOn} disabled={!available} busy={asking} onChange={toggleSystem} />
      <SwitchRow settingKey="news.systemForeground" title={foregroundText.title} description={<Desc text={foregroundText.desc} more={foregroundText.more} />}
        badge={systemOn ? undefined : '先打开上一项'} checked={prefs.systemForeground} disabled={!systemOn} onChange={(next) => { setPrefs({ systemForeground: next }) }} />
    </>
  )
}
