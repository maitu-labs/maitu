package store

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/engine"
	"market-thermometer/internal/sim"
)

func TestTransferWorkspace(t *testing.T) {
	ctx, now := t.Context(), time.Now()
	src, dst := openTemp(t), openTemp(t)
	const filters = `{"kind":"stock","priceMin":"3","priceMax":"20","chgMin":"2","chgMax":"3","turnoverMin":"3","turnoverMax":"5","prefix":"688","market":"star","amtMax":"90","industry":"银行","board":"A","exclude":"B","industryPePctMax":"10","desc":"0","watched":true,"limit":50,"factorWeights":{"value":1,"growth":2,"quality":3,"dividend":4,"momentum":5,"lowVol":6}}`
	if _, err := src.SaveScreenerPreset(ctx, "筛选", filters, now); err != nil {
		t.Fatal(err)
	}
	p := engine.CalibratedParams()
	p.CheapBelow = 22
	var key string
	for _, name := range []string{"独立", "同名"} {
		sid, err := src.CreateThermoStrategy(ctx, name, p, nil, now)
		if err != nil {
			t.Fatal(err)
		}
		key = StrategyKeyThermo + sid
	}
	if err := src.SetStrategyHidden(ctx, key, true, now); err != nil {
		t.Fatal(err)
	}
	if _, err := dst.CreateThermoStrategy(ctx, "同名", engine.DefaultParams(), nil, now); err != nil {
		t.Fatal(err)
	}
	account := SimAccount{Name: "相同", Cash: 10000, Start: "2026-01-01", Params: sim.DefaultParams()}
	for _, s := range []*Store{src, dst} {
		if _, err := s.CreateSimAccount(ctx, account, now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := src.ReplaceSimBindings(ctx, 1, []SimBinding{{StrategyKey: key, AllocPct: 1, Mode: SimFollowAuto}}, now); err != nil {
		t.Fatal(err)
	}
	b, err := src.ExportWorkspace(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	var backup WorkspaceBackup
	if err := json.Unmarshal([]byte(mustJSON(b)), &backup); err != nil {
		t.Fatal(err)
	}
	merge := func(s *Store) WorkspaceReport {
		pv, err := s.RestoreWorkspace(ctx, backup, nil, true, "", now)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.RestoreWorkspace(ctx, backup, nil, false, pv.Confirm, now); err != nil {
			t.Fatal(err)
		}
		return pv
	}
	merge(dst)
	merge(dst)
	restored, err := dst.ExportWorkspace(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	var expected map[string]json.RawMessage
	if err := json.Unmarshal([]byte(filters), &expected); err != nil {
		t.Fatal(err)
	}
	if mustJSON(restored.Presets[0].Filters) != mustJSON(expected) {
		t.Errorf("filters %s", mustJSON(restored.Presets))
	}
	items, err := dst.ThermoStrategies(ctx)
	if err != nil || len(items) != 3 {
		t.Errorf("strategies %d %v", len(items), err)
	}
	hidden, _ := dst.HiddenStrategies(ctx)
	list, err := dst.SimBindings(ctx, 1)
	if err != nil || len(list) != 1 || list[0].StrategyKey != key || !hidden[key] || len(hidden) != 1 || list[0].Mode != SimFollowProposal {
		t.Errorf("bindings %+v hidden %v err %v", list, hidden, err)
	}
	dup := openTemp(t)
	for range 2 {
		if _, err := dup.CreateSimAccount(ctx, account, now); err != nil {
			t.Fatal(err)
		}
	}
	if pv := merge(dup); pv.SkippedBindings != 1 {
		t.Errorf("missing preview warning %+v", pv)
	}
	if _, err := dst.ReplaceSimBindings(ctx, 1, nil, now); err != nil {
		t.Fatal(err)
	}
	updated := p
	updated.CheapBelow++
	if _, err := dst.UpdateThermoStrategy(ctx, strings.TrimPrefix(key, StrategyKeyThermo), nil, &updated, "", now); err != nil {
		t.Fatal(err)
	}
	if pv := merge(dst); pv.SkippedBindings != 1 {
		t.Fatalf("version conflict %+v", pv)
	}
	if got, err := dst.AllSimBindings(ctx); err != nil || len(got) != 0 {
		t.Errorf("version conflict %+v %v", got, err)
	}
	if got, err := dup.AllSimBindings(ctx); err != nil || len(got) != 0 {
		t.Errorf("ambiguous %+v %v", got, err)
	}
}

func TestTransferInterruptedConversion(t *testing.T) {
	main := filepath.Join(t.TempDir(), "mt.db")
	path := DefaultDuckPath(main)
	if err := os.WriteFile(path+sqliteFallbackBackupSuffix, []byte(sqliteFileMagic), 0600); err != nil {
		t.Fatal(err)
	}
	d := diagByRole(t, DiagnoseFiles(main, ""), "market")
	if strings.Contains(d.Detail, "可删除") || strings.Contains(d.Detail, "首次运行") || !strings.Contains(d.Detail, "保留") {
		t.Error(d)
	}
}

func TestTransferDamagedConversion(t *testing.T) {
	main := filepath.Join(t.TempDir(), "mt.db")
	path := DefaultDuckPath(main)
	if err := os.WriteFile(path+sqliteFallbackBackupSuffix, []byte(sqliteFileMagic), 0600); err != nil {
		t.Fatal(err)
	}
	for _, data := range []string{"", "unknown format"} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		d := diagByRole(t, DiagnoseFiles(main, ""), "market")
		if d.Status != DiagFail || !d.Exists || strings.Contains(d.Detail, "可删除") || !strings.Contains(d.Detail, "保留") {
			t.Error(d)
		}
	}
}

func TestTransferHistory(t *testing.T) {
	ctx, now := t.Context(), time.Now()
	first := engine.CalibratedParams()
	first.CheapBelow = 21
	current := first
	current.CheapBelow++
	if first.Version() > current.Version() {
		first, current = current, first
	}
	sid := first.Version()
	key := StrategyKeyThermo + sid
	account := SimAccount{Name: "账户", Cash: 10000, Start: "2026-01-01", Params: sim.DefaultParams()}
	src := openTemp(t)
	if err := src.SaveParams(ctx, "首版", first, false, now); err != nil {
		t.Fatal(err)
	}
	if err := src.syncThermoStrategies(ctx); err != nil {
		t.Fatal(err)
	}
	name := "当前策略"
	if _, err := src.UpdateThermoStrategy(ctx, sid, &name, &current, "", now); err != nil {
		t.Fatal(err)
	}
	if err := src.SetStrategyHidden(ctx, key, true, now); err != nil {
		t.Fatal(err)
	}
	if _, err := src.CreateSimAccount(ctx, account, now); err != nil {
		t.Fatal(err)
	}
	if _, err := src.ReplaceSimBindings(ctx, 1, []SimBinding{{StrategyKey: key, AllocPct: 1, Mode: SimFollowProposal}}, now); err != nil {
		t.Fatal(err)
	}
	backup, err := src.ExportWorkspace(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	// v1.0.0 和 v1.0.1 的参数行没有身份列表，只有当前行有 strategy，sid 只见于跟踪。
	legacy := `{"schemaVersion":1,"params":[{"name":"首版","params":` + mustJSON(first) + `},{"name":"当前策略","strategy":"当前策略","hidden":true,"params":` + mustJSON(current) + `}],"simBindings":[{"accountName":"账户","strategyName":"当前策略","strategyKey":"` + key + `","allocPct":1,"mode":"` + SimFollowProposal + `"}]}`
	for format, raw := range map[string]string{"current": mustJSON(backup), "v1.0.x": legacy} {
		t.Run(format, func(t *testing.T) {
			var b WorkspaceBackup
			if err := json.Unmarshal([]byte(raw), &b); err != nil {
				t.Fatal(err)
			}
			dst := openTemp(t)
			if _, err := dst.CreateSimAccount(ctx, account, now); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				pv, err := dst.RestoreWorkspace(ctx, b, nil, true, "", now)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := dst.RestoreWorkspace(ctx, b, nil, false, pv.Confirm, now); err != nil {
					t.Fatal(err)
				}
				if err := dst.syncThermoStrategies(ctx); err != nil {
					t.Fatal(err)
				}
			}
			list, err := dst.ThermoStrategies(ctx)
			if err != nil || len(list) != 1 || list[0].SID != sid || list[0].Name != name || list[0].Version != current.Version() {
				t.Errorf("wrong identities: %d %v", len(list), err)
			}
			versions, err := dst.StrategyVersions(ctx, key, "")
			if err != nil || len(versions) != 2 || versions[0].SpecVersion != sid || versions[1].SpecVersion != current.Version() {
				t.Errorf("wrong history: %d %v", len(versions), err)
			}
			bindings, err := dst.SimBindings(ctx, 1)
			hidden, _ := dst.HiddenStrategies(ctx)
			if err != nil || len(bindings) != 1 || bindings[0].StrategyKey != key || !hidden[key] {
				t.Errorf("bindings %+v hidden %v %v", bindings, hidden, err)
			}
		})
	}
}

func TestTransferLegacyUnknownHistory(t *testing.T) {
	ctx, now := t.Context(), time.Now()
	dst := openTemp(t)
	first := engine.CalibratedParams()
	first.CheapBelow = 21
	current := first
	current.CheapBelow++
	b := WorkspaceBackup{SchemaVersion: 1, Params: []WorkspaceParams{{Name: "历史参数", Params: first}, {Name: "策略", Strategy: "策略", Params: current}}}
	pv, err := dst.RestoreWorkspace(ctx, b, nil, true, "", now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dst.RestoreWorkspace(ctx, b, nil, false, pv.Confirm, now); err != nil {
		t.Fatal(err)
	}
	if err := dst.syncThermoStrategies(ctx); err != nil {
		t.Fatal(err)
	}
	if list, err := dst.ThermoStrategies(ctx); err != nil || len(list) != 1 || list[0].Version != current.Version() {
		t.Errorf("wrong identities: %d %v", len(list), err)
	}
	if list, err := dst.ListParams(ctx); err != nil || len(list) != 2 {
		t.Errorf("lost parameters: %d %v", len(list), err)
	}
}

func TestTransferStrategyCounts(t *testing.T) {
	ctx, now := t.Context(), time.Now()
	dst := openTemp(t)
	p := engine.CalibratedParams()
	if err := dst.SaveParams(ctx, "已有", p, false, now); err != nil {
		t.Fatal(err)
	}
	b := WorkspaceBackup{SchemaVersion: 1, Params: []WorkspaceParams{{Name: "已有", Params: p, Identities: []WorkspaceThermo{{SID: "111111111111", Name: "新策略"}}}}}
	for i := range 2 {
		pv, err := dst.RestoreWorkspace(ctx, b, nil, true, "", now)
		if err != nil {
			t.Fatal(err)
		}
		if pv.Groups["params"].Skipped != 1 || pv.Groups["thermoStrategies"] != (WorkspaceCount{Added: 1 - i, Skipped: i}) {
			t.Error(pv.Groups)
		}
		if _, err := dst.RestoreWorkspace(ctx, b, nil, false, pv.Confirm, now); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTransferFiniteBars(t *testing.T) {
	s := openTemp(t)
	for _, v := range []float64{math.Inf(1), math.NaN(), 0, -1} {
		if err := s.SaveStockBars(t.Context(), "csv", map[string][]ds.StockBar{"600000": {{Date: "2026-01-01", Close: 1, Mult: v}}}); err == nil {
			t.Errorf("mult %v", v)
		}
	}
}

func TestTransferCacheLock(t *testing.T) {
	s := openTemp(t)
	ctx := t.Context()
	q, err := s.factorResearchQuery(ctx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, save := range []func(){
		func() {
			s.saveFactorResearch(ctx, q, `{"samples":7}`)
		},
		func() { _ = s.saveScreenerSnapshot(ctx, "2026-01-01", nil, "1") },
	} {
		unlock := s.HoldDuckWriteLock()
		done := make(chan struct{})
		go func() { defer close(done); save() }()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("cache waiting on write lock")
		}
		unlock()
		<-done
	}
	if got, ok, err := s.FactorResearchCached(ctx, "", ""); err != nil || !ok || got.Samples != 7 {
		t.Errorf("missing computed result %+v %v", got, err)
	}
	if _, ok, err := s.FactorResearchLastResult(ctx, "", ""); err != nil || !ok {
		t.Errorf("last result %v %v", ok, err)
	}
}

func TestTransferSnapshot(t *testing.T) {
	if !SnapshotSupported {
		t.Skip("DuckDB")
	}
	s := openTemp(t)
	ctx, now := t.Context(), time.Now()
	exec := func(q string) {
		if _, err := s.duck.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO stock_bar(code,d,close,mult,source) VALUES('600000',20260101,1,1,'test')")
	exec("INSERT INTO fund_nav(code,d,nav,acc_nav,source) VALUES('000001',20260101,1,1,'test')")
	sn, err := s.ExportParquetSnapshot(ctx, "try", now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ExportParquetSnapshot(ctx, "try", now); err == nil {
		t.Error("duplicate export overwrote snapshot")
	}
	exec("DELETE FROM stock_bar")
	path := filepath.Join(s.snapshotsDir(), sn.Name, "fund_nav.parquet")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	for _, v := range [][]byte{nil, []byte("bad")} {
		if v != nil {
			if err := os.WriteFile(path, v, 0600); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := s.ImportParquetSnapshot(ctx, sn.Name, now); err == nil {
			t.Error("bad snapshot accepted")
		}
		var n int
		if err := s.duck.QueryRow("SELECT COUNT(*) FROM stock_bar").Scan(&n); err != nil || n != 0 {
			t.Errorf("partial import %d %v", n, err)
		}
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	before, _ := s.AnalyticsVersion(ctx)
	if _, err := s.db.Exec("CREATE TRIGGER fail_list BEFORE INSERT ON stock_list BEGIN SELECT RAISE(ABORT,'stop'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ImportParquetSnapshot(ctx, sn.Name, now); err == nil {
		t.Fatal("ignored metadata failure")
	}
	if _, err := s.db.Exec("DROP TRIGGER fail_list"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		added, err := s.ImportSnapshot(ctx, sn.Name, now)
		if err != nil || added.Imported["stock_bar"] != 0 || added.Skipped["stock_bar"] != 1 || added.Imported["fund_nav"] != 0 {
			t.Errorf("counts %v %v", added, err)
		}
	}
	if stocks, err := s.StockList(ctx); err != nil || len(stocks) != 1 || stocks[0].LastDate != "2026-01-01" {
		t.Errorf("retry %+v %v", stocks, err)
	}
	if after, err := s.AnalyticsVersion(ctx); err != nil || before == after {
		t.Errorf("version %s %v", after, err)
	}
	exec("DROP TABLE fund_nav")
	if _, err := s.ExportParquetSnapshot(ctx, "broken", now); err == nil {
		t.Error("missing table ignored")
	}
}
