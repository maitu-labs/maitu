package job

import "slices"

// HomeRanks 是本轮有成交的 A 股涨幅、跌幅前八。量比和换手不在扫描数据里，仍单独取。
type HomeRanks struct {
	Rise []HomeRankItem `json:"rise"`
	Fall []HomeRankItem `json:"fall"`
}

type HomeRankItem struct {
	Code  string  `json:"code"`
	Name  string  `json:"name"`
	Price float64 `json:"price"`
	Value float64 `json:"value"` // 与排行接口一致，单位为百分点
}

func homeRanks(stocks map[string]HomeStock, names map[string]string) HomeRanks {
	ranks := HomeRanks{Rise: []HomeRankItem{}, Fall: []HomeRankItem{}}
	for code, x := range stocks {
		pct, ok := x.Pct()
		if !ok || x.NoTrade() || pct == 0 {
			continue
		}
		list := &ranks.Rise
		if pct < 0 {
			list = &ranks.Fall
		}
		// 只保留前八；同涨跌幅按代码排，避免相同数据每次重启时顺序不同。
		item := HomeRankItem{code, names[code], x.Price, pct * 100}
		i := 0
		for _, prev := range *list {
			if (pct > 0 && item.Value > prev.Value) || (pct < 0 && item.Value < prev.Value) || item.Value == prev.Value && code < prev.Code {
				break
			}
			i++
		}
		if i < 8 {
			*list = slices.Insert(*list, i, item)
			if len(*list) > 8 {
				*list = (*list)[:8]
			}
		}
	}
	return ranks
}
