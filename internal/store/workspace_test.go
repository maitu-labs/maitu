package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/backtest"
	"market-thermometer/internal/engine"
)

func TestWorkspaceExportAndMergePreserveAssetsWithoutSecrets(t *testing.T) {
	ctx := t.Context()
	src, dest := openTemp(t), openTemp(t)
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	t.Setenv("MT_RESEARCH_AI_API_KEY", "fixture-model-key")
	for key, value := range map[string]string{"admin_password_hash": "fixture-password", "proxy_password": "fixture-proxy-password", "plugin_command": "fixture-executable"} {
		if err := src.SetSetting(ctx, key, value); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := src.SaveNotifyChannel(ctx, NotifyChannel{Kind: "dingtalk", Name: "fixture", Config: map[string]string{"webhook": "fixture-webhook", "secret": "fixture-secret"}}); err != nil {
		t.Fatal(err)
	}
	custom := backtest.CustomSpec{Plugin: "safe_demo", PluginSettings: map[string]float64{"window": 20, "api_key": 9123, "AccessToken": 100, "Command": 1}}
	if _, err := src.SaveCustomStrategy(ctx, CustomStrategyItem{Name: "技术策略", Spec: custom}, now); err != nil {
		t.Fatal(err)
	}
	rotation := backtest.RotationSpec{Universe: []string{"510300", "159915"}, Lookback: 20, Factor: "roc", Frequency: "weekly", Top: 1, Weighting: "equal", Filter: "none"}
	if _, err := src.SaveCustomStrategy(ctx, CustomStrategyItem{Name: "轮动策略", Spec: backtest.CustomSpec{Rotation: &rotation}}, now); err != nil {
		t.Fatal(err)
	}
	params := engine.DefaultParams()
	if err := src.SaveParams(ctx, "源端参数", params, true, now); err != nil {
		t.Fatal(err)
	}
	localParams := params
	localParams.EMASpan++
	if err := dest.SaveParams(ctx, "目标端正在使用的参数", localParams, true, now); err != nil {
		t.Fatal(err)
	}
	if _, err := dest.SavePortfolio(ctx, Portfolio{Name: "目标端原有组合", Items: []PortfolioItem{{Kind: SecStock, Code: "600000", Weight: 1}}}, now); err != nil {
		t.Fatal(err)
	}
	sourceID, err := src.SavePortfolio(ctx, Portfolio{Name: "主题配置", Items: []PortfolioItem{{Kind: SecFund, Code: "510300", Weight: .5}, {Kind: SecOFund, Code: "110022", Weight: .5}}}, now)
	if err != nil {
		t.Fatal(err)
	}
	noteTime := now.AddDate(0, -2, 0)
	if _, err := src.SaveNote(ctx, ResearchNote{Target: fmt.Sprintf("portfolio:%d", sourceID), Title: "组合说明", Content: "保留这段笔记"}, noteTime); err != nil {
		t.Fatal(err)
	}
	if err := src.WatchStock(ctx, SecOFund, "110022", now); err != nil {
		t.Fatal(err)
	}
	if _, err := src.SaveScreenerPreset(ctx, "价值预设", `{"kind":"stock","peMax":"15","watched":true,"unknown":{"webhook":"fixture-preset-secret"}}`, now); err != nil {
		t.Fatal(err)
	}
	if _, err := src.SavePriceAlert(ctx, PriceAlert{Kind: "fund", Code: "510300", Name: "沪深300", Metric: "price", Op: "lte", Threshold: 3, CooldownMin: 60, Enabled: true}, now); err != nil {
		t.Fatal(err)
	}
	backup, err := src.ExportWorkspace(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(backup)
	if err != nil {
		t.Fatal(err)
	}
	lower := strings.ToLower(string(raw))
	for _, forbidden := range []string{"password", "secret", "webhook", "command", "token", "api_key", "fixture-model-key", "fixture-executable"} {
		if strings.Contains(lower, forbidden) {
			t.Fatalf("backup includes secret or sensitive key %q", forbidden)
		}
	}
	if backup.Strategies[0].Spec.PluginSettings["window"] != 20 || backup.Presets[0].Filters["peMax"] == nil {
		t.Fatal("legitimate research settings lost")
	}
	notesOnly, err := dest.RestoreWorkspace(ctx, backup, []string{"notes"}, true, "", now)
	if err != nil || notesOnly.Groups["notes"].Unlinked != 1 {
		t.Fatalf("portable missing reference not reported: %v %v", notesOnly, err)
	}
	preview, err := dest.RestoreWorkspace(ctx, backup, nil, true, "", now)
	if err != nil {
		t.Fatal(err)
	}
	for _, group := range WorkspaceGroups {
		if preview.Groups[group].Added != 1 || preview.Groups[group].Skipped != 0 {
			t.Fatalf("preview %s: %+v", group, preview.Groups[group])
		}
	}
	if p, _ := dest.Portfolios(ctx); len(p) != 1 {
		t.Fatalf("preview wrote portfolios: %+v", p)
	}
	if _, err := dest.RestoreWorkspace(ctx, backup, nil, false, "", now); !errors.Is(err, ErrWorkspaceConfirmation) {
		t.Fatalf("merge without confirmation: %v", err)
	}
	if _, err := dest.RestoreWorkspace(ctx, backup, []string{"alerts"}, false, preview.Confirm, now); !errors.Is(err, ErrWorkspaceConfirmation) {
		t.Fatalf("other selection accepted: %v", err)
	}
	merged, err := dest.RestoreWorkspace(ctx, backup, nil, false, preview.Confirm, now)
	if err != nil || merged.Groups["notes"].Added != 1 {
		t.Fatalf("restore: %v %v", merged, err)
	}
	repeated, err := dest.RestoreWorkspace(ctx, backup, nil, false, preview.Confirm, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, group := range WorkspaceGroups {
		if repeated.Groups[group].Added != 0 || repeated.Groups[group].Skipped != 1 {
			t.Fatalf("duplicate %s: %+v", group, repeated.Groups[group])
		}
	}
	if p, _ := dest.ActiveParams(ctx, now); p.Version() != localParams.Version() {
		t.Fatal("restore changed active parameters")
	}
	portfolios, err := dest.Portfolios(ctx)
	if err != nil || len(portfolios) != 2 || portfolios[0].Name != "目标端原有组合" || portfolios[1].ID == sourceID {
		t.Fatalf("destination portfolios: %+v %v", portfolios, err)
	}
	notes, err := dest.Notes(ctx, fmt.Sprintf("portfolio:%d", portfolios[1].ID), 20)
	if err != nil || len(notes) != 1 || notes[0].Content != "保留这段笔记" || notes[0].CreatedAt != ts(noteTime) {
		t.Fatalf("note link lost or points to old ID: %v %v", notes, err)
	}
	if watch, err := dest.WatchedFunds(ctx); err != nil || len(watch) != 1 || watch[0].Code != "110022" {
		t.Fatalf("ofund watchlist not restored: %+v %v", watch, err)
	}
}

func TestWorkspaceInvalidAssetRollsBackOtherGroups(t *testing.T) {
	st := openTemp(t)
	ctx, now := t.Context(), time.Now()
	backup := WorkspaceBackup{SchemaVersion: WorkspaceVersion, Watchlist: []WorkspaceWatch{{Kind: "stock", Code: "600000"}}, Notes: []WorkspaceNote{{Title: "ok"}}}
	confirm, err := st.RestoreWorkspace(ctx, backup, nil, true, "", now)
	if err != nil {
		t.Fatal(err)
	}
	backup.Notes[0].Title = ""
	// Directly previewing invalid input exercises rollback after the earlier watchlist insert.
	if _, err := st.RestoreWorkspace(ctx, backup, nil, true, "", now); err == nil {
		t.Fatal("invalid note accepted")
	}
	if _, err := st.RestoreWorkspace(ctx, backup, nil, false, confirm.Confirm, now); !errors.Is(err, ErrWorkspaceConfirmation) {
		t.Fatalf("edited archive accepted: %v", err)
	}
	if rows, err := st.StockWatched(ctx); err != nil || len(rows) != 0 {
		t.Fatalf("invalid or previewed archive committed data: %v %v", rows, err)
	}
}

func TestLegacyCustomStrategyRoundTrip(t *testing.T) {
	for _, target := range []backtest.CustomTarget{{Kind: "fund", Code: "510300"}, {Kind: "stock", Code: "920001"}} {
		t.Run(target.Code, func(t *testing.T) {
			st, ctx, now := openTemp(t), t.Context(), time.Now()
			// 旧版只会把股票的默认资金写进参数。
			spec := backtest.CustomSpec{Target: target, BuyLogic: "and", SellLogic: "or", PositionPct: 1, From: "2018-01-01",
				BuyRules: []backtest.CustomRule{{Type: "roc", Param1: 1, Op: "gt"}}, StopLossPct: 10}
			if target.Kind == "stock" {
				spec.InitialCash = 1e6
			}
			item := CustomStrategyItem{Name: "旧规则", Spec: spec}
			id, err := st.SaveCustomStrategy(ctx, item, now)
			if err != nil {
				t.Fatal(err)
			}
			key := fmt.Sprintf("cs:%d", id)
			account, err := st.CreateSimAccount(ctx, SimAccount{Name: "跟踪", Cash: 1e5, Start: "2026-11-01"}, now)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = st.ReplaceSimBindings(ctx, account, []SimBinding{{StrategyKey: key, Mode: SimFollowProposal, AllocPct: .3}}, now); err != nil {
				t.Fatal(err)
			}
			backup, err := st.ExportWorkspace(ctx, now)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(backup)
			if err != nil {
				t.Fatal(err)
			}
			restore := func(preview bool, confirm string) (WorkspaceReport, error) {
				var copy WorkspaceBackup
				if err := json.Unmarshal(raw, &copy); err != nil {
					t.Fatal(err)
				}
				return st.RestoreWorkspace(ctx, copy, nil, preview, confirm, now)
			}
			preview, err := restore(true, "")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = restore(false, preview.Confirm); err != nil {
				t.Fatal(err)
			}
			if items, err := st.ListCustomStrategies(ctx); err != nil || len(items) != 1 {
				t.Errorf("恢复后策略数=%d err=%v", len(items), err)
			}
			if bs, err := st.SimBindings(ctx, account); err != nil || len(bs) != 1 || bs[0].StrategyKey != key || bs[0].AllocPct != .3 {
				t.Errorf("恢复后绑定=%+v err=%v", bs, err)
			}
			item.ID = id
			if err := backtest.ValidateCustomSpec(&item.Spec); err != nil {
				t.Fatal(err)
			}
			if _, err := st.SaveCustomStrategy(ctx, item, now); err != nil {
				t.Fatal(err)
			}
			if vs, err := st.StrategyVersions(ctx, key, ""); err != nil || len(vs) != 1 || vs[0].SpecVersion != CustomSpecVersion(spec) {
				t.Errorf("原参数重存后版本数=%d err=%v", len(vs), err)
			}
		})
	}
}
