package store

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"market-thermometer/internal/store/storetest"
)

func openBoardsStore(t *testing.T) *Store {
	t.Helper()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "boards.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// T1：迁移只新增、幂等（Open 已跑一次，再跑不报错）。
func TestBoardsMigrationIdempotent(t *testing.T) {
	st := openBoardsStore(t)
	if err := st.migrateBoards(); err != nil {
		t.Fatalf("重复迁移：%v", err)
	}
}

// T1：整体替换的事务语义——成功板块替换成员、失败板块保留旧成员、完整类别删除下市板块。
func TestReplaceBoardSyncScopedReplacement(t *testing.T) {
	st := openBoardsStore(t)
	ctx := context.Background()
	r1 := BoardSyncResult{
		Boards: []Board{
			{Code: "880001", Name: "银行", Kind: BoardIndustry},
			{Code: "880002", Name: "证券", Kind: BoardIndustry},
			{Code: "885001", Name: "概念一", Kind: BoardConcept},
		},
		Members:       map[string][]string{"880001": {"600000", "600001"}, "880002": {"600002"}, "885001": {"600000"}},
		SyncedBoards:  []string{"880001", "880002", "885001"},
		CompleteKinds: []string{BoardIndustry, BoardConcept},
		UpdatedAt:     100,
	}
	if err := st.ReplaceBoardSync(ctx, r1); err != nil {
		t.Fatal(err)
	}

	// 第二轮：行业列表完整（880002 下市），880001 成员抓取失败（不在 SyncedBoards）；
	// 概念列表失败（不在 CompleteKinds）→ 概念旧数据不动。
	r2 := BoardSyncResult{
		Boards:        []Board{{Code: "880001", Name: "银行", Kind: BoardIndustry}, {Code: "880003", Name: "保险", Kind: BoardIndustry}},
		Members:       map[string][]string{"880003": {"600000"}},
		SyncedBoards:  []string{"880003"},
		CompleteKinds: []string{BoardIndustry},
		UpdatedAt:     200,
	}
	if err := st.ReplaceBoardSync(ctx, r2); err != nil {
		t.Fatal(err)
	}
	// 失败板块 880001 旧成员完整保留。
	members, err := st.BoardMembers(ctx, "880001")
	if err != nil || !slices.Equal(members, []string{"600000", "600001"}) {
		t.Fatalf("失败板块旧成员应保留：%v err=%v", members, err)
	}
	// 下市板块 880002 连同成员删除。
	if members, err := st.BoardMembers(ctx, "880002"); err != nil || len(members) != 0 {
		t.Fatalf("下市板块成员应删除：%v err=%v", members, err)
	}
	boards, err := st.Boards(ctx, BoardIndustry)
	if err != nil {
		t.Fatal(err)
	}
	var codes []string
	for _, b := range boards {
		codes = append(codes, b.Code)
	}
	if !slices.Equal(codes, []string{"880001", "880003"}) {
		t.Fatalf("行业板块列表=%v，want [880001 880003]", codes)
	}
	// 概念列表失败：885001 与成员原样保留。
	if members, err := st.BoardMembers(ctx, "885001"); err != nil || !slices.Equal(members, []string{"600000"}) {
		t.Fatalf("概念列表失败应保留旧数据：%v err=%v", members, err)
	}

	// 第三轮：880001 同步成功且成员变化 → 本轮未出现的旧成员删除。
	r3 := BoardSyncResult{
		Boards:        []Board{{Code: "880001", Name: "银行", Kind: BoardIndustry}},
		Members:       map[string][]string{"880001": {"600001", "600009"}},
		SyncedBoards:  []string{"880001"},
		CompleteKinds: nil,
		UpdatedAt:     300,
	}
	if err := st.ReplaceBoardSync(ctx, r3); err != nil {
		t.Fatal(err)
	}
	if members, err := st.BoardMembers(ctx, "880001"); err != nil || !slices.Equal(members, []string{"600001", "600009"}) {
		t.Fatalf("成功板块成员应整体替换：%v err=%v", members, err)
	}
}

// T1：中途失败整体回滚，旧数据完整保留（用 SQLite 触发器在写入中途注入失败）。
func TestReplaceBoardSyncRollbackKeepsOldData(t *testing.T) {
	st := openBoardsStore(t)
	ctx := context.Background()
	r1 := BoardSyncResult{
		Boards:        []Board{{Code: "880001", Name: "银行", Kind: BoardIndustry}},
		Members:       map[string][]string{"880001": {"600000", "600001"}},
		SyncedBoards:  []string{"880001"},
		CompleteKinds: []string{BoardIndustry},
		UpdatedAt:     100,
	}
	if err := st.ReplaceBoardSync(ctx, r1); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`CREATE TRIGGER boards_fail BEFORE INSERT ON board_member WHEN NEW.stock_code='999999' BEGIN SELECT RAISE(ABORT,'注入失败'); END`); err != nil {
		t.Fatal(err)
	}
	r2 := BoardSyncResult{
		Boards:        []Board{{Code: "880001", Name: "银行改名", Kind: BoardIndustry}},
		Members:       map[string][]string{"880001": {"600002", "999999"}},
		SyncedBoards:  []string{"880001"},
		CompleteKinds: []string{BoardIndustry},
		UpdatedAt:     200,
	}
	if err := st.ReplaceBoardSync(ctx, r2); err == nil {
		t.Fatal("中途失败应返回错误")
	}
	members, err := st.BoardMembers(ctx, "880001")
	if err != nil || !slices.Equal(members, []string{"600000", "600001"}) {
		t.Fatalf("回滚后旧成员应完整保留：%v err=%v", members, err)
	}
	boards, err := st.Boards(ctx, "")
	if err != nil || len(boards) != 1 || boards[0].Name != "银行" || boards[0].UpdatedAt != 100 {
		t.Fatalf("回滚后旧板块应完整保留：%+v err=%v", boards, err)
	}
}

// T1：主行业 = 所属行业中成分最少（层级最细）的板块，并列取代码最小；概念返回多个。
func TestStockPrimaryIndustryAndConcepts(t *testing.T) {
	st := openBoardsStore(t)
	ctx := context.Background()
	res := BoardSyncResult{
		Boards: []Board{
			{Code: "880001", Name: "金融", Kind: BoardIndustry},
			{Code: "880002", Name: "银行", Kind: BoardIndustry},
			{Code: "880003", Name: "股份制银行", Kind: BoardIndustry},
			{Code: "885001", Name: "概念一", Kind: BoardConcept},
			{Code: "885002", Name: "概念二", Kind: BoardConcept},
		},
		Members: map[string][]string{
			"880001": {"600000", "600001", "600002"},
			"880002": {"600000", "600001"},
			"880003": {"600000"},
			"885001": {"600000"},
			"885002": {"600000", "600001"},
		},
		SyncedBoards:  []string{"880001", "880002", "880003", "885001", "885002"},
		CompleteKinds: []string{BoardIndustry, BoardConcept},
		UpdatedAt:     100,
	}
	if err := st.ReplaceBoardSync(ctx, res); err != nil {
		t.Fatal(err)
	}
	b, ok, err := st.StockPrimaryIndustry(ctx, "600000")
	if err != nil || !ok || b.Code != "880003" || b.Name != "股份制银行" {
		t.Fatalf("主行业=%+v ok=%v err=%v，want 880003（成分最少）", b, ok, err)
	}
	// 600001 属于 880001(3 只) 与 880002(2 只) → 880002。
	if b, ok, err := st.StockPrimaryIndustry(ctx, "600001"); err != nil || !ok || b.Code != "880002" {
		t.Fatalf("主行业=%+v ok=%v err=%v，want 880002", b, ok, err)
	}
	// 无映射个股。
	if _, ok, err := st.StockPrimaryIndustry(ctx, "999999"); err != nil || ok {
		t.Fatalf("无映射应返回 false：ok=%v err=%v", ok, err)
	}
	concepts, err := st.StockConcepts(ctx, "600000")
	if err != nil || len(concepts) != 2 || concepts[0].Code != "885001" || concepts[1].Code != "885002" {
		t.Fatalf("概念=%+v err=%v，want 885001/885002", concepts, err)
	}
	// 批量与单只一致；并列成分数取代码最小（构造 880004 与 880003 同为 1 只）。
	res2 := BoardSyncResult{
		Boards:        []Board{{Code: "880004", Name: "细分银行", Kind: BoardIndustry}},
		Members:       map[string][]string{"880004": {"600000"}},
		SyncedBoards:  []string{"880004"},
		CompleteKinds: nil,
		UpdatedAt:     200,
	}
	if err := st.ReplaceBoardSync(ctx, res2); err != nil {
		t.Fatal(err)
	}
	if b, ok, _ := st.StockPrimaryIndustry(ctx, "600000"); !ok || b.Code != "880003" {
		t.Fatalf("并列成分数应取代码最小：%+v", b)
	}
	batch, err := st.StockPrimaryIndustries(ctx, []string{"600000", "600001", "999999"})
	if err != nil {
		t.Fatal(err)
	}
	if len(batch) != 2 || batch["600000"].Code != "880003" || batch["600001"].Code != "880002" {
		t.Fatalf("批量主行业=%+v，want 600000→880003、600001→880002", batch)
	}
	if empty, err := st.StockPrimaryIndustries(ctx, nil); err != nil || len(empty) != 0 {
		t.Fatalf("空代码列表应返回空 map：%v err=%v", empty, err)
	}
}

// 两轮同步时间戳相同（同一毫秒）或时钟回拨时，第二轮仍须替换成员、清理下市板块。
func TestReplaceBoardSyncNonIncreasingStamp(t *testing.T) {
	for _, second := range []int64{100, 50} {
		st := openBoardsStore(t)
		ctx := context.Background()
		round := func(stamp int64, boards []Board, members map[string][]string) {
			t.Helper()
			synced := make([]string, 0, len(boards))
			for _, b := range boards {
				synced = append(synced, b.Code)
			}
			if err := st.ReplaceBoardSync(ctx, BoardSyncResult{Boards: boards, Members: members, SyncedBoards: synced,
				CompleteKinds: []string{BoardIndustry}, UpdatedAt: stamp}); err != nil {
				t.Fatal(err)
			}
		}
		round(100, []Board{{Code: "880001", Name: "银行", Kind: BoardIndustry}, {Code: "880002", Name: "证券", Kind: BoardIndustry}},
			map[string][]string{"880001": {"600000"}, "880002": {"600030"}})
		round(second, []Board{{Code: "880001", Name: "银行", Kind: BoardIndustry}}, map[string][]string{"880001": {"600009"}})
		if got, err := st.BoardMembers(ctx, "880001"); err != nil || !slices.Equal(got, []string{"600009"}) {
			t.Fatalf("second stamp %d: members %v err=%v", second, got, err)
		}
		boards, err := st.Boards(ctx, BoardIndustry)
		if err != nil || len(boards) != 1 || boards[0].Code != "880001" || boards[0].UpdatedAt <= 100 {
			t.Fatalf("second stamp %d: boards %+v err=%v", second, boards, err)
		}
	}
}
