package store

import (
	"context"
	"fmt"
	"math"
	"strings"
)

// RT1：个股近 20 交易日复权涨跌幅，口径与 SectorETFRadar / 选股器一致。
// 只用本地 stock_bar 的 close 与除权乘数 mult 做链式复权（前复权口径，不用后复权），
// 取最近第 21 根到最新根的比值；不发任何网络请求。数据不足 21 根或基期非正的代码不出现在结果里。

// StockReturns20D 批量计算个股近 20 交易日复权涨跌幅。codes 为六位纯代码；
// 返回 code→收益率（round4）。只读每只股票最近 21 根日线，读取量与持仓数量成正比。
func (s *Store) StockReturns20D(ctx context.Context, codes []string) (map[string]float64, error) {
	out := make(map[string]float64, len(codes))
	uniq := make([]string, 0, len(codes))
	seen := make(map[string]bool, len(codes))
	for _, c := range codes {
		if c != "" && !seen[c] {
			seen[c] = true
			uniq = append(uniq, c)
		}
	}
	if len(uniq) == 0 {
		return out, nil
	}
	ph := make([]string, len(uniq))
	args := make([]any, len(uniq))
	for i, c := range uniq {
		ph[i], args[i] = "?", c
	}
	// 每只股票最近 21 根（含基期），按代码、日期升序，链式复权只需要这一段窗口。
	q := fmt.Sprintf(`
		SELECT code, d, close, mult FROM (
			SELECT code, d, close, mult, ROW_NUMBER() OVER (PARTITION BY code ORDER BY d DESC) AS rn
			FROM stock_bar WHERE code IN (%s)
		) t WHERE rn <= 21 ORDER BY code, d ASC`, strings.Join(ph, ","))
	rows, err := s.duckRead.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type barPt struct{ c, m float64 }
	byCode := make(map[string][]barPt, len(uniq))
	for rows.Next() {
		var code string
		var d int
		var bp barPt
		if err := rows.Scan(&code, &d, &bp.c, &bp.m); err != nil {
			return nil, err
		}
		byCode[code] = append(byCode[code], bp)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for code, buf := range byCode {
		n := len(buf)
		if n < 21 {
			continue
		}
		hfq := make([]float64, n)
		hfq[0] = buf[0].c
		for i := 1; i < n; i++ {
			if buf[i-1].c > 0 && buf[i].m > 0 {
				hfq[i] = hfq[i-1] * buf[i].c * buf[i].m / buf[i-1].c
			} else {
				hfq[i] = hfq[i-1]
			}
		}
		base := hfq[n-21]
		if base <= 0 {
			continue
		}
		ret := hfq[n-1]/base - 1
		if math.IsNaN(ret) || math.IsInf(ret, 0) {
			continue
		}
		out[code] = round4(ret)
	}
	return out, nil
}

// boardMemberReturnCap 单个板块参与等权收益计算的成分上限：超过时只取有数据的前 500 只（按代码升序），
// 控制读取量。成分中有数据的不少于 boardMemberReturnMin 只才算有效。
const (
	boardMemberReturnCap = 500
	boardMemberReturnMin = 5
)

// BoardEqualWeightReturn20D 计算板块成分股的等权近 20 交易日复权收益（RT1：TDX 行业类基准收益）。
// 只读该板块成分；成分超过 500 只时按代码升序只取有数据的前 500 只。
// 有数据的成分不少于 5 只才返回 ok=true；否则 ok=false，调用方退回整体基准收益。
func (s *Store) BoardEqualWeightReturn20D(ctx context.Context, boardCode string) (ret float64, validCount int, ok bool, err error) {
	members, err := s.BoardMembers(ctx, boardCode)
	if err != nil {
		return 0, 0, false, err
	}
	collected := make(map[string]float64, boardMemberReturnCap)
	sum := 0.0
	// 成分已按代码升序；分批读取，凑满 500 只有数据的成分即停，避免大板块全量读取。
	for start := 0; start < len(members) && len(collected) < boardMemberReturnCap; start += boardMemberReturnCap {
		end := min(start+boardMemberReturnCap, len(members))
		rets, rerr := s.StockReturns20D(ctx, members[start:end])
		if rerr != nil {
			return 0, 0, false, rerr
		}
		for _, c := range members[start:end] {
			if len(collected) >= boardMemberReturnCap {
				break
			}
			if r, ok := rets[c]; ok {
				collected[c] = r
				sum += r
			}
		}
	}
	validCount = len(collected)
	if validCount < boardMemberReturnMin {
		return 0, validCount, false, nil
	}
	return round4(sum / float64(validCount)), validCount, true, nil
}
