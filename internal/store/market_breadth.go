package store

import (
	"context"
	"database/sql"
	"math"
	"slices"
	"strings"
)

type BreadthBucket struct {
	Key   string `json:"key"`
	Count int    `json:"count"`
}

type MABreadth struct {
	Period   int `json:"period"`
	Above    int `json:"above"`
	Coverage int `json:"coverage"`
}

type ThemeETF struct {
	Code     string   `json:"code"`
	Name     string   `json:"name"`
	Date     string   `json:"date"`
	Ret1D    *float64 `json:"ret1d"`
	Ret5D    *float64 `json:"ret5d"`
	Ret20D   *float64 `json:"ret20d"`
	DistMA20 *float64 `json:"distMa20"`
}

type MarketBreadth struct {
	AsOf          string          `json:"asOf"`
	StockCount    int             `json:"stockCount"`
	ComparedCount int             `json:"comparedCount"`
	Distribution  []BreadthBucket `json:"distribution"`
	MovingAverage []MABreadth     `json:"movingAverage"`
	Themes        []ThemeETF      `json:"themes"`
	// 样本不足（全市场个股日线覆盖不够）时 Sufficient=false：涨跌家数与站上均线不能代表全市场（方案 11.4）。
	// ListedCount 是 stock_list 中在市个股数，用作覆盖率分母（未同步证券清单时为 0）。
	ListedCount int `json:"listedCount"`
	Sufficiency
}

var coreThemeETFs = []ThemeETF{
	{Code: "510300", Name: "沪深300"}, {Code: "588000", Name: "科创50"}, {Code: "159915", Name: "创业板"},
	{Code: "515080", Name: "中证红利"}, {Code: "512480", Name: "半导体"}, {Code: "159928", Name: "消费"},
	{Code: "512010", Name: "医药"}, {Code: "516160", Name: "新能源"}, {Code: "512880", Name: "券商"},
	{Code: "512660", Name: "军工"}, {Code: "518880", Name: "黄金"}, {Code: "511010", Name: "国债"},
	{Code: "513180", Name: "恒生科技"}, {Code: "513100", Name: "纳指100"},
}

func CoreThemeETFs() []ThemeETF { return slices.Clone(coreThemeETFs) }

// 历史北交所存量代码与换号后的 920 代码都参与市场行情统计。
const activeMarketStockCode = `'(?:000|001|002|003|300|301|302|600|601|603|605|688|689|920)[0-9]{3}|(?:43|83|87|88)[0-9]{4}'`

// MarketBreadthDetail aggregates the latest sufficiently covered session through cutoff.
func (s *Store) MarketBreadthDetail(ctx context.Context, cutoff string) (MarketBreadth, error) {
	out := MarketBreadth{
		Distribution:  []BreadthBucket{{Key: "limitUp"}, {Key: "aboveFive"}, {Key: "up"}, {Key: "flat"}, {Key: "down"}, {Key: "belowFive"}, {Key: "limitDown"}},
		MovingAverage: []MABreadth{{Period: 20}, {Period: 60}, {Period: 200}},
		Themes:        append([]ThemeETF{}, coreThemeETFs...),
	}
	// 股票只统计到全市场日线够数的那一天；主题 ETF 各取自己的最新一天。
	market, err := s.marketCutoff(ctx, dateInt(cutoff))
	if err != nil {
		return MarketBreadth{}, err
	}
	rows, err := s.breadthRows(ctx, market, dateInt(cutoff))
	if err != nil {
		return MarketBreadth{}, err
	}
	themeIndex := make(map[string]int, len(out.Themes))
	for i, row := range out.Themes {
		themeIndex[row.Code] = i
	}
	var latestETF string
	for _, r := range rows {
		code, count, current, averages := r.code, r.count, r.current, r.averages
		previous, fifth, twentieth := r.previous, r.fifth, r.twentieth
		day := intDate(r.date)
		if r.stock {
			out.AsOf = day
			out.StockCount++
			if previous.Valid && previous.Float64 > 0 {
				out.ComparedCount++
				out.Distribution[marketBucket(code, current, previous.Float64)].Count++
			}
			for i, avg := range averages {
				if count >= out.MovingAverage[i].Period {
					out.MovingAverage[i].Coverage++
					if current-avg > current*1e-10 {
						out.MovingAverage[i].Above++
					}
				}
			}
			continue
		}
		row := &out.Themes[themeIndex[code]]
		row.Date = day
		latestETF = max(latestETF, day)
		row.Ret1D, row.Ret5D, row.Ret20D = marketReturn(current, previous), marketReturn(current, fifth), marketReturn(current, twentieth)
		if count >= 20 {
			row.DistMA20 = marketReturn(current, sql.NullFloat64{Float64: averages[0], Valid: true})
		}
	}
	if out.AsOf == "" {
		out.AsOf = latestETF
	}
	out.ListedCount = s.listedStockCount(ctx)
	out.Sufficiency = breadthSufficiency(out.ComparedCount, out.ListedCount)
	return out, nil
}

// breadthRow 是一只证券的广度统计：最新一天，以及前 1、5、20 个交易日的复权价与 20 / 60 / 200 日均价。
type breadthRow struct {
	code                       string
	stock                      bool
	date, count                int
	current                    float64
	previous, fifth, twentieth sql.NullFloat64
	averages                   [3]float64
}

// breadthRows 统计股票截至 market、主题 ETF 截至 cutoff 的最新一天。
func (s *Store) breadthRows(ctx context.Context, market, cutoff int) ([]breadthRow, error) {
	if !duckDialect() {
		themes := make([]string, len(coreThemeETFs))
		for i, t := range coreThemeETFs {
			themes[i] = t.Code
		}
		return s.sqliteScan().breadth(ctx, market, cutoff, themes)
	}
	return s.breadthRowsSQL(ctx, market, cutoff)
}

// breadthRowsSQL 用一条查询统计全市场（DuckDB 版的取法；测试里也用来核对逐只取数的结果）。
func (s *Store) breadthRowsSQL(ctx context.Context, market, cutoff int) ([]breadthRow, error) {
	args := []any{market, cutoff}
	vars := make([]string, len(coreThemeETFs))
	for i, row := range coreThemeETFs {
		vars[i] = "?"
		args = append(args, row.Code)
	}
	// 两种分析引擎通用：QUALIFY 改为子查询内 row_number() 再外层过滤，SEMI JOIN 改为 IN 子查询；
	// 正则与 isfinite 经方言辅助函数输出（DuckDB 保持原写法）。
	stockMatch := sqlActiveMarketStock("code")
	finiteClose := sqlIsFinite("close")
	query := `WITH market_day AS (
		SELECT max(d) AS d FROM stock_bar WHERE d<=? AND close>0 AND ` + finiteClose + ` AND ` + stockMatch + `
	), market_codes AS (
		SELECT code FROM stock_bar WHERE d=(SELECT d FROM market_day) AND close>0 AND ` + finiteClose + ` AND ` + stockMatch + `
	), selected AS (
		SELECT code, d, close, mult, is_stock FROM (
			SELECT code, d, close, mult, true AS is_stock, row_number() OVER(PARTITION BY code ORDER BY d DESC) AS pick
			FROM stock_bar WHERE code IN (SELECT code FROM market_codes) AND d<=(SELECT d FROM market_day) AND close>0 AND ` + finiteClose + `
		) AS stock_rows WHERE pick<=200
		UNION ALL
		SELECT code, d, close, mult, is_stock FROM (
			SELECT code, d, close, mult, false AS is_stock, row_number() OVER(PARTITION BY code ORDER BY d DESC) AS pick
			FROM stock_bar WHERE d<=? AND code IN (` + strings.Join(vars, ",") + `) AND close>0 AND ` + finiteClose + `
		) AS theme_rows WHERE pick<=21
	), adjusted AS (
		SELECT code, d, is_stock, close * exp(-coalesce(sum(ln(CASE WHEN mult>0 AND ` + sqlIsFinite("mult") + ` THEN mult ELSE 1 END))
		  OVER seq,0)) AS adjusted, row_number() OVER ordered AS rn
		FROM selected
		WINDOW ordered AS (PARTITION BY code ORDER BY d DESC), seq AS (ordered ROWS BETWEEN UNBOUNDED PRECEDING AND 1 PRECEDING)
	)
	SELECT code, is_stock, max(d), count(*),
	 max(adjusted) FILTER(WHERE rn=1), max(adjusted) FILTER(WHERE rn=2),
	 max(adjusted) FILTER(WHERE rn=6), max(adjusted) FILTER(WHERE rn=21),
	 avg(adjusted) FILTER(WHERE rn<=20), avg(adjusted) FILTER(WHERE rn<=60), avg(adjusted)
	FROM adjusted GROUP BY code,is_stock`
	rows, err := s.duckRead.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []breadthRow
	for rows.Next() {
		var r breadthRow
		if err := rows.Scan(&r.code, &r.stock, &r.date, &r.count, &r.current, &r.previous, &r.fifth, &r.twentieth, &r.averages[0], &r.averages[1], &r.averages[2]); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// listedStockCount 返回证券清单里在市个股数；查询失败按 0 处理（只影响覆盖率分母，门槛仍有绝对下限）。
func (s *Store) listedStockCount(ctx context.Context) int {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM stock_list WHERE kind='stock' AND delisted=0`).Scan(&n); err != nil {
		return 0
	}
	return n
}

func marketReturn(close float64, baseline sql.NullFloat64) *float64 {
	if !baseline.Valid || baseline.Float64 <= 0 {
		return nil
	}
	ret := close/baseline.Float64 - 1
	if math.IsNaN(ret) || math.IsInf(ret, 0) {
		return nil
	}
	return new(round4(ret))
}

func marketBucket(code string, current, previous float64) int {
	limit := 0.10
	switch code[:3] {
	case "300", "301", "302", "688", "689":
		limit = 0.20
	default:
		switch code[:2] {
		case "43", "83", "87", "88", "92":
			limit = 0.30
		}
	}
	change := current/previous - 1
	upper := math.Round(previous*(1+limit)*100) / 100
	lower := math.Round(previous*(1-limit)*100) / 100
	const epsilon = 1e-10
	switch {
	case change > epsilon && current >= upper-epsilon:
		return 0
	case change > 0.05+epsilon:
		return 1
	case change > epsilon:
		return 2
	case math.Abs(change) <= epsilon:
		return 3
	case current <= lower+epsilon:
		return 6
	case change < -0.05-epsilon:
		return 5
	default:
		return 4
	}
}
