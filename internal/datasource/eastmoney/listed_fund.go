package eastmoney

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
)

var (
	foreignShare = regexp.MustCompile(`美元|美金|港元|港币|欧元|英镑|日元|日圆|澳元|钞|汇份额|外币|[a-zA-ZＡ-Ｚａ-ｚ]`)
	listedCode   = regexp.MustCompile(`var\s+fS_code\s*=\s*"([0-9]{6})"\s*;`)
	listedName   = regexp.MustCompile(`var\s+fS_name\s*=\s*"([^"<>]{1,100})"\s*;`)
	errShare     = errors.New("无法确认场内人民币份额")
)

// ListedFundUnit 只按当前场内代码取一份原文，不用场外联接、其他币种或累计净值补位。
func (s *FundSource) ListedFundUnit(ctx context.Context, code string) (ds.ListedUnit, error) {
	if !ds.IsExchangeFund(code) {
		return ds.ListedUnit{}, errShare
	}
	if err := ds.Eastmoney.Wait(ctx); err != nil {
		return ds.ListedUnit{}, err
	}
	body, err := ds.GetBodyOnce(ctx, s.http, fmt.Sprintf(fundNAVURL, code), map[string]string{"Referer": "https://fund.eastmoney.com/"})
	ds.Eastmoney.Observe(err)
	if err != nil {
		return ds.ListedUnit{}, err
	}
	return parseListedUnit(body, code)
}

// 场内主代码按人民币计价。只接受同码 ETF 或 LOF 主份额（含明确写 A 的 LOF）。
// 去掉可确认的标记后仍有字母、货币或份额后缀的，宁可只给原文。
func listedShare(name string) bool {
	if !strings.Contains(name, "LOF") && (!strings.Contains(name, "ETF") || strings.Contains(name, "联接")) {
		return false
	}
	n := strings.NewReplacer("人民币", "", "QDII", "", "ETF", "", "LOF", "", "（", "", "）", "", "(", "", ")", "").Replace(name)
	if strings.Contains(name, "LOF") {
		n = strings.TrimSuffix(n, "A")
	}
	return !foreignShare.MatchString(n)
}

func parseListedUnit(body []byte, code string) (ds.ListedUnit, error) {
	cm, nm := listedCode.FindAllSubmatch(body, 2), listedName.FindAllSubmatch(body, 2)
	if len(cm) != 1 || string(cm[0][1]) != code || len(nm) != 1 || !listedShare(string(nm[0][1])) {
		return ds.ListedUnit{}, errShare
	}
	type point struct {
		unitPoint
		Event  string   `json:"unitMoney"`
		Change *float64 `json:"equityReturn"`
	}
	rows, err := unitTrend[point](body)
	if err != nil || len(rows) < 2 {
		return ds.ListedUnit{}, errors.New("净值数据不全")
	}
	a, b := rows[len(rows)-2], rows[len(rows)-1]
	day := time.UnixMilli(b.X).In(ds.Shanghai)
	// 只认北京零点的最新记录。分红、拆分和净值变动与公布涨幅（百分数，两位小数）不符时不向前借值。
	if a.X <= 0 || a.X >= b.X || day.Format("15:04:05.000") != "00:00:00.000" || a.Y <= 0 || b.Y <= 0 || b.Event != "" || b.Change == nil || math.Abs((b.Y/a.Y-1)*100-*b.Change) > 0.01 {
		return ds.ListedUnit{}, errors.New("单位净值或份额变动待核对")
	}
	return ds.ListedUnit{Date: day.Format(time.DateOnly), NAV: b.Y, Name: string(nm[0][1])}, nil
}
