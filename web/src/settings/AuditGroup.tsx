import { useCallback, useEffect, useState } from 'react'
import { RefreshCw } from 'lucide-react'
import { api, type AuditEntry } from '../api'
import { HelpTip } from '../ui/HelpTip'
import { SettingGroup } from '../ui/SettingGroup'
import { EmptyState, ErrorState, LoadingState } from '../ui/StateViews'
import { AUDIT_FILTERS, auditSentence, auditTime, groupAudits } from './auditText'

/**
 * 操作记录（方案 7.10）：一行一句白话（“12-11 20:44 你在数据健康点了「补齐指数」”），原始动作与 JSON 折叠在“详情”。
 * v5 W10（方案 6.8）：相邻的同类操作合并成一条，写“×6 · 20:24 起”，详情里列出每一条。只改显示，不改存储格式。
 */
export function AuditGroup({ reloadKey }: { reloadKey: number }) {
  const [filter, setFilter] = useState('')
  const [items, setItems] = useState<AuditEntry[] | null>(null)
  const [error, setError] = useState('')

  const load = useCallback(() => {
    setError('')
    api.audits(filter, 100).then(setItems, (e) => setError(e instanceof Error ? e.message : String(e)))
  }, [filter])
  // 进入这一组、换筛选或别的分组改了设置之后都重新拉一次。
  useEffect(load, [load, reloadKey])

  return (
    <SettingGroup title={<span className="inline-flex items-center gap-1">最近 100 条<HelpTip helpKey="audit-log" label="操作记录" /></span>}
      actions={<>
        <label className="sr-only" htmlFor="audit-filter">按类别筛选</label>
        <select id="audit-filter" className="setting-input h-8 text-xs" value={filter} onChange={(e) => setFilter(e.target.value)}>
          {AUDIT_FILTERS.map((f) => <option key={f.value} value={f.value}>{f.label}</option>)}
        </select>
        <button type="button" className="btn btn-ghost h-8 px-2 text-xs" onClick={load} aria-label="刷新操作记录"><RefreshCw className="h-3.5 w-3.5" aria-hidden />刷新</button>
      </>}>
      <div data-setting-key="audit.log" data-ux-block="audit-log" data-help-key="audit-log">
        {error ? <div className="p-4"><ErrorState title="读取操作记录失败" error={error} onRetry={load} /></div>
          : !items ? <LoadingState inline label="正在读取操作记录" className="px-4 py-3" />
          : items.length === 0 ? <EmptyState title={filter ? '这一类还没有记录' : '还没有操作记录'} hint="改设置、修复数据、安装插件或签发令牌后会记在这里。" action={filter ? { label: '看全部类别', onClick: () => setFilter('') } : null} />
          : (
            <ul className="audit-list">
              {groupAudits(items).map(({ entry: a, items: group, count, firstAt }) => (
                <li key={a.id} data-audit-count={count}>
                  <time dateTime={a.at}>{auditTime(a.at)}</time>
                  <span className="audit-text">
                    {auditSentence(a)}
                    {count > 1 && <span className="audit-repeat mono" title={`${count} 次，最早 ${auditTime(firstAt)}`}> ×{count} · {auditTime(firstAt).slice(6)} 起</span>}
                  </span>
                  <details>
                    <summary>详情</summary>
                    <pre>{JSON.stringify(count > 1
                      ? group.map((g) => ({ 时间: auditTime(g.at), 动作: g.action, 对象: g.target || undefined, 来源: g.actor, 内容: g.detail }))
                      : { 动作: a.action, 对象: a.target || undefined, 来源: a.actor, 内容: a.detail }, null, 2)}</pre>
                  </details>
                </li>
              ))}
            </ul>
          )}
      </div>
    </SettingGroup>
  )
}
