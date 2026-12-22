package web

import (
	"context"
	"net/http"
	"sort"

	"market-thermometer/internal/datasource/tdx"
	"market-thermometer/internal/job"
	"market-thermometer/internal/store"
)

// V8 行业热力（方案 7.1、7.3）：按通达信行业分组，面积 = 成交额，颜色 = 涨跌；行业块内再按个股成交额细分。
// 个股口径来自首页全市场扫描（每 60 秒一轮），行业归属来自本地板块成分（每天同步一次），
// 行业涨跌优先用 MAC 行业板块指数，取不到时用成分股按成交额加权的涨跌估算。

const (
	heatMaxGroups = 24 // 首页一屏放得下、看得清的行业数
	heatStocksPer = 8  // 每个行业块里最多细分几只个股
)

type heatStock struct {
	Code   string  `json:"code"`
	Name   string  `json:"name"`
	Pct    float64 `json:"pct"`
	Price  float64 `json:"price"`
	Amount float64 `json:"amount"`
	Mine   bool    `json:"mine"`
}

type heatGroup struct {
	Code      string      `json:"code"`
	Name      string      `json:"name"`
	Pct       float64     `json:"pct"`
	Amount    float64     `json:"amount"`
	Count     int         `json:"count"`
	Mine      int         `json:"mine"`
	Estimated bool        `json:"estimated"` // 行业涨跌按成分股估算（板块指数没取到）
	Stocks    []heatStock `json:"stocks"`
}

// buildIndustryHeat 是行业热力的纯函数：stocks 为全市场扫描个股，primary 为个股 → 主行业，boards 为 MAC 行业板块行情。
// mineOnly 时只保留含自选或持仓的行业，块内也只列这些股票。
func buildIndustryHeat(stocks map[string]job.HomeStock, primary map[string]store.Board, boards []tdx.BoardQuote, mine map[string]bool, mineOnly bool, maxGroups, perGroup int) []heatGroup {
	boardPct := map[string]float64{}
	for _, b := range boards {
		if b.Price > 0 && b.PreClose > 0 {
			boardPct[b.Code] = b.Price/b.PreClose - 1
		}
	}
	type acc struct {
		g        heatGroup
		weighted float64
		all      []heatStock
	}
	groups := map[string]*acc{}
	for code, st := range stocks {
		ind, ok := primary[code]
		if !ok || st.Amount <= 0 {
			continue
		}
		pct, ok := st.Pct()
		if !ok {
			continue
		}
		a := groups[ind.Code]
		if a == nil {
			a = &acc{g: heatGroup{Code: ind.Code, Name: ind.Name}}
			groups[ind.Code] = a
		}
		a.g.Amount += st.Amount
		a.g.Count++
		a.weighted += pct * st.Amount
		if mine[code] {
			a.g.Mine++
		}
		a.all = append(a.all, heatStock{Code: code, Pct: pct, Price: st.Price, Amount: st.Amount, Mine: mine[code]})
	}
	out := make([]heatGroup, 0, len(groups))
	for _, a := range groups {
		if mineOnly && a.g.Mine == 0 {
			continue
		}
		if p, ok := boardPct[a.g.Code]; ok {
			a.g.Pct = p
		} else if a.g.Amount > 0 {
			a.g.Pct = a.weighted / a.g.Amount
			a.g.Estimated = true
		}
		sort.Slice(a.all, func(i, j int) bool {
			if a.all[i].Amount != a.all[j].Amount {
				return a.all[i].Amount > a.all[j].Amount
			}
			return a.all[i].Code < a.all[j].Code
		})
		picked := make([]heatStock, 0, perGroup)
		for _, s := range a.all {
			if mineOnly && !s.Mine {
				continue
			}
			if len(picked) < perGroup {
				picked = append(picked, s)
			}
		}
		// 自选与持仓即使成交额排不进前几名也放进块里（“只看我的”之外同样标出来）。
		if !mineOnly {
			for _, s := range a.all[min(len(a.all), perGroup):] {
				if s.Mine && len(picked) < perGroup+3 {
					picked = append(picked, s)
				}
			}
		}
		a.g.Stocks = picked
		out = append(out, a.g)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Amount != out[j].Amount {
			return out[i].Amount > out[j].Amount
		}
		return out[i].Code < out[j].Code
	})
	if len(out) > maxGroups {
		out = out[:maxGroups]
	}
	return out
}

// boardsState 是缺行业分类时随云图、行业热力一起返回的同步进度。
type boardsState struct {
	Enabled bool `json:"enabled"` // 这台实例会不会自己同步（-schedule=false 时不会，也不能点“立即同步”）
	job.BoardProgress
}

// missingBoards 写明为什么还没有行业分类、大约还要多久（云图、首页小图与行业热力共用同一句话）。
func (s *Server) missingBoards(ctx context.Context, payload map[string]any) {
	st := boardsState{}
	if b := s.opt.Boards; b != nil {
		st = boardsState{Enabled: true, BoardProgress: b.Progress(ctx)}
		st.LastError = "" // 原始报错在数据健康里看
	}
	payload["available"], payload["reason"], payload["fix"], payload["boards"] = false, s.boardsReason(ctx), "sync.boards", st
}

// boardsReason 用一句话说明为什么还没有行业分类、大约还要多久。
func (s *Server) boardsReason(ctx context.Context) string {
	b := s.opt.Boards
	if b == nil {
		return "缺行业分类：这台实例没有启用板块同步（-schedule=false）"
	}
	p := b.Progress(ctx)
	if p.Running {
		return "正在同步行业分类：" + p.Text(s.now())
	}
	return "缺行业分类：" + p.Text(s.now())
}

// industryHeat GET /api/market/industry-heat?mine=1
func (s *Server) industryHeat(w http.ResponseWriter, r *http.Request) {
	s.startHome()
	ctx := r.Context()
	mineOnly := r.URL.Query().Get("mine") == "1"
	st := s.home.market.Status()
	payload := map[string]any{"mineOnly": mineOnly, "groups": []any{}, "fix": "", "scanning": st.Scanning}
	if st.Snapshot == nil {
		s.home.market.Kick()
		payload["available"] = false
		payload["reason"] = "正在扫描全市场行情（约 1 分钟），扫完就画出行业热力"
		if st.LastError != "" {
			payload["reason"] = "全市场行情暂时取不到（通达信排序行情），稍后自动重试"
		}
		writeJSON(w, http.StatusOK, payload)
		return
	}
	primary, err := s.store.AllPrimaryIndustries(ctx)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	if len(primary) == 0 {
		s.missingBoards(ctx, payload)
		writeJSON(w, http.StatusOK, payload)
		return
	}
	mine := s.mineStockCodes(ctx)
	groups := buildIndustryHeat(st.Snapshot.Stocks, primary, st.Snapshot.Boards, mine, mineOnly, heatMaxGroups, heatStocksPer)
	if len(groups) == 0 {
		payload["available"] = false
		payload["reason"] = "今天还没有成交，开盘后画出行业热力"
		if mineOnly {
			payload["reason"] = "自选和持仓里还没有能归到行业、今天有成交的股票"
		}
		writeJSON(w, http.StatusOK, payload)
		return
	}
	// 名称：一次批量查询，缺名的交给后台补名。
	var secs []store.Security
	for _, g := range groups {
		for _, x := range g.Stocks {
			secs = append(secs, store.Security{Kind: store.SecStock, Code: x.Code})
		}
	}
	names := s.secNames(ctx, secs)
	for gi := range groups {
		for si := range groups[gi].Stocks {
			groups[gi].Stocks[si].Name = names[store.SecStock+":"+groups[gi].Stocks[si].Code]
		}
	}
	payload["available"] = true
	payload["groups"] = groups
	payload["asOf"] = rfc3339OrEmpty(st.Snapshot.AsOf)
	payload["day"] = st.Snapshot.Day
	payload["boardsLive"] = len(st.Snapshot.Boards) > 0
	writeJSON(w, http.StatusOK, payload)
}
