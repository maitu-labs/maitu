package store

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"market-thermometer/internal/store/storetest"
)

func deviceStore(t *testing.T) *Store {
	t.Helper()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "device.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func deviceValid(t *testing.T, st *Store, token string, now time.Time) bool {
	t.Helper()
	ok, err := st.LoginDeviceValid(t.Context(), token, now)
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

func TestLoginDeviceExpiresAndRenews(t *testing.T) {
	st, now := deviceStore(t), time.Now()
	if err := st.AddLoginDevice(t.Context(), "phone", now, time.Hour, 3); err != nil {
		t.Fatal(err)
	}
	var stored string
	if err := st.db.QueryRow(`SELECT token_hash FROM login_device`).Scan(&stored); err != nil || stored != hashToken("phone") {
		t.Fatalf("stored %q, %v: only the hash may be kept", stored, err)
	}
	if !deviceValid(t, st, "phone", now) || deviceValid(t, st, "forged", now) || deviceValid(t, st, "phone", now.Add(2*time.Hour)) {
		t.Fatal("validity does not follow existence and expiry")
	}
	if ok, err := st.RenewLoginDevice(t.Context(), "phone", now.Add(30*time.Minute), time.Hour); err != nil || !ok {
		t.Fatalf("renew = %v %v", ok, err)
	}
	if !deviceValid(t, st, "phone", now.Add(80*time.Minute)) {
		t.Fatal("renewal did not extend the expiry")
	}
	if ok, _ := st.RenewLoginDevice(t.Context(), "phone", now.Add(3*time.Hour), time.Hour); ok {
		t.Fatal("an expired marker was revived")
	}
}

// 数量有上限；反复登录却不带标识回来的脚本挤不掉用过的设备。
func TestLoginDeviceLimitKeepsReturningDevices(t *testing.T) {
	st, now := deviceStore(t), time.Now()
	const limit = 3
	if err := st.AddLoginDevice(t.Context(), "phone", now, 24*time.Hour, limit); err != nil {
		t.Fatal(err)
	}
	if ok, err := st.RenewLoginDevice(t.Context(), "phone", now, 24*time.Hour); err != nil || !ok {
		t.Fatal(ok, err)
	}
	for i := range 10 {
		now = now.Add(time.Minute)
		if err := st.AddLoginDevice(t.Context(), fmt.Sprintf("script-%d", i), now, 24*time.Hour, limit); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM login_device`).Scan(&n); err != nil || n != limit {
		t.Fatalf("%d markers kept, %v", n, err)
	}
	if !deviceValid(t, st, "phone", now) || !deviceValid(t, st, "script-9", now) || deviceValid(t, st, "script-0", now) {
		t.Fatal("wrong markers evicted")
	}
}

func TestLoginDeviceRevokedAfterTooManyFailures(t *testing.T) {
	st, now := deviceStore(t), time.Now()
	if err := st.AddLoginDevice(t.Context(), "phone", now, time.Hour, 3); err != nil {
		t.Fatal(err)
	}
	fail := func(n int) {
		for range n {
			if err := st.FailLoginDevice(t.Context(), "phone", 4); err != nil {
				t.Fatal(err)
			}
		}
	}
	fail(3)
	if _, err := st.RenewLoginDevice(t.Context(), "phone", now, time.Hour); err != nil { // 登录成功清零
		t.Fatal(err)
	}
	fail(3)
	if !deviceValid(t, st, "phone", now) {
		t.Fatal("success did not reset the failure count")
	}
	fail(1)
	if deviceValid(t, st, "phone", now) {
		t.Fatal("marker survived too many failures")
	}
}

func TestLoginDevicesRevokedWithSessions(t *testing.T) {
	st, now := deviceStore(t), time.Now()
	add := func() {
		if err := st.AddLoginDevice(t.Context(), "phone", now, time.Hour, 3); err != nil {
			t.Fatal(err)
		}
	}
	add()
	if err := st.SetAdminPasswordSession(t.Context(), "hash", "session", now, time.Hour, false); err != nil {
		t.Fatal(err)
	}
	if deviceValid(t, st, "phone", now) {
		t.Fatal("marker survived a password change")
	}
	add()
	if err := st.DeleteAllSessions(t.Context()); err != nil {
		t.Fatal(err)
	}
	if deviceValid(t, st, "phone", now) {
		t.Fatal("marker survived signing out everywhere")
	}
	add()
	dst := filepath.Join(t.TempDir(), "backup.db")
	if err := st.BackupMetaRedactedTo(t.Context(), dst); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dst))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM login_device`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("redacted backup keeps %d markers, %v", n, err)
	}
}
