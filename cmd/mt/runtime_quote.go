package main

import (
	"context"
	"net/http"
	"sync"
	"time"

	"market-thermometer/internal/config"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/quote"
	"market-thermometer/internal/store"
)

// tradingDayChecker 判断某日是否交易日（本地交易日历），结果按日期缓存 10 分钟。
type tradingDayChecker func(ctx context.Context, date string) bool

// newQuoteEngine 装配 V9b 行情引擎：通达信批量报价（主，兼做分时、逐笔与分钟 K）、腾讯批量报价（备）。
// 交易时段判断叠加本地交易日历，节假日不按盘中频率轮询。cfg.Disabled 时返回 nil（沿用旧链路）。
func newQuoteEngine(cfg config.Realtime, isTradingDay tradingDayChecker, refClose quote.RefCloser) *quote.Engine {
	if cfg.Disabled {
		return nil
	}
	tdx := quote.NewTDXSource(cfg.TDXHosts)
	httpClient := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{Proxy: nil, MaxIdleConnsPerHost: 4}}
	tencent := quote.NewTencentSource(func(ctx context.Context, url string) ([]byte, error) {
		return ds.GetBodyOnce(ctx, httpClient, url, nil)
	})
	tencent.OnEmpty = ds.RecordSourceEmpty
	byName := map[string]quote.Source{"tdx": tdx, "tencent": tencent}
	var sources []quote.Source
	for _, name := range cfg.RealtimeSources() {
		sources = append(sources, byName[name])
	}
	engine := quote.New(quote.Options{
		Config: quote.Config{
			FocusEvery:     time.Duration(cfg.FocusMs) * time.Millisecond,
			ListEvery:      time.Duration(cfg.ListMs) * time.Millisecond,
			TickEvery:      time.Duration(cfg.TickMs) * time.Millisecond,
			CalibrateEvery: time.Duration(cfg.CalibrateSec) * time.Second,
			MaxFocus:       cfg.MaxFocus,
		},
		Sources:      sources,
		Detail:       tdx,
		Trading:      cachedTrading(isTradingDay),
		RefClose:     refClose,
		IsTradingDay: isTradingDay,
	})
	engine.Start()
	return engine
}

// cachedTrading 把“交易时段（工作日 9:15–11:32、12:58–15:05）”与本地交易日历合在一起，日历结果缓存 10 分钟。
func cachedTrading(isTradingDay tradingDayChecker) func(time.Time) bool {
	var (
		mu      sync.Mutex
		day     string
		open    bool
		checked time.Time
	)
	return func(now time.Time) bool {
		if !quote.InSession(now) {
			return false
		}
		if isTradingDay == nil {
			return true
		}
		date := now.In(quote.Shanghai).Format(time.DateOnly)
		mu.Lock()
		defer mu.Unlock()
		if date != day || now.Sub(checked) > 10*time.Minute {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			open = isTradingDay(ctx, date)
			cancel()
			day, checked = date, now
		}
		return open
	}
}

// localRefClose 用本地日线（stock_bar，个股与场内基金的不复权收盘）给行情引擎做价格核对的参考。
func localRefClose(st *store.Store) quote.RefCloser {
	if st == nil {
		return nil
	}
	return func(ctx context.Context, k quote.Key) (float64, string, error) {
		after := time.Now().In(quote.Shanghai).AddDate(0, 0, -30).Format(time.DateOnly)
		bars, err := st.StockBars(ctx, k.Code, after)
		if err != nil || len(bars) == 0 {
			return 0, "", err
		}
		last := bars[len(bars)-1]
		return last.Close, last.Date, nil
	}
}
