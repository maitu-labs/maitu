package store

import (
	"context"
	"maps"
	"testing"
	"time"
)

func TestIndexMembersReplaceAndFailure(t *testing.T) {
	st := openBoardsStore(t)
	ctx := context.Background()
	set, meta, err := st.IndexMembers(ctx, "000300")
	if err != nil || len(set) != 0 || meta.UpdatedAt != 0 {
		t.Fatalf("空名单：%v %+v %v", set, meta, err)
	}
	if err := st.ReplaceIndexMembers(ctx, "000300", "csindex", []string{"600519", "000001", "600519"}, 1000); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordIndexMemberFailure(ctx, "000300", "中证官网：超时", 2000); err != nil {
		t.Fatal(err)
	}
	set, meta, err = st.IndexMembers(ctx, "000300")
	if err != nil {
		t.Fatal(err)
	}
	if len(set) != 2 || !set["600519"] || meta.Source != "csindex" || meta.Count != 3 || meta.UpdatedAt != 1000 || meta.LastTry != 2000 || meta.LastError != "中证官网：超时" {
		t.Fatalf("失败后应保留旧名单并记原因：%v %+v", set, meta)
	}
	if err := st.ReplaceIndexMembers(ctx, "000300", "eastmoney", []string{"601398"}, 3000); err != nil {
		t.Fatal(err)
	}
	set, meta, _ = st.IndexMembers(ctx, "000300")
	if len(set) != 1 || !set["601398"] || meta.LastError != "" || meta.Source != "eastmoney" {
		t.Fatalf("整体替换：%v %+v", set, meta)
	}
	if err := st.ReplaceIndexMembers(ctx, "000300", "csindex", nil, 4000); err == nil {
		t.Fatal("空名单不应入库")
	}
}

func TestMineStockCodesByAccount(t *testing.T) {
	st := openBoardsStore(t)
	ctx := t.Context()
	if err := st.WatchStock(ctx, SecStock, "000001", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SavePortfolio(ctx, Portfolio{Items: []PortfolioItem{{Kind: SecStock, Code: "000002"}, {Kind: SecFund, Code: "510300"}}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := st.CreateSimAccount(ctx, SimAccount{}, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	_, err := st.db.Exec(`INSERT INTO sim_order(account_id,code,kind,side,qty,status,placed_date,source,created_at,updated_at) VALUES
		(1,'000003','stock','buy',100,'filled','','','',''),
		(2,'000003','stock','sell',100,'filled','','','',''),
		(1,'000004','stock','buy',100,'filled','','','',''),
		(1,'000004','stock','sell',100,'filled','','','',''),
		(2,'000005','stock','buy',100,'pending','','','',''),
		(2,'510300','fund','buy',100,'filled','','','','')`)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"000001": true, "000002": true, "000003": true}
	if got := st.MineStockCodes(ctx); !maps.Equal(got, want) {
		t.Fatalf("mine = %v, want %v", got, want)
	}
}

func TestCloudReadCountIndependentOfAccounts(t *testing.T) {
	st := openBoardsStore(t)
	ctx := t.Context()
	// 禁用空闲连接，每条独立查询归还连接时都会增加一次 MaxIdleClosed。
	st.readDB.SetMaxIdleConns(0)
	for range 4 {
		if _, err := st.CreateSimAccount(ctx, SimAccount{}, time.Now()); err != nil {
			t.Fatal(err)
		}
		if _, err := st.SavePortfolio(ctx, Portfolio{}, time.Now()); err != nil {
			t.Fatal(err)
		}
		before := st.readDB.Stats().MaxIdleClosed
		st.MineStockCodes(ctx)
		if n := st.readDB.Stats().MaxIdleClosed - before; n != 3 {
			t.Fatalf("personal scope: %d reads, want 3", n)
		}
	}
}
