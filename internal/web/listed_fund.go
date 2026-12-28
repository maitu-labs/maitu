package web

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
)

type listedCache struct {
	ds.ListedUnit
	FirstSeen string    `json:"firstSeen,omitempty"`
	Checked   time.Time `json:"checked"`
	Failed    bool      `json:"failed,omitempty"`
}

type fundComparison struct {
	Code      string   `json:"code"`
	Date      string   `json:"date,omitempty"`
	Name      string   `json:"name,omitempty"`
	FirstSeen string   `json:"firstSeen,omitempty"`
	NAV       float64  `json:"nav,omitempty"`
	Close     float64  `json:"close,omitempty"`
	Gap       *float64 `json:"gap,omitempty"`
	RecheckAt int64    `json:"recheckAt,omitempty"` // 可再次向来源查询的时间（毫秒）
}

func (c listedCache) recheckAt() time.Time {
	if c.Failed {
		return c.Checked.Add(10 * time.Minute)
	}
	return c.Checked.Add(3 * time.Hour)
}

// 净值复查和收盘差共用本地日历及 15:30 定稿线，休市日沿用最近交易日。
func (s *Server) listedDays(ctx context.Context, now time.Time) (string, string, error) {
	cal, err := s.store.TradingCalendar(ctx, now.AddDate(0, 0, -40).Format(time.DateOnly), ds.LatestFinalDate(now))
	if err != nil {
		return "", "", err
	}
	latest := job.HealthCalendar{TradingCalendar: cal}.Expected(now)
	return latest, cal.Previous(latest), nil
}

// 场外 fund_nav 没有份额核验、分拆标记和首次取得时间。这里只在 meta 留每只最近一条，
// 不动场外清单。切换代码取消首个请求时，不打断同代码其他读取者的共享请求。
func (s *Server) listedUnit(ctx context.Context, code string, fetch func(context.Context, string) (ds.ListedUnit, error)) (listedCache, error) {
	key := "listed-nav.v1." + code
	v, err, _ := s.listedGroup.Do(key, func() (any, error) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 14*time.Second)
		defer cancel()
		raw, err := s.store.Setting(ctx, key)
		if err != nil {
			return nil, err
		}
		var c listedCache
		now := s.now().In(ds.Shanghai)
		if json.Unmarshal([]byte(raw), &c) == nil && !now.Before(c.Checked) {
			if now.Before(c.recheckAt()) {
				return c, nil
			}
			if !c.Failed {
				// 晚间或跨境净值可能还没公布；仅在再次查看且仍落后时补查。
				latest, _, err := s.listedDays(ctx, now)
				if err != nil {
					return nil, err
				}
				if c.Date == latest {
					return c, nil
				}
			}
		}
		remote, stop := context.WithTimeout(ctx, 12*time.Second)
		defer stop()
		u, err := fetch(remote, code)
		c.Checked = s.now().In(ds.Shanghai)
		c.Failed = err != nil
		if err == nil {
			if c.ListedUnit != u {
				c.FirstSeen = c.Checked.Format(time.RFC3339)
			}
			c.ListedUnit = u
		}
		data, err := json.Marshal(c)
		if err != nil {
			return nil, err
		}
		return c, s.store.SetSetting(ctx, key, string(data))
	})
	if err != nil {
		return listedCache{}, err
	}
	return v.(listedCache), nil
}

func (s *Server) listedComparison(ctx context.Context, code string, c listedCache) (fundComparison, error) {
	out := fundComparison{Code: code}
	if !c.Checked.IsZero() {
		out.RecheckAt = c.recheckAt().UnixMilli()
	}
	if c.Failed || c.NAV <= 0 || c.Date == "" {
		return out, nil
	}
	now := s.now().In(ds.Shanghai)
	cutoff, prior, err := s.listedDays(ctx, now)
	if err != nil {
		return out, err
	}
	if c.Date > cutoff {
		return out, nil
	}
	out.Date, out.FirstSeen, out.Name = c.Date, c.FirstSeen, c.Name
	if c.Date == cutoff {
		out.RecheckAt = 0 // 最新定稿日已有净值，跨过下个定稿点时前端会换查询键。
	}
	if c.Date != cutoff && c.Date != prior {
		return out, nil
	}
	from := now.AddDate(0, 0, -40).Format(time.DateOnly)
	bars, err := s.store.StockBars(ctx, code, from)
	if err != nil {
		return out, err
	}
	ext, err := s.store.StockExtAfter(ctx, code, from)
	if err != nil {
		return out, err
	}
	// 只查净值所属日。缺成交、除权或数量级可疑均不退回其他日期或盘中快照。
	for _, b := range bars {
		if b.Date != c.Date || b.Close <= 0 || b.Mult != 1 {
			continue
		}
		gap := b.Close/c.NAV - 1
		// 偏离达到一半时不展示，避免疑似拆分或价格单位错位被解释成溢价。
		if math.Abs(gap) >= 0.5 {
			return out, nil
		}
		for _, e := range ext {
			if e.Date == b.Date && e.Volume > 0 {
				out.NAV, out.Close, out.Gap = c.NAV, b.Close, &gap
				return out, nil
			}
		}
	}
	return out, nil
}

func (s *Server) fundCloseGap(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	if !ds.IsExchangeFund(code) {
		writeErr(w, http.StatusBadRequest, "需要场内基金代码")
		return
	}
	ctx := r.Context()
	if s.opt.ListedUnit == nil {
		writeJSON(w, http.StatusOK, fundComparison{Code: code})
		return
	}
	c, err := s.listedUnit(ctx, code, s.opt.ListedUnit)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	out, err := s.listedComparison(ctx, code, c)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) fundNotice(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	if !ds.IsExchangeFund(code) {
		writeErr(w, http.StatusBadRequest, "需要场内基金代码")
		return
	}
	if s.opt.FundNotice == nil || code[0] != '1' {
		writeJSON(w, http.StatusOK, nil)
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 14*time.Second)
	defer cancel()
	item := s.opt.FundNotice(ctx, code, s.now())
	if item.Code != code {
		writeJSON(w, http.StatusOK, nil)
		return
	}
	writeJSON(w, http.StatusOK, item)
}
