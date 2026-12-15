package web

import (
	"encoding/json"
	"math"
	"net/http"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/ai/insight"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/indicator/readbar"
	"market-thermometer/internal/store"
)

// weekdaysBefore 生成截至 end（含）之前的 n 个工作日，升序。
func weekdaysBefore(end time.Time, n int) []string {
	out := make([]string, n)
	t := end
	for i := n - 1; i >= 0; {
		if wd := t.Weekday(); wd != time.Saturday && wd != time.Sunday {
			out[i] = t.Format(time.DateOnly)
			i--
		}
		t = t.AddDate(0, 0, -1)
	}
	return out
}

// breakoutRaw 生成 301 根不复权日线：前 300 根正弦摆动（有确认的摆动高低点），最后一根放量大阳线收在最高附近、
// 突破前一日最高价与最近摆动高点。
func breakoutRaw(end time.Time) []readbar.RawDay {
	dates := weekdaysBefore(end, 301)
	days := make([]readbar.RawDay, 0, 301)
	maxHigh := 0.0
	for i := 0; i < 300; i++ {
		p := 10 + 0.5*math.Sin(float64(i)/8)
		o := p - 0.02*math.Cos(float64(i))
		d := readbar.RawDay{Date: dates[i], Close: p, Mult: 1, Open: o, High: math.Max(o, p) + 0.05, Low: math.Min(o, p) - 0.05, Volume: 1e6}
		maxHigh = math.Max(maxHigh, d.High)
		days = append(days, d)
	}
	prev := days[299].Close
	c := math.Round((maxHigh+0.3)*100) / 100
	days = append(days, readbar.RawDay{Date: dates[300], Close: c, Mult: 1, Open: prev, High: c + 0.02, Low: prev - 0.05, Volume: 3e6})
	return days
}

func sampleReadbar(days []readbar.RawDay) *stockReadbar {
	bars := readbar.Adjust(days, 0.1, 2)
	pts := readbar.Series(bars, readbar.Options{})
	return &stockReadbar{Code: "600519", Kind: store.SecStock, AsOf: bars[len(bars)-1].Date, bars: bars, points: pts,
		Reading: readbar.ReadAt(bars, pts, len(pts)-1, readbar.Options{})}
}

func TestReadbarInStockTodayRule(t *testing.T) {
	in := sampleStockToday()
	in.Readbar = sampleReadbar(breakoutRaw(time.Date(2026, 12, 11, 0, 0, 0, 0, ds.Shanghai)))
	p := stockTodayPack(in)
	rule := stockTodayRule(p)
	assertRuleClean(t, "stock_today readbar", rule, p)
	_, points := insight.Split(rule)
	line := points[len(points)-1]
	for _, s := range []string{"K 线（2026-12-11 收盘）：阳线", "收在全天振幅的", "高位", "放量，成交量是 20 日均量的", "高于前一日最高价", "收盘向上突破最近摆动高点", "近 5 个交易日阳线"} {
		if !strings.Contains(line, s) {
			t.Fatalf("K 线要点缺 %q：\n%s", s, line)
		}
	}
	// “今天发生了什么”只放描述性的 K 线事实，不放行情状态与周线偏向。
	for _, f := range p.Facts {
		if strings.HasPrefix(f.Label, rbPrefixToday) && (strings.Contains(f.Label, rbRegime) || strings.Contains(f.Label, rbHTF)) {
			t.Fatalf("today pack should not carry %s", f.Label)
		}
		if strings.HasPrefix(f.Label, rbPrefixToday) && f.AsOf != "2026-12-11" && !strings.Contains(f.Label, rbSwingHigh) {
			t.Fatalf("K 线事实应标收盘日期：%+v", f)
		}
	}
}

func TestReadbarInStockDiagRule(t *testing.T) {
	in := sampleStockDiag()
	in.Readbar = sampleReadbar(breakoutRaw(time.Date(2026, 12, 10, 0, 0, 0, 0, ds.Shanghai)))
	p := stockDiagPackFrom(in)
	rule := stockDiagRule(p)
	assertRuleClean(t, "stock_diag readbar", rule, p)
	_, points := insight.Split(rule)
	if len(points) != len(stockDiagSections) || !strings.HasPrefix(points[3], rbSection+"：") {
		t.Fatalf("points = %q", points)
	}
	for _, s := range []string{"阳线", "收盘向上突破最近摆动高点", "行情状态：", "ATR 百分位"} {
		if !strings.Contains(points[3], s) {
			t.Fatalf("K 线与结构缺 %q：%s", s, points[3])
		}
	}
	for _, f := range p.Facts {
		if strings.HasPrefix(f.Label, rbPrefixDiag) {
			return
		}
	}
	t.Fatal("diag pack has no K 线与结构 facts")
}

// 没有数据时不显示，不写 0：缺开高低的最后一根只写收盘与涨跌；一字涨停写涨停、不写实体与影线。
func TestReadbarMissingAndLimitBoards(t *testing.T) {
	end := time.Date(2026, 12, 11, 0, 0, 0, 0, ds.Shanghai)
	days := breakoutRaw(end)
	n := len(days)
	days[n-1].Open, days[n-1].High, days[n-1].Low, days[n-1].Volume = 0, 0, 0, 0
	in := stockTodayInput{Code: "600519", HasQuote: true, Pct: 1.2, AsOf: "2026-12-11 15:00", Readbar: sampleReadbar(days)}
	p := stockTodayPack(in)
	rule := stockTodayRule(p)
	assertRuleClean(t, "close-only", rule, p)
	if strings.Contains(rule, "实体占振幅") || strings.Contains(rule, "阳线") || strings.Contains(rule, "成交量是") {
		t.Fatalf("缺开高低时不应写形状与量能：\n%s", rule)
	}
	if !strings.Contains(strings.Join(p.Notes, "；"), "缺开高低") {
		t.Fatalf("notes = %v", p.Notes)
	}

	days = breakoutRaw(end)
	prev := days[n-2].Close
	up, _ := readbar.LimitPrices(prev, 1, 0.1, 2)
	days[n-1] = readbar.RawDay{Date: days[n-1].Date, Close: up, Mult: 1, Open: up, High: up, Low: up, Volume: 2e5}
	in.Readbar = sampleReadbar(days)
	p = stockTodayPack(in)
	rule = stockTodayRule(p)
	assertRuleClean(t, "limit board", rule, p)
	if !strings.Contains(rule, "收盘涨停（一字板") || strings.Contains(rule, "实体占振幅") || strings.Contains(rule, "收在全天振幅") {
		t.Fatalf("一字涨停：\n%s", rule)
	}

	in.Readbar.Pending = true
	p = stockTodayPack(in)
	if !strings.Contains(strings.Join(p.Notes, "；"), "今天盘中这根还没收盘") {
		t.Fatalf("盘中应写明当日 K 未收盘：%v", p.Notes)
	}
}

// 接口：本地日线 → 前复权读盘 → 事实与规则句；未定稿的日 K 不参与。
func TestSecurityReadbarEndpoint(t *testing.T) {
	h, cookies, st, srv := newChatServer(t, "", nil)
	last, _ := time.ParseInLocation(time.DateOnly, ds.LatestFinalDate(srv.now()), ds.Shanghai)
	days := breakoutRaw(last)
	// 再加一根“明天”的日线：晚于最新定稿日，必须被裁掉。
	future := last.AddDate(0, 0, 3).Format(time.DateOnly)
	bars := map[string][]ds.StockBar{}
	ext := map[string][]ds.StockExt{}
	for _, d := range days {
		bars["600519"] = append(bars["600519"], ds.StockBar{Date: d.Date, Close: d.Close, Mult: 1})
		ext["600519"] = append(ext["600519"], ds.StockExt{Date: d.Date, Open: d.Open, High: d.High, Low: d.Low, Volume: d.Volume})
	}
	bars["600519"] = append(bars["600519"], ds.StockBar{Date: future, Close: 1, Mult: 1})
	if err := st.SaveStockBatch(t.Context(), map[string]map[string][]ds.StockBar{"test": bars}, ext); err != nil {
		t.Fatal(err)
	}
	w := do(h, http.MethodGet, "/api/securities/stock/600519/readbar", "", cookies, "")
	if w.Code != http.StatusOK {
		t.Fatalf("readbar = %d %s", w.Code, w.Body)
	}
	var out struct {
		AsOf    string           `json:"asOf"`
		Reading *readbar.Reading `json:"reading"`
		Facts   []struct {
			ID    string `json:"id"`
			Label string `json:"label"`
		} `json:"facts"`
		Lines []string `json:"lines"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.AsOf != days[len(days)-1].Date || out.Reading == nil || out.Reading.Candle.Direction != "bull" || len(out.Lines) == 0 || len(out.Facts) == 0 {
		t.Fatalf("readbar = %+v", out)
	}
	if !strings.Contains(strings.Join(out.Lines, ""), "收盘向上突破最近摆动高点") {
		t.Fatalf("lines = %q", out.Lines)
	}
	for _, bad := range []string{"/api/securities/index/000300/readbar", "/api/securities/stock/abc/readbar"} {
		if w := do(h, http.MethodGet, bad, "", cookies, ""); w.Code != http.StatusBadRequest {
			t.Fatalf("%s = %d", bad, w.Code)
		}
	}
}
