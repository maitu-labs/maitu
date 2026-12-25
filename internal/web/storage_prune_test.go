package web

import (
	"net/http/httptest"
	"strings"
	"testing"

	"market-thermometer/internal/store"
)

func TestPruneNeedsExplicitDays(t *testing.T) {
	s, st := newToolServer(t)
	key, err := st.PMBookKey(t.Context(), "token")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SavePMSnapshot(t.Context(), []store.PMBookRow{{Key: key, T: 1}}, nil); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{`{}`, `{"days":0}`, `{"keepDays":null}`, `{"keepDays":-1}`, `{"keepDays":0} {}`, `{"keepDays":0}`} {
		w := httptest.NewRecorder()
		s.storagePruneTick(w, httptest.NewRequest("POST", "/", strings.NewReader(body)))
		status, n := 400, 1
		if body == `{"keepDays":0}` {
			status, n = 200, 0
		}
		if stats, err := st.PMBookStatsAll(t.Context()); err != nil || stats.Books != n || w.Code != status {
			t.Errorf("%s: %d %+v %v", body, w.Code, stats, err)
		}
	}
}
