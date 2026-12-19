package binance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	ds "market-thermometer/internal/datasource"
)

// v5 W5：币安现货交易对清单（/api/v3/exchangeInfo）与全市场 24h 行情（/api/v3/ticker/24hr?type=MINI）。
// 只读公共接口；调用方（internal/web/crypto_symbols.go）负责缓存与代理。bases 依次尝试，451/403 换下一个地址
// （与 Source.get 一致：主站不可用时改用 data-api.binance.vision 公共镜像）。

// SpotSymbols 返回状态为 TRADING、允许现货交易、且计价币可同步（ds.CryptoSymbolQuotes）的交易对。
func SpotSymbols(ctx context.Context, client *http.Client, bases []string) ([]ds.CryptoSymbol, error) {
	var info struct {
		Symbols []struct {
			Symbol    string `json:"symbol"`
			Status    string `json:"status"`
			Base      string `json:"baseAsset"`
			Quote     string `json:"quoteAsset"`
			SpotTrade *bool  `json:"isSpotTradingAllowed"`
		} `json:"symbols"`
	}
	if err := getFirst(ctx, client, bases, "/api/v3/exchangeInfo?showPermissionSets=false", &info); err != nil {
		return nil, err
	}
	out := make([]ds.CryptoSymbol, 0, len(info.Symbols))
	for _, s := range info.Symbols {
		if s.Status != "TRADING" || (s.SpotTrade != nil && !*s.SpotTrade) {
			continue
		}
		sym, ok := ds.SyncableCryptoSymbol(s.Base, s.Quote)
		if !ok || sym.Symbol != s.Symbol {
			continue
		}
		out = append(out, sym)
	}
	if len(out) == 0 {
		return nil, errors.New("binance: exchangeInfo 没有可用的现货交易对")
	}
	return out, nil
}

// SpotTickers24h 返回全部现货交易对的滚动 24h 行情（键为统一写法，与币安的 symbol 相同）。
func SpotTickers24h(ctx context.Context, client *http.Client, bases []string) (map[string]ds.CryptoTicker24h, error) {
	var rows []struct {
		Symbol      string `json:"symbol"`
		Open        string `json:"openPrice"`
		High        string `json:"highPrice"`
		Low         string `json:"lowPrice"`
		Last        string `json:"lastPrice"`
		QuoteVolume string `json:"quoteVolume"`
	}
	if err := getFirst(ctx, client, bases, "/api/v3/ticker/24hr?type=MINI", &rows); err != nil {
		return nil, err
	}
	out := make(map[string]ds.CryptoTicker24h, len(rows))
	for _, r := range rows {
		if r.Symbol == "" {
			continue
		}
		out[r.Symbol] = ds.CryptoTicker24h{
			Last: ds.OptionalPositive(r.Last), Open: ds.OptionalPositive(r.Open), High: ds.OptionalPositive(r.High),
			Low: ds.OptionalPositive(r.Low), QuoteVolume: ds.OptionalPositive(r.QuoteVolume),
		}
	}
	return out, nil
}

// getFirst 依次请求 bases（只请求一次、不重试）：451/403 换下一个地址，其他错误直接返回。
func getFirst(ctx context.Context, client *http.Client, bases []string, path string, v any) error {
	if len(bases) == 0 {
		bases = DefaultBases
	}
	var lastErr error
	for _, base := range bases {
		body, err := ds.GetBodyOnce(ctx, client, base+path, nil)
		if err != nil {
			lastErr = err
			var he *ds.HTTPError
			if errors.As(err, &he) && (he.Status == http.StatusUnavailableForLegalReasons || he.Status == http.StatusForbidden) {
				continue
			}
			return fmt.Errorf("binance: %w", err)
		}
		if err := json.Unmarshal(body, v); err != nil {
			return fmt.Errorf("binance: decode %.200s: %w", body, err)
		}
		return nil
	}
	return fmt.Errorf("binance: %w", lastErr)
}
