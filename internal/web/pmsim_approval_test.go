package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/pmsim"
	"market-thermometer/internal/pmtrade"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"

	"golang.org/x/crypto/bcrypt"
)

func TestPMProposalApprovalAndSettlementAPI(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "approval.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	hash, err := bcrypt.GenerateFromPassword([]byte("approval-test"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	src := &struct{ ds.PredictionSource }{}
	pm := job.NewPMSyncer(st, src, nil, 0, 0)
	s := New(Options{PasswordHash: string(hash), PM: pm}, st, nil, nil)
	defer s.Close()
	s.pmSim = pmtrade.NewSim(st, nil)
	s.pmSim.BookOf = func(_ context.Context, token string) (ds.Book, error) {
		return ds.Book{Token: token, Asks: []ds.BookLevel{{Price: .5, Size: 100}}}, nil
	}
	h := s.Handler()
	const origin = "http://mt.local"
	login := do(h, http.MethodPost, "/api/auth/login", `{"password":"approval-test"}`, nil, origin)
	if login.Code != http.StatusOK {
		t.Fatalf("login %d: %s", login.Code, login.Body)
	}
	cookies := login.Result().Cookies()
	created := do(h, http.MethodPost, "/api/pm/sim/accounts", `{"name":"paper","cash":100}`, cookies, origin)
	var account struct{ ID int64 }
	if err := json.Unmarshal(created.Body.Bytes(), &account); err != nil || created.Code != http.StatusOK || account.ID == 0 {
		t.Fatalf("create account %d: %s (%v)", created.Code, created.Body, err)
	}
	now := time.Now().Truncate(time.Second)
	market := ds.PMMarket{ConditionID: "cond", Tokens: []string{"up", "down"}, Outcomes: []string{"Up", "Down"}, End: now.Add(5 * time.Minute), Winner: -1}
	event := ds.PMEvent{ID: "event", Slug: "btc-updown-15m-sim", End: market.End, Markets: []ds.PMMarket{market}}
	if err := st.SavePMEvents(ctx, []ds.PMEvent{event}, now); err != nil {
		t.Fatal(err)
	}
	proposal, err := st.AddPMProposal(ctx, store.PMProposal{Slug: event.Slug, Cond: market.ConditionID, Strategy: "test-shadow",
		AccountID: account.ID, P: .7, SuggestedUSD: 5, CreatedAt: now.UnixMilli(), ExpiresAt: now.Add(time.Minute).UnixMilli()}, now)
	if err != nil || proposal == 0 {
		t.Fatalf("create proposal %d: %v", proposal, err)
	}
	approve := fmt.Sprintf("/api/pm/proposals/%d/approve", proposal)
	if w := do(h, http.MethodPost, approve, `{}`, nil, origin); w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated approval %d: %s", w.Code, w.Body)
	}
	w := do(h, http.MethodPost, approve, `{}`, cookies, origin)
	var approval struct{ Order pmsim.Order }
	if err := json.Unmarshal(w.Body.Bytes(), &approval); err != nil || w.Code != http.StatusOK || approval.Order.ID == 0 || approval.Order.Status != pmsim.StatusFilled || approval.Order.Fill.Shares != 10 {
		t.Fatalf("approval %d: %s (%v)", w.Code, w.Body, err)
	}
	if w := do(h, http.MethodPost, approve, `{}`, cookies, origin); w.Code != http.StatusConflict {
		t.Fatalf("duplicate approval %d: %s", w.Code, w.Body)
	}
	// 已有持仓时关闭数据源，仍可查看本地账本，写入继续受限。
	pm.Reconfigure(nil, nil, 0, 0)
	w = do(h, http.MethodGet, "/api/pm/sim", "", cookies, origin)
	var state struct {
		Accounts []pmtrade.AccountView
		ReadOnly bool
	}
	if err := json.Unmarshal(w.Body.Bytes(), &state); err != nil || w.Code != http.StatusOK || !state.ReadOnly || len(state.Accounts) != 1 || state.Accounts[0].Equity != nil || state.Accounts[0].State.Cash != 95 {
		t.Errorf("offline list %d: %s (%v)", w.Code, w.Body, err)
	}
	w = do(h, http.MethodGet, fmt.Sprintf("/api/pm/sim/accounts/%d", account.ID), "", cookies, origin)
	var offline struct {
		pmtrade.AccountView
		ReadOnly bool
	}
	if err := json.Unmarshal(w.Body.Bytes(), &offline); err != nil || w.Code != http.StatusOK || !offline.ReadOnly || len(offline.Orders) != 1 || offline.Equity != nil || offline.Unrealized != nil || offline.State.Cash != 95 {
		t.Errorf("offline account %d: %s (%v)", w.Code, w.Body, err)
	}
	if w := do(h, http.MethodPost, "/api/pm/sim/accounts", `{"name":"blocked","cash":100}`, cookies, origin); w.Code != http.StatusBadRequest {
		t.Errorf("offline write %d", w.Code)
	}
	path := fmt.Sprintf("/api/pm/sim/accounts/%d", account.ID)
	params := `{"maxOrderUsd":12,"maxDailyUsd":500,"maxMarketUsd":100,"maxAssetUsd":150}`
	for _, syncer := range []*job.PMSyncer{pm, nil} {
		s.opt.PM = syncer
		for _, req := range []struct{ method, path, body string }{{http.MethodPut, path + "/params", params}, {http.MethodDelete, path, ""}} {
			w = do(h, req.method, req.path, req.body, cookies, origin)
			if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "只读") {
				t.Errorf("offline %s %d: %s", req.method, w.Code, w.Body)
			}
		}
	}
	s.opt.PM = pm
	pm.Reconfigure(src, nil, 0, 0)
	w = do(h, http.MethodGet, path, "", cookies, origin)
	var restored struct {
		pmtrade.AccountView
		ReadOnly *bool
	}
	if err := json.Unmarshal(w.Body.Bytes(), &restored); err != nil || w.Code != http.StatusOK || restored.ReadOnly == nil || *restored.ReadOnly || len(restored.Orders) != 1 || restored.Account.Params != pmsim.DefaultParams() {
		t.Fatalf("restored account %d: %s (%v)", w.Code, w.Body, err)
	}
	if w = do(h, http.MethodPut, path+"/params", params, cookies, origin); w.Code != http.StatusOK {
		t.Fatalf("online update %d: %s", w.Code, w.Body)
	}
	// 两页交错操作：甲只存限额，不能解除乙刚开启的熔断；乙只解除熔断也不能回写旧限额。
	for _, tc := range []struct {
		body               string
		status             int
		halted             bool
		maxOrder, maxAsset float64
	}{
		{`{"halted":true}`, 200, true, 12, 150},
		{`{"maxOrderUsd":25,"maxAssetUsd":0}`, 200, true, 25, 0},
		{`{"maxDailyUsd":10,"halted":false}`, 400, true, 25, 0},
		{`{"halted":false}`, 200, false, 25, 0},
	} {
		w = do(h, http.MethodPut, path+"/params", tc.body, cookies, origin)
		a, err := st.PMSimAccountByID(ctx, account.ID)
		want := pmsim.Params{MaxOrderUSD: tc.maxOrder, MaxMarketUSD: 100, MaxDailyUSD: 500, MaxAssetUSD: tc.maxAsset, Halted: tc.halted}
		if err != nil || w.Code != tc.status || a.Params != want {
			t.Fatalf("params %s: HTTP %d, got %+v, want %+v (%v)", tc.body, w.Code, a.Params, want, err)
		}
	}
	event.Closed = true
	event.Markets[0].Winner, event.Markets[0].Closed = 0, true
	if err := st.SavePMEvents(ctx, []ds.PMEvent{event}, now.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	w = do(h, http.MethodGet, fmt.Sprintf("/api/pm/sim/accounts/%d", account.ID), "", cookies, origin)
	var settled pmtrade.AccountView
	if err := json.Unmarshal(w.Body.Bytes(), &settled); err != nil || w.Code != http.StatusOK || settled.State.Cash != 105 || len(settled.Orders) != 1 || len(settled.State.Positions) != 1 || !settled.State.Positions[0].Settled {
		t.Fatalf("settled account %d: %s (%v)", w.Code, w.Body, err)
	}
	if w = do(h, http.MethodDelete, path, "", cookies, origin); w.Code != http.StatusOK {
		t.Fatalf("online delete %d: %s", w.Code, w.Body)
	}
}
