package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/datasource/cninfo"
	"market-thermometer/internal/datasource/research"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

type webFakeResearch struct{ calls atomic.Int32 }

func (f *webFakeResearch) Reports(context.Context, string, int) (research.ReportsResult, error) {
	f.calls.Add(1)
	return research.ReportsResult{Source: "eastmoney", Items: []research.Report{{Date: "2026-12-01", Title: "研报<b>x</b>", Org: "某证券", URL: "https://pdf.dfcfw.com/pdf/H3_A_1.pdf"}}}, nil
}
func (f *webFakeResearch) QA(context.Context, string, int) (research.QAResult, error) {
	f.calls.Add(1)
	return research.QAResult{}, errors.New("http 403")
}
func (f *webFakeResearch) StockLHB(context.Context, string, int) ([]research.LHBRecord, error) {
	f.calls.Add(1)
	return nil, nil
}
func (f *webFakeResearch) MarketLHBOn(_ context.Context, d string) (research.MarketLHB, error) {
	f.calls.Add(1)
	return research.MarketLHB{Date: d, Source: "eastmoney", Total: 1, Items: []research.LHBRecord{{Date: d, Code: "000001"}}}, nil
}
func (f *webFakeResearch) SocialFinancing(context.Context) (research.SocialFinancing, error) {
	return research.SocialFinancing{Year: 2026}, nil
}
func (f *webFakeResearch) PMI(context.Context) (research.PMI, error) {
	return research.PMI{}, errors.New("PMI 正文措辞可能已变更")
}
func (f *webFakeResearch) LPR(context.Context, int) ([]research.LPRPoint, error) { return nil, nil }
func (f *webFakeResearch) TreasuryCurve(context.Context) (research.YieldCurve, error) {
	return research.YieldCurve{Date: "2026-12-04"}, nil
}
func (f *webFakeResearch) Announcements(context.Context, string, int) ([]cninfo.Announcement, error) {
	f.calls.Add(1)
	return nil, nil
}

func newResearchServer(t *testing.T, src job.ResearchSources) http.Handler {
	t.Helper()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "t.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	hub, err := ds.NewHub(ds.Env{}, []string{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	hash, _ := bcrypt.GenerateFromPassword([]byte("correct-horse"), bcrypt.MinCost)
	opt := Options{PasswordHash: string(hash)}
	if src != nil {
		opt.Research = job.NewResearchData(st, src)
	}
	return New(opt, st, hub, job.NewRunner(st, hub, market.CN, time.Now())).Handler()
}

func TestResearchExtEndpointsP10(t *testing.T) {
	src := &webFakeResearch{}
	h := newResearchServer(t, src)
	cookies := testAdminCookies(t, h)
	if w := do(h, http.MethodGet, "/api/securities/stock/600519/research-ext", "", nil, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("未登录应 401: %d", w.Code)
	}
	for _, bad := range []string{"/api/securities/fund/510300/research-ext", "/api/securities/stock/60051X/research-ext", "/api/securities/stock/600519/research-ext?parts=cyq,evil"} {
		if w := do(h, http.MethodGet, bad, "", cookies, ""); w.Code != http.StatusBadRequest {
			t.Fatalf("%s: %d", bad, w.Code)
		}
	}
	// 默认只算本地 CYQ，不触发任何联网信源
	w := do(h, http.MethodGet, "/api/securities/stock/600519/research-ext", "", cookies, "")
	var body struct {
		Parts map[string]job.PartResult `json:"parts"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); w.Code != 200 || err != nil || len(body.Parts) != 1 || body.Parts["cyq"].Available || src.calls.Load() != 0 {
		t.Fatalf("default: %d %s calls=%d", w.Code, w.Body, src.calls.Load())
	}
	w = do(h, http.MethodGet, "/api/securities/stock/600519/research-ext?parts=reports,qa,lhb,announcements", "", cookies, "")
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || !body.Parts["reports"].Available || body.Parts["qa"].Available || body.Parts["qa"].Error == "" || !body.Parts["lhb"].Available {
		t.Fatalf("parts: %s", w.Body)
	}
	m := do(h, http.MethodGet, "/api/macro/cn", "", cookies, "")
	var macro map[string]job.PartResult
	if err := json.Unmarshal(m.Body.Bytes(), &macro); err != nil || !macro["socialFinancing"].Available || macro["pmi"].Available || len(macro) != 4 {
		t.Fatalf("macro: %s", m.Body)
	}
	if w := do(h, http.MethodGet, "/api/market/dragon-tiger?date=bad", "", cookies, ""); w.Code != http.StatusBadRequest {
		t.Fatalf("bad date: %d", w.Code)
	}
	d := do(h, http.MethodGet, "/api/market/dragon-tiger?date=2026-12-04", "", cookies, "")
	var lhb job.PartResult
	if err := json.Unmarshal(d.Body.Bytes(), &lhb); err != nil || !lhb.Available {
		t.Fatalf("lhb: %s", d.Body)
	}
}

func TestResearchEndpointsDisabled(t *testing.T) {
	h := newResearchServer(t, nil)
	cookies := testAdminCookies(t, h)
	for _, p := range []string{"/api/securities/stock/600519/research-ext", "/api/macro/cn", "/api/market/dragon-tiger"} {
		if w := do(h, http.MethodGet, p, "", cookies, ""); w.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s: %d", p, w.Code)
		}
	}
}
