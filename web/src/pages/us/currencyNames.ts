// 币种代码 → 中文单位（v8 G7 P2-5）：美股页的估值、一致预期、季度财务共用一张表。中概股、海外公司的财报常用本国货币，
// 直接写代码（“亿 TWD”）看不懂。表里没有的仍原样写代码，不默认美元。
const NAMES: Record<string, string> = {
  USD: '美元', CNY: '元人民币', HKD: '港元', TWD: '新台币', JPY: '日元', KRW: '韩元', SGD: '新加坡元', INR: '印度卢比',
  EUR: '欧元', GBP: '英镑', CHF: '瑞士法郎', DKK: '丹麦克朗', SEK: '瑞典克朗', NOK: '挪威克朗', ILS: '以色列谢克尔', TRY: '土耳其里拉',
  CAD: '加元', AUD: '澳元', NZD: '新西兰元', BRL: '巴西雷亚尔', MXN: '墨西哥比索', ZAR: '南非兰特', IDR: '印尼盾', ARS: '阿根廷比索',
}

/** 中文单位；不认识的币种返回空串，由调用方写代码。 */
export function currencyName(code: string | undefined): string {
  return code ? NAMES[code] ?? '' : ''
}
