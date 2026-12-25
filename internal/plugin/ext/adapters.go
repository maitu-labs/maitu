package ext

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/datasource/csindex"
	"market-thermometer/internal/notify"
	"market-thermometer/internal/plugin"
)

// 外部进程插件宿主桥接：支持全部核心插件类型（指标源、个股日线源、场外基金源、加密行情源、预测市场源、新闻源、消息推送、
// 交易通道、策略），以及协议 v2 的海外市场包（market_source）与专题数据集（dataset_source）；
// 一个插件可通过清单 provides 以多种角色挂载（同一进程），并支持运行时动态热安装、热升级与卸载。

const maxPoints = 500_000

var (
	mu     sync.Mutex
	procs  = map[string]*Process{} // 主 ID（kind/name）→ 进程
	owners = map[string]string{}   // 每个角色 ID（role/name）→ 主 ID，含主角色自己
	// incompatible 记录因主程序版本或协议版本不兼容而没有挂载的已安装插件（ID → 白话原因），供数据健康页提示。
	incompatible = map[string]Incompatible{}
)

// Incompatible 是一个因版本不兼容而没有挂载的插件。
type Incompatible struct {
	ID     string
	Label  string
	Reason string
}

// Install 安装（或热替换）一个独立进程插件并桥接到对应业务注册表。
func Install(spec Spec) (*Process, error) {
	return install(spec, false, nil)
}

// InstallOrReplace 允许覆盖同名已安装插件（用于插件在线更新或重装）。
func InstallOrReplace(spec Spec) (*Process, error) {
	return install(spec, true, nil)
}

// InstallAfterCheck 在清单和全部角色校验通过后、发布新挂载前提交安装记录。
// commit 在注册表锁内运行，不得回调插件注册表。失败时原挂载（含本地插件）保持原样。
func InstallAfterCheck(spec Spec, commit func(*Process) error) (*Process, error) {
	return install(spec, true, commit)
}

func install(spec Spec, replace bool, commit func(*Process) error) (*Process, error) {
	p, err := load(spec, 2)
	if err != nil {
		return nil, err
	}
	m := p.manifest
	mu.Lock()
	defer mu.Unlock()
	if err := m.CheckHost(); err != nil {
		incompatible[m.ID()] = Incompatible{ID: m.ID(), Label: m.Label, Reason: err.Error()}
		return nil, err
	}
	delete(incompatible, m.ID())
	if previous, dup := plugin.Get(m.Kind, m.Name); dup && (previous.Builtin || !replace) {
		return nil, fmt.Errorf("插件 %s 与已有插件重名", m.ID())
	}
	roles := m.Roles()
	// 先校验全部角色，再登记任何一个：避免挂了一半。
	for _, role := range roles {
		roleID := string(role) + "/" + m.Name
		if role != m.Kind {
			if previous, dup := plugin.Get(role, m.Name); dup && previous.Builtin {
				return nil, fmt.Errorf("插件 %s 的角色 %s 与内置插件 %s 重名", m.ID(), role, roleID)
			}
		}
		if owner, ok := owners[roleID]; ok && owner != m.ID() {
			return nil, fmt.Errorf("插件 %s 的角色 %s 已由插件 %s 提供", m.ID(), roleID, owner)
		}
		if err := checkRole(role, m); err != nil {
			return nil, err
		}
	}
	// load 已验证相同清单，Upsert 只重复该验证并登记。
	if commit != nil {
		if err := commit(p); err != nil {
			return nil, err
		}
	}
	if err := plugin.Upsert(m); err != nil {
		return nil, err
	}
	old := procs[m.ID()]
	if old != nil {
		// 升级时去掉了的角色要注销。
		for _, role := range old.manifest.Roles() {
			if !slices.Contains(roles, role) {
				unmountRole(role, old.manifest)
				delete(owners, string(role)+"/"+m.Name)
			}
		}
	}
	for _, role := range roles {
		mountRole(role, p)
		owners[string(role)+"/"+m.Name] = m.ID()
	}
	if old != nil {
		old.Close()
	}
	procs[m.ID()] = p
	return p, nil
}

// checkRole 校验插件能否以 role 角色挂载（不改任何注册表）。
func checkRole(role plugin.Kind, m plugin.Manifest) error {
	switch role {
	case plugin.KindMetric:
		if len(m.Metrics) == 0 {
			return fmt.Errorf("指标数据源插件 %s 未声明 metrics", m.Name)
		}
	case plugin.KindStock, plugin.KindFund, plugin.KindCrypto, plugin.KindPrediction, plugin.KindNotifier,
		plugin.KindBroker, plugin.KindStrategy, plugin.KindNews, plugin.KindMarket, plugin.KindDataset:
	default:
		return fmt.Errorf("暂不支持外部 %s 类型的插件（%s）", plugin.KindLabel[role], m.Name)
	}
	return nil
}

// mountRole 把插件以 role 角色登记到对应业务注册表（调用方已用 checkRole 校验过）。
func mountRole(role plugin.Kind, p *Process) {
	m := p.manifest
	switch role {
	case plugin.KindMetric:
		for _, d := range m.Metrics {
			if _, ok := ds.Lookup(ds.MetricID(d.ID)); !ok {
				ds.Define(ds.Metric{
					ID: ds.MetricID(d.ID), Market: d.Market, Name: orDefault(d.Name, d.ID), Unit: d.Unit,
					LagDays: d.LagDays, Note: orDefault(d.Note, "由插件 "+m.Label+" 提供"),
				})
			}
		}
		ds.Upsert(m.Name, func(env ds.Env) (ds.Source, error) { return &metricSource{p: p, now: env.Now}, nil })

	case plugin.KindStock:
		ds.UpsertStock(m.Name, func(env ds.Env) (ds.StockSource, error) {
			stock := &stockSource{p: p}
			if m.Name == "tdx" || slices.Contains(m.Capabilities, "barsBatch") {
				return &batchStockSource{stockSource: stock}, nil
			}
			return stock, nil
		})

	case plugin.KindFund:
		ds.UpsertFund(m.Name, func(env ds.Env) (ds.FundSource, error) {
			return &fundSource{p: p}, nil
		})

	case plugin.KindCrypto:
		ds.UpsertKline(m.Name, func(env ds.Env) (ds.KlineSource, error) {
			return &cryptoSource{p: p}, nil
		})

	case plugin.KindPrediction:
		ds.UpsertPrediction(m.Name, func(env ds.Env) (ds.PredictionSource, error) {
			return &predictionSource{p: p}, nil
		})

	case plugin.KindNews:
		ds.UpsertNews(m.Name, func(env ds.Env) (ds.NewsSource, error) {
			return &newsSource{p: p}, nil
		})

	case plugin.KindMarket:
		ds.UpsertMarket(m.Name, func(env ds.Env) (ds.MarketSource, error) {
			return &marketSource{p: p}, nil
		})

	case plugin.KindDataset:
		ds.UpsertDataset(m.Name, func(env ds.Env) (ds.DatasetSource, error) {
			return &datasetSource{p: p}, nil
		})

	case plugin.KindNotifier:
		notify.Upsert(notify.Kind{
			Name: m.Name, Label: m.Label, Fields: m.Config, External: true,
			New: func(cfg map[string]string, env notify.Env) (notify.Notifier, error) {
				return &notifier{p: p, cfg: cfg, proxy: env.ProxyAddr}, nil
			},
		})

	case plugin.KindBroker, plugin.KindStrategy:
		// 交易通道与策略由宿主按名称调用（Get 会解析角色 ID）。
	}
}

func unmountRole(role plugin.Kind, m plugin.Manifest) {
	switch role {
	case plugin.KindMetric:
		ds.Unregister(m.Name)
	case plugin.KindStock:
		ds.UnregisterStock(m.Name)
	case plugin.KindFund:
		ds.UnregisterFund(m.Name)
	case plugin.KindCrypto:
		ds.UnregisterKline(m.Name)
	case plugin.KindPrediction:
		ds.UnregisterPrediction(m.Name)
	case plugin.KindNews:
		ds.UnregisterNews(m.Name)
	case plugin.KindMarket:
		ds.UnregisterMarket(m.Name)
	case plugin.KindDataset:
		ds.UnregisterDataset(m.Name)
	case plugin.KindNotifier:
		notify.Unregister(m.Name)
	}
}

// Uninstall 停止插件进程并从全部注册表（全部角色）中移除。
func Uninstall(id string) {
	mu.Lock()
	defer mu.Unlock()
	delete(incompatible, id)
	p := procs[id]
	delete(procs, id)
	if p != nil {
		m := p.manifest
		p.Close()
		for _, role := range m.Roles() {
			unmountRole(role, m)
			delete(owners, string(role)+"/"+m.Name)
		}
		plugin.Unregister(id)
	}
}

// Get 按 ID 返回插件进程；ID 可以是主 ID，也可以是 provides 中其他角色的 ID（如 stock_source/ths-finance）。
func Get(id string) *Process {
	mu.Lock()
	defer mu.Unlock()
	if p := procs[id]; p != nil {
		return p
	}
	if owner, ok := owners[id]; ok {
		return procs[owner]
	}
	return nil
}

// IncompatiblePlugins 返回因版本不兼容而没有挂载的已安装插件。
func IncompatiblePlugins() []Incompatible {
	mu.Lock()
	defer mu.Unlock()
	out := make([]Incompatible, 0, len(incompatible))
	for _, v := range incompatible {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func snapshotProcs() []*Process {
	mu.Lock()
	defer mu.Unlock()
	out := make([]*Process, 0, len(procs))
	for _, p := range procs {
		out = append(out, p)
	}
	return out
}

func CloseAll() {
	mu.Lock()
	defer mu.Unlock()
	for _, p := range procs {
		p.Close()
	}
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// ---- 1. 指标数据源 (metric_source) ----

type metricSource struct {
	p   *Process
	now func() time.Time
}

func (s *metricSource) Name() string { return s.p.manifest.Name }

func (s *metricSource) Provides() []ds.MetricID {
	var out []ds.MetricID
	for _, d := range s.p.manifest.Metrics {
		out = append(out, ds.MetricID(d.ID))
	}
	return out
}

func (s *metricSource) Fetch(ctx context.Context, m ds.MetricID, from, to time.Time) ([]ds.Point, error) {
	fromStr, toStr := from.Format(time.DateOnly), to.Format(time.DateOnly)
	var raw []ds.Point
	if s.Name() == "csindex" {
		code, field := csindex.MetricField(m)
		if code != "" {
			rows, err := csindex.SharedPerfCache().Fetch(ctx, code, from, to, func(ctx context.Context) ([]csindex.Row, error) {
				return FetchCSIndexPerf(ctx, s.p, code, from, to)
			})
			if err == nil {
				raw = csindex.Points(rows, field)
			} else if !metricMethodUnavailable(err) {
				return nil, unwrapRPC(err)
			}
		}
	}
	if raw == nil {
		reqTo := toStr
		if s.Name() == "csindex" {
			if err := ds.PaceCSIndex(ctx); err != nil {
				return nil, err
			}
			reqTo = to.AddDate(0, 0, 1).Format(time.DateOnly)
		}
		var res struct {
			Points []ds.Point `json:"points"`
		}
		params := map[string]string{"metric": string(m), "from": fromStr, "to": reqTo}
		if err := s.p.Call(ctx, "metric.fetch", params, &res); err != nil {
			return nil, unwrapRPC(err)
		}
		raw = res.Points
	}
	pts, err := CleanPoints(raw, fromStr, toStr)
	if err != nil {
		return nil, fmt.Errorf("插件 %s 返回的数据不合法：%w", s.Name(), err)
	}
	if s.now != nil {
		pts = ds.ClipFinal(pts, s.now())
	}
	return pts, nil
}

func metricMethodUnavailable(err error) bool {
	var rpc *rpcError
	return errors.As(err, &rpc) && (rpc.Code == -32601 || strings.Contains(rpc.Message, "method not found"))
}

// FetchCSIndexPerf 获取原始指数行，保留旧插件 pe 字段兼容性。
func FetchCSIndexPerf(ctx context.Context, p *Process, code string, from, to time.Time) ([]csindex.Row, error) {
	fromDate, toDate := from.Format(time.DateOnly), to.Format(time.DateOnly)
	var out struct {
		Rows []struct {
			csindex.Row
			LegacyPE *float64 `json:"pe"`
		} `json:"rows"`
	}
	err := p.Call(ctx, "radar.perf", map[string]string{
		"code": code,
		"from": fromDate,
		"to":   to.AddDate(0, 0, 1).Format(time.DateOnly),
	}, &out)
	if err != nil {
		return nil, err
	}
	rows := make([]csindex.Row, 0, len(out.Rows))
	for _, wire := range out.Rows {
		row := wire.Row
		if row.PE == nil {
			row.PE = wire.LegacyPE
		}
		if date := row.Date; date >= fromDate && date <= toDate {
			rows = append(rows, row)
		}
	}
	return rows, nil
}

func CleanPoints(pts []ds.Point, from, to string) ([]ds.Point, error) {
	if len(pts) > maxPoints {
		return nil, fmt.Errorf("数据点过多（%d > %d）", len(pts), maxPoints)
	}
	out := make([]ds.Point, 0, len(pts))
	for _, p := range pts {
		if _, err := time.Parse("2006-01-02", p.Date); err != nil {
			return nil, fmt.Errorf("日期 %q 格式应为 YYYY-MM-DD", truncate(p.Date, 20))
		}
		if math.IsNaN(p.Value) || math.IsInf(p.Value, 0) {
			return nil, fmt.Errorf("%s 的数值不是有限数", p.Date)
		}
		if p.Date >= from && p.Date <= to {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Date < out[j].Date })
	for i := 1; i < len(out); i++ {
		if out[i].Date == out[i-1].Date {
			return nil, fmt.Errorf("日期 %s 重复", out[i].Date)
		}
	}
	return out, nil
}

// ---- 2. 个股与场内基金源 (stock_source，支持 ExtCollector + NameCollector) ----

type stockSource struct {
	p     *Process
	mu    sync.Mutex
	names map[string]string
	ext   map[string][]ds.StockExt
}

func (s *stockSource) Name() string { return s.p.manifest.Name }

func (s *stockSource) ListStocks(ctx context.Context) ([]ds.Stock, error) {
	var res struct {
		Stocks []ds.Stock        `json:"stocks"`
		Names  map[string]string `json:"names"`
	}
	err := s.p.Call(ctx, "stocks.list", map[string]any{}, &res)
	if err != nil {
		var re *rpcError
		if errors.As(err, &re) && (re.Code == -32004 || strings.Contains(re.Message, "不支持")) {
			return nil, ds.ErrNotSupported
		}
		return nil, unwrapRPC(err)
	}
	if len(res.Names) > 0 {
		s.mu.Lock()
		if s.names == nil {
			s.names = map[string]string{}
		}
		for k, v := range res.Names {
			if v != "" {
				s.names[k] = v
			}
		}
		s.mu.Unlock()
	}
	return res.Stocks, nil
}

type stockBarResponse struct {
	Bars  []ds.StockBar `json:"bars"`
	Ext   []ds.StockExt `json:"ext"`
	Name  string        `json:"name"`
	Error string        `json:"error"`
}

func (s *stockSource) Bars(ctx context.Context, code, from, to string) ([]ds.StockBar, error) {
	var res stockBarResponse
	if err := s.p.Call(ctx, "stocks.bars", map[string]string{"code": code, "from": from, "to": to}, &res); err != nil {
		return nil, unwrapRPC(err)
	}
	if ds.ReturnRequestExt(ctx, res.Ext) {
		res.Ext = nil
	}
	s.recordBars(code, res)
	return res.Bars, nil
}

func (s *stockSource) recordBars(code string, res stockBarResponse) {
	if len(res.Ext) == 0 && res.Name == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(res.Ext) > 0 {
		if s.ext == nil {
			s.ext = map[string][]ds.StockExt{}
		}
		s.ext[code] = res.Ext
	}
	if res.Name != "" {
		if s.names == nil {
			s.names = map[string]string{}
		}
		s.names[code] = res.Name
	}
}

type batchStockSource struct {
	*stockSource
	unsupported atomic.Bool
}

func (s *batchStockSource) BarsBatch(ctx context.Context, requests []ds.StockBarRequest, to string) (map[string][]ds.StockBar, error) {
	if s.unsupported.Load() {
		return nil, ds.ErrNotSupported
	}
	var res struct {
		Items map[string]stockBarResponse `json:"items"`
	}
	if err := s.p.Call(ctx, "stocks.barsBatch", map[string]any{"requests": requests, "to": to}, &res); err != nil {
		var rpc *rpcError
		if errors.As(err, &rpc) && (rpc.Code == -32601 || rpc.Code == -32004) {
			s.unsupported.Store(true)
			return nil, ds.ErrNotSupported
		}
		return nil, unwrapRPC(err)
	}
	bars := make(map[string][]ds.StockBar, len(res.Items))
	for _, req := range requests {
		if item, ok := res.Items[req.Code]; ok && item.Error == "" {
			bars[req.Code] = item.Bars
			s.recordBars(req.Code, item)
		}
	}
	return bars, nil
}

func (s *stockSource) TakeExt() map[string][]ds.StockExt {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.ext
	s.ext = nil
	return out
}

// ProvidesValuation 由清单 capabilities 中的 "valuation" 声明：扩展字段里带 PE(TTM) / PB。
func (s *stockSource) ProvidesValuation() bool {
	return slices.Contains(s.p.manifest.Capabilities, "valuation")
}

func (s *stockSource) TakeNames() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.names
	s.names = nil
	return out
}

// ---- 3. 场外公募基金源 (fund_source) ----

type fundSource struct {
	p *Process
}

func (s *fundSource) Name() string { return s.p.manifest.Name }

func (s *fundSource) ListFunds(ctx context.Context) ([]ds.FundInfo, error) {
	var res struct {
		Funds []ds.FundInfo `json:"funds"`
	}
	if err := s.p.Call(ctx, "funds.list", map[string]any{}, &res); err != nil {
		return nil, unwrapRPC(err)
	}
	return res.Funds, nil
}

func (s *fundSource) NAV(ctx context.Context, code, from string) ([]ds.FundNAV, error) {
	var res struct {
		NAVs []ds.FundNAV `json:"navs"`
	}
	if err := s.p.Call(ctx, "funds.nav", map[string]string{"code": code, "from": from}, &res); err != nil {
		return nil, unwrapRPC(err)
	}
	return res.NAVs, nil
}

// ---- 4. 加密货币行情源 (crypto_source) ----

type cryptoSource struct {
	p *Process
}

func (s *cryptoSource) Name() string { return s.p.manifest.Name }

func (s *cryptoSource) Klines(ctx context.Context, symbol, interval string, from, to int64) ([]ds.Kline, error) {
	var res struct {
		Klines []ds.Kline `json:"klines"`
	}
	params := map[string]any{"symbol": symbol, "interval": interval, "from": from, "to": to}
	if err := s.p.Call(ctx, "crypto.klines", params, &res); err != nil {
		return nil, unwrapRPC(err)
	}
	return res.Klines, nil
}

func (s *cryptoSource) Price(ctx context.Context, symbol string) (float64, error) {
	var res struct {
		Price float64 `json:"price"`
	}
	if err := s.p.Call(ctx, "crypto.price", map[string]string{"symbol": symbol}, &res); err != nil {
		return 0, unwrapRPC(err)
	}
	return res.Price, nil
}

// ---- 5. 预测市场行情源 (prediction_source，含 PredictionActivity) ----

type predictionSource struct {
	p *Process
}

func (s *predictionSource) Name() string { return s.p.manifest.Name }

func (s *predictionSource) Events(ctx context.Context, q ds.PMEventQuery) ([]ds.PMEvent, error) {
	var res struct {
		Events []ds.PMEvent `json:"events"`
	}
	if err := s.p.Call(ctx, "pm.events", map[string]any{"query": q}, &res); err != nil {
		return nil, unwrapRPC(err)
	}
	return res.Events, nil
}

func (s *predictionSource) EventsAfter(ctx context.Context, q ds.PMEventQuery, cursor string) ([]ds.PMEvent, string, error) {
	var res struct {
		Events     []ds.PMEvent `json:"events"`
		NextCursor string       `json:"nextCursor"`
	}
	if err := s.p.Call(ctx, "pm.eventsAfter", map[string]any{"query": q, "cursor": cursor}, &res); err != nil {
		return nil, "", unwrapRPC(err)
	}
	return res.Events, res.NextCursor, nil
}

func (s *predictionSource) Search(ctx context.Context, text string, limit int) ([]ds.PMEvent, error) {
	var res struct {
		Events []ds.PMEvent `json:"events"`
	}
	if err := s.p.Call(ctx, "pm.search", map[string]any{"text": text, "limit": limit}, &res); err != nil {
		return nil, unwrapRPC(err)
	}
	return res.Events, nil
}

func (s *predictionSource) PriceHistory(ctx context.Context, token string, from, to int64, fidelity int) ([]ds.PricePoint, error) {
	var res struct {
		Points []ds.PricePoint `json:"points"`
	}
	params := map[string]any{"token": token, "from": from, "to": to, "fidelity": fidelity}
	if err := s.p.Call(ctx, "pm.priceHistory", params, &res); err != nil {
		return nil, unwrapRPC(err)
	}
	return res.Points, nil
}

func (s *predictionSource) Book(ctx context.Context, token string) (ds.Book, error) {
	var res struct {
		Book ds.Book `json:"book"`
	}
	if err := s.p.Call(ctx, "pm.book", map[string]string{"token": token}, &res); err != nil {
		return ds.Book{}, unwrapRPC(err)
	}
	return res.Book, nil
}

func (s *predictionSource) Books(ctx context.Context, tokens []string) ([]ds.Book, error) {
	var res struct {
		Books []ds.Book `json:"books"`
	}
	if err := s.p.Call(ctx, "pm.books", map[string]any{"tokens": tokens}, &res); err != nil {
		return nil, unwrapRPC(err)
	}
	return res.Books, nil
}

func (s *predictionSource) TopActiveEvents(ctx context.Context, limit int) ([]ds.PMEvent, error) {
	var res struct {
		Events []ds.PMEvent `json:"events"`
	}
	if err := s.p.Call(ctx, "pm.topActive", map[string]any{"limit": limit}, &res); err != nil {
		return nil, unwrapRPC(err)
	}
	return res.Events, nil
}

func (s *predictionSource) RecentTrades(ctx context.Context, user, condID string, limit int) ([]ds.PMTrade, error) {
	var res struct {
		Trades []ds.PMTrade `json:"trades"`
	}
	params := map[string]any{"user": user, "condId": condID, "limit": limit}
	if err := s.p.Call(ctx, "pm.recentTrades", params, &res); err != nil {
		return nil, unwrapRPC(err)
	}
	return res.Trades, nil
}

// ---- 6. 推送渠道 (notifier) ----

type notifier struct {
	p     *Process
	cfg   map[string]string
	proxy string
}

func (n *notifier) Send(ctx context.Context, m notify.Message) error {
	params := map[string]any{
		"config":   n.cfg,
		"proxy":    n.proxy,
		"title":    m.Title,
		"lines":    m.Body(),
		"markdown": m.Markdown(),
		"text":     m.Text(),
	}
	err := n.p.Call(ctx, "notify.send", params, nil)
	if errors.Is(err, ErrRateLimited) || errors.Is(err, ErrUpstreamDown) { // 过一会儿再发可能成功
		return &notify.SendError{Msg: "通知插件说对方暂时收不了", Detail: unwrapRPC(err).Error(), Retry: true, After: RetryAfter(err)}
	}
	if err != nil {
		return &notify.SendError{Msg: "通知插件没有发出去", Detail: unwrapRPC(err).Error()}
	}
	return nil
}
