package job

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
)

// HomeDisplayStatus 仅供市场带、云图展示。提醒、异动、收盘记录等仍从 Status 取本进程的扫描结果。
type HomeDisplayStatus struct {
	HomeMarketStatus
	Restored    bool
	LatestClose bool
}

func (h *HomeMarket) DisplayStatus(ctx context.Context, now time.Time) HomeDisplayStatus {
	h.mu.RLock()
	st := HomeDisplayStatus{HomeMarketStatus: h.statusLocked()}
	if st.Snapshot == nil && h.restored != nil {
		st.Snapshot, st.Restored = h.restored, true
	}
	h.mu.RUnlock()
	if st.Restored {
		s := st.Snapshot
		// 休市日、开盘前的扫描时间可能与行情日不同。早盘或午休留下的半天数据不能当收盘。
		now = now.In(ds.Shanghai)
		final := s.Day != s.QuoteDay || minuteOf(s.AsOf) >= 15*60
		st.LatestClose = final && !h.inSession(ctx, now) && s.QuoteDay == h.quoteDay(ctx, now)
	}
	return st
}

// 与成交曲线同放在 mt.db，只覆盖一个键。版本随缓存格式走，不需迁移，损坏时等下一轮扫描。
const homeSnapshotKey = "home_market.snapshot.v1"
const homeSnapshotLimit = 4 << 20

type diskSnapshot struct {
	*HomeMarketSnapshot
	Named, Capped int
}

func saveHomeSnapshot(ctx context.Context, st *store.Store, snap *HomeMarketSnapshot) error {
	var buf bytes.Buffer
	z, _ := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	if err := json.NewEncoder(z).Encode(diskSnapshot{snap, snap.named, snap.capped}); err != nil {
		return err
	}
	if err := z.Close(); err != nil {
		return err
	}
	if buf.Len() > homeSnapshotLimit {
		return fmt.Errorf("行情快照过大")
	}
	return st.SetSetting(ctx, homeSnapshotKey, base64.StdEncoding.EncodeToString(buf.Bytes()))
}

func readHomeSnapshot(st *store.Store) *HomeMarketSnapshot {
	raw, err := st.Setting(context.Background(), homeSnapshotKey)
	if err != nil || raw == "" || len(raw) > base64.StdEncoding.EncodedLen(homeSnapshotLimit) {
		return nil
	}
	buf, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return nil
	}
	z, err := gzip.NewReader(bytes.NewReader(buf))
	if err != nil {
		return nil
	}
	defer z.Close()
	data, err := io.ReadAll(io.LimitReader(z, homeSnapshotLimit+1))
	if err != nil || len(data) > homeSnapshotLimit {
		return nil
	}
	var d diskSnapshot
	if json.Unmarshal(data, &d) != nil || d.HomeMarketSnapshot == nil {
		return nil
	}
	s := d.HomeMarketSnapshot
	if _, err := time.Parse(time.DateOnly, s.QuoteDay); err != nil || s.AsOf.IsZero() || s.Day != s.AsOf.In(ds.Shanghai).Format(time.DateOnly) || s.QuoteDay > s.Day || len(s.Stocks) != s.Breadth.Total || s.Breadth.Up+s.Breadth.Down+s.Breadth.Flat == 0 {
		return nil
	}
	s.named, s.capped = d.Named, d.Capped
	return s
}
