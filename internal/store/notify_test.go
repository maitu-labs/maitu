package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
)

func TestNotifyChannels(t *testing.T) {
	s, ctx := openTemp(t), context.Background()
	id, err := s.SaveNotifyChannel(ctx, NotifyChannel{Kind: "dingtalk", Name: "群", Config: map[string]string{"webhook": "w", "secret": "s"}, Enabled: true})
	if err != nil || id == 0 {
		t.Fatalf("insert: %d %v", id, err)
	}
	if _, err := s.SaveNotifyChannel(ctx, NotifyChannel{ID: id, Kind: "dingtalk", Name: "群2", Config: map[string]string{"webhook": "w2"}}); err != nil {
		t.Fatal(err)
	}
	c, err := s.NotifyChannel(ctx, id)
	if err != nil || c.Name != "群2" || c.Config["webhook"] != "w2" || c.Enabled {
		t.Fatalf("get: %+v %v", c, err)
	}
	if _, err := s.SaveNotifyChannel(ctx, NotifyChannel{ID: 999, Kind: "x", Config: map[string]string{}}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("update missing: %v", err)
	}
	if err := s.DeleteNotifyChannel(ctx, id); err != nil {
		t.Fatal(err)
	}
	if list, err := s.NotifyChannels(ctx); err != nil || len(list) != 0 {
		t.Fatalf("list after delete: %v %v", list, err)
	}
}

func TestNotifyLogAndSettings(t *testing.T) {
	s, ctx, now := openTemp(t), context.Background(), time.Now()
	if sent, err := s.NotifySent(ctx, "k"); err != nil || sent {
		t.Fatalf("sent before log: %v %v", sent, err)
	}
	if err := s.LogNotify(ctx, NotifyLog{Key: "k", Title: "t", Result: "ok"}, now); err != nil {
		t.Fatal(err)
	}
	if sent, _ := s.NotifySent(ctx, "k"); !sent {
		t.Fatal("not marked sent")
	}
	if v, err := s.Setting(ctx, "notify.signals"); err != nil || v != "" {
		t.Fatalf("default setting: %q %v", v, err)
	}
	if err := s.SetSetting(ctx, "notify.signals", "on"); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.Setting(ctx, "notify.signals"); v != "on" {
		t.Fatalf("setting: %q", v)
	}
}

func TestSaveStockExtKeepsValuation(t *testing.T) {
	s, ctx := openTemp(t), context.Background()
	pe := 6.89
	if err := s.SaveStockExt(ctx, map[string][]ds.StockExt{"600000": {{Date: "2026-11-20", Open: 1, High: 2, Low: 1, Volume: 10, PETTM: &pe}}}); err != nil {
		t.Fatal(err)
	}
	// 另一个来源只有开高低与成交：覆盖价格，但保留估值
	if err := s.SaveStockExt(ctx, map[string][]ds.StockExt{"600000": {{Date: "2026-11-20", Open: 1.5, High: 2.5, Low: 1.4, Volume: 11}}}); err != nil {
		t.Fatal(err)
	}
	got, err := s.StockExt(ctx, "600000")
	if err != nil || len(got) != 1 || got[0].High != 2.5 || got[0].PETTM == nil || *got[0].PETTM != 6.89 {
		t.Fatalf("ext: %+v %v", got, err)
	}
}

// 升级时把旧发送记录搬过来；去重仍认旧记录；等待重试的算“已在发”，放弃的不算。
func TestNotifyDeliveryStore(t *testing.T) {
	s, ctx, now := openTemp(t), context.Background(), time.Now()
	if err := s.LogNotify(ctx, NotifyLog{Key: "old", Title: "旧记录", Result: "群：成功"}, now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := s.importNotifyLog(); err != nil {
		t.Fatal(err)
	}
	rows, err := s.RecentDeliveries(ctx, 10, now)
	if err != nil || len(rows) != 1 || rows[0].Title != "旧记录" || rows[0].Status != DeliverySent || rows[0].CreatedAt/1000 != now.Add(-time.Hour).Unix() {
		t.Fatalf("import: %+v %v", rows, err)
	}
	d := NotifyDelivery{Key: "k", Category: "alert", ChannelID: 1, ChannelName: "群", Title: "t", Message: "{}", Status: DeliveryPending, CreatedAt: now.UnixMilli(), NextAt: now.UnixMilli()}
	row, added, err := s.AddDelivery(ctx, d, false)
	if err != nil || !added {
		t.Fatalf("add: %v %v", added, err)
	}
	if _, added, err := s.AddDelivery(ctx, d, true); err != nil || added {
		t.Fatalf("pending row must not restart: %v %v", added, err)
	}
	if sent, _ := s.NotifySent(ctx, "k"); !sent {
		t.Fatal("pending should count as handled")
	}
	claimed, err := s.ClaimDelivery(ctx, 1, now, now.Add(time.Minute))
	if err != nil || claimed.ID != row.ID || claimed.Attempts != 1 {
		t.Fatalf("claim: %+v %v", claimed, err)
	}
	if _, err := s.ClaimDelivery(ctx, 1, now, now.Add(time.Minute)); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("claimed twice: %v", err)
	}
	claimed.Status, claimed.Error, claimed.UpdatedAt = DeliveryFailed, "x", now.UnixMilli()
	if err := s.FinishDelivery(ctx, claimed); err != nil {
		t.Fatal(err)
	}
	if sent, _ := s.NotifySent(ctx, "k"); sent {
		t.Fatal("failed should not count as sent")
	}
	newer := d
	newer.Key, newer.CreatedAt = "newer", now.Add(time.Minute).UnixMilli()
	if _, _, err := s.AddDelivery(ctx, newer, false); err != nil {
		t.Fatal(err)
	}
	if rows, err := s.RecentDeliveries(ctx, 1, now.Add(-time.Hour)); err != nil || len(rows) != 2 || rows[0].Key != "newer" || rows[1].Key != "k" {
		t.Fatalf("recent failure pushed out of the list: %+v %v", rows, err)
	}
	if _, added, err := s.AddDelivery(ctx, d, false); err != nil || added {
		t.Fatalf("failed row restarted without again: %v %v", added, err)
	}
	if _, added, err := s.AddDelivery(ctx, d, true); err != nil || !added {
		t.Fatalf("again: %v %v", added, err)
	}
}

// #208 建的表没有 detail 列：启动时补上，旧记录照常读；旧程序按列名写入也不受影响。
func TestNotifyDeliveryDetailColumnAdded(t *testing.T) {
	s, ctx := openTemp(t), context.Background()
	if _, err := s.db.Exec(`ALTER TABLE notify_delivery DROP COLUMN detail`); err != nil {
		t.Fatal(err)
	}
	insert := `INSERT INTO notify_delivery(key,category,channel_id,channel_name,title,message,status,attempts,error,created_at,updated_at,next_at,expires_at)
		VALUES(?,'alert',1,'群','t','','failed',1,'HTTP 500',1,1,0,0)`
	if _, err := s.db.Exec(insert, "before"); err != nil {
		t.Fatal(err)
	}
	for range 2 { // 可重复执行
		if err := s.migrateNotify(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.Exec(insert, "old-program"); err != nil {
		t.Fatal(err)
	}
	rows, err := s.RecentDeliveries(ctx, 10, time.Now())
	if err != nil || len(rows) != 2 || rows[0].Detail != "" {
		t.Fatalf("rows: %+v %v", rows, err)
	}
	rows[0].Detail = "对方原文"
	if err := s.FinishDelivery(ctx, rows[0]); err != nil {
		t.Fatal(err)
	}
	if rows, err = s.RecentDeliveries(ctx, 1, time.Now()); err != nil || rows[0].Detail != "对方原文" {
		t.Fatalf("detail: %+v %v", rows, err)
	}
}

// 早先的失败记录把对方原文写在 error 里：读出来时网址（含转义写法、已打码的）都换掉，其余文字不动。
func TestOldDeliveryErrorURLsMasked(t *testing.T) {
	s, ctx := openTemp(t), context.Background()
	for i, raw := range []string{
		`试了 6 次没发出去。最后一次：HTTP 500：{"url":"https://open.feishu.cn/open-apis/bot/v2/hook/***"}`,
		`HTTP 502：{"url":"https:\/\/oapi.dingtalk.com\/robot\/send?***"}`,
	} {
		if _, err := s.db.Exec(`INSERT INTO notify_delivery(key,category,channel_id,channel_name,title,message,status,attempts,error,created_at,updated_at,next_at,expires_at)
			VALUES(?,'alert',1,'群','t','','failed',6,?,?,1,0,0)`, i, raw, i); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := s.FailedDeliveries(ctx, time.UnixMilli(0), 10)
	if err != nil || len(rows) != 2 {
		t.Fatalf("rows: %+v %v", rows, err)
	}
	for _, r := range rows {
		for _, leak := range []string{"feishu.cn", "dingtalk.com", "open-apis", "robot", "http"} {
			if strings.Contains(r.Error, leak) {
				t.Errorf("%q still in %q", leak, r.Error)
			}
		}
		if !strings.Contains(r.Error, "HTTP 50") || !strings.Contains(r.Error, "网址已隐藏") {
			t.Errorf("rest of the text lost: %q", r.Error)
		}
	}
}

func TestCalendarReminderTransaction(t *testing.T) {
	st, ctx := openTemp(t), t.Context()
	if _, err := st.db.Exec(`CREATE TRIGGER reject_channel BEFORE INSERT ON notify_delivery WHEN NEW.channel_id=2 BEGIN SELECT RAISE(ABORT,'reject'); END`); err != nil {
		t.Fatal(err)
	}
	rows := []NotifyDelivery{{Key: "calendar:batch:1", ChannelID: 1, Status: DeliveryPending}, {Key: "calendar:batch:1", ChannelID: 2, Status: DeliveryPending}}
	if err := st.SaveCalendarDeliveries(ctx, "test.calendar", "sent", rows); err == nil {
		t.Fatal("第二个渠道拒写应回滚")
	}
	if v, err := st.Setting(ctx, "test.calendar"); err != nil || v != "" {
		t.Fatal(v, err)
	}
	if got, err := st.RecentDeliveries(ctx, 10, time.Time{}); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	if _, err := st.db.Exec("DROP TRIGGER reject_channel"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := st.SaveCalendarDeliveries(ctx, "test.calendar", "sent", rows); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := st.RecentDeliveries(ctx, 10, time.Time{}); err != nil || len(got) != 2 {
		t.Fatal(got, err)
	}
}
