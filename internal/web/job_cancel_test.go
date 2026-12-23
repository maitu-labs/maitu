package web

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

type cancelTestStocks struct{}

func (cancelTestStocks) Name() string { return "local-test" }
func (cancelTestStocks) ListStocks(ctx context.Context) ([]ds.Stock, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}
func (cancelTestStocks) Bars(context.Context, string, string, string) ([]ds.StockBar, error) {
	return nil, ds.ErrNotSupported
}

func TestCancelJobRouteAuthenticatesAndAudits(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "jobs.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	hub, _ := ds.NewHub(ds.Env{}, nil, nil, nil)
	runner := job.NewRunner(st, hub, market.CN, time.Now())
	runner.SetStocks([]ds.StockSource{cancelTestStocks{}}, 1)
	hash, _ := bcrypt.GenerateFromPassword([]byte("correct-horse"), bcrypt.MinCost)
	s := New(Options{PasswordHash: string(hash)}, st, hub, runner)
	t.Cleanup(s.Close)
	h := s.Handler()
	cookies := testAdminCookies(t, h)
	status, err := runner.StartSyncStocks()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = runner.Cancel(status.ID)
		for deadline := time.Now().Add(time.Second); runner.Current().State == "running" && time.Now().Before(deadline); {
			time.Sleep(2 * time.Millisecond)
		}
	})
	const path = "/api/jobs/cancel"
	body := fmt.Sprintf(`{"id":%d}`, status.ID)
	if w := do(h, "POST", path, body, nil, "http://mt.local"); w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized cancel %d %s", w.Code, w.Body)
	}
	if w := do(h, "POST", path, fmt.Sprintf(`{"id":%d}`, status.ID+1), cookies, "http://mt.local"); w.Code != http.StatusConflict {
		t.Fatalf("wrong id %d %s", w.Code, w.Body)
	}
	if w := do(h, "POST", path, body, cookies, "http://mt.local"); w.Code != http.StatusAccepted {
		t.Fatalf("cancel %d %s", w.Code, w.Body)
	}
	if items, err := st.RecentAudits(t.Context(), "job.cancel", 10); err != nil || len(items) != 1 || items[0].Target != fmt.Sprint(status.ID) {
		t.Fatalf("audit %+v err=%v", items, err)
	}
}
