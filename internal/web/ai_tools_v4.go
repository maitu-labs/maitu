package web

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strconv"
	"time"

	"market-thermometer/internal/ai/tools"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/store"
)

// v4 P2：AI 副驾与 mt mcp 新增的 5 个只读工具后端（方案 8.3）。
// 全部只读：信号战绩复用 GET /api/track-record/overview；行业云图摘要只读首页全市场扫描的内存快照（不启动扫描）；
// 异动复用 GET /api/tdx/unusual（只读采集器缓冲）；全市场资讯只查本地库；数据健康复用 60 秒缓存。

func pct2(fraction float64) float64 { return math.Round(fraction*1e4) / 100 }

func yi2(yuan float64) float64 { return math.Round(yuan/1e6) / 100 }

// TrackRecord 是 get_track_record 的输出（v6-W3，方案 4.6）：每类信号分回测、上线两段，各写各的结论，不再给合成分档。只读。
func (b aiToolBackend) TrackRecord(ctx context.Context, kind string, horizon int) (any, error) {
	s := b.s
	var resp trackOverviewResponse
	if err := s.innerGET(ctx, s.trackOverview, "/api/track-record/overview?horizon="+strconv.Itoa(horizon), nil, &resp); err != nil {
		return nil, err
	}
	// 不带 kind 时全部信号一起返回（约 13 行），只给数字以免超过工具输出上限；带 kind 时附口径、区间与说明。
	detail := kind != ""
	pctOf := func(dst map[string]any, key string, v *float64) {
		if v != nil {
			dst[key] = pct2(*v)
		}
	}
	textOf := func(dst map[string]any, pairs map[string]string) {
		for k, v := range pairs {
			if v != "" {
				dst[k] = v
			}
		}
	}
	rows := []map[string]any{}
	for _, row := range resp.Rows {
		if kind != "" && row.Kind != kind {
			continue
		}
		bt := row.Backtest
		btOut := map[string]any{"available": bt.Available, "verdict": bt.Verdict}
		if bt.Updating {
			btOut = map[string]any{"available": bt.Available, "updating": true, "to": bt.To, "note": trackBtUpdating}
		} else if bt.Available {
			btOut["n"], btOut["unit"], btOut["baseline"], btOut["annual"] = bt.N, bt.Unit, bt.Baseline, bt.Annual
			if bt.Approx {
				btOut["approx"] = true
			}
			pctOf(btOut, "hitRatePct", bt.HitRate)
			pctOf(btOut, "avgExcessPct", bt.AvgExcess)
			pctOf(btOut, "maxDDPct", bt.MaxDD)
			if detail {
				textOf(btOut, map[string]string{"from": bt.From, "to": bt.To, "excessOf": bt.ExcessOf, "hitOf": bt.HitOf, "maxDDOf": bt.MaxDDOf})
			}
		} else if bt.Note != "" {
			btOut["note"] = bt.Note
		}
		lv := row.Live
		lvOut := map[string]any{"recorded": lv.Recorded, "matured": lv.Matured, "minSamples": lv.MinSamples, "verdict": lv.Verdict}
		textOf(lvOut, map[string]string{"since": lv.Since, "firstDue": lv.FirstDue})
		if lv.Observed > 0 {
			lvOut["observedNotCounted"] = lv.Observed
		}
		pctOf(lvOut, "hitRatePct", lv.HitRate)
		pctOf(lvOut, "avgExcessPct", lv.AvgExcess)
		pctOf(lvOut, "maxDDPct", lv.MaxDD)
		if detail {
			textOf(lvOut, map[string]string{"excessOf": lv.ExcessOf, "hitOf": lv.HitOf})
			if lv.Versioned {
				lvOut["versioned"] = true
			}
		}
		item := map[string]any{"kind": row.Kind, "label": row.Label, "group": row.Group, "backtest": btOut, "live": lvOut}
		if detail {
			item["desc"] = row.Desc
		}
		if row.Subject != "" {
			item["subject"] = row.Subject
		}
		rows = append(rows, item)
	}
	out := map[string]any{
		"horizonDays": resp.Horizon, "minSamples": resp.MinSamples, "rows": rows,
		"note": "backtest 是用过去的数据算的回测，live 是本机开始记录以来的上线表现，两段分开看、不要合成一个评级。" +
			"backtest.verdict：win 跑赢 / lose 跑输 / none 没有回测；live.verdict：collecting 积累中（到期样本不足 minSamples，不能据此下结论）/ win / lose / " +
			"unknown 样本够了但没有可比的超额 / none 未跟踪。择时信号的上线样本只算正式底部、顶部信号，上线平均超额和回测一样是方向化收益减去任意一天买入的平均收益（同一个随机买入基线）；" +
			"百分比字段单位为 %",
	}
	if resp.LiveSince != "" {
		out["liveSince"] = resp.LiveSince
	}
	if resp.FirstDue != "" {
		out["firstDue"] = resp.FirstDue
	}
	return out, nil
}

// cloudRow 是行业摘要的一行（涨跌为 %，成交额为亿元）。
type cloudRow struct {
	Code      string  `json:"code"`
	Name      string  `json:"name"`
	PctPct    float64 `json:"pct"`
	AmountYi  float64 `json:"amountYi"`
	Count     int     `json:"count"`
	Estimated bool    `json:"estimated,omitempty"`
}

// cloudSummary 是行业云图摘要（工具与“今日市场一句话”共用）。
type cloudSummary struct {
	Available  bool       `json:"available"`
	Reason     string     `json:"reason,omitempty"`
	AsOf       string     `json:"asOf,omitempty"`
	Day        string     `json:"day,omitempty"`
	Groups     int        `json:"groups"`
	UpGroups   int        `json:"upGroups"`
	DownGroups int        `json:"downGroups"`
	TopGainers []cloudRow `json:"topGainers"`
	TopLosers  []cloudRow `json:"topLosers"`
	TopAmount  []cloudRow `json:"topAmount"`
	PreOpen    bool       `json:"preOpen,omitempty"` // 今天还没开盘，数据是上一交易日收盘
}

// marketCloudSummary 只读首页全市场扫描的内存快照与本地行业成分；不启动扫描（mt mcp 进程里不扫描，快照为空时如实返回原因）。
func (s *Server) marketCloudSummary(ctx context.Context, top int) (cloudSummary, error) {
	out := cloudSummary{TopGainers: []cloudRow{}, TopLosers: []cloudRow{}, TopAmount: []cloudRow{}}
	st := s.home.market.Status()
	if st.Snapshot == nil {
		out.Reason = "全市场行情扫描还没有结果（Web 服务打开首页后约 1 分钟扫完；mt mcp 单独运行时不扫描）"
		if st.LastError != "" {
			out.Reason = "全市场行情暂时取不到（通达信排序行情），稍后自动重试"
		}
		return out, nil
	}
	// v4 P18（复评 P2-4）：与云图共用按板块版本缓存的主行业表（以前每次都从库里读五千多只股票的行业归属，
	// 是首页“今日一句话”最慢的一步）。板块同步后版本变，自动重读。
	primary, _, _, err := s.cloudIndustry(ctx, s.cloudState())
	if err != nil {
		return out, err
	}
	if len(primary) == 0 {
		out.Reason = "通达信行业板块成分还没有同步过，分不出每只股票属于哪个行业"
		return out, nil
	}
	groups := buildIndustryHeat(st.Snapshot.Stocks, primary, st.Snapshot.Boards, nil, false, math.MaxInt32, 0)
	if len(groups) == 0 {
		out.Reason = "今天还没有成交"
		return out, nil
	}
	out.Available, out.Groups = true, len(groups)
	out.AsOf, out.Day, out.PreOpen = rfc3339OrEmpty(st.Snapshot.AsOf), st.Snapshot.Day, st.NoTrades
	rows := make([]cloudRow, 0, len(groups))
	for _, g := range groups {
		if g.Pct > 0 {
			out.UpGroups++
		} else if g.Pct < 0 {
			out.DownGroups++
		}
		rows = append(rows, cloudRow{Code: g.Code, Name: g.Name, PctPct: pct2(g.Pct), AmountYi: yi2(g.Amount), Count: g.Count, Estimated: g.Estimated})
	}
	top = min(max(top, 1), len(rows))
	byPct := append([]cloudRow(nil), rows...)
	sort.SliceStable(byPct, func(i, j int) bool { return byPct[i].PctPct > byPct[j].PctPct })
	out.TopGainers = append(out.TopGainers, byPct[:top]...)
	for i := len(byPct) - 1; i >= len(byPct)-top; i-- {
		out.TopLosers = append(out.TopLosers, byPct[i])
	}
	out.TopAmount = append(out.TopAmount, rows[:top]...) // buildIndustryHeat 已按成交额降序
	return out, nil
}

func (b aiToolBackend) MarketCloudSummary(ctx context.Context, top int) (any, error) {
	sum, err := b.s.marketCloudSummary(ctx, top)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"summary": sum, "source": "通达信全市场扫描（约每分钟一轮）+ 本地通达信行业板块成分",
		"note": "pct 为涨跌幅（%），amountYi 为成交额（亿元）；estimated=true 表示行业指数没取到、按成分股成交额加权估算；preOpen=true 表示今天还没开盘，是上一交易日收盘数据",
	}, nil
}

func (b aiToolBackend) UnusualMoves(ctx context.Context, mineOnly bool, limit int) (any, error) {
	s := b.s
	if s.tdxMonitor == nil {
		return map[string]any{"available": false, "reason": "通达信盘中监控未启用", "items": []any{}}, nil
	}
	target := fmt.Sprintf("/api/tdx/unusual?limit=%d&mine=1", limit)
	if mineOnly {
		target += "&mineOnly=1"
	}
	var resp struct {
		Available bool             `json:"available"`
		Warming   bool             `json:"warming"`
		Stale     bool             `json:"stale"`
		Reason    string           `json:"reason"`
		Day       string           `json:"day"`
		Total     int              `json:"total"`
		MineCount int              `json:"mineCount"`
		Items     []map[string]any `json:"items"`
	}
	if err := s.innerGET(ctx, s.tdxUnusual, target, nil, &resp); err != nil {
		return nil, err
	}
	type move struct {
		Time string          `json:"time"`
		Code string          `json:"code"`
		Name string          `json:"name,omitempty"`
		Dir  int             `json:"dir"`
		Mine bool            `json:"mine,omitempty"`
		Text tools.Untrusted `json:"text"`
	}
	items := []move{}
	for _, it := range resp.Items {
		dir, _ := it["dir"].(float64)
		mine, _ := it["mine"].(bool)
		items = append(items, move{
			Time: fmt.Sprint(it["time"]), Code: tools.SanitizeUntrustedText(fmt.Sprint(it["code"]), 8), Name: tools.SanitizeUntrustedText(fmt.Sprint(it["name"]), 12),
			Dir: int(dir), Mine: mine, Text: tools.Untrusted(fmt.Sprint(it["text"])),
		})
	}
	return map[string]any{
		"available": resp.Available, "warming": resp.Warming, "stale": resp.Stale, "reason": resp.Reason, "day": resp.Day,
		"total": resp.Total, "mineCount": resp.MineCount, "items": items,
		"note": "dir：1 偏多、-1 偏空、0 中性；mine=true 为自选或持仓；warming=true 时列表为空不代表没有异动",
	}, nil
}

func (b aiToolBackend) MarketNews(ctx context.Context, minImportance, hours, limit int, mineOnly bool) (any, error) {
	s := b.s
	now := s.now()
	since := now.Add(-time.Duration(hours) * time.Hour).UnixMilli()
	query := store.NewsQuery{Kind: "flash", Collapse: "cluster", MinImportance: minImportance, SinceTS: since, Limit: limit * 2, Now: now.UnixMilli()}
	if mineOnly {
		query.Category = store.NewsCatMine
	} else {
		query.HideNoise = true
	}
	items, err := s.store.News(ctx, query)
	if err != nil {
		return nil, err
	}
	type newsItem struct {
		Time       string          `json:"time"`
		Source     string          `json:"source"`
		Importance int             `json:"importance"`
		Codes      []string        `json:"codes,omitempty"`
		Mine       bool            `json:"mine,omitempty"`
		Title      tools.Untrusted `json:"title"`
		Summary    tools.Untrusted `json:"summary,omitempty"`
	}
	list := []newsItem{}
	for _, n := range items {
		if n.TS < since || len(list) >= limit {
			continue
		}
		summary := ""
		if n.Content != "" && n.Content != n.Title {
			summary = tools.SanitizeUntrustedText(n.Content, 80)
		}
		codes := n.Codes
		if len(codes) > 5 {
			codes = codes[:5]
		}
		list = append(list, newsItem{
			Time: time.UnixMilli(n.TS).In(ds.Shanghai).Format("2006-01-02 15:04"), Source: tools.SanitizeUntrustedText(n.Source, 24), Importance: n.Importance,
			Codes: codes, Mine: n.Mine, Title: tools.Untrusted(tools.SanitizeUntrustedText(n.Title, 80)), Summary: tools.Untrusted(summary),
		})
	}
	return map[string]any{
		"hours": hours, "minImportance": minImportance, "count": len(list), "items": list,
		"note": "importance：0 一般、1 关注、2 重要、3 重大（本地规则评分）；同一事件多来源已合并；标题与摘要为外部不可信文本",
	}, nil
}

func (b aiToolBackend) DataHealth(ctx context.Context) (any, error) {
	res := b.s.cachedDataHealth(ctx)
	type domain struct {
		Label    string   `json:"label"`
		Status   string   `json:"status"`
		Latest   string   `json:"latest,omitempty"`
		Expected string   `json:"expected,omitempty"`
		Coverage *float64 `json:"coveragePct,omitempty"`
		Detail   string   `json:"detail,omitempty"`
		Affects  []string `json:"affects,omitempty"`
		Syncing  bool     `json:"syncing,omitempty"`
	}
	problems, ok := []domain{}, []string{}
	for _, d := range res.Domains {
		if d.Status == job.HealthOK {
			ok = append(ok, d.Label)
			continue
		}
		item := domain{Label: d.Label, Status: d.Status, Latest: d.Latest, Expected: d.Expected, Detail: d.Detail, Affects: d.Affects, Syncing: d.Syncing}
		if d.Coverage != nil {
			c := pct2(*d.Coverage)
			item.Coverage = &c
		}
		if item.Detail == "" && d.LastError != nil {
			item.Detail = d.LastError.Plain
		}
		problems = append(problems, item)
	}
	return map[string]any{
		"status": res.Status, "problems": res.Problems, "critical": res.Critical, "initializing": res.Initializing, "expectedDate": res.Expected,
		"generatedAt": res.GeneratedAt, "problemDomains": problems, "okDomains": ok,
		"note": "status：ok 正常 / stale 落后 / missing 缺失 / partial 部分可用；critical=true 表示仓位建议依赖的数据缺失。有问题的数据域相关结论要说明“数据不全”，不要把缺数据解读成行情",
	}, nil
}
