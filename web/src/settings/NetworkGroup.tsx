import { useState } from 'react'
import { Wifi } from 'lucide-react'
import { api, ApiError, type AppConfigResp, type AppConfigSaveResp } from '../api'
import { saveResultMessage, withNetworkDraft, type NetworkDraft } from './settingsConfig'
import { useConfirm, useToast } from '../ui/Feedback'
import { SettingGroup } from '../ui/SettingGroup'
import { SettingRow, SwitchRow } from '../ui/SettingRow'
import { settingText } from './settingsIndex'
import { Desc } from './SettingInfo'

const draftOf = (resp: AppConfigResp): NetworkDraft => ({
  httpProxy: resp.config.httpProxy ?? '',
  disableUpdateCheck: resp.config.disableUpdateCheck ?? false,
  listen: resp.config.listen ?? '',
  allowedHosts: resp.config.allowedHosts?.join(', ') ?? '',
})
const sameDraft = (a: NetworkDraft, b: NetworkDraft) => a.disableUpdateCheck === b.disableUpdateCheck &&
  a.httpProxy.trim() === b.httpProxy.trim() && a.listen.trim() === b.listen.trim() && a.allowedHosts.trim() === b.allowedHosts.trim()

/** 网络：代理、访问地址与端口、允许的主机名。改错会打不开页面或断掉推送，所以要显式保存（方案 7.10、决策 D5）。 */
export function NetworkGroup({ resp, onSaved, onAudit }: { resp: AppConfigResp; onSaved: (r: AppConfigSaveResp) => void; onAudit: () => void }) {
  const [draft, setDraft] = useState<NetworkDraft>(() => draftOf(resp))
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [testing, setTesting] = useState(false)
  const [proxyResult, setProxyResult] = useState<{ ok: boolean; text: string } | null>(null)
  const toast = useToast()
  const confirm = useConfirm()
  const saved = draftOf(resp)
  const dirty = !sameDraft(draft, saved)


  const save = async () => {
    const listen = draft.listen.trim()
    const host = listen.slice(0, listen.lastIndexOf(':')).toLowerCase()
    const loopback = host === 'localhost' || host === 'localhost.' || host === '[::1]' || /^127(?:\.\d{1,3}){3}$/.test(host)
    const confirmPublic = listen !== (resp.config.listen ?? resp.defaults.listen) && listen.includes(':') && !loopback
    if (confirmPublic && !(await confirm({
      title: '确认开放网络访问',
      message: `访问地址 ${listen} 重启后允许其他设备访问。请只在受信任的网络里这样做，并确认已经设置了登录口令。`,
      confirmText: '确认保存',
      danger: true,
    }))) return
    setBusy(true)
    setError('')
    try {
      const r = await api.saveAppConfig(withNetworkDraft(resp.config, draft), confirmPublic)
      setDraft(draftOf({ ...resp, config: r.config }))
      onSaved(r)
      const message = saveResultMessage(r, '网络设置已保存')
      toast[message.level](message.text)
      onAudit()
    } catch (e) {
      setError(e instanceof ApiError ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }

  const testProxy = async () => {
    setTesting(true)
    setProxyResult(null)
    try {
      const r = await api.testProxy(draft.httpProxy)
      setProxyResult(r.ok ? { ok: true, text: `能连通（HTTP ${r.status} · ${r.elapsedMs} 毫秒）` } : { ok: false, text: `连不上：${r.error}` })
    } catch (e) {
      setProxyResult({ ok: false, text: e instanceof ApiError ? e.message : String(e) })
    } finally {
      setTesting(false)
    }
  }

  const proxy = settingText('httpProxy')
  const updates = settingText('disableUpdateCheck')
  const listen = settingText('listen')
  const hosts = settingText('allowedHosts')

  return (
    <SettingGroup title="网络"
      save={{
        onSave: () => { void save() },
        busy,
        disabled: !dirty,
        label: '保存网络设置',
        reason: dirty ? '改错访问地址或主机名会打不开页面，改错代理会让推送和海外资讯中断，所以这一组要核对后再保存。' : '这一组改错会影响访问，所以要显式保存；现在没有未保存的改动。',
      }}>
      <SettingRow settingKey="httpProxy" title={proxy.title} htmlFor="net-proxy"
        description={proxyResult ? (proxyResult.ok ? <span className="ok-text">{proxyResult.text}</span> : <span className="bad-text"><Desc text="连不上" more={proxyResult.text} /></span>) : <Desc text={proxy.desc} more={`${proxy.more ?? ''}代理改了立即用于下一次请求。`} />}
        control={<span className="setting-inline">
          <input id="net-proxy" className="setting-input mono w-64" placeholder="例如 http://127.0.0.1:7890" value={draft.httpProxy} onChange={(e) => setDraft({ ...draft, httpProxy: e.target.value })} />
          <button type="button" className="btn h-8 px-2.5 text-xs" disabled={testing || !draft.httpProxy.trim()} onClick={() => { void testProxy() }}>
            <Wifi className="h-3.5 w-3.5" aria-hidden />{testing ? '测速中…' : '测速'}
          </button>
        </span>} />
      <SwitchRow settingKey="disableUpdateCheck" title={updates.title} description={<Desc text={updates.desc} more={updates.more} />}
        checked={!draft.disableUpdateCheck} onChange={checked => setDraft({ ...draft, disableUpdateCheck: !checked })} />
      <SettingRow settingKey="listen" title={listen.title} description={<Desc text={listen.desc} more={listen.more} />} badge="需重启" htmlFor="net-listen"
        control={<input id="net-listen" className="setting-input mono w-48" value={draft.listen} onChange={(e) => setDraft({ ...draft, listen: e.target.value })} />} />
      <SettingRow settingKey="allowedHosts" title={hosts.title} description={<Desc text={hosts.desc} more={hosts.more} />} badge="需重启" htmlFor="net-hosts"
        control={<input id="net-hosts" className="setting-input mono w-64" placeholder="例如 mt.example.com" value={draft.allowedHosts} onChange={(e) => setDraft({ ...draft, allowedHosts: e.target.value })} />} />
      {error && <p className="setting-error" role="alert">{error}</p>}
    </SettingGroup>
  )
}
