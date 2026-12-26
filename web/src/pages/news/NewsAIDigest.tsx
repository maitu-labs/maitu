import { Sparkles } from 'lucide-react'
import type { NewsAIResp, NewsItemWithAI } from '../../api/types'
import { bjClock } from '../../fmt'
import { HelpTip } from '../../ui/HelpTip'
import { hashHref } from '../../ui/stateViewsModel'
import { SecName } from '../../ui/SecName'
import { securityNewsHref } from '../../notifyRules'
import { aiStatusTag, digestView, horizonLine, trackShort } from './newsAIModel'

/**
 * v4 P10 资讯详情顶部的“摘要位”（方案 7.4，决策 D4）：
 * AI 生效时显示一句话摘要、影响对象、方向与依据句（原文子串），方向旁紧跟这类判断的上线战绩，样本不足写“尚无战绩”；
 * 没配模型或开关没开时显示“规则摘要”：原文前 60 字 + 规则分类，不显示方向。全部按纯文本渲染。
 * 方向不配色、不加粗（方案 8.5：没有战绩时不强调方向）。
 * v5 W7：规则摘要时 AI 没生效的原因改成头部一个小标签（悬停看原因、点击去设置），这条没做 AI 摘要的原因放进标签的悬停；
 * “不构成投资建议”只在 AI 模式下出现。
 * 评审标记沿用 P2 的 AI 卡片：data-ux-block="ai-insight"、模式 data-insight-mode，依据句带 data-cite（帮助条目键 news-ai-digest）。
 */
export function NewsAIDigest({ item, ai, simAccount }: { simAccount?: number; item: NewsItemWithAI; ai: NewsAIResp | null }) {
  const view = digestView(item, ai)
  const track = ai?.track
  const tag = view.mode === 'rule' ? aiStatusTag(ai) : null
  return (
    <div className="news-ai" data-ux-block="ai-insight" data-help-key="news-ai-digest" data-ai-source={view.mode} role="region" aria-label={view.mode === 'ai' ? 'AI 摘要' : '规则摘要'}>
      <div className="news-ai-head">
        <Sparkles className="h-3.5 w-3.5 text-[var(--accent)]" aria-hidden />
        <strong data-insight-mode={view.mode}>{view.mode === 'ai' ? 'AI 摘要' : '规则摘要'}</strong>
        <span className="muted">{view.mode === 'ai' ? `生成于 ${bjClock(view.at, false)}` : `规则分类：${view.category}`}</span>
        {tag ? (tag.href ? <a className="tag tag-muted no-underline" href={hashHref(tag.href)} title={tag.title}>{tag.label}</a> : <span className="tag tag-muted" title={tag.title}>{tag.label}</span>)
          : view.mode === 'rule' && view.note && <span className="tag tag-muted" title={view.note}>未做 AI 摘要</span>}
        <HelpTip helpKey="news-ai-digest" label="AI 摘要与影响判断" className="ml-auto" />
      </div>
      <p className="news-ai-summary">{view.summary || '这条资讯没有可摘要的文字。'}</p>
      {view.mode === 'ai' ? (
        <dl className="news-ai-facts">
          {view.targets.length > 0 && (
            <div>
              <dt>影响对象</dt>
              <dd className="flex flex-wrap items-baseline gap-x-2">
                {view.targets.map(t => t.type === 'stock'
                  ? <SecName key={`s:${t.code}`} code={t.code} name={t.name || undefined} href={securityNewsHref(t.code, item.id, simAccount)} />
                  : <span key={`i:${t.code}`}>{t.name}<span className="muted text-[11px]">（行业）</span></span>)}
              </dd>
            </div>
          )}
          <div>
            <dt>方向</dt>
            <dd>
              <span className="tag tag-muted">{view.direction}</span>
              {view.directional && <span className="muted ml-1.5" title={track?.basis}>{track ? track.text : trackShort(null)}</span>}
              {!view.directional && <span className="muted ml-1.5">不进战绩（只有利好 / 利空才统计准不准）</span>}
            </dd>
          </div>
          {view.evidence && (
            <div>
              <dt>依据</dt>
              <dd><q className="news-ai-evidence" data-cite="evidence" title="原文里的这句话，可在下方正文中找到">{view.evidence}</q><span className="muted text-[11px]">（原文）</span></dd>
            </div>
          )}
        </dl>
      ) : null}
      {view.mode === 'ai' && view.directional && track && (
        <details className="news-ai-track">
          <summary>方向判断战绩明细</summary>
          <ul>{track.horizons.map(h => <li key={h.horizon}>{horizonLine(h, track.minSamples)}</li>)}</ul>
          <p className="muted m-0">{track.basis}</p>
        </details>
      )}
      {view.mode === 'ai' && <p className="muted m-0 text-[11px]">AI 只做摘要和方向参考，不构成投资建议；方向判断要看战绩，别只凭一条资讯下单。</p>}
    </div>
  )
}
