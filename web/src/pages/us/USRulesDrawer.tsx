// v5 W4：美股交易规则的 L3 帮助抽屉（方案 6.3：规则不再写在右栏，入口是报价头“交易规则 ⓘ”和右栏时段条的“规则”）。
// 先放接口给的内容（今天开不开市、交易时段、规则要点、提醒、插件数据说明），再放 help/us.ts 里的规则说明（LULD、熔断、PDT、交收）。
import type { USSecurityStatus } from '../../api'
import { US_RULE_SECTIONS } from '../../help/us'
import { HelpDrawer } from '../../ui/HelpDrawer'
import { usNextOpenLine, usNextSpecialText, usRulesText, usTodayText } from './usPageModel'

/** 抽屉正文（纯展示，单测直接渲染）。 */
export function USRulesBody({ status }: { status: Pick<USSecurityStatus, 'today' | 'nextSpecialDay' | 'nextOpenDay' | 'rules' | 'source' | 'badge' | 'syncError' | 'metaDiffs'> }) {
  const t = status.today
  const reopen = usNextOpenLine(t, status.nextOpenDay)
  const next = usNextSpecialText(status.nextSpecialDay)
  return (
    <div className="page-help" data-ux-block="us-rules">
      <dl className="us-rules-dl">
        {t?.date && <><dt>今天（美东 {t.date}）</dt><dd>{usTodayText(t)}</dd></>}
        {reopen && <><dt>下次开市</dt><dd>{reopen}</dd></>}
        {next && <><dt>休市预告</dt><dd>{next}</dd></>}
        <dt>交易时段</dt><dd>{status.rules.session}</dd>
        <dt>交易规则</dt><dd>{usRulesText(status.rules)}</dd>
        {status.rules.notes?.length ? <><dt>提醒</dt><dd><ul>{status.rules.notes.map((n) => <li key={n}>{n}</li>)}</ul></dd></> : null}
        {status.source && (
          <>
            <dt>数据</dt>
            <dd>
              由插件「{status.source}」提供；{status.badge?.title || '免费公开源，非交易所授权'}。
              {status.syncError && <span className="us-warn"> 最近一次同步：{status.syncError}</span>}
              {status.metaDiffs?.length ? <span className="muted"> 插件的市场规则与本机不一致（以本机为准）：{status.metaDiffs.join('；')}</span> : null}
            </dd>
          </>
        )}
      </dl>
      {US_RULE_SECTIONS.map((s) => (
        <section key={s.key} data-rule={s.key}>
          <h3>{s.title}</h3>
          {s.body.map((p) => <p key={p}>{p}</p>)}
        </section>
      ))}
    </div>
  )
}

export function USRulesDrawer({ status, onClose }: { status: USSecurityStatus; onClose: () => void }) {
  return (
    <HelpDrawer page="us" title="美股交易规则" onClose={onClose}>
      <USRulesBody status={status} />
    </HelpDrawer>
  )
}
