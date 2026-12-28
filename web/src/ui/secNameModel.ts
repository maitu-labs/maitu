// 证券“名称 + 代码”的展示规则（方案 V1 / 产品原则 5：代码永远带名称）。
// 纯函数，无 DOM 依赖；node --test 行为测试见 secNameModel.test.mjs。

/** 名称缺失时的提示（后端已在后台补名）。 */
export const NAME_PENDING = '名称同步中'

/** 去掉首尾空白，并去掉汉字之间的空白（通达信清单把三字简称补齐成“五 粮 液”）；与代码相同的“名称”视为缺失（旧接口曾用代码冒充名称）。
 *  kind 为 us（美股）且名称是英文时，换成英文简称（去掉“- Common Stock”“Inc.”这类后缀，方案 8.7）；其余类别不受 kind 影响。 */
export function cleanSecName(code: string, name: string | null | undefined, kind?: string): string {
  let n = (name ?? '').trim().replace(/(\p{Script=Han})\s+(?=\p{Script=Han})/gu, '$1')
  if (kind === 'us' && n && !/\p{Script=Han}/u.test(n)) n = shortUSName(n)
  return n && n !== code.trim() ? n : ''
}

// 纳斯达克官方目录的名称形如“Apple Inc. - Common Stock”：“ - ”之后是证券说明，再去掉公司形式后缀。
const US_SECURITY_DESC = /\s+(?:common stock|ordinary shares?|american depositary shares?|class [a-z])\b.*$/i
const US_COMPANY_SUFFIX = /(?:,?\s+(?:inc|incorporated|corp|corporation|co|company|ltd|limited|plc|n\.v|s\.a|ag|se|l\.p)\.?)+$/i

/** 美股英文简称：“Apple Inc. - Common Stock”→“Apple”，“Tesla, Inc.”→“Tesla”；去光了就保留原名。 */
export function shortUSName(name: string): string {
  const full = name.trim()
  const n = full.split(' - ')[0].replace(US_SECURITY_DESC, '').replace(US_COMPANY_SUFFIX, '').trim()
  return n || full
}

/** 交易所给名称加的状态前缀：XD 除息、XR 除权、DR 除权除息、N 上市首日、C 上市后前 5 日（只在后面紧跟汉字时算前缀）。 */
const SEC_PREFIX = /^(XD|XR|DR|N|C)(?=\p{Script=Han})/u

/**
 * v5（方案 4.4）：把“XD贵州茅”这类前缀拆成小标签，名称单独显示。
 * 返回 { prefix, name }；没有前缀时 prefix 为空串。ST、*ST 是风险警示，属于名称本身，不拆。
 */
export function splitSecPrefix(name: string): { prefix: string; name: string } {
  const m = SEC_PREFIX.exec(name)
  if (!m) return { prefix: '', name }
  const rest = name.slice(m[0].length)
  return rest ? { prefix: m[1], name: rest } : { prefix: '', name }
}

/** 体验评审约定的市场标记（tools/ux-review/README.md 第 6 节“v5 标记约定”）：a（A 股、ETF、基金）、us、crypto。 */
export type SecMarket = 'a' | 'us' | 'crypto'

/** 证券类别 → 市场标记：us、crypto 原样，其余（stock、fund、index、otc…）都算 A 股。 */
export function secMarket(kind?: string | null): SecMarket {
  return kind === 'us' ? 'us' : kind === 'crypto' ? 'crypto' : 'a'
}

/** data-sec 属性值：“a:600519”“us:AAPL”“crypto:BTCUSDT”（代码原样，加密去掉斜杠）。 */
export function secAttr(code: string, kind?: string | null): string {
  const market = secMarket(kind)
  return `${market}:${market === 'crypto' ? code.replace(/[/\s-]/g, '') : code}`
}

/** 纯文本形式：“贵州茅台 600519”；缺名时“600519（名称同步中）”。用于 title、toast、aria-label 等。 */
export function secLabel(code: string, name: string | null | undefined, kind?: string): string {
  const n = cleanSecName(code, name, kind)
  return n ? `${n} ${code}` : `${code}（${NAME_PENDING}）`
}
