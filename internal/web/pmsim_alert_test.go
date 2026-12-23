package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/notify"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

type testNotifier func(context.Context, notify.Message) error

func (f testNotifier) Send(ctx context.Context, m notify.Message) error { return f(ctx, m) }

func TestPMHaltAlertSurvivesRequestCancellation(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "alerts.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	const kind = "pm-halt-test"
	returned := make(chan struct{})
	sent := make(chan struct{}, 1)
	notify.Upsert(notify.Kind{Name: kind, External: true, New: func(map[string]string, notify.Env) (notify.Notifier, error) {
		return testNotifier(func(ctx context.Context, _ notify.Message) error {
			<-returned
			if err := ctx.Err(); err != nil {
				return err
			}
			sent <- struct{}{}
			return nil
		}), nil
	}})
	t.Cleanup(func() { notify.Unregister(kind) })
	ctx := t.Context()
	if err := st.SetSetting(ctx, job.SettingOpsAlerts, "on"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveNotifyChannel(ctx, store.NotifyChannel{Name: kind, Kind: kind, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	s := &Server{store: st, pusher: job.NewPusher(st, notify.Env{}, market.CN), now: time.Now}
	requestCtx, cancel := context.WithCancel(ctx)
	w := httptest.NewRecorder()
	s.setPMHalt(w, httptest.NewRequestWithContext(requestCtx, http.MethodPost, "/api/pm/halt", strings.NewReader(`{"on":true}`)))
	cancel()
	close(returned)
	if w.Code != http.StatusOK {
		t.Fatalf("halt returned %d", w.Code)
	}
	select {
	case <-sent:
	case <-time.After(time.Second):
		t.Fatal("alert was dropped after the request ended")
	}
}
