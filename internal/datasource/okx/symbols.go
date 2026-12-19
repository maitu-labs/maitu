package okx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	ds "market-thermometer/internal/datasource"
)

// v5 W5：OKX 现货交易对清单（/api/v5/public/instruments?instType=SPOT）与全市场 24h 行情
// （/api/v5/market/tickers?instType=SPOT）。只读公共接口；调用方（internal/web/crypto_symbols.go）负责缓存与代理。

// DefaultBase 是 OKX REST 地址（与插件一致）。
const DefaultBase = "https://www.okx.com"

// SpotSymbols 返回状态为 live、且计价币可同步（ds.CryptoSymbolQuotes）的现货交易对；统一写法与 InstID 互逆。
func SpotSymbols(ctx context.Context, client *http.Client, base string) ([]ds.CryptoSymbol, error) {
	var r struct {
		Code string `json:"code"`
		Msg  string `json:"msg"`
		Data []struct {
			InstID string `json:"instId"`
			Base   string `json:"baseCcy"`
			Quote  string `json:"quoteCcy"`
			State  string `json:"state"`
		} `json:"data"`
	}
	if err := getJSON(ctx, client, base, "/api/v5/public/instruments?instType=SPOT", &r.Code, &r.Msg, &r); err != nil {
		return nil, err
	}
	out := make([]ds.CryptoSymbol, 0, len(r.Data))
	for _, d := range r.Data {
		if d.State != "live" {
			continue
		}
		sym, ok := ds.SyncableCryptoSymbol(d.Base, d.Quote)
		if !ok || InstID(sym.Symbol) != d.InstID {
			continue
		}
		out = append(out, sym)
	}
	if len(out) == 0 {
		return nil, errors.New("okx: instruments 没有可用的现货交易对")
	}
	return out, nil
}

// SpotTickers24h 返回全部现货交易对的滚动 24h 行情（键为统一写法 BTCUSDT）。现货的 volCcy24h 是计价币成交额。
func SpotTickers24h(ctx context.Context, client *http.Client, base string) (map[string]ds.CryptoTicker24h, error) {
	var r struct {
		Code string `json:"code"`
		Msg  string `json:"msg"`
		Data []struct {
			InstID string `json:"instId"`
			Last   string `json:"last"`
			Open   string `json:"open24h"`
			High   string `json:"high24h"`
			Low    string `json:"low24h"`
			VolCcy string `json:"volCcy24h"`
		} `json:"data"`
	}
	if err := getJSON(ctx, client, base, "/api/v5/market/tickers?instType=SPOT", &r.Code, &r.Msg, &r); err != nil {
		return nil, err
	}
	out := make(map[string]ds.CryptoTicker24h, len(r.Data))
	for _, d := range r.Data {
		symbol := strings.ReplaceAll(d.InstID, "-", "")
		if symbol == "" || symbol == d.InstID {
			continue
		}
		out[symbol] = ds.CryptoTicker24h{
			Last: ds.OptionalPositive(d.Last), Open: ds.OptionalPositive(d.Open), High: ds.OptionalPositive(d.High),
			Low: ds.OptionalPositive(d.Low), QuoteVolume: ds.OptionalPositive(d.VolCcy),
		}
	}
	return out, nil
}

func getJSON(ctx context.Context, client *http.Client, base, path string, code, msg *string, v any) error {
	if base == "" {
		base = DefaultBase
	}
	body, err := ds.GetBodyOnce(ctx, client, strings.TrimRight(base, "/")+path, nil)
	if err != nil {
		return fmt.Errorf("okx: %w", err)
	}
	if err := json.Unmarshal(body, v); err != nil {
		return fmt.Errorf("okx: decode %.200s: %w", body, err)
	}
	if *code != "0" {
		return fmt.Errorf("okx: code %s %s", *code, *msg)
	}
	return nil
}
