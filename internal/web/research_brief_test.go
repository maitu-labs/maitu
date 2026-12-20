package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/notify"
	"market-thermometer/internal/store"
)

func TestResearchBriefArchiveOverwritesSameDayAndListsNewestFirst(t *testing.T) {
	h, st := newTestServerStore(t)
	cookies := testAdminCookies(t, h)
	now := time.Now()
	for _, date := range []string{"2025-11-28", "2025-11-26", "2025-11-27"} {
		entry := store.ResearchBrief{Date: date, Sections: []briefSection{{Title: "本地记录", Lines: []string{date}}}}
		if err := st.SaveResearchBrief(t.Context(), &entry, now); err != nil {
			t.Fatal(err)
		}
	}
	w := do(h, http.MethodGet, "/api/ai/research-briefs?limit=2", "", cookies, "")
	var history struct{ Items []store.ResearchBrief }
	if err := json.Unmarshal(w.Body.Bytes(), &history); err != nil || w.Code != http.StatusOK || len(history.Items) != 2 || history.Items[0].Date != "2025-11-28" || history.Items[1].Date != "2025-11-27" {
		t.Fatalf("archive order: %d %s (%v)", w.Code, w.Body, err)
	}
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": "整理后的投研简报"}}}})
	}))
	defer model.Close()
	t.Setenv("MT_RESEARCH_AI_BASE_URL", model.URL+"/v1")
	t.Setenv("MT_RESEARCH_AI_MODEL", "fixture")
	t.Setenv("MT_RESEARCH_AI_API_KEY", "fixture-model-test-key")
	const path = "/api/ai/research-brief"
	var first store.ResearchBrief
	w = do(h, http.MethodPost, path, `{"model":true}`, cookies, "http://mt.local")
	if err := json.Unmarshal(w.Body.Bytes(), &first); err != nil || w.Code != http.StatusOK || !first.ModelUsed || first.Narrative != "整理后的投研简报" || first.CreatedAt == "" {
		t.Fatalf("model archive: %d %s (%v)", w.Code, w.Body, err)
	}
	w = do(h, http.MethodPost, path, `{"model":false}`, cookies, "http://mt.local")
	if w.Code != http.StatusOK {
		t.Fatalf("replace brief: %d %s", w.Code, w.Body)
	}
	latest, err := st.ResearchBriefForDate(t.Context(), first.Date)
	if err != nil || latest.ModelUsed || latest.Narrative != "" || len(latest.Sections) != 5 {
		t.Fatalf("same-day overwrite: %+v %v", latest, err)
	}
	entries, err := st.ResearchBriefs(t.Context(), 100)
	if err != nil || len(entries) != 4 {
		t.Fatalf("duplicate records: %v %v", entries, err)
	}
}

type fixtureBriefNotify func(context.Context, notify.Message) error

func (f fixtureBriefNotify) Send(ctx context.Context, m notify.Message) error { return f(ctx, m) }

func TestAutomaticResearchBriefFallsBackAndRetriesOnlyFailedChannel(t *testing.T) {
	h, st := newTestServerStore(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 1, 18, 0, 0, 0, ds.Shanghai)
	const date = "2026-12-01"
	if _, err := st.UpsertPoints(ctx, ds.CNHS300Close, "csindex", []ds.Point{{Date: date, Value: 4200}}, now); err != nil {
		t.Fatal(err)
	}
	var modelCalls atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		modelCalls.Add(1)
		http.Error(w, "fixture offline", http.StatusBadGateway)
	}))
	defer model.Close()
	t.Setenv("MT_RESEARCH_AI_BASE_URL", model.URL+"/v1")
	t.Setenv("MT_RESEARCH_AI_MODEL", "fixture")
	t.Setenv("MT_RESEARCH_AI_API_KEY", "")
	var accepted, retried int
	var messages []notify.Message
	const kind = "test_research_briefs"
	notify.Upsert(notify.Kind{Name: kind, Label: "测试", New: func(cfg map[string]string, _ notify.Env) (notify.Notifier, error) {
		return fixtureBriefNotify(func(_ context.Context, m notify.Message) error {
			if cfg["fixture"] == "retry" {
				retried++
				if retried == 1 {
					return errors.New("fixture delivery offline")
				}
			} else {
				accepted++
			}
			messages = append(messages, m)
			return nil
		}), nil
	}})
	t.Cleanup(func() { notify.Unregister(kind) })
	for _, name := range []string{"ok", "retry", "disabled"} {
		if _, err := st.SaveNotifyChannel(ctx, store.NotifyChannel{Kind: kind, Name: name, Enabled: name != "disabled", Config: map[string]string{"fixture": name}}); err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{store: st, pusher: job.NewPusher(st, notify.Env{}, market.CN), now: func() time.Time { return now }}
	if err := s.pushResearchBrief(ctx, date); err != nil || modelCalls.Load() != 0 || accepted != 0 {
		t.Fatalf("default-off mode attempted delivery: %v %d %d", err, modelCalls.Load(), accepted)
	}
	if _, err := st.ResearchBriefForDate(ctx, date); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("default-off mode wrote an archive: %v", err)
	}
	cookies := testAdminCookies(t, h)
	w := do(h, http.MethodPost, "/api/notify/settings", `{"dailyBrief":true,"dailyBriefModel":true}`, cookies, "http://mt.local")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"dailyBriefModel":true`) {
		t.Fatalf("notify settings: %d %s", w.Code, w.Body)
	}
	if err := s.pushResearchBrief(ctx, date); err == nil {
		t.Fatal("failed test channel was silently ignored")
	}
	for range 2 {
		if err := s.pushResearchBrief(ctx, date); err != nil {
			t.Fatal(err)
		}
	}
	// 502 是暂时性错误：那一次简报里模型请求按退避重试，共 3 次（fix/ai-connection），之后降级为规则版，不再调模型。
	if accepted != 1 || retried != 2 || modelCalls.Load() != 3 || len(messages) != 2 {
		t.Fatalf("delivery retries: accepted=%d retry=%d model=%d", accepted, retried, modelCalls.Load())
	}
	for _, msg := range messages {
		if !strings.Contains(msg.Title, date) || !strings.Contains(msg.Text(), "沪深300 4200.00") || !strings.Contains(msg.Text(), "收盘策略信号") {
			t.Fatalf("missing rule fallback facts: %s", msg.Text())
		}
	}
	entry, err := st.ResearchBriefForDate(ctx, date)
	if err != nil || entry.ModelUsed || entry.Narrative != "" || len(entry.Sections) != 5 {
		t.Fatalf("rule archive: %+v %v", entry, err)
	}
}
