package web

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"market-thermometer/internal/screen"
	"market-thermometer/internal/store"
)

// nlTestBoards 是解析用的板块表：含一级行业“银行”（v4 P4 之后才有）、二级行业与概念。
func nlTestBoards(withL1 bool) []store.BoardWithCount {
	b := func(code, name, kind string, n int) store.BoardWithCount {
		return store.BoardWithCount{Board: store.Board{Code: code, Name: name, Kind: kind}, Members: n}
	}
	out := []store.BoardWithCount{
		b("881386", "全国性银行", store.BoardIndustry, 15),
		b("881389", "地方性银行", store.BoardIndustry, 27),
		b("881394", "证券", store.BoardIndustry, 48),
		b("881395", "保险", store.BoardIndustry, 5),
		b("881319", "半导体", store.BoardIndustry, 188),
		b("881130", "酿酒", store.BoardIndustry, 36),
		b("881459", "电力", store.BoardIndustry, 102),
		b("880901", "白酒概念", store.BoardConcept, 20),
		b("880902", "芯片", store.BoardConcept, 300),
		b("880903", "高股息", store.BoardConcept, 80),
	}
	if withL1 {
		out = append(out, b("881385", "银行", nlBoardIndustryL1, 42))
	}
	return out
}

func TestNLRulesParseCommonSentences(t *testing.T) {
	cases := []struct {
		text string
		want map[string]string // 期望的条件（kind=stock 默认带上，不用写）
	}{
		{"市值 100 亿以上、股息率 3% 以上、近 20 天没怎么跌的银行股", map[string]string{"mvMin": "100", "divYieldMin": "3", "ret20Min": "-5", "board": "881385"}},
		{"PE小于20倍", map[string]string{"peMax": "20"}},
		{"市盈率 10 到 30 倍之间", map[string]string{"peMin": "10", "peMax": "30"}},
		{"市净率低于1", map[string]string{"pbMax": "1"}},
		{"破净的银行股", map[string]string{"pbMin": "0", "pbMax": "1", "board": "881385"}},
		{"股息率不低于4个点", map[string]string{"divYieldMin": "4"}},
		{"ROE大于15%", map[string]string{"roeMin": "15"}},
		{"净资产收益率 20% 以上", map[string]string{"roeMin": "20"}},
		{"负债率低于60%", map[string]string{"debtRatioMax": "60"}},
		{"资产负债率不超过五成", map[string]string{"debtRatioMax": "50"}},
		{"净利润增速超过30%", map[string]string{"profitYoYMin": "30"}},
		{"业绩增长的公司", map[string]string{"profitYoYMin": "0"}},
		{"总市值一千亿以上", map[string]string{"mvMin": "1000"}},
		{"市值在50亿到200亿之间", map[string]string{"mvMin": "50", "mvMax": "200"}},
		{"市值超过1万亿", map[string]string{"mvMin": "10000"}},
		{"小盘股", map[string]string{"mvMax": "100"}},
		{"近20日涨幅超过10%", map[string]string{"ret20Min": "10"}},
		{"近一个月跌幅超过15%", map[string]string{"ret20Max": "-15"}},
		{"近20天跌幅不超过5%", map[string]string{"ret20Min": "-5"}},
		{"涨幅不超过5%", map[string]string{"ret20Max": "5"}},
		{"近20天没跌", map[string]string{"ret20Min": "0"}},
		{"超跌股", map[string]string{"ret20Max": "-10"}},
		{"站上年线的大盘股", map[string]string{"aboveMa200": "1", "mvMin": "200"}},
		{"跌破200日均线", map[string]string{"aboveMa200": "0"}},
		{"PE分位低于20%", map[string]string{"pePctMax": "20"}},
		{"估值处于历史低位", map[string]string{"pePctMax": "20"}},
		{"行业内PE分位30%以下", map[string]string{"industryPePctMax": "30"}},
		{"成交额大于5亿", map[string]string{"amtMin": "50000"}},
		{"低波动高股息", map[string]string{"vol20Max": "25", "divYieldMin": "3"}},
		{"我的自选里市盈率低于15倍的", map[string]string{"watched": "1", "peMax": "15"}},
		{"半导体行业，PE(TTM) 50 倍以内", map[string]string{"industry": "881319", "peMax": "50"}},
		{"券商股", map[string]string{"industry": "881394"}},
		{"白酒", map[string]string{"board": "880901"}},
		{"百分之三以上股息率", map[string]string{"divYieldMin": "3"}},
		{"ROE 15% 以上、负债率低于 50%、PB 小于 2 的电力股", map[string]string{"roeMin": "15", "debtRatioMax": "50", "pbMax": "2", "industry": "881459"}},
		{"市盈率低、股息率5%以上", map[string]string{"peMin": "0", "peMax": "15", "divYieldMin": "5"}},
	}
	boards := nlTestBoards(true)
	for _, c := range cases {
		res, left := nlParseRules(c.text, boards)
		want := map[string]string{"kind": "stock"}
		for k, v := range c.want {
			want[k] = v
		}
		if !reflect.DeepEqual(res.Filters, want) {
			t.Errorf("%q\n got  %v\n want %v (leftover %q, ignored %+v)", c.text, res.Filters, want, left, res.Ignored)
			continue
		}
		if len(left) != 0 {
			t.Errorf("%q: unexpected leftover %q", c.text, left)
		}
		if !nlFiltersValid(res.Filters) {
			t.Errorf("%q: filters %v fail screen.FromQuery/Validate", c.text, res.Filters)
		}
		for k := range c.want {
			if res.Sources[k] != "rule" || res.Phrases[k] == "" {
				t.Errorf("%q: key %s source=%q phrase=%q", c.text, k, res.Sources[k], res.Phrases[k])
			}
		}
	}
}

func TestNLRulesS15WithoutLevel1Industry(t *testing.T) {
	// P4 的一级行业没同步前：“银行”对应两个二级行业，先按成分多的筛，另一个作为可切换的候选，并说明。
	res, left := nlParseRules("市值 100 亿以上、股息率 3% 以上、近 20 天没怎么跌的银行股", nlTestBoards(false))
	if len(left) != 0 || res.Filters["industry"] != "881389" || res.Filters["board"] != "" {
		t.Fatalf("filters=%v leftover=%q", res.Filters, left)
	}
	if len(res.Alternatives) != 1 || res.Alternatives[0].Code != "881386" || !strings.Contains(res.Notes["industry"], "全国性银行") {
		t.Fatalf("alternatives=%+v notes=%v", res.Alternatives, res.Notes)
	}
	if !strings.Contains(res.Notes["ret20Min"], "没怎么跌") || !strings.Contains(res.Notes["ret20Min"], "5%") {
		t.Fatalf("vague note missing: %v", res.Notes)
	}
	u := nlUnderstood(res)
	for _, part := range []string{"行业：地方性银行", "总市值 ≥ 100 亿", "股息率 ≥ 3%", "近20日涨跌 ≥ -5%"} {
		if !strings.Contains(u, part) {
			t.Errorf("understood %q missing %q", u, part)
		}
	}
}

func TestNLRulesReportUnsupportedAndLeftovers(t *testing.T) {
	boards := nlTestBoards(true)
	res, left := nlParseRules("近60日涨幅超过20%，换手率大于5%，剔除ST", boards)
	if _, ok := res.Filters["ret20Min"]; ok {
		t.Fatalf("60-day window must not become ret20: %v", res.Filters)
	}
	if res.Filters["turnoverMin"] != "5" || len(res.Ignored) != 2 || len(left) != 0 {
		t.Fatalf("ignored=%+v leftover=%q", res.Ignored, left)
	}
	for _, ig := range res.Ignored {
		if !strings.Contains(ig.Reason, "已忽略") {
			t.Errorf("reason should say ignored: %+v", ig)
		}
	}
	res, left = nlParseRules("市值100亿以上，管理层靠谱", boards)
	if res.Filters["mvMin"] != "100" || len(left) != 1 || left[0] != "管理层靠谱" {
		t.Fatalf("filters=%v leftover=%q", res.Filters, left)
	}
	if res, _ := nlParseRules("周期股", boards); len(res.Ignored) != 0 {
		t.Fatalf("“周期”不是时间窗口：%+v", res.Ignored)
	}
	if res, _ := nlParseRules("ETF", boards); res.Filters["kind"] != "fund" {
		t.Fatalf("ETF → kind=fund, got %v", res.Filters)
	}
	if res, _ := nlParseRules("帮我找一下", boards); !strings.HasPrefix(nlUnderstood(res), "没有识别出") {
		t.Fatalf("empty understood: %q", nlUnderstood(res))
	}
}

// 价格、代码开头与上市板块：约数按上下各 12.5% 取区间；“股价低于 200 日均线”不能当成 200 元。
func TestNLRulesPricePrefixAndMarket(t *testing.T) {
	boards := nlTestBoards(true)
	for text, want := range map[string]map[string]string{
		"4元左右、00开头的主板股票":    {"priceMin": "3.5", "priceMax": "4.5", "prefix": "00", "market": "main"},
		"股价在3到5元之间的创业板":     {"priceMin": "3", "priceMax": "5", "market": "chinext"},
		"股价不超过10元，今日涨幅大于3%": {"priceMax": "10", "chgMin": "3"},
		"股价低于200日均线":        {"aboveMa200": "0"},
		"科创板和北交所":           {"market": "star,bse"},
	} {
		res, left := nlParseRules(text, boards)
		delete(res.Filters, "kind")
		if !maps.Equal(res.Filters, want) || len(left) != 0 {
			t.Errorf("%q: filters=%v leftover=%q, want %v", text, res.Filters, left, want)
		}
		if !nlFiltersValid(res.Filters) {
			t.Errorf("%q: filters fail validation", text)
		}
	}
}

// 排除板块换成选其余板块；说不清或排除后不剩的不设条件，列为已忽略。
func TestNLRulesExcludeMarkets(t *testing.T) {
	boards := nlTestBoards(true)
	for text, want := range map[string]string{
		"不要创业板":            "main,star,bse",
		"剔除科创板和北交所":        "main,chinext",
		"非主板":              "chinext,star,bse",
		"不含北交所的股票":         "main,chinext,star",
		"不要创业板、科创板、北交所":    "main",
		"除了创业板以外":          "main,star,bse",
		"主板以外的":            "chinext,star,bse",
		"创业板和科创板都不要":       "main,bse",
		"创业板，科创板都不要":       "main,bse",
		"北交所除外":            "main,chinext,star",
		"不看好科创板":           "main,chinext,bse",
		"我没有创业板权限":         "main,star,bse",
		"要主板，不要创业板":        "main",
		"只要主板":             "main",
		"特别看主板":            "main",
		"有没有主板的股票":         "main",
		"剔除ST的创业板":         "chinext",
		"主板和创业板":           "main,chinext",
		"不要创业板，主板":         "", // 只隔逗号，说不清主板是要还是不要
		"不限主板":             "",
		"不要主板以外的":          "",
		"不要主板、创业板、科创板、北交所": "",
	} {
		res, _ := nlParseRules(text, boards)
		if res.Filters["market"] != want {
			t.Errorf("%q: market=%q, want %q", text, res.Filters["market"], want)
		}
		if want == "" && len(res.Ignored) != 1 {
			t.Errorf("%q: must explain what was ignored: %+v", text, res.Ignored)
		}
	}
	res, left := nlParseRules("4元左右，不要创业板", boards)
	if !strings.Contains(res.Notes["market"], "只选主板、科创板、北交所") || !strings.Contains(nlUnderstood(res), "主板、科创板、北交所") || len(left) != 0 {
		t.Errorf("notes=%v understood=%q leftover=%q", res.Notes, nlUnderstood(res), left)
	}
}

// 其他以元计的说法不是股价；“低于 4 元左右”按上限；指数名不是上市板块。
func TestNLRulesAboutPriceAndIndexNames(t *testing.T) {
	boards := nlTestBoards(true)
	for text, want := range map[string]map[string]string{
		"每股收益4元左右":        {},
		"分红1元左右":          {},
		"目标价20元左右":        {},
		"回购价格不超过10元":      {},
		"发行价格在3到5元之间":     {},
		"涨停价4元左右":         {},
		"低于4元左右":          {"priceMax": "4"},
		"股价低于4元左右":        {"priceMax": "4"},
		"股价不低于4元左右":       {"priceMin": "4"},
		"帮我找4元左右的股票":      {"priceMin": "3.5", "priceMax": "4.5"},
		"分红1元左右，股价10元左右":  {"priceMin": "8.75", "priceMax": "11.25"},
		"创业板指成分股":         {},
		"科创板50":           {},
		"创业板指数":           {},
		"科创板，市值50亿以上":     {"market": "star", "mvMin": "50"},
		"市值50亿以上的科创板50成分": {"mvMin": "50"},
	} {
		res, left := nlParseRules(text, boards)
		delete(res.Filters, "kind")
		if !maps.Equal(res.Filters, want) {
			t.Errorf("%q: filters=%v, want %v", text, res.Filters, want)
		}
		if len(want) == 0 && len(res.Ignored)+len(left) == 0 {
			t.Errorf("%q: silently dropped", text)
		}
	}
}

func TestNLChineseNumerals(t *testing.T) {
	for in, want := range map[string]string{"一百亿": "100亿", "近二十天": "近20天", "两千亿": "2000亿", "三个点": "3个点", "十五倍": "15倍", "筛一下": "筛一下", "一些": "一些"} {
		if got := nlNormalize(in); got != want {
			t.Errorf("nlNormalize(%q) = %q, want %q", in, got, want)
		}
	}
	if got := nlNormalize("ＰＥ＜２０，股息率≥３％"); got != "pe<20，股息率≥3%" {
		t.Errorf("full width: %q", got)
	}
}

// 白名单与选股页参数解析（screen.FromQuery）不能漂移：白名单里每个键都要被识别，Filter 里每个条件键也都要在白名单里。
func TestNLWhitelistMatchesScreenFromQuery(t *testing.T) {
	q := url.Values{}
	for k := range nlNumberKeys {
		q.Set(k, "1")
	}
	q.Set("aboveMa200", "1")
	q.Set("watched", "1")
	q.Set("industry", "银行")
	q.Set("board", "芯片")
	q.Set("kind", "stock")
	q.Set("prefix", "00")
	q.Set("market", "main")
	q.Set("exclude", "银行")
	f := screen.FromQuery(q)
	raw, _ := json.Marshal(f)
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatal(err)
	}
	for k := range q {
		if _, ok := parsed[k]; !ok {
			t.Errorf("whitelist key %q is not recognised by screen.FromQuery", k)
		}
	}
	for k := range parsed {
		if _, ok := nlNumberKeys[k]; !ok && !nlTextKeys[k] {
			t.Errorf("screen.Filter key %q is missing from the NL whitelist", k)
		}
	}
	for k := range nlNumberKeys {
		if nlKeyLabel[k] == "" {
			t.Errorf("missing label for %s", k)
		}
	}
	if nlFiltersValid(map[string]string{"volRatioMin": "5"}) {
		t.Fatal("unknown key must be rejected")
	}
}

func TestNLModelOutputIsValidatedAndClipped(t *testing.T) {
	boards := nlTestBoards(true)
	res, left := nlParseRules("市值100亿以上，管理层靠谱，换手活跃，市净率小于2", boards)
	if len(left) != 2 {
		t.Fatalf("leftover %q", left)
	}
	out, err := nlParseModelOutput("```json\n" + `{"conditions":[
		{"phrase":"换手活跃","key":"volRatioMin","value":3},
		{"phrase":"换手活跃","key":"divYieldMin","value":500},
		{"phrase":"市净率小于2","key":"pbMax","value":5},
		{"phrase":"编造的片段","key":"roeMin","value":"12"},
		{"phrase":"x","key":"industry","value":"不存在的行业"}],
		"industry":{"phrase":"银行","name":"银行"},
		"unsupported":[{"phrase":"管理层靠谱","reason":"没有管理层数据"}]}` + "\n```")
	if err != nil {
		t.Fatal(err)
	}
	p := &nlParser{res: res, boards: boards}
	p.applyModel(out, left)
	if res.Filters["pbMax"] != "2" || res.Sources["pbMax"] != "rule" {
		t.Fatalf("model must not overwrite rule result: %v", res.Filters)
	}
	if _, ok := res.Filters["roeMin"]; ok {
		t.Fatalf("accepted model condition with a made-up phrase: %v %v", res.Filters, res.Phrases)
	}
	if _, ok := res.Filters["divYieldMin"]; ok {
		t.Fatal("out-of-range value must be dropped")
	}
	if _, ok := res.Filters["volRatioMin"]; ok {
		t.Fatal("unknown key must be dropped")
	}
	if res.Filters["board"] != "881385" || res.Sources["board"] != "ai" {
		t.Fatalf("industry from model resolved against boards: %v", res.Filters)
	}
	reasons := map[string]string{}
	for _, ig := range p.ignored {
		reasons[ig.Text] += ig.Reason + ";"
	}
	if !strings.Contains(reasons["换手活跃"], "暂不支持") || !strings.Contains(reasons["换手活跃"], "合理范围") ||
		!strings.Contains(reasons["管理层靠谱"], "没有管理层数据") || !strings.Contains(reasons["行业"], "不存在的行业") ||
		!strings.Contains(reasons["市净率小于2"], "已按前面的说法设置") {
		t.Fatalf("ignored reasons: %v", reasons)
	}
	if !nlFiltersValid(res.Filters) {
		t.Fatalf("merged filters invalid: %v", res.Filters)
	}
	if _, err := nlParseModelOutput("我觉得应该选银行"); err == nil {
		t.Fatal("non-JSON output must fail")
	}
}

func TestScreenerNLEndpointRuleModeWithoutModel(t *testing.T) {
	h, st := newTestServerStore(t)
	if err := st.ReplaceBoardSync(t.Context(), store.BoardSyncResult{
		Boards:  []store.Board{{Code: "881386", Name: "全国性银行", Kind: store.BoardIndustry}, {Code: "881389", Name: "地方性银行", Kind: store.BoardIndustry}},
		Members: map[string][]string{"881386": {"601398"}, "881389": {"601838", "600015"}}, SyncedBoards: []string{"881386", "881389"},
		CompleteKinds: []string{store.BoardIndustry}, UpdatedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}
	cookies := do(h, http.MethodPost, "/api/auth/login", `{"password":"correct-horse"}`, nil, "").Result().Cookies()
	w := do(h, http.MethodPost, "/api/screener/nl", `{"text":"市值 100 亿以上、股息率 3% 以上、近 20 天没怎么跌的银行股，管理层靠谱"}`, cookies, "")
	if w.Code != http.StatusOK {
		t.Fatalf("status %d %s", w.Code, w.Body)
	}
	var res screenerNLResult
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Mode != "rule" || res.Configured || res.Filters["mvMin"] != "100" || res.Filters["industry"] != "881389" || res.Boards["881389"].Name != "地方性银行" {
		t.Fatalf("result %+v", res)
	}
	if !strings.Contains(res.Fallback, "还没有配置 AI 模型") || len(res.Ignored) != 1 || res.Ignored[0].Text != "管理层靠谱" {
		t.Fatalf("fallback %q ignored %+v", res.Fallback, res.Ignored)
	}
	if !strings.HasPrefix(res.Understood, "我理解的是：") {
		t.Fatalf("understood %q", res.Understood)
	}
	for body, code := range map[string]int{`{"text":""}`: 400, `{"text":"` + strings.Repeat("市", nlMaxText+1) + `"}`: 400, `not json`: 400} {
		if w := do(h, http.MethodPost, "/api/screener/nl", body, cookies, ""); w.Code != code {
			t.Errorf("body %.20q: status %d, want %d", body, w.Code, code)
		}
	}
	// 一句话选股出现在 AI 用量里（设置页可调每日上限）。
	w = do(h, http.MethodGet, "/api/ai/usage", "", cookies, "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"kind":"screener_nl"`) {
		t.Fatalf("usage %d %s", w.Code, w.Body)
	}
}

// 配了模型：规则解析不了的片段交给模型；同一句话再问命中缓存不再调用；额度用完与输出不是 JSON 时退回规则版并说明。
func TestScreenerNLModelPathBudgetAndCache(t *testing.T) {
	var model *chatModel
	model = &chatModel{respond: func(n int, w http.ResponseWriter, _ *http.Request) {
		reply := "我觉得应该选银行"
		if n == 1 {
			reply = "```json\n" + `{"conditions":[{"phrase":"平时交投至少五亿元","key":"amtMin","value":50000},{"phrase":"换手活跃","key":"volRatioMin","value":3}],
				"unsupported":[{"phrase":"管理层靠谱","reason":"没有管理层数据"}]}` + "\n```"
		}
		writeJSON(w, http.StatusOK, map[string]any{"model": "chat-model", "choices": []any{map[string]any{"message": map[string]any{"content": reply}}},
			"usage": map[string]any{"prompt_tokens": 300, "completion_tokens": 40}})
	}}
	ts := model.start(t)
	h, cookies, _, _ := newChatServer(t, ts.URL, nil)
	ask := func(text string) screenerNLResult {
		t.Helper()
		w := do(h, http.MethodPost, "/api/screener/nl", `{"text":"`+text+`"}`, cookies, "http://mt.local")
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", text, w.Code, w.Body)
		}
		var res screenerNLResult
		if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
			t.Fatal(err)
		}
		return res
	}
	const s1 = "市值100亿以上，平时交投至少五亿元，换手活跃，管理层靠谱"
	res := ask(s1)
	if res.Mode != "ai" || res.Model != "chat-model" || !res.Configured || res.Filters["amtMin"] != "50000" || res.Sources["amtMin"] != "ai" ||
		res.Filters["mvMin"] != "100" || res.Sources["mvMin"] != "rule" || res.Fallback != "" {
		t.Fatalf("model result %+v", res)
	}
	if _, ok := res.Filters["volRatioMin"]; ok {
		t.Fatal("unknown key from the model must be dropped")
	}
	if !strings.Contains(fmt.Sprint(res.Ignored), "没有管理层数据") {
		t.Fatalf("ignored %+v", res.Ignored)
	}
	user, _ := model.body(0)["messages"].([]any)[1].(map[string]any)["content"].(string)
	if !strings.Contains(user, "<<<UNTRUSTED") || !strings.Contains(user, "管理层靠谱") || strings.Contains(user, "市值100亿") {
		t.Fatalf("only the unparsed segments go to the model, inside an untrusted block: %s", user)
	}
	if again := ask(s1); model.count() != 1 || again.Filters["amtMin"] != "50000" || again.Mode != "ai" {
		t.Fatalf("same sentence must hit the cache: %d calls, %+v", model.count(), again)
	}
	// 输出不是 JSON：退回规则版，片段提示已忽略，不报错。
	bad := ask("股息率3%以上，护城河深")
	if bad.Mode != "rule" || !strings.Contains(bad.Fallback, "格式不对") || bad.Filters["divYieldMin"] != "3" || model.count() != 2 {
		t.Fatalf("bad output: %+v (%d calls)", bad, model.count())
	}
	// 额度用完：不再调用模型。
	if w := do(h, http.MethodPut, "/api/ai/usage/limits", `{"limits":{"screener_nl":2}}`, cookies, "http://mt.local"); w.Code != http.StatusOK {
		t.Fatalf("limits %d %s", w.Code, w.Body)
	}
	over := ask("ROE大于15%，老板靠谱")
	if over.Mode != "rule" || !strings.Contains(over.Fallback, "额度") || model.count() != 2 || over.Filters["roeMin"] != "15" {
		t.Fatalf("budget: %+v (%d calls)", over, model.count())
	}
}

// 单位对不上就不设条件并说明；“负债低于 40%”按写的数设，不被“负债低”这种说法抢走。
func TestNLRulesUnitMismatch(t *testing.T) {
	boards := nlTestBoards(true)
	for text, reason := range map[string]string{
		"跌了3块以上": "百分比", "跌了5毛以上": "百分比", "跌了3天以上": "百分比", "涨幅超过5元": "百分比", "今天跌了2块以上": "百分比", "跌了1到2块": "百分比",
		"负债低于50亿元": "百分比", "负债小于50亿": "百分比", "负债率低于50亿元": "百分比", "波动小于2元": "百分比", "股息率超过3元": "百分比", "50亿元以下的负债": "百分比",
		"市值100元以上": "亿元", "市盈率低于20元": "倍数",
	} {
		res, left := nlParseRules(text, boards)
		if len(res.Filters) != 1 || len(left) != 0 || len(res.Ignored) != 1 || !strings.Contains(res.Ignored[0].Reason, "按"+reason+"筛，这里的单位对不上") {
			t.Errorf("%q: filters=%v ignored=%+v leftover=%q", text, res.Filters, res.Ignored, left)
		}
	}
	for text, want := range map[string]map[string]string{
		"跌了3%以上": {"ret20Max": "-3"}, "跌了3个点以上": {"ret20Max": "-3"}, "跌了3成": {"ret20Max": "-30"},
		"负债低于40%": {"debtRatioMax": "40"}, "负债低于50": {"debtRatioMax": "50"}, "负债比较低": {"debtRatioMax": "50"}, "低负债5元以下": {"debtRatioMax": "50"},
		"低负债，5元以下": {"debtRatioMax": "50", "priceMax": "5"}, "波动小于20%": {"vol20Max": "20"}, "波动比较小": {"vol20Max": "25"}, "低波动5元以下": {"vol20Max": "25"},
		"成交额5000块以上": {"amtMin": "0.5"}, "股价低于200日均线": {"aboveMa200": "0"}, "跌了3块以上，市值100亿以上": {"mvMin": "100"},
	} {
		res, left := nlParseRules(text, boards)
		delete(res.Filters, "kind")
		if !maps.Equal(res.Filters, want) {
			t.Errorf("%q: %v, want %v (ignored %+v, leftover %q)", text, res.Filters, want, res.Ignored, left)
		}
	}
}

func TestNLModelNumberEvidence(t *testing.T) {
	for _, tc := range []struct{ text, phrase, key, value, want string }{
		{"成交规模至少5亿元", "成交规模至少5亿元", "amtMax", "50000", ""},
		{"成交规模至少5亿元", "成交规模至少5亿元", "mvMin", "5", ""},
		{"成交规模至少5亿元", "5亿元", "amtMax", "50000", ""},
		{"成交规模至少5亿元", "成交规模至少5亿元", "amtMin", "50000", "50000"},
		{"今日回落超过3%", "今日回落超过3%", "chgMax", "-3", "-3"},
		{"今日回落超过3%", "今日回落超过3%", "chgMin", "3", ""},
		{"今日回落超过3%", "今日回落超过3%", "ret20Max", "-3", ""},
		{"今日回落不超过3%", "今日回落不超过3%", "chgMin", "-3", "-3"},
		{"成交规模3到5亿元", "成交规模3到5亿元", "amtMin", "30000", "30000"},
		{"成交规模3-5亿元", "成交规模3-5亿元", "amtMax", "50000", "50000"},
		{"成交规模3-5亿元", "成交规模3-5亿元", "amtMin", "50000", ""},
		{"今日涨跌幅-5%到-3%", "今日涨跌幅-5%到-3%", "chgMin", "-5", "-5"},
		{"今日涨跌幅-5%到-3%", "今日涨跌幅-5%到-3%", "chgMax", "-3", "-3"},
		{"价格0元", "价格0元", "priceMax", "null", ""},
		{"价格0元", "价格0元", "priceMax", "0", "0"},
		{"价格0元", "价格0元", "priceMax", `"0"`, ""},
		{"均线下方", "均线下方", "aboveMa200", "null", ""},
		{"市值大", "市值500亿", "mvMin", "500", ""},
		{"市值大", "市值大", "mvMin", "500", ""},
		{"市值1500亿元", "500亿元", "mvMin", "500", ""},
		{"市值500万元", "市值500", "mvMin", "500", ""},
		{"市值500万元", "市值500万元", "mvMin", "500", ""},
		{"市值500亿元", "市值500亿元", "mvMin", "500", "500"},
		{"市值五百亿", "市值五百亿", "mvMin", "500", "500"},
		{"成交规模5亿元", "成交规模5亿元", "amtMin", "50000", "50000"},
		{"股息率3%", "股息率3%", "divYieldMin", "4", ""},
	} {
		res, _ := nlParseRules("", nil)
		res.Text = tc.text
		p := nlParser{res: res}
		out, err := nlParseModelOutput(fmt.Sprintf(`{"conditions":[{"phrase":%q,"key":%q,"value":%s}]}`, tc.phrase, tc.key, tc.value))
		if err != nil {
			t.Fatal(err)
		}
		p.applyModel(out, []string{nlNormalize(tc.text)})
		if res.Filters[tc.key] != tc.want || tc.want == "" && len(p.ignored) == 0 {
			t.Errorf("%+v: filters=%v ignored=%v", tc, res.Filters, p.ignored)
		}
	}
}

func TestNLScreenerDoesNotReuseV2Cache(t *testing.T) {
	const segment = "成交规模至少5亿元"
	_, hash := nlCacheKey(segment, []string{segment})
	old := sha256.Sum256([]byte("v2|" + segment))
	if hash == fmt.Sprintf("%x", old[:12]) {
		t.Fatal("新版提示词仍会复用 v2 缓存")
	}
}

// 同一句原话、同一份预期，分别走完整规则链和独立的模型输出核对。
// 后者从空结果开始，避免已设置的规则键把核对失败掩盖掉。
func TestNLSpokenConditions(t *testing.T) {
	type filters map[string]string
	for _, tc := range []struct {
		text string
		want filters
	}{
		{"五百亿以上的大盘股", filters{"mvMin": "500"}},
		{"市值五百亿以上的大盘股", filters{"mvMin": "500"}},
		{"50亿元以下的小盘股", filters{"mvMax": "50"}},
		{"总市值三百到五百亿", filters{"mvMin": "300", "mvMax": "500"}},
		{"市值至少1万亿元", filters{"mvMin": "10000"}},
		{"四块左右", filters{"priceMin": "3.5", "priceMax": "4.5"}},
		{"4 块左右", filters{"priceMin": "3.5", "priceMax": "4.5"}},
		{"股价不超过十块钱", filters{"priceMax": "10"}},
		{"三到五元之间", filters{"priceMin": "3", "priceMax": "5"}},
		{"股价高于8.5元", filters{"priceMin": "8.5"}},
		{"今天回落了3个点", filters{"chgMax": "-3"}},
		{"今日回落不超过百分之三", filters{"chgMin": "-3"}},
		{"今日涨幅超过2.5%", filters{"chgMin": "2.5"}},
		{"今日跌了三个点以上", filters{"chgMax": "-3"}},
		{"跌了 3 个点以上", filters{"ret20Max": "-3"}},
		{"近二十天回落了三到五个点", filters{"ret20Min": "-5", "ret20Max": "-3"}},
		{"近一个月涨幅至少一成", filters{"ret20Min": "10"}},
		{"市盈率 20 倍以下、换手 3 到 5 个点", filters{"peMax": "20", "turnoverMin": "3", "turnoverMax": "5"}},
		{"换手在3%到5%", filters{"turnoverMin": "3", "turnoverMax": "5"}},
		{"换手三到五个点", filters{"turnoverMin": "3", "turnoverMax": "5"}},
		{"换手率至少百分之二", filters{"turnoverMin": "2"}},
		{"换手不高于6.5%", filters{"turnoverMax": "6.5"}},
		{"市盈率二十倍以下", filters{"peMax": "20"}},
		{"PE在10到15倍之间", filters{"peMin": "10", "peMax": "15"}},
		{"滚动市盈率大于八倍", filters{"peMin": "8"}},
		{"市盈率不超过12.5倍", filters{"peMax": "12.5"}},
		{"成交额至少五亿元", filters{"amtMin": "50000"}},
		{"成交金额在3000到5000万元", filters{"amtMin": "3000", "amtMax": "5000"}},
		{"成交额低于两千万", filters{"amtMax": "2000"}},
		{"成交规模3-5亿元", filters{"amtMin": "30000", "amtMax": "50000"}},
	} {
		t.Run(tc.text, func(t *testing.T) {
			res, left := nlParseRules(tc.text, nil)
			delete(res.Filters, "kind")
			if !maps.Equal(res.Filters, tc.want) || len(left) != 0 || len(res.Ignored) != 0 {
				t.Errorf("规则得到 %v，剩余 %v，忽略 %v，期望 %v", res.Filters, left, res.Ignored, tc.want)
			}
			var conditions []string
			for key, value := range tc.want {
				conditions = append(conditions, fmt.Sprintf(`{"phrase":%q,"key":%q,"value":%s}`, tc.text, key, value))
			}
			out, err := nlParseModelOutput(`{"conditions":[` + strings.Join(conditions, ",") + `]}`)
			if err != nil {
				t.Fatal(err)
			}
			p := nlParser{res: newNLResult(tc.text)}
			p.applyModel(out, []string{nlNormalize(tc.text)})
			if !maps.Equal(p.res.Filters, tc.want) || len(p.ignored) != 0 {
				t.Errorf("模型得到 %v，忽略 %v，期望 %v", p.res.Filters, p.ignored, tc.want)
			}
		})
	}
}

func TestNLSizeDoesNotStealOtherMetrics(t *testing.T) {
	for text, want := range map[string]map[string]string{
		"成交额五亿以上的大盘股": {"amtMin": "50000", "mvMin": "200"},
		"股息率3%以上的大盘股": {"divYieldMin": "3", "mvMin": "200"},
	} {
		res, left := nlParseRules(text, nil)
		delete(res.Filters, "kind")
		if !maps.Equal(res.Filters, want) || len(left) != 0 || len(res.Ignored) != 0 {
			t.Errorf("%s 得到 %v，剩余 %v，忽略 %v", text, res.Filters, left, res.Ignored)
		}
	}
}

func TestNLUncertainNumericEvidence(t *testing.T) {
	for _, tc := range []struct {
		text, key, value string
		accept           bool
	}{
		{"平时交投至少五亿元", "amtMin", "50000", true},
		{"平时交投至少五亿元", "amtMax", "50000", false},
		{"平时交投至少五亿元", "amtMin", "5", false},
		{"换手控制在三个点", "turnoverMax", "3", true},
		{"换手控制在三个点", "divYieldMin", "3", false},
		{"换手控制在三倍", "turnoverMax", "3", false},
		{"今天回落了3个点", "ret20Max", "-3", false},
		{"近5天回落了3个点", "ret20Max", "-3", false},
		{"1.5倍量", "turnoverMin", "1.5", false},
		{"五百亿以上的大盘股", "mvMin", "200", false},
		{"五百亿以上的大盘股", "amtMin", "5000000", false},
	} {
		out, err := nlParseModelOutput(fmt.Sprintf(`{"conditions":[{"phrase":%q,"key":%q,"value":%s}]}`, tc.text, tc.key, tc.value))
		if err != nil {
			t.Fatal(err)
		}
		res, left := nlParseRules(tc.text, nil)
		if tc.accept && len(left) == 0 {
			t.Fatalf("%s 未进入兜底路径", tc.text)
		}
		if len(left) == 0 {
			res, left = newNLResult(tc.text), []string{nlNormalize(tc.text)}
		}
		p := nlParser{res: res}
		p.applyModel(out, left)
		if tc.accept {
			if res.Filters[tc.key] != tc.value || res.Sources[tc.key] != "ai" || res.Notes[tc.key] == "" || len(p.ignored) > 0 {
				t.Errorf("%+v 得到 %v，说明 %v，忽略 %v", tc, res.Filters, res.Notes, p.ignored)
			}
		} else if res.Filters[tc.key] != "" || len(p.ignored) == 0 {
			t.Errorf("%+v 应忽略，实际得到 %v", tc, res.Filters)
		}
	}
}
