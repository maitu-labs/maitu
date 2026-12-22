package web

// v8：美股财报日与一致预期的同步状态进数据健康（顶栏状态胶囊、首页顶部的待修复提示同源）。
//
// 只在确实取不到、而且已经影响使用时才报，不做常驻提示：
//   - 没装或停用插件、插件低于 0.2.0（没有 events、estimates 能力）、没有自选美股个股（指数、ETF 本来就没有）时没有这一项；
//   - 失败后约半小时内会自动重试 6 次，这期间算“正在补齐”，不报；
//   - 重试完还是取不到、并且从没取到过，或上次取到已经超过 2 天（连着两次每日同步都没成功）才报；
//     只有一天没取到时沿用昨天的，写在说明里，状态仍是正常；
//   - 每日同步整个没有跑（超过 3 天没有查过）也报；以 -schedule=false 运行时本来就不跑，不报。
//
// 全部或多数（超过一半）股票取不到才上首页和顶栏；个别取不到时只在数据健康页列出（HealthDomain.Minor）。
// 报出来时带“立即重试”，并写明什么时候会自动再取。Yahoo 明确说没有的（404）插件回 none，不算失败。

import (
	"context"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/store"
)

const (
	usEarningsFailGrace  = 48 * time.Hour // 上次取到在这之内：先沿用，不报
	usEarningsStaleGrace = 72 * time.Hour // 没有失败记录、但这么久没有查过：每日同步没有跑
)

// usEarningsRow 是一只自选个股的一类数据：state 为库里的同步状态。
type usEarningsRow struct {
	key      job.USEarningsKey
	name     string
	state    store.IntlFetchState
	retrying bool
}

// 一行的结论。
const (
	usRowFine     = iota
	usRowKept     // 最近一次没取到，沿用 2 天内取到的
	usRowRetrying // 该报，但正在自动重试
	usRowBad      // 该报
)

func (r usEarningsRow) verdict(now time.Time, scheduleOff bool) int {
	st := r.state
	age := func(stamp string) time.Duration {
		t, err := time.Parse(time.RFC3339, stamp)
		if err != nil {
			return usEarningsStaleGrace + time.Hour
		}
		return now.Sub(t)
	}
	bad := false
	if st.Status == store.IntlFetchFailed {
		if st.LastOKAt != "" && age(st.LastOKAt) < usEarningsFailGrace {
			return usRowKept
		}
		bad = true
	} else {
		bad = !scheduleOff && age(st.CheckedAt) >= usEarningsStaleGrace
	}
	switch {
	case !bad:
		return usRowFine
	case r.retrying:
		return usRowRetrying
	}
	return usRowBad
}

// usEarningsRows 列出自选美股个股的同步状态；ok 为 false 表示这一项不适用（见文件头第一条）。
// 刚加自选、还没有任何记录的不列（加自选时已在后台取一次）。
func (s *Server) usEarningsRows(ctx context.Context) (rows []usEarningsRow, ok bool, err error) {
	src, _, installed := s.us.Source()
	if !installed || s.store == nil {
		return nil, false, nil
	}
	var datasets []string
	if ds.MarketHasCapability(src, ds.MarketCapEvents) {
		datasets = append(datasets, store.IntlDatasetEvents)
	}
	if ds.MarketHasCapability(src, ds.MarketCapEstimates) {
		datasets = append(datasets, store.IntlDatasetEstimates)
	}
	if len(datasets) == 0 {
		return nil, false, nil
	}
	watched, err := s.store.IntlWatched(ctx, store.SecUS)
	if err != nil {
		return nil, true, err
	}
	codes := make([]string, 0, len(watched))
	for _, w := range watched {
		codes = append(codes, w.Code)
	}
	infos := s.usInfos(ctx, codes)
	sync := s.us.Earnings()
	for _, dataset := range datasets {
		states, err := s.store.IntlFetchStates(ctx, job.USMarketID, dataset)
		if err != nil {
			return nil, true, err
		}
		for _, code := range codes {
			st, found := states[code]
			if t := infos[code].Type; !found || t == ds.SecurityIndex || t == ds.SecurityETF {
				continue
			}
			key := job.USEarningsKey{Dataset: dataset, Symbol: code}
			name := infos[code].Name
			if name == "" {
				name = code
			}
			rows = append(rows, usEarningsRow{key: key, name: name, state: st, retrying: sync.Retrying(key)})
		}
	}
	return rows, len(rows) > 0, nil
}

func (s *Server) usEarningsHealth(ctx context.Context, now time.Time) (job.HealthDomain, bool) {
	rows, ok, err := s.usEarningsRows(ctx)
	if err != nil {
		return readFailure(job.HealthDomainUSEarnings, usEarningsHealthLabel, job.HealthGroupOther, err), true
	}
	if !ok {
		return job.HealthDomain{}, false
	}
	return usEarningsDomain(rows, now, s.us.Earnings().NextDaily(ctx), s.opt.ScheduleOff), true
}

const usEarningsHealthLabel = "美股财报日与一致预期"

// usEarningsDomain（纯函数）：next 是下一次每日同步的时刻，scheduleOff 时不会自动跑。
func usEarningsDomain(rows []usEarningsRow, now, next time.Time, scheduleOff bool) job.HealthDomain {
	d := job.HealthDomain{Domain: job.HealthDomainUSEarnings, Label: usEarningsHealthLabel, Group: job.HealthGroupOther, Source: "Yahoo（美股插件）",
		Affects: []string{"首页美股提醒", "美股报价头", "事件日历", "一致预期"}}
	var fine, retrying, bad, everOK int
	names := map[string][]string{} // 数据集 → 该报的证券名
	all, failing := map[string]bool{}, map[string]bool{}
	var kept []string
	var reason, since, latest string
	for _, r := range rows {
		if r.state.LastOKAt > latest {
			latest = r.state.LastOKAt
		}
		all[r.key.Symbol] = true
		v := r.verdict(now, scheduleOff)
		switch v {
		case usRowFine:
			fine++
			continue
		case usRowKept:
			fine++
			if !slices.Contains(kept, r.name) {
				kept = append(kept, r.name)
			}
			continue
		case usRowRetrying:
			retrying++
		default:
			bad++
		}
		if r.state.LastOKAt != "" {
			everOK++
		}
		failing[r.key.Symbol] = true
		names[r.key.Dataset] = append(names[r.key.Dataset], r.name)
		if r.state.Reason != "" {
			reason = r.state.Reason
		}
		if at := r.state.FailedSince; at != "" && (since == "" || at < since) {
			since = at
		}
	}
	if latest != "" {
		if t, err := time.Parse(time.RFC3339, latest); err == nil {
			d.Latest = t.In(ds.Shanghai).Format("2006-01-02 15:04")
		}
	}
	d.Coverage = job.Ratio(fine, len(rows))
	if bad+retrying == 0 {
		d.Status = job.HealthOK
		if len(kept) > 0 {
			d.Detail = laggingSummary(kept, 3) + "：最近一次没取到，沿用上次的，之后每天自动再取"
		}
		return d
	}
	switch {
	case bad+retrying < len(rows):
		d.Status = job.HealthPartial
	case everOK == 0:
		d.Status = job.HealthMissing
	default:
		d.Status = job.HealthStale
	}
	var parts []string
	verb := "取不到："
	if since == "" {
		verb = "没有更新："
	}
	for _, set := range []struct{ key, label string }{{store.IntlDatasetEvents, "财报日"}, {store.IntlDatasetEstimates, "一致预期"}} {
		if n := names[set.key]; len(n) > 0 {
			parts = append(parts, set.label+verb+laggingSummary(n, 3))
		}
	}
	d.Detail = strings.Join(parts, "；")
	if at := bjStamp(since); at != "" {
		d.Detail += "（" + at + " 起失败）"
	} else {
		d.Detail += "（超过 3 天没有同步）"
	}
	if reason != "" {
		d.LastError = &job.HealthError{Plain: reason}
	}
	if bad == 0 { // 全都在自动重试
		d.Syncing = true
		d.Recover = "正在自动重试，最多约半小时；取到后自动恢复"
		return d
	}
	d.Fix = &job.HealthFix{Action: "sync.us-earnings", Label: "立即重试", Estimate: "约 1 分钟"}
	if scheduleOff {
		d.Recover = "服务以 -schedule=false 运行，不会自动再取，请点“立即重试”"
	} else if !next.After(now) { // 今天的每日同步马上就跑
		d.Recover = "也会在几分钟内自动再取"
	} else {
		d.Recover = fmt.Sprintf("也会在北京 %s 自动再取", next.In(ds.Shanghai).Format("01-02 15:04"))
	}
	// 只有个别股票取不到（不超过一半）时只写在数据健康页，不上首页和顶栏：多半是这一只自己的问题，点了重试也消不掉。
	d.Minor = len(failing)*2 <= len(all)
	return d
}

// retryUSEarnings 是“立即重试”：只重试该报的那几项，在同步循环里做，不阻塞请求。
func (s *Server) retryUSEarnings(ctx context.Context) {
	rows, _, err := s.usEarningsRows(ctx)
	if err != nil {
		log.Printf("web: retry us earnings: %v", err)
		return
	}
	var keys []job.USEarningsKey
	for _, r := range rows {
		if r.verdict(s.now(), s.opt.ScheduleOff) == usRowBad {
			keys = append(keys, r.key)
		}
	}
	s.us.Earnings().RetryNow(keys)
}
