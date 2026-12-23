package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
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
	s := New(Options{PasswordHash: string(hash)}, st, nil, nil)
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
}
