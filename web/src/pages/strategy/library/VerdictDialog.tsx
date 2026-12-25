import { Modal } from '../../../ui/Modal'
import { VERDICT_CAVEAT, VERDICT_LABEL, VERDICT_RULES, type Verdict, type VerdictCheck } from './strategyVerdict'

const STATE_TEXT: Record<VerdictCheck['state'], string> = { ok: '满足', no: '不满足', missing: '缺数据' }

/** v11-P1：点卡片上的结论打开。先逐条列出这条策略满足哪几条，再写三档怎么定；规则文字和判断在同一个文件（strategyVerdict.ts）。 */
export function VerdictDialog({ name, verdict, onClose }: { name: string; verdict: Verdict; onClose: () => void }) {
  return (
    <Modal title={`${verdict.label}：${name}`} description={verdict.text} size="lg" onClose={onClose}>
      <div className="strat-rule" data-ux-block="strategy-verdict-rule">
        {verdict.checks.length > 0 && (
          <ul className="strat-rule-checks" aria-label="逐条判断">
            {verdict.checks.map((c) => (
              <li key={c.id} data-state={c.state}>
                <b>{STATE_TEXT[c.state]}</b>
                <span>{c.label}<small>{c.detail}</small></span>
              </li>
            ))}
          </ul>
        )}
        <dl className="strat-rule-levels">
          {VERDICT_RULES.map((r) => <div key={r.level}><dt>{VERDICT_LABEL[r.level]}</dt><dd>{r.text}</dd></div>)}
        </dl>
        <p>{VERDICT_CAVEAT}</p>
      </div>
    </Modal>
  )
}
