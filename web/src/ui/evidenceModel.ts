// v5 EvidenceText（方案 4.6、D2a）的纯函数：把“上涨 3,120 家[F1]”切成“普通文本 + 带出处的锚点”。
// 正文不再显示 F 角标：[F#] 前面的数字（没有数字时是前面的几个字）加淡虚线，悬停看“来源 · 原值 · 时间”。
// 本文件需能被 node --test 直接导入（只用可擦除的类型语法）。单测见 evidenceModel.test.mjs。
import { splitCites } from './aiInsightModel.ts'

export type EvidenceSegment =
  | { type: 'text'; text: string }
  /** 带出处的锚点：text 是要加虚线的原文（可能含 **粗体** 这类行内 Markdown，整对标记都在里面）。 */
  | { type: 'evidence'; text: string; ids: string[] }
  /** 前面找不到可挂的文字（例如一句话以 [F1] 开头）：只放一个小的出处标记。 */
  | { type: 'marker'; ids: string[] }

// 结尾的数字 + 可选单位（单位前允许一个空格）：“3,120 家”“1.71 万亿元”“−0.52%”“+2.09 个百分点”“28.41 倍”。
const TRAILING_NUMBER = /[+\-−]?\d[\d,]*(?:\.\d+)?(?:\s?(?:万亿元|亿元|万元|元|万亿|亿|万|个百分点|百分点|%|倍|家|只|次|天|日|手|股|点|分|年|bp|°))?$/u
// 结尾整对的行内 Markdown（粗体、斜体、行内代码）：整对挂上去，不把标记切开。
const TRAILING_MARKDOWN = /(?:\*\*[^*\n]+\*\*|`[^`\n]+`|\*[^*\n]+\*)$/u
// 没有数字时挂在最后几个字上：连续的汉字、字母、数字（不跨空格、标点和 Markdown 标记）。
const TRAILING_WORD = /[\p{Script=Han}\p{L}\p{N}.%]{1,6}$/u
// 引用前可以隔着的标点（“下跌。[F1]”），挂锚点时跳过、原样留在锚点后面。
const TRAILING_PUNCT = /[\s。，、；：！？,.;:!?）)]*$/u

/** 在一段文本的结尾找可以挂出处的部分：返回 [前面的文本, 锚点, 锚点后面的标点]；找不到时锚点为空串。 */
export function splitAnchor(text: string): [string, string, string] {
  const punct = TRAILING_PUNCT.exec(text)?.[0] ?? ''
  // 标点后面紧跟的就是锚点；但“1.71%”里的小数点不能当标点吃掉，所以只在去掉标点后仍有内容时才剥离。
  const body = punct && punct.length < text.length ? text.slice(0, text.length - punct.length) : text
  const tail = body === text ? '' : punct
  for (const re of [TRAILING_MARKDOWN, TRAILING_NUMBER, TRAILING_WORD]) {
    const m = re.exec(body)
    if (m && m[0].trim()) return [body.slice(0, m.index), m[0], tail]
  }
  return [text, '', '']
}

/**
 * 把带 [F#] 引用的文本切成段：引用挂到它前面的数字（或几个字）上；连续的引用合并到同一个锚点；
 * 文本开头就是引用时给一个出处标记。拼回去的文字与原文去掉 [F#] 后完全一致。
 */
export function evidenceSegments(text: string): EvidenceSegment[] {
  const out: EvidenceSegment[] = []
  for (const seg of splitCites(text)) {
    if (seg.type === 'text') { out.push({ type: 'text', text: seg.text }); continue }
    const prev = out[out.length - 1]
    if (!prev) { out.push({ type: 'marker', ids: [...seg.ids] }); continue }
    if (prev.type !== 'text') { prev.ids = [...prev.ids, ...seg.ids.filter((id) => !prev.ids.includes(id))]; continue }
    const [before, anchor, after] = splitAnchor(prev.text)
    if (!anchor) { out.push({ type: 'marker', ids: [...seg.ids] }); continue }
    out.pop()
    if (before) out.push({ type: 'text', text: before })
    out.push({ type: 'evidence', text: anchor, ids: [...seg.ids] })
    if (after) out.push({ type: 'text', text: after })
  }
  return out
}

/** 文本里引用到的全部编号（按出现顺序、去重）。 */
export function citedIds(text: string): string[] {
  const seen: string[] = []
  for (const seg of splitCites(text)) if (seg.type === 'cite') for (const id of seg.ids) if (!seen.includes(id)) seen.push(id)
  return seen
}
