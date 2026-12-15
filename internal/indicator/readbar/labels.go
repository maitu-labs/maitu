package readbar

// 枚举的中文名（事实包、规则摘要与前端共用）。只描述形状与位置，不带方向判断。

var patternNames = map[string]string{
	PatternFlat:             "一字线（最高 = 最低）",
	PatternBullishEngulfing: "阳包阴（吞没形态）",
	PatternBearishEngulfing: "阴包阳（吞没形态）",
	PatternDoji:             "十字星",
	PatternHammer:           "锤头线",
	PatternShootingStar:     "射击之星",
	PatternBullishMarubozu:  "光头光脚阳线",
	PatternBearishMarubozu:  "光头光脚阴线",
	PatternInsideBar:        "内包线（高低点都在前一根之内）",
	PatternOutsideBar:       "外包线（高低点都超出前一根）",
	PatternWideRangeBull:    "大振幅阳线",
	PatternWideRangeBear:    "大振幅阴线",
	PatternNone:             "无典型形态",
}

// PatternName 返回形态中文名；未知或空串返回空串。
func PatternName(p string) string { return patternNames[p] }

var regimeNames = map[string]string{
	RegimeHighVol:   "高波动",
	RegimeTrendUp:   "上升趋势",
	RegimeTrendDown: "下降趋势",
	RegimeRange:     "震荡",
}

// RegimeName 返回行情状态中文名。
func RegimeName(r string) string { return regimeNames[r] }

var biasNames = map[string]string{
	Bullish: "摆动高点、低点同步抬高",
	Bearish: "摆动高点、低点同步降低",
	Mixed:   "摆动高低点交错",
}

// StructureBiasName 返回结构偏向的中文描述。
func StructureBiasName(b string) string { return biasNames[b] }

var eventNames = map[string]string{
	BreakUp:   "收盘向上突破最近摆动高点",
	BreakDown: "收盘跌破最近摆动低点",
}

// StructureEventName 返回结构事件中文描述；NONE 返回空串。
func StructureEventName(e string) string { return eventNames[e] }

var stackNames = map[string]string{
	Bullish: "多头排列（快 > 中 > 慢）",
	Bearish: "空头排列（快 < 中 < 慢）",
	Mixed:   "交错",
}

// StackName 返回均线排列中文名。
func StackName(s string) string { return stackNames[s] }

var htfNames = map[string]string{
	HTFUp:   "上一根周线收在 50 周均线上方",
	HTFDown: "上一根周线收在 50 周均线下方",
	HTFFlat: "上一根周线与 50 周均线持平",
	HTFNA:   "已收盘周线不足，周线偏向暂缺",
}

// HTFName 返回周线偏向中文描述。
func HTFName(b string) string { return htfNames[b] }

var dirNames = map[string]string{"bull": "阳线", "bear": "阴线", "flat": "平盘（开盘 = 收盘）"}

// DirectionName 返回 K 线方向中文名。
func DirectionName(d string) string { return dirNames[d] }
