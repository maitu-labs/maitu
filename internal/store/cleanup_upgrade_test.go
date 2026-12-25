package store

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPruneKeepsLiveBookKeys(t *testing.T) {
	ctx := t.Context()
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for i, days := range []int{0, 7} {
		token := []string{"A", "B"}[i]
		key, err := s.PMBookKey(ctx, token)
		if err != nil {
			t.Fatal(err)
		}
		save := func() {
			if err := s.SavePMSnapshot(ctx, []PMBookRow{{Key: key, T: 10}}, nil); err != nil {
				t.Fatal(err)
			}
		}
		save()
		if _, err := s.PruneTickHistory(ctx, days, time.Now()); err != nil {
			t.Fatal(err)
		}
		save()
		other, err := s.PMBookKey(ctx, token+"2")
		if err != nil || key == other {
			t.Errorf("days=%d reused key %d: %v", days, key, err)
		}
	}
	if _, err := s.tick.Exec("DROP TABLE pm_spot"); err != nil {
		t.Fatal(err)
	}
	for _, days := range []int{0, 7} {
		if _, err := s.PruneTickHistory(ctx, days, time.Now()); err == nil {
			t.Error("missing spot ignored")
		}
		var n int
		if err := s.tick.QueryRow("SELECT COUNT(*) FROM pm_book").Scan(&n); err != nil || n != 1 {
			t.Errorf("partial deletion %d: %v", n, err)
		}
	}
}

func legacyFixture(t *testing.T, path, q string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(q); err != nil {
		t.Fatal(err)
	}
}

func TestUpgradeFundWatch(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "old.db")
	legacyFixture(t, path, `CREATE TABLE fund_watch(code TEXT PRIMARY KEY, added_at TEXT NOT NULL) WITHOUT ROWID;
 INSERT INTO fund_watch VALUES ('000001','old')`)
	for range 2 {
		s, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		var added string
		if err := s.db.QueryRow("SELECT added_at FROM stock_watch WHERE kind='ofund' AND code='000001'").Scan(&added); err != nil || added != "old" {
			t.Errorf("watch %s: %v", added, err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.db.Exec(`CREATE TRIGGER fail_add BEFORE INSERT ON fund_watch BEGIN SELECT RAISE(ABORT,'fail'); END;
 CREATE TRIGGER fail_del BEFORE DELETE ON fund_watch BEGIN SELECT RAISE(ABORT,'fail'); END;`); err != nil {
		t.Fatal(err)
	}
	if s.WatchStock(ctx, SecOFund, "000002", time.Now()) == nil || s.UnwatchStock(ctx, SecOFund, "000001") == nil {
		t.Error("ignored watch error")
	}
	if got, err := s.StockWatched(ctx); err != nil || len(got) != 1 || got[0].Code != "000001" {
		t.Errorf("partial watch %+v: %v", got, err)
	}
}

func TestUpgradeCustomTick(t *testing.T) {
	for _, both := range []bool{true, false} {
		main := filepath.Join(t.TempDir(), "old.db")
		custom := filepath.Join(t.TempDir(), "book.db")
		if both {
			legacyFixture(t, DefaultLegacyTickSQLitePath(main), `CREATE TABLE pm_spot(symbol TEXT,t INT,p REAL); INSERT INTO pm_spot VALUES('BTC',10,42)`)
		}
		legacyFixture(t, custom, `CREATE TABLE pm_book_token(id INTEGER PRIMARY KEY,token TEXT UNIQUE);
 INSERT INTO pm_book_token VALUES(1,'old');
 CREATE TABLE pm_book(k INT,t INT,bids TEXT,asks TEXT,PRIMARY KEY(k,t));
 INSERT INTO pm_book VALUES(1,10,'','');
 CREATE TABLE pm_spot(symbol TEXT,t INT);
 INSERT INTO pm_spot VALUES('BTC',10)`)
		s, err := OpenWithTick(main, custom)
		if err != nil {
			t.Fatal(err)
		}
		if stats, err := s.PMBookStatsAll(t.Context()); err != nil || stats.Books != 0 || stats.Spots != 0 {
			t.Errorf("partial or wrong source %+v %v", stats, err)
		}
		if _, err := s.PMBookKey(t.Context(), "live"); err != nil {
			t.Fatal(err)
		}
		s.Close()
		legacyFixture(t, custom, `ALTER TABLE pm_spot ADD COLUMN p REAL; UPDATE pm_spot SET p=99`)
		for range 2 {
			s, err = OpenWithTick(main, custom)
			if err != nil {
				t.Fatal(err)
			}
			books, err := s.PMBooks(t.Context(), "old", 0, 0, 0)
			if err != nil || len(books) != 1 {
				t.Errorf("old books %+v %v", books, err)
			}
			spots, err := s.PMSpots(t.Context(), "BTC", 0, 0)
			if err != nil || len(spots) != 1 || spots[0].P != 99 {
				t.Errorf("wrong source %+v %v", spots, err)
			}
			s.Close()
		}
		if _, err := os.Stat(custom); err != nil {
			t.Fatal(err)
		}
		if both {
			s, err = Open(main)
			if err != nil {
				t.Fatal(err)
			}
			s.Close()
			if _, err := os.Stat(DefaultLegacyTickSQLitePath(main)); err != nil {
				t.Error(err)
			}
		}
	}
}

func TestUpgradeMissingTick(t *testing.T) {
	main := filepath.Join(t.TempDir(), "mt.db")
	missing := filepath.Join(t.TempDir(), "missing.db")
	if s, err := OpenWithTick(main, missing); err == nil {
		s.Close()
		t.Fatal("missing source accepted")
	}
	if d := diagByRole(t, DiagnoseFiles(main, missing), "legacy-tick"); d.Status != DiagFail || d.Path != missing {
		t.Fatalf("diagnosis %+v", d)
	}
}
