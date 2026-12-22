package binance

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	ds "market-thermometer/internal/datasource"
)

// notListed 在“交易对不存在”时给错误包上 ds.ErrSymbolNotListed：币安现货 /api/v3/klines 与永续 /fapi/v1/klines
// 对不存在的交易对回 HTTP 400、正文 {"code":-1121,"msg":"Invalid symbol."}（2026-12-22 实测）。
// 其它 400（-1100 参数含非法字符、-1102 缺参数、-1120 周期非法等）多半是我们自己拼错参数，原样返回，不能当成没上架。
// 注意：永续统计接口（openInterestHist、takerlongshortRatio 等）对不存在的交易对回 200 加空数组，不经过这里。
func notListed(err error) error {
	var he *ds.HTTPError
	if !errors.As(err, &he) || he.Status != http.StatusBadRequest {
		return err
	}
	var body struct {
		Code int `json:"code"`
	}
	if json.Unmarshal([]byte(he.Body), &body) == nil && body.Code == -1121 {
		return fmt.Errorf("%w: %w", ds.ErrSymbolNotListed, err)
	}
	return err
}
