package web

import (
	"cmp"
	"context"
	"errors"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
)

// 只用两地交易日历和本地已收盘的日线，不触发同步。
type overnightWindow struct {
	From     time.Time `json:"from"`
	Cutoff   time.Time `json:"cutoff"`
	Open     time.Time `json:"open"`
	Base     string    `json:"base,omitempty"`
	Sessions []string  `json:"sessions,omitempty"`
}

func (s *Server) overnightRange(ctx context.Context, now time.Time, recent bool) (overnightWindow, error) {
	now = now.In(ds.Shanghai)
	cal, err := s.store.TradingCalendar(ctx, now.AddDate(0, 0, -60).Format(time.DateOnly), now.AddDate(0, 0, 30).Format(time.DateOnly))
	if err != nil {
		return overnightWindow{}, err
	}
	open := time.Date(now.Year(), now.Month(), now.Day(), 9, 30, 0, 0, ds.Shanghai)
	// 今日行每五分钟刷新一次。刚开盘时旧入口可能仍在，回看本次开盘，不能把今天下午当成起点。
	if cal.Open(now) && !now.Before(open) && now.Hour() < 15 {
		recent = true
	}
	for range 30 {
		if cal.Open(open) && open.After(now) != recent {
			prev, err := time.ParseInLocation(time.DateOnly, cal.Previous(open.Format(time.DateOnly)), ds.Shanghai)
			if err != nil {
				break
			}
			w := overnightWindow{Open: open, From: prev.Add(15 * time.Hour), Cutoff: now}
			if recent {
				w.Cutoff = open
			}
			w.Base, _, _ = s.us.LastSession(ctx, w.From)
			// 一次只回看一个 A 股休市区间。提前收盘和夏令时由美股日历处理。
			end := w.Cutoff.In(market.USMeta.Location())
			for d := w.From.In(market.USMeta.Location()); d.Format(time.DateOnly) <= end.Format(time.DateOnly); d = d.AddDate(0, 0, 1) {
				day := s.us.Day(ctx, d.Format(time.DateOnly))
				if spans := market.USMeta.SessionsOn(day); len(spans) > 0 {
					closeAt := spans[len(spans)-1].Close
					if closeAt.After(w.From) && !closeAt.After(w.Cutoff) {
						w.Sessions = append(w.Sessions, day.Date)
					}
				}
			}
			return w, nil
		}
		if recent {
			open = open.AddDate(0, 0, -1)
		} else {
			open = open.AddDate(0, 0, 1)
		}
	}
	return overnightWindow{}, errors.New("暂时无法确认 A 股开盘日")
}

type overnightMove struct {
	Source string  `json:"source"`
	Change float64 `json:"change"` // NDX 为百分数，VIX 为点，US10Y 为基点
	Last   float64 `json:"last"`
}

type overnightHeadline struct {
	ID    string `json:"id"`
	TS    int64  `json:"ts"`
	Title string `json:"title"`
}

type overnightContext struct {
	overnightWindow
	NDX      *overnightMove      `json:"ndx,omitempty"`
	Mismatch string              `json:"mismatch,omitempty"`
	VIX      *overnightMove      `json:"vix,omitempty"`
	US10Y    *overnightMove      `json:"us10y,omitempty"`
	News     []overnightHeadline `json:"news,omitempty"`
}

// 不从两条不完整的日线各取一端。多场累计时，需要每场都有收盘价。
func overnightNDX(dates []string, plugin, global map[string]float64) (*overnightMove, string) {
	for _, d := range dates {
		a, b := global[d], plugin[d]
		if a > 0 && b > 0 && math.Abs(a/b-1) > overseasCloseTolerance {
			return nil, d
		}
	}
	for _, series := range []struct {
		name   string
		prices map[string]float64
	}{{"美股日线", plugin}, {"海外指数", global}} {
		p := series.prices
		if slices.ContainsFunc(dates, func(d string) bool { return p[d] <= 0 }) {
			continue
		}
		n := len(dates)
		last := p[dates[n-1]]
		return &overnightMove{Source: series.name, Change: (last/p[dates[0]] - 1) * 100, Last: (last/p[dates[n-2]] - 1) * 100}, ""
	}
	return nil, ""
}

func (s *Server) overnightPrices(ctx context.Context, out *overnightContext) error {
	if out.Base == "" || len(out.Sessions) == 0 {
		return nil
	}
	from, to := out.Base, out.Sessions[len(out.Sessions)-1]
	plugin := make(map[string]float64)
	bars, err := s.store.IntlBars(ctx, job.USMarketID, "NDX", from, min(to, market.USMeta.LatestFinalDate(out.Cutoff)))
	if err != nil {
		return err
	}
	for _, b := range bars {
		plugin[b.Date] = b.Close
	}
	for _, code := range []string{"NDX", "VIX", "US10Y"} {
		rows, _, err := s.store.IndexBars(ctx, "global:"+code, from, to)
		if err != nil {
			return err
		}
		p := make(map[string]float64, len(rows))
		for _, b := range rows {
			p[b.Date] = b.Close
		}
		switch {
		case code == "NDX":
			out.NDX, out.Mismatch = overnightNDX(append([]string{from}, out.Sessions...), plugin, p)
		case p[from] <= 0 || p[to] <= 0:
			// 美债与股市不一定同休，首尾不齐就不展示。
		case code == "VIX":
			out.VIX = &overnightMove{Source: "海外指数", Change: p[to] - p[from]}
		case code == "US10Y":
			out.US10Y = &overnightMove{Source: "海外指数", Change: (p[to] - p[from]) * 100}
		}
	}
	return nil
}

// 同一数据的两份快讯有时只差电头和末尾前值。保留数值中的小数点和正负号。
func overnightHeadlineKey(title string) string {
	if prefix, body, ok := strings.Cut(title, "日电，"); ok && strings.Contains(prefix, "月") && len([]rune(prefix)) <= 16 {
		title = body
	}
	title, _, _ = strings.Cut(title, "，前值")
	return strings.TrimRight(strings.TrimSpace(title), "。")
}

// 先在库里按发布时间截断，再跨分类去重，避免开盘后的同事件更新挤掉盘前消息。
func (s *Server) overnightNews(ctx context.Context, out *overnightContext) error {
	var candidates []store.NewsRecord
	for _, category := range []string{store.NewsCatOverseas, store.NewsCatMacro} {
		for _, importance := range []int{3, 2} {
			rows, err := s.store.News(ctx, store.NewsQuery{
				SinceTS: out.From.UnixMilli() + 1, Before: out.Cutoff.UnixMilli(),
				Category: category, MinImportance: importance, Limit: 24,
			})
			if err != nil {
				return err
			}
			candidates = append(candidates, rows...)
		}
	}
	slices.SortStableFunc(candidates, func(a, b store.NewsRecord) int {
		return cmp.Or(cmp.Compare(b.Importance, a.Importance), cmp.Compare(b.TS, a.TS))
	})
	seen := make(map[string]bool)
	for _, n := range candidates {
		key := cmp.Or(n.ClusterID, n.ID)
		title := cmp.Or(strings.TrimSpace(n.Title), strings.TrimSpace(n.Content))
		if seen[key] || title == "" {
			continue
		}
		seen[key] = true
		if len(out.News) > 0 {
			prev := out.News[0]
			gap := time.Duration(n.TS-prev.TS) * time.Millisecond
			if gap.Abs() <= 5*time.Minute && overnightHeadlineKey(title) == overnightHeadlineKey(prev.Title) {
				continue
			}
		}
		out.News = append(out.News, overnightHeadline{ID: n.ID, TS: n.TS, Title: clipRunes(title, 100)})
		if len(out.News) == 2 {
			break
		}
	}
	return nil
}

func (s *Server) homeOvernightContext(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	window, err := s.overnightRange(ctx, s.now(), r.URL.Query().Get("recent") == "1")
	out := overnightContext{overnightWindow: window}
	if err == nil {
		err = s.overnightPrices(ctx, &out)
	}
	if err == nil {
		err = s.overnightNews(ctx, &out)
	}
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}
