package job

// v8-G3（G3b，方案 4.4、6.3 G3）：美股季度财务的每周同步。
//
//   - 范围：美股自选里的个股（清单里标成 index、etf 的不问：指数和 ETF 没有财报）；
//   - 节奏：每分钟最多取一只（插件对东财 F10 的限速是每分钟 6 次，宿主这样远低于它），美股常规时段不取
//     （插件只有一个进程，别挡住盘中报价）；同一只取到后 7 天内不再取；
//   - 插件回 -32003（上游慢，插件已在后台继续取）或 -32029：记 pending，5 分钟后再问，连续 usFinMaxPending 次仍没有就记 failed；
//   - 其他错误记 failed（带原因），6 小时后再试；插件答空列表记 none（ETF、东财查不到的类股，如 BRK.B），7 天后再看一次；
//   - 取到的行整只替换写进 intl_financial；空结果和失败都保留上一次的行（页面写明取数日期）；
//   - 插件还是 0.1.1（没声明 financials 能力）时什么都不写，1 小时后再看插件是否升级。
// 状态记在 intl_fetch_state（dataset='financials'），页面据此写“取数时间”和取不到的原因。
// 新加自选时由 FetchOnWatch 补取一次（-schedule=false 的实例也会补）；打开不在自选里的个股页时由 EnsureOnOpen 补取（us_financials_open.go）。

import (
	"context"
	"errors"
	"log"
	"slices"
	"strconv"
	"sync"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/plugin/ext"
	"market-thermometer/internal/store"
)

const (
	// USFinancialsLimit 是一次请求的行数（单季与全年合计，插件上限 12）：12 行约 8–9 个单季，页面显示最近 4–8 个。
	USFinancialsLimit = 12
	usFinRefresh      = 7 * 24 * time.Hour // 取到（或确认没有）后多久再取
	usFinPendingRetry = 5 * time.Minute    // -32003 / -32029 后多久再问
	usFinFailedRetry  = 6 * time.Hour      // 其他失败后多久再试
	usFinMaxPending   = 6                  // 连续几次 pending 后记成 failed
	usFinUnsupported  = time.Hour          // 插件不提供季度财务时，多久再看一次（插件可能已升级）
	usFinCallTimeout  = 10 * time.Second   // 单次调用（插件 3 秒内先答缓存或 -32003）
)

// USFinancials 是美股季度财务的同步服务（每周任务与新加自选时的补取共用）。
type USFinancials struct {
	st    *store.Store
	us    *USMarket
	now   func() time.Time
	logf  func(string, ...any)
	every time.Duration // 检查间隔（零值 1 分钟）
	// source 可在测试中替换；默认取 us.Source()。
	source func() (ds.MarketSource, string, bool)

	mu               sync.Mutex
	pending          map[string]int // 代码 → 连续 pending 次数（取到、确认没有或记 failed 后清零）
	unsupportedUntil time.Time
	running          bool
	open             usFinOpenState // 打开非自选个股时的按需补取（us_financials_open.go）
	openGap          time.Duration  // 按需补取两次之间的间隔（零值 usFinOpenGap，测试改短）
}

// NewUSFinancials 创建季度财务同步服务。
func NewUSFinancials(st *store.Store, us *USMarket) *USFinancials {
	f := &USFinancials{st: st, us: us, now: time.Now, logf: log.Printf, pending: map[string]int{}}
	f.source = func() (ds.MarketSource, string, bool) { return f.us.Source() }
	return f
}

var usFinShared sync.Map // *USMarket → *USFinancials

// SharedUSFinancials 返回这个美股服务对应的唯一同步对象：每周任务与新加自选时的补取共用（共享 pending 计数与“插件不支持”的退避）。
func SharedUSFinancials(st *store.Store, us *USMarket) *USFinancials {
	if f, ok := usFinShared.Load(us); ok {
		return f.(*USFinancials)
	}
	f, _ := usFinShared.LoadOrStore(us, NewUSFinancials(st, us))
	return f.(*USFinancials)
}

// Run 每分钟检查一次，到期的取一只。
func (f *USFinancials) Run(ctx context.Context) {
	every := f.every
	if every <= 0 {
		every = time.Minute
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		f.RunOnce(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// RunOnce 取一只到期的自选美股，返回取的代码（没有到期的、常规时段、插件不提供时返回空串）。
func (f *USFinancials) RunOnce(ctx context.Context) string {
	src, _, ok := f.source()
	if !ok || f.st == nil {
		return ""
	}
	now := f.now()
	f.mu.Lock()
	if f.running || now.Before(f.unsupportedUntil) {
		f.mu.Unlock()
		return ""
	}
	f.running = true
	f.mu.Unlock()
	defer func() { f.mu.Lock(); f.running = false; f.mu.Unlock() }()
	if f.us != nil && f.us.InRegularSession(ctx, now) {
		return ""
	}
	syms, err := f.candidates(ctx)
	if err != nil || len(syms) == 0 {
		return ""
	}
	states, err := f.st.IntlFetchStates(ctx, USMarketID, store.IntlFinancialsDataset)
	if err != nil {
		return ""
	}
	for _, sym := range syms {
		st, has := states[sym]
		if !has || f.due(st, now) {
			f.fetch(ctx, src, sym)
			return sym
		}
	}
	return ""
}

// candidates 返回美股自选里的个股（去掉清单里标成指数、ETF 的；清单里还没有的照常问，插件答空就记 none）。
func (f *USFinancials) candidates(ctx context.Context) ([]string, error) {
	watched, err := f.st.IntlWatched(ctx, store.SecUS)
	if err != nil {
		return nil, err
	}
	codes := make([]string, 0, len(watched))
	for _, w := range watched {
		if store.IsIntlSymbol(w.Code) && !slices.Contains(codes, w.Code) {
			codes = append(codes, w.Code)
		}
	}
	secs, err := f.st.IntlSecuritiesBySymbols(ctx, USMarketID, codes)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(codes, func(c string) bool { return !usHasFinancials(secs[c].Type) }), nil
}

// usHasFinancials：指数、ETF 没有季度财务（清单类型为空时按个股处理，插件答空再记 none）。
func usHasFinancials(secType string) bool {
	return secType != "index" && secType != "etf"
}

// due 判断一只已有状态的代码是否到了该再取的时候。
func (f *USFinancials) due(st store.IntlFetchState, now time.Time) bool {
	checked := parseRFC3339(st.CheckedAt)
	// 这几次插件回的是 -32003（后台在取）：不论表里原来是什么状态，都按 pending 的节奏隔 5 分钟再问。
	// 原来是 failed 的，pending 时状态仍是 failed（last_ok_at 也不动），所以先看内存里的计数。
	f.mu.Lock()
	n := f.pending[st.Symbol]
	f.mu.Unlock()
	if n > 0 || st.Status == store.IntlFetchPending {
		return now.Sub(checked) >= usFinPendingRetry
	}
	switch st.Status {
	case store.IntlFetchOK, store.IntlFetchNone:
		last := parseRFC3339(st.LastOKAt)
		if last.IsZero() {
			last = checked
		}
		return now.Sub(last) >= usFinRefresh
	case store.IntlFetchFailed:
		return now.Sub(checked) >= usFinFailedRetry
	}
	return true
}

func parseRFC3339(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

// fetch 取一只并写库，返回写下的状态（插件不提供季度财务时返回空串，不写状态）。
func (f *USFinancials) fetch(ctx context.Context, src ds.MarketSource, sym string) string {
	rows, err := f.call(ctx, src, sym)
	now := f.now()
	if ctx.Err() != nil {
		return "" // 关停：不把取消记成失败
	}
	switch {
	case errors.Is(err, ds.ErrNotSupported):
		f.mu.Lock()
		f.unsupportedUntil = now.Add(usFinUnsupported)
		f.mu.Unlock()
		return ""
	case err != nil && usFinRetryable(err):
		f.mu.Lock()
		f.pending[sym]++
		n := f.pending[sym]
		if n >= usFinMaxPending {
			delete(f.pending, sym)
		}
		f.mu.Unlock()
		if n >= usFinMaxPending {
			reason := "插件连续 " + strconv.Itoa(n) + " 次没取到（" + usFinErrReason(err) + "）"
			f.logf("美股季度财务 %s：%s；原文：%v", sym, reason, err)
			_ = f.st.SetIntlFetchState(ctx, USMarketID, sym, store.IntlFinancialsDataset, store.IntlFetchFailed, reason, "", now)
			return store.IntlFetchFailed
		}
		_ = f.st.SetIntlFetchState(ctx, USMarketID, sym, store.IntlFinancialsDataset, store.IntlFetchPending, "", "", now)
		return store.IntlFetchPending
	case err != nil:
		f.clearPending(sym)
		f.logf("美股季度财务 %s 取失败：%v", sym, err)
		_ = f.st.SetIntlFetchState(ctx, USMarketID, sym, store.IntlFinancialsDataset, store.IntlFetchFailed, usFinErrReason(err), "", now)
		return store.IntlFetchFailed
	}
	f.clearPending(sym)
	if len(rows) == 0 {
		_ = f.st.SetIntlFetchState(ctx, USMarketID, sym, store.IntlFinancialsDataset, store.IntlFetchNone, "", "", now)
		return store.IntlFetchNone
	}
	if err := f.st.ReplaceIntlFinancials(ctx, USMarketID, sym, rows, now); err != nil {
		f.logf("美股季度财务 %s 写库失败：%v", sym, err)
		_ = f.st.SetIntlFetchState(ctx, USMarketID, sym, store.IntlFinancialsDataset, store.IntlFetchFailed, "本机写库失败", "", now)
		return store.IntlFetchFailed
	}
	if q := countQuarters(rows); q < 2 {
		// 留痕：插件给了数据，但单季不到 2 期（宿主清洗时丢掉了分不清口径的行，或上游本来就少），页面不出现财务表
		f.logf("美股季度财务 %s：插件返回 %d 行，其中单季 %d 期（少于 2 期，页面不显示）", sym, len(rows), q)
	}
	_ = f.st.SetIntlFetchState(ctx, USMarketID, sym, store.IntlFinancialsDataset, store.IntlFetchOK, "", "", now)
	return store.IntlFetchOK
}

// call 调一次插件的 financials.quarterly。后台协程里调用：适配器 panic 时只把这一只记成失败，不带崩进程。
func (f *USFinancials) call(ctx context.Context, src ds.MarketSource, sym string) (rows []ds.MarketFinancial, err error) {
	defer func() {
		if r := recover(); r != nil {
			f.logf("美股季度财务 %s：调用插件时内部错误：%v", sym, r)
			rows, err = nil, errors.New("插件适配器内部错误")
		}
	}()
	cctx, cancel := context.WithTimeout(ctx, usFinCallTimeout)
	defer cancel()
	return src.Financials(cctx, USMarketID, sym, USFinancialsLimit)
}

func (f *USFinancials) clearPending(sym string) {
	f.mu.Lock()
	delete(f.pending, sym)
	f.mu.Unlock()
}

func countQuarters(rows []ds.MarketFinancial) int {
	n := 0
	for _, r := range rows {
		if r.PeriodType == ds.PeriodQuarter {
			n++
		}
	}
	return n
}

// usFinErrReason 把失败原因换成固定的白话（进库、上页面）；插件原文只进日志（调用处 logf），不上页面。
func usFinErrReason(err error) string {
	switch {
	case errors.Is(err, ext.ErrUpstreamDown):
		return "插件的上游暂时不可用"
	case errors.Is(err, ext.ErrRateLimited):
		return "插件的上游限流"
	case errors.Is(err, ext.ErrNotConfigured):
		return "美股插件未配置"
	case errors.Is(err, ext.ErrUnauthorized):
		return "美股插件未获授权"
	case errors.Is(err, context.DeadlineExceeded):
		return "美股插件超时没有回应"
	}
	return "美股插件没有取到季度财务"
}

// usFinRetryable：插件说上游慢（-32003，已在后台继续取）、限流（-32029）或本次调用超时，过几分钟再问就可能有。
func usFinRetryable(err error) bool {
	return errors.Is(err, ext.ErrUpstreamDown) || errors.Is(err, ext.ErrRateLimited) || errors.Is(err, context.DeadlineExceeded)
}

// FetchOnWatch 在新加自选后补取一次季度财务（-schedule=false 的实例也会补）：指数、ETF 不取；7 天内取到过（或确认没有）的不取；
// 插件回 -32003 时（东财 F10 慢，插件已在后台继续取）隔 interval 再问，最多 tries 次。ctx 取消即停。
func (f *USFinancials) FetchOnWatch(ctx context.Context, sym string, interval time.Duration, tries int) string {
	src, _, ok := f.source()
	if !ok || f.st == nil || !store.IsIntlSymbol(sym) {
		return ""
	}
	if secs, err := f.st.IntlSecuritiesBySymbols(ctx, USMarketID, []string{sym}); err == nil && !usHasFinancials(secs[sym].Type) {
		return ""
	}
	if st, has, err := f.st.IntlFetchStateOf(ctx, USMarketID, sym, store.IntlFinancialsDataset); err == nil && has &&
		(st.Status == store.IntlFetchOK || st.Status == store.IntlFetchNone) && !f.due(st, f.now()) {
		return st.Status
	}
	status := ""
	for i := range max(tries, 1) {
		if i > 0 {
			select {
			case <-ctx.Done():
				return status
			case <-time.After(interval):
			}
		}
		if status = f.fetch(ctx, src, sym); status != store.IntlFetchPending {
			return status
		}
	}
	return status
}
