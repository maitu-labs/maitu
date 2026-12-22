package web

// v8-G3（G3b，方案 4.3、4.4）：美股个股资讯与季度财务（“资讯”“财务”两个下方页签）。
//
// GET /api/securities/us/{code}/news
//   - 只对有中文名（含汉字）的个股开：指数、ETF、没有中文名的（如 ACU）不请求插件，available=false；
//   - 插件 news.list（腾讯，按名称关键词匹配）原样交回，宿主按 us_news_filter.go 过滤；过滤后一条不剩 available=false；
//   - 只在内存里缓存 10 分钟（按代码），不写 news 表，不进分级、推送、铃铛、“与我相关”；
//   - 插件回 -32003 / -32029（上游慢，插件已在后台继续取）时 available=false 并给 retryAfterSec，前端在这只仍选中时再问一次。
//   前端在选中一只股票并停留 800 毫秒后才请求（↑↓ 快速扫自选时不发请求）。
//
// GET /api/securities/us/{code}/financials
//   - 读库（每周任务与新加自选时的补取写进 intl_financial，见 job/us_financials.go），页面请求不等上游；
//   - 不在自选里的个股没有数据（或超过 7 天）时 needsFetch=true：前端停留 800 毫秒后带 ensure=1 再问一次，这时才在后台排队补取
//     （限速，见 job/us_financials_open.go）；pending=true 表示正在取，“财务”页签先出来写“正在取”，不会先没有后出现；
//   - 插件现在不提供这一类（回滚到 0.1.1）、库里有旧数据时照常给，状态写 unsupported，页面写“上次取到”；没有旧数据时什么都不给；
//   - quarters：最近 8 个单季（从新到旧）；不到 2 期时不给（页面不出现财务表）；
//   - estimate：一致预期（G3a 的 intl_estimate），放在“财务”页签第一行；
//   - available：有一致预期、单季不少于 2 期，或正在取；都没有时“财务”页签不出现；
//   - state：季度财务的取数状态（取不到时页面写一行原因和上次取到的日期）。

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/plugin/ext"
	"market-thermometer/internal/store"
)

const (
	usNewsTTL        = 10 * time.Minute // 资讯在宿主内存里的缓存时长（与插件一致）
	usNewsErrTTL     = time.Minute      // 插件报错（非 -32003）后多久内不再问
	usNewsLimit      = 30               // 一次向插件要的条数（插件上限 30）
	usNewsRetryAfter = 5                // 插件回 -32003 时建议前端几秒后再问
	usFinMaxQuarters = 8                // 页面最多显示几个单季
	usFinMinQuarters = 2                // 单季少于几期不显示财务表
)

// usNewsResp 是资讯接口的返回。
type usNewsResp struct {
	Code          string       `json:"code"`
	Available     bool         `json:"available"`
	Items         []usNewsItem `json:"items"`
	Dropped       int          `json:"dropped,omitempty"` // 按名称过滤掉的条数（留痕：页面小字里写明）
	Name          string       `json:"name,omitempty"`    // 匹配用的中文简称
	Source        string       `json:"source,omitempty"`  // tencent
	FetchedAt     int64        `json:"fetchedAt,omitempty"`
	RetryAfterSec int          `json:"retryAfterSec,omitempty"`
}

type usNewsCacheEntry struct {
	resp usNewsResp
	at   time.Time
	ttl  time.Duration
}

// usNewsCaches：每个 Server 一份资讯缓存（只在内存里，进程重启即清空）。
var usNewsCaches sync.Map // *Server → *usNewsCache

type usNewsCache struct {
	mu sync.Mutex
	m  map[string]usNewsCacheEntry
}

func (s *Server) usNewsCache() *usNewsCache {
	c, _ := usNewsCaches.LoadOrStore(s, &usNewsCache{m: map[string]usNewsCacheEntry{}})
	return c.(*usNewsCache)
}

func (c *usNewsCache) get(code string, now time.Time) (usNewsResp, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[code]
	if !ok || now.Sub(e.at) >= e.ttl {
		return usNewsResp{}, false
	}
	return e.resp, true
}

func (c *usNewsCache) put(code string, resp usNewsResp, now time.Time, ttl time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.m) > 500 { // 防御：清掉过期项
		for k, e := range c.m {
			if now.Sub(e.at) >= e.ttl {
				delete(c.m, k)
			}
		}
	}
	c.m[code] = usNewsCacheEntry{resp: resp, at: now, ttl: ttl}
}

// usNewsTarget 判断一只美股能不能看资讯，返回匹配用的中文简称（空串表示不能：指数、ETF、清单里没有中文名）。
func usNewsTarget(sec store.IntlSecurity, found bool) string {
	if !found || sec.Type == "index" || sec.Type == "etf" {
		return ""
	}
	return usNewsName(sec.NameCN)
}

// securityUSNews：GET /api/securities/us/{code}/news。
func (s *Server) securityUSNews(w http.ResponseWriter, r *http.Request) {
	code, ok := normalizeUSCode(r.PathValue("code"))
	if !ok {
		writeErr(w, http.StatusBadRequest, "美股代码应为字母，如 AAPL、BRK.B")
		return
	}
	ctx := r.Context()
	out := usNewsResp{Code: code, Items: []usNewsItem{}}
	src, _, installed := s.us.Source()
	if !installed || !ds.MarketHasCapability(src, ds.MarketCapNews) { // 先看能力再看缓存：刚回滚到 0.1.1 时缓存里还有几分钟前的
		writeJSON(w, http.StatusOK, out)
		return
	}
	sec, found, err := s.store.IntlSecurity(ctx, job.USMarketID, code)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	name := usNewsTarget(sec, found)
	if name == "" {
		writeJSON(w, http.StatusOK, out)
		return
	}
	cache := s.usNewsCache()
	now := s.now()
	if c, hit := cache.get(code, now); hit {
		writeJSON(w, http.StatusOK, c)
		return
	}
	nctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	res, err := src.News(nctx, job.USMarketID, code, usNewsLimit)
	cancel()
	switch {
	case errors.Is(err, ds.ErrNotSupported):
		// 插件还是 0.1.1：本来就没有，整块不出现。不缓存：这是宿主按清单能力就地判断的（不打插件），插件升级后马上就能取
		writeJSON(w, http.StatusOK, out)
		return
	case err != nil && (errors.Is(err, ext.ErrUpstreamDown) || errors.Is(err, ext.ErrRateLimited) || errors.Is(err, context.DeadlineExceeded)):
		out.RetryAfterSec = usNewsRetryAfter // 插件在后台继续取，过几秒再问（不缓存）
		writeJSON(w, http.StatusOK, out)
		return
	case err != nil:
		if ctx.Err() == nil {
			cache.put(code, out, now, usNewsErrTTL)
		}
		writeJSON(w, http.StatusOK, out)
		return
	}
	kept, dropped := filterUSNews(code, name, res.Items)
	out.Name, out.Source, out.FetchedAt, out.Dropped = name, "tencent", now.UnixMilli(), dropped
	if len(kept) > 0 {
		out.Available, out.Items = true, kept
	}
	cache.put(code, out, now, usNewsTTL)
	writeJSON(w, http.StatusOK, out)
}

// ---- 季度财务 ----

// usFinQuarter 是财务表的一行（单季）。金额是金额本身，按 currency；同比、ROE、毛利率是百分数（11.7 表示 11.7%）。
type usFinQuarter struct {
	PeriodEnd    string   `json:"periodEnd"`
	Revenue      *float64 `json:"revenue"`
	RevenueYoY   *float64 `json:"revenueYoY"`
	NetIncome    *float64 `json:"netIncome"`
	NetIncomeYoY *float64 `json:"netIncomeYoY"`
	EPS          *float64 `json:"eps"`
	ROE          *float64 `json:"roe"`
	GrossMargin  *float64 `json:"grossMargin"`
	Currency     string   `json:"currency,omitempty"`
}

// usEstimateFor 读一只美股的一致预期（G3a 每日同步写进 intl_estimate，见 job/us_events.go），作为“财务”页签第一行。
// 没有记录、或记录里一样能显示的都没有（EPS、营收预期、评级、目标均价全空）时返回 nil：这一行不出现。
func (s *Server) usEstimateFor(ctx context.Context, code string) (*store.IntlEstimate, error) {
	e, found, err := s.store.IntlEstimate(ctx, job.USMarketID, code)
	if err != nil || !found || !usEstimateShowable(e) {
		return nil, err
	}
	return &e, nil
}

// usEstimateShowable：至少有一段能写进那一行。
func usEstimateShowable(e store.IntlEstimate) bool {
	if e.EPS != nil || e.Revenue != nil || e.TargetMean != nil {
		return true
	}
	if r := e.Ratings; r != nil && r.StrongBuy+r.Buy+r.Hold+r.Sell+r.StrongSell > 0 {
		return true
	}
	return false
}

// usFinancialsResp 是季度财务接口的返回。
type usFinancialsResp struct {
	Code      string                `json:"code"`
	Available bool                  `json:"available"`
	Estimate  *store.IntlEstimate   `json:"estimate,omitempty"`
	Quarters  []usFinQuarter        `json:"quarters"`
	Currency  string                `json:"currency,omitempty"`  // 各期币种一致时给出（中概股可能是 CNY）
	Source    string                `json:"source,omitempty"`    // eastmoney
	FetchedAt string                `json:"fetchedAt,omitempty"` // 这批数据的取数时间（RFC3339 UTC）
	State     *store.IntlFetchState `json:"state,omitempty"`     // 季度财务的取数状态（failed 时页面写原因）
	// v8-G3b 跟进：EPS 口径。一致预期（Yahoo）是每份 ADS、经调整；季度表（东财）是每股普通股、GAAP。两边不可比时季度表不列 EPS。
	EstimateADS   bool              `json:"estimateAds,omitempty"`   // 一致预期按每份 ADS（清单类型是 adr）
	EPSHidden     string            `json:"epsHidden,omitempty"`     // 季度表不列 EPS 的原因：adr | currency
	EstimateState *usEstimateStatus `json:"estimateState,omitempty"` // 一致预期“同步失败”或“插件不再提供”（其余情况不给）
	// Pending：季度财务或一致预期还没有结果、正在取；NeedsFetch：季度财务该取了，前端停留后带 ensure=1 再问。
	Pending    bool `json:"pending,omitempty"`
	NeedsFetch bool `json:"needsFetch,omitempty"`
}

// 季度表不列 EPS 的原因。
const (
	usEPSHiddenADR      = "adr"      // 清单类型是 adr：东财 EPS 按普通股计，预期按每份 ADS（BABA 1 ADS = 8 股），不并排
	usEPSHiddenCurrency = "currency" // 财报币种不是 USD（如 TSM 报 TWD，也可能是直接上市的外国普通股）：不断言是 ADS，也不并排
)

// usEPSBasis 判断季度表的 EPS 能不能和一致预期并排。换算比例（每份 ADS 是几股）东财、Yahoo 都不给，
// 而且一边是 GAAP、一边是经调整，换算了也不可比（BABA 2026-09-30：GAAP 每份 ADS 26.96 元，经调整 8.10 元），所以不换算，只决定列不列。
func usEPSBasis(secType string, quarters []usFinQuarter, estCurrency string) (hidden string, ads bool) {
	if secType == "adr" {
		return usEPSHiddenADR, true
	}
	if estCurrency != "" && estCurrency != "USD" { // 没有季度数据时也按一致预期的币种判断（TSM 未加自选）
		return usEPSHiddenCurrency, false
	}
	for _, q := range quarters {
		if q.Currency != "" && q.Currency != "USD" {
			return usEPSHiddenCurrency, false
		}
	}
	return "", false
}

// usEstimateEPSCurrencyOK：一致预期里的 EPS 币种可信（USD，或已查实与 Yahoo earningsCurrency 一致的 CNY）。币种为空时不当作不可信。
func usEstimateEPSCurrencyOK(cur string) bool {
	return cur == "" || cur == "USD" || cur == "CNY"
}

// usEstimateStatus 是一致预期的同步状况：只在确实同步失败（failed，since 起）时给；lastOk 是上次取到的时间（没有为空）。
// 没有分析师覆盖属于“本来就没有”，不给（页面不写一行）。
type usEstimateStatus struct {
	Kind   string `json:"kind"`
	Since  string `json:"since,omitempty"`
	LastOK string `json:"lastOk,omitempty"`
	Reason string `json:"reason,omitempty"` // G3a 的白话原因（悬停时显示）
}

// usUnsupportedReason：插件现在不提供这一类时的说明（页面放悬停）。
func usUnsupportedReason(what string) string {
	return "当前的美股插件不提供" + what + "，升级后恢复更新"
}

// usEstimateStatusOf：只在确实同步失败时给；没同步过、还在取（pending）、正常、没有覆盖（none）时为 nil。
func usEstimateStatusOf(est *store.IntlEstimate, st store.IntlFetchState, has bool) *usEstimateStatus {
	if !has || st.Status != store.IntlFetchFailed {
		return nil
	}
	out := &usEstimateStatus{Kind: store.IntlFetchFailed, Since: st.FailedSince, Reason: st.Reason}
	if est != nil {
		out.LastOK = est.FetchedAt
	}
	return out
}

// usFinQuarters 从库里的行挑出最近 max 个单季（库里已按报告期从新到旧），返回各期币种是否一致与最新的取数时间。
func usFinQuarters(rows []store.IntlFinancial, max int) (out []usFinQuarter, currency, fetchedAt, source string) {
	out = []usFinQuarter{}
	mixed := false
	for _, f := range rows {
		if f.FetchedAt > fetchedAt {
			fetchedAt = f.FetchedAt
		}
		if f.PeriodType != ds.PeriodQuarter || len(out) >= max {
			continue
		}
		if len(out) == 0 {
			currency, source = f.Currency, f.Source
		} else if f.Currency != currency {
			mixed = true
		}
		out = append(out, usFinQuarter{PeriodEnd: f.PeriodEnd, Revenue: f.Revenue, RevenueYoY: f.RevenueYoY, NetIncome: f.NetIncome,
			NetIncomeYoY: f.NetIncomeYoY, EPS: f.EPS, ROE: f.ROE, GrossMargin: f.GrossMargin, Currency: f.Currency})
	}
	if mixed {
		currency = ""
	}
	return out, currency, fetchedAt, source
}

// securityUSFinancials：GET /api/securities/us/{code}/financials[?ensure=1]（读库；ensure=1 时顺带在后台排队补取）。
func (s *Server) securityUSFinancials(w http.ResponseWriter, r *http.Request) {
	code, ok := normalizeUSCode(r.PathValue("code"))
	if !ok {
		writeErr(w, http.StatusBadRequest, "美股代码应为字母，如 AAPL、BRK.B")
		return
	}
	ctx := r.Context()
	out := usFinancialsResp{Code: code, Quarters: []usFinQuarter{}}
	if !s.usInstalled() {
		writeJSON(w, http.StatusOK, out)
		return
	}
	est, err := s.usEstimateFor(ctx, code)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	rows, err := s.store.IntlFinancials(ctx, job.USMarketID, code)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	q, cur, fetchedAt, source := usFinQuarters(rows, usFinMaxQuarters)
	if len(q) >= usFinMinQuarters {
		out.Quarters, out.Currency, out.FetchedAt, out.Source = q, cur, fetchedAt, source
	}
	sec, _, _ := s.store.IntlSecurity(ctx, job.USMarketID, code)
	company := sec.Type != ds.SecurityIndex && sec.Type != ds.SecurityETF
	finSt, finHas, finErr := s.store.IntlFetchStateOf(ctx, job.USMarketID, code, store.IntlFinancialsDataset)
	switch {
	case !s.usProvides(ds.MarketCapFinancials):
		if len(out.Quarters) > 0 {
			out.State = &store.IntlFetchState{Status: usUnsupported, Reason: usUnsupportedReason("季度财务")}
		}
	case company && finErr == nil:
		if finHas && finSt.Status == store.IntlFetchFailed {
			out.State = &finSt
		}
		fin := job.SharedUSFinancials(s.store, s.us)
		out.NeedsFetch = fin.NeedsFetch(finSt, finHas)
		// 以前确认没有（none）、到期再看一次的不算“正在取”：页签不因此出现
		out.Pending = out.NeedsFetch && len(out.Quarters) == 0 && (!finHas || finSt.Status != store.IntlFetchNone)
		if out.NeedsFetch && r.URL.Query().Get("ensure") == "1" {
			fin.EnsureOnOpen(code, sec.Type, s.goBackground)
		}
	}
	if len(out.Quarters) > 0 || est != nil {
		estCur := ""
		if est != nil {
			estCur = est.Currency
		}
		out.EPSHidden, out.EstimateADS = usEPSBasis(sec.Type, out.Quarters, estCur)
		if out.EPSHidden != "" {
			for i := range out.Quarters {
				out.Quarters[i].EPS = nil
			}
		}
		// EPS 预期的币种：插件 0.2.0 把 financialCurrency 同时当成 EPS 和营收预期的币种（协议只有一个 currency 字段），
		// 而 Yahoo earningsTrend 的 earningsCurrency 可能不同。2026-12-22 实查：TSM（TWD 财报）、TM、SONY（JPY 财报）的 EPS 预期是 USD；
		// BABA、PDD、JD 的是 CNY，与财报一致；NVO 都是 DKK。所以只在币种是 USD 或已查实一致的 CNY 时写 EPS，
		// 其余第一行不写 EPS（营收预期、评级、目标价照写），等协议加 epsCurrency 后再放开。
		if est != nil && est.EPS != nil && !usEstimateEPSCurrencyOK(est.Currency) {
			e := *est
			e.EPS = nil
			est = nil
			if usEstimateShowable(e) {
				est = &e
			}
		}
	}
	estSt, estHas, err := s.store.IntlFetchStateOf(ctx, job.USMarketID, code, store.IntlDatasetEstimates)
	switch {
	case !s.usProvides(ds.MarketCapEstimates):
		if est != nil {
			out.EstimateState = &usEstimateStatus{Kind: usUnsupported, LastOK: est.FetchedAt, Reason: usUnsupportedReason("一致预期")}
		}
	case err == nil:
		out.EstimateState = usEstimateStatusOf(est, estSt, estHas)
		// 一致预期由报价头的财报日接口在后台补取（us_earnings.go），这里只看有没有结果
		out.Pending = out.Pending || (company && est == nil && (!estHas || estSt.Status == store.IntlFetchPending))
	}
	out.Estimate = est
	out.Available = est != nil || len(out.Quarters) > 0 || out.Pending
	writeJSON(w, http.StatusOK, out)
}

// usFinancialsOnWatch 在新加美股自选后补取一次季度财务（后台进行；-32003 时隔 1 分钟再问，最多 4 次）。
func (s *Server) usFinancialsOnWatch(code string) {
	s.goBackground(func(ctx context.Context) {
		job.SharedUSFinancials(s.store, s.us).FetchOnWatch(ctx, code, time.Minute, 4)
	})
}
