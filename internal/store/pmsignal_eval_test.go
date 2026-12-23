package store

import (
	"path/filepath"
	"testing"

	"market-thermometer/internal/store/storetest"
)

func TestPMSignalsForEvalReadsTheWholeFixedWindow(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "eval.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	_, err = st.db.ExecContext(ctx, `WITH RECURSIVE timestamps(t) AS (
		VALUES(1) UNION ALL SELECT t+1 FROM timestamps WHERE t<50002
	)
	INSERT INTO pm_signal(t,strategy,slug,cond,outcome,p,ask,ask_size,fee_rate,edge,k,k_src,sd_bp,tau,spot,basis)
	SELECT t,'shadow','market','condition',0,0.6,0.5,10,0,0.1,1,'spot',1,30,1,0 FROM timestamps`)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := st.PMSignalsForEval(ctx, 2, 50002, 0)
	if err != nil || len(rows) != 50001 || rows[0].T != 2 || rows[len(rows)-1].T != 50002 {
		t.Fatalf("fixed window rows=%d, error=%v", len(rows), err)
	}
	limited, err := st.PMSignalsForEval(ctx, 2, 50002, 3)
	if err != nil || len(limited) != 3 || limited[0].T != 2 || limited[2].T != 4 {
		t.Fatalf("limited rows=%+v, error=%v", limited, err)
	}
}
