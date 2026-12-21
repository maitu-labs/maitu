package job

// v8-G2（方案 4.5、C2）：美股估值快照。
//
//   - 报价头：Valuation 调插件的 fundamentals.snapshot（腾讯口径），宿主缓存 10 分钟；同一只同时来的请求只问一次插件
//     （插件只有一个进程，估值慢了不能多次排在报价前面）。插件出错时有上次的值就返回上次的值并标 stale；
//   - 每日快照：美股日线同步写完成之后，对自选美股按 maxBatch 分批调一次，写进 intl_valuation（只存不显示）。
//     不在美股常规时段跑；失败不影响日线的完成标记、不进同步错误，30 分钟后重试，同一定稿日最多 3 轮；
//     插件没声明 fundamentals 能力时直接记完成。
//
// 插件给的股息率已经是百分数（0.33 表示 0.33%），宿主不再乘 100。
// 币种：协议的 fundamentals.snapshot 没有币种字段，us-market 给的市值是美元；接口按清单里这只证券的币种标单位（见 web/us_valuation.go）。
// 以后接港股等别的市场包时，要先给协议和 intl_valuation 加币种，不能沿用“美元”。
// 插件取不到时只在 24 小时内返回上次的值（标 stale），再旧就整条不出现，免得几天前的市值一直挂在报价头上。腾讯对缺失的字段也可能写 0：
// 市值、PB、股息率不是正数时当作没有；PE(TTM) 为 0 当作没有，负数当作“亏损”（不把负数交给页面）。

import (
	"context"
	"errors"
	"math"
	"slices"
	"sync"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"

	"golang.org/x/sync/singleflight"
)

const (
	settingUSValuationDone = "us.sync.valuation.done" // 已写估值快照的美东定稿日期
	usValuationTTL         = 10 * time.Minute
	usValuationTimeout     = 6 * time.Second
	usValuationRetry       = 30 * time.Minute
	usValuationStaleMax    = 24 * time.Hour // 插件取不到时，上次的值最多用多久
	usValuationMaxRounds   = 3
	// USValuationSource 是估值的口径（插件 us-market 的 fundamentals.snapshot 取自腾讯批量报价）。
	USValuationSource = "tencent"
)

// USValuation 是一只美股的估值快照；缺的字段为 nil。Loss 表示 PE(TTM) 为负（亏损），此时 PeTTM 为 nil。
type USValuation struct {
	Symbol           string    `json:"symbol"`
	MarketCap        *float64  `json:"marketCap"` // 美元
	PeTTM            *float64  `json:"peTtm"`
	Loss             bool      `json:"loss,omitempty"`
	PB               *float64  `json:"pb"`
	DividendYieldPct *float64  `json:"dividendYieldPct"` // 百分数
	AsOf             string    `json:"asOf,omitempty"`   // 插件给的数据日期（美东）
	Source           string    `json:"source"`
	FetchedAt        time.Time `json:"fetchedAt"`
	Stale            bool      `json:"stale,omitempty"` // 插件这次取不到，返回的是上次取到的
}

// Empty 表示四项都没有（指数、插件没给）。
func (v USValuation) Empty() bool {
	return v.MarketCap == nil && v.PeTTM == nil && !v.Loss && v.PB == nil && v.DividendYieldPct == nil
}

type usValCached struct {
	v  USValuation
	at time.Time
}

// usValState 挂在 USMarket 上：报价头估值的缓存与每日快照的重试状态。
type usValState struct {
	mu      sync.Mutex
	cache   map[string]usValCached
	group   singleflight.Group
	final   string // 每日快照失败轮数所属的定稿日
	fails   int
	retryAt time.Time
}

func posOrNil(v *float64) *float64 {
	if v == nil || !(*v > 0) || math.IsInf(*v, 0) {
		return nil
	}
	x := *v
	return &x
}

// usValuationFrom 把插件返回的一条整理成页面能直接用的口径（见文件头）。
func usValuationFrom(f ds.MarketFundamental, now time.Time) USValuation {
	v := USValuation{Symbol: f.Symbol, MarketCap: posOrNil(f.MarketCap), PB: posOrNil(f.PB), DividendYieldPct: posOrNil(f.DividendYield),
		Source: USValuationSource, FetchedAt: now}
	if f.PeTTM != nil && !math.IsNaN(*f.PeTTM) && !math.IsInf(*f.PeTTM, 0) {
		switch pe := *f.PeTTM; {
		case pe > 0:
			v.PeTTM = &pe
		case pe < 0:
			v.Loss = true
		}
	}
	if _, err := time.Parse(time.DateOnly, f.AsOf); err == nil {
		v.AsOf = f.AsOf
	}
	return v
}

// Valuation 返回一只美股的估值快照（缓存 10 分钟）。ok=false 表示插件没给这只的任何一项（指数、代码不认识）。
// 没装插件时返回 ErrUSNotInstalled（不返回缓存：插件停用后报价头这一条要消失）；插件不提供估值时返回 ds.ErrNotSupported。
func (u *USMarket) Valuation(ctx context.Context, sym string) (USValuation, bool, error) {
	src, _, ok := u.Source()
	if !ok {
		return USValuation{}, false, ErrUSNotInstalled
	}
	now := u.now()
	u.val.mu.Lock()
	c, hit := u.val.cache[sym]
	u.val.mu.Unlock()
	if hit && now.Sub(c.at) < usValuationTTL && now.Sub(c.at) >= 0 {
		return c.v, !c.v.Empty(), nil
	}
	res, err, _ := u.val.group.Do(sym, func() (any, error) {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), usValuationTimeout)
		defer cancel()
		items, err := src.Fundamentals(cctx, USMarketID, []string{sym})
		if err != nil {
			return nil, err
		}
		v := USValuation{Symbol: sym, Source: USValuationSource, FetchedAt: now}
		for _, f := range items {
			if f.Symbol == sym {
				v = usValuationFrom(f, now)
			}
		}
		u.val.mu.Lock()
		if u.val.cache == nil || len(u.val.cache) > 500 {
			u.val.cache = map[string]usValCached{}
		}
		u.val.cache[sym] = usValCached{v: v, at: now}
		u.val.mu.Unlock()
		return v, nil
	})
	if err != nil {
		if hit && !errors.Is(err, ds.ErrNotSupported) && !c.v.Empty() && now.Sub(c.at) <= usValuationStaleMax {
			stale := c.v
			stale.Stale = true
			return stale, true, nil
		}
		return USValuation{}, false, err
	}
	v := res.(USValuation)
	return v, !v.Empty(), nil
}

// syncValuations 在日线同步写完成之后做每日估值快照（RunOnce 调用；见文件头）。返回是否做了（测试用）。
func (u *USMarket) syncValuations(ctx context.Context, src ds.MarketSource, name, final string, inSession bool) bool {
	if inSession {
		return false
	}
	if done, _ := u.st.Setting(ctx, settingUSValuationDone); done == final {
		return false
	}
	if bars, _ := u.st.Setting(ctx, settingUSBarsDone); bars != final {
		return false // 日线还没写完成：估值快照排在它后面
	}
	now := u.now()
	u.val.mu.Lock()
	if u.val.final != final {
		u.val.final, u.val.fails, u.val.retryAt = final, 0, time.Time{}
	}
	wait := now.Before(u.val.retryAt)
	u.val.mu.Unlock()
	if wait {
		return false
	}
	n, err := u.SnapshotValuations(ctx, src, final)
	if err == nil || errors.Is(err, ds.ErrNotSupported) {
		_ = u.st.SetSetting(ctx, settingUSValuationDone, final)
		return true
	}
	u.val.mu.Lock()
	u.val.fails++
	fails := u.val.fails
	u.val.retryAt = now.Add(usValuationRetry)
	u.val.mu.Unlock()
	u.logf("美股估值快照（插件 %s，美东 %s）：写了 %d 只，失败：%v（第 %d 轮）", name, final, n, err, fails)
	if fails >= usValuationMaxRounds {
		_ = u.st.SetSetting(ctx, settingUSValuationDone, final) // 当天放弃，下一个定稿日再试
	}
	return true
}

// SnapshotValuations 对自选美股取一次估值写进 intl_valuation（日期用插件给的美东日期，没给用定稿日；不往前夹）。
// 有一批失败时继续写其余批次，返回写入只数与第一个错误。
func (u *USMarket) SnapshotValuations(ctx context.Context, src ds.MarketSource, final string) (int, error) {
	watched, err := u.st.IntlWatched(ctx, store.SecUS)
	if err != nil {
		return 0, err
	}
	var syms []string
	for _, w := range watched {
		if store.IsIntlSymbol(w.Code) && !slices.Contains(syms, w.Code) {
			syms = append(syms, w.Code)
		}
	}
	if len(syms) == 0 {
		return 0, nil
	}
	now := u.now()
	batch := ds.MarketBatch(src)
	var rows []store.IntlValuation
	var firstErr error
	for start := 0; start < len(syms); start += batch {
		chunk := syms[start:min(start+batch, len(syms))]
		cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		items, err := src.Fundamentals(cctx, USMarketID, chunk)
		cancel()
		if err != nil {
			if errors.Is(err, ds.ErrNotSupported) {
				return 0, err
			}
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		for _, f := range items {
			v := usValuationFrom(f, now)
			if v.Empty() {
				continue
			}
			// 日期用插件给的美东日期（最后一笔成交的那天）；不夹到定稿日：定稿前跑的那次记在当天，定稿后再跑一次覆盖成收盘值
			d := v.AsOf
			if d == "" {
				d = final
			}
			pe := v.PeTTM
			if v.Loss && f.PeTTM != nil {
				x := *f.PeTTM
				pe = &x // 快照里亏损照存负数，以后算分位时区分
			}
			rows = append(rows, store.IntlValuation{Symbol: f.Symbol, Date: d, MarketCap: v.MarketCap, PeTTM: pe, PB: v.PB,
				DividendYield: v.DividendYieldPct, Source: USValuationSource})
		}
	}
	n, err := u.st.UpsertIntlValuations(ctx, USMarketID, rows)
	if err != nil {
		return n, err
	}
	return n, firstErr
}
