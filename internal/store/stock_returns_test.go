package store

import (
	"context"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"testing"

	"market-thermometer/internal/store/storetest"
)

// RT1：个股 20 日复权收益与板块成分等权收益（本地日线，不发网络请求）。

func openReturnsStore(t *testing.T) *Store {
	t.Helper()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "returns.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// insertReturnBars 为一只股票写入 n 根日线（日期递增），closes/mults 长度须为 n。
func insertReturnBars(t *testing.T, st *Store, code string, closes, mults []float64) {
	t.Helper()
	if len(closes) != len(mults) {
		t.Fatal("closes/mults 长度不一致")
	}
	for i := range closes {
		if _, err := st.duck.ExecContext(context.Background(),
			`INSERT INTO stock_bar(code,d,close,mult,source) VALUES(?,?,?,?,?)`,
			code, 20260101+i, closes[i], mults[i], "test"); err != nil {
			t.Fatal(err)
		}
	}
}

func constBars(n int, close float64) ([]float64, []float64) {
	closes := make([]float64, n)
	mults := make([]float64, n)
	for i := range closes {
		closes[i] = close
		mults[i] = 1
	}
	return closes, mults
}

func TestStockReturns20DChainAdjustment(t *testing.T) {
	st := openReturnsStore(t)
	ctx := context.Background()
	// 600519：收盘价不变，最后一根除权乘数 1.1 → 20 日收益 0.1（复权口径计入除权）。
	closes, mults := constBars(21, 10)
	mults[20] = 1.1
	insertReturnBars(t, st, "600519", closes, mults)
	// 000001：10 → 12 线性上涨，无除权 → 0.2。
	closes2, mults2 := constBars(21, 10)
	for i := range closes2 {
		closes2[i] = 10 + float64(i)*0.1
	}
	insertReturnBars(t, st, "000001", closes2, mults2)
	// 300750：只有 20 根，不足 21 根 → 无结果。
	closes3, mults3 := constBars(20, 10)
	insertReturnBars(t, st, "300750", closes3, mults3)

	rets, err := st.StockReturns20D(ctx, []string{"600519", "000001", "300750", "600519"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rets) != 2 {
		t.Fatalf("应只有 2 只股票有 20 日收益：%v", rets)
	}
	if math.Abs(rets["600519"]-0.1) > 1e-9 {
		t.Fatalf("除权复权收益 = %v, want 0.1", rets["600519"])
	}
	if math.Abs(rets["000001"]-0.2) > 1e-9 {
		t.Fatalf("线性上涨收益 = %v, want 0.2", rets["000001"])
	}
}

func syncReturnBoard(t *testing.T, st *Store, code, name string, members []string) {
	t.Helper()
	res := BoardSyncResult{
		Boards:        []Board{{Code: code, Name: name, Kind: BoardIndustry}},
		Members:       map[string][]string{code: members},
		SyncedBoards:  []string{code},
		CompleteKinds: []string{BoardIndustry},
		UpdatedAt:     1,
	}
	if err := st.ReplaceBoardSync(context.Background(), res); err != nil {
		t.Fatal(err)
	}
}

func TestBoardEqualWeightReturn20D(t *testing.T) {
	st := openReturnsStore(t)
	ctx := context.Background()
	// 5 只成分，收益 0.01–0.05（最后一根除权乘数制造收益），等权 0.03。
	members := []string{"600001", "600002", "600003", "600004", "600005"}
	for i, code := range members {
		closes, mults := constBars(21, 10)
		mults[20] = 1 + float64(i+1)*0.01
		insertReturnBars(t, st, code, closes, mults)
	}
	syncReturnBoard(t, st, "B1", "酿酒", members)
	ret, count, ok, err := st.BoardEqualWeightReturn20D(ctx, "B1")
	if err != nil || !ok || count != 5 {
		t.Fatalf("5 只有效成分应有效：ret=%v count=%v ok=%v err=%v", ret, count, ok, err)
	}
	if math.Abs(ret-0.03) > 1e-9 {
		t.Fatalf("等权收益 = %v, want 0.03", ret)
	}
	// 只有 4 只有数据（第 5 只无日线）→ 无效。
	members4 := []string{"600011", "600012", "600013", "600014", "600015"}
	for i, code := range members4[:4] {
		closes, mults := constBars(21, 10)
		mults[20] = 1 + float64(i+1)*0.01
		insertReturnBars(t, st, code, closes, mults)
	}
	syncReturnBoard(t, st, "B2", "银行", members4)
	_, count, ok, err = st.BoardEqualWeightReturn20D(ctx, "B2")
	if err != nil || ok || count != 4 {
		t.Fatalf("4 只有效成分应无效：count=%v ok=%v err=%v", count, ok, err)
	}
	// 空板块 → 无效。
	syncReturnBoard(t, st, "B3", "空板块", nil)
	_, _, ok, err = st.BoardEqualWeightReturn20D(ctx, "B3")
	if err != nil || ok {
		t.Fatalf("空板块应无效：ok=%v err=%v", ok, err)
	}
}

func TestBoardEqualWeightReturn20DCapsAt500WithData(t *testing.T) {
	st := openReturnsStore(t)
	ctx := context.Background()
	// 600 只成分全部有数据：只取按代码升序的前 500 只。
	// close = 10 + 序号*0.001 + 天序*0.01，mult=1 → 每只收益随序号变化。
	// 夹具在 Go 里生成，DuckDB 与 SQLite 回退两种分析引擎通用（range()/lpad 为 DuckDB 专有）。
	tx, err := st.duck.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 600 {
		args := make([]any, 0, 21*4)
		for j := range 21 {
			args = append(args, fmt.Sprintf("%06d", i+1), 20260101+j, 10+float64(i+1)*0.001+float64(j)*0.01, 1.0)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO stock_bar(code,d,close,mult,source) VALUES `+
			strings.TrimSuffix(strings.Repeat("(?,?,?,?,'test'),", 21), ","), args...); err != nil {
			tx.Rollback()
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	members := make([]string, 600)
	for i := range members {
		members[i] = fmt.Sprintf("%06d", i+1)
	}
	syncReturnBoard(t, st, "B4", "大板块", members)
	ret, count, ok, err := st.BoardEqualWeightReturn20D(ctx, "B4")
	if err != nil || !ok || count != 500 {
		t.Fatalf("应只取前 500 只有数据成分：count=%v ok=%v err=%v", count, ok, err)
	}
	retOf := func(i int) float64 {
		base := 10 + float64(i)*0.001
		return round4((base+0.2)/base - 1)
	}
	sum500, sum600 := 0.0, 0.0
	for i := 1; i <= 600; i++ {
		r := retOf(i)
		sum600 += r
		if i <= 500 {
			sum500 += r
		}
	}
	want := round4(sum500 / 500)
	if math.Abs(ret-want) > 1e-9 {
		t.Fatalf("前 500 等权收益 = %v, want %v", ret, want)
	}
	if math.Abs(ret-round4(sum600/600)) < 1e-6 {
		t.Fatalf("上限未生效：与全量 600 等权相同 %v", ret)
	}
}
