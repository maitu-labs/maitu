package job

// 美股日线批量回补（方案 U3：五因子在美股上单独回测要用的长历史）。
//
// 与 USMarket.SyncBars 的区别：日常同步只拉自选与隔夜小卡的最近约 3 年；回补按给定区间拉一批代码的全部历史，
// 只在命令行（mt us-backfill）里对数据副本运行，不进 mt serve。请求纪律（方案 10.2 第 5 条）：
//   - 逐只拉，两只之间隔 Pace（默认 15 秒；每只两次插件调用：日线与公司行动），让插件对上游保持每分钟个位数请求；
//   - 日线或公司行动任何一次失败、或 Check 报告上游异常（例如 Yahoo 失败后插件改用了备用源），这只算失败、不入库，
//     并触发熔断：暂停 Cooldown（默认 10 分钟）再继续；连续熔断 MaxTrips 次（默认 3）就整批停止；
//   - 公司行动拿不到时整只不入库：没有拆股记录的不复权日线会把拆股读成暴跌。

import (
	"context"
	"errors"
	"fmt"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
)

// USBackfillOptions 是回补参数（零值用默认）。
type USBackfillOptions struct {
	From, To string        // 美东当地日期区间（含）
	Pace     time.Duration // 两只之间的间隔，默认 15 秒
	Cooldown time.Duration // 熔断后暂停多久，默认 10 分钟
	MaxTrips int           // 连续熔断几次后整批停止，默认 3
	// Check 在每只取完后调用：返回错误表示上游异常（这只不入库并熔断）。可为 nil。
	Check func(ctx context.Context) error
	// Done 在每只成功入库后调用（命令行用它记进度，断点续跑）。可为 nil。
	Done func(symbol string, bars int)
	Logf func(format string, args ...any)
	// sleep 供单测替换；nil 时按真实时间等待。
	sleep func(ctx context.Context, d time.Duration) error
}

// USBackfillResult 是回补结果。
type USBackfillResult struct {
	OK      []string          `json:"ok"`
	Failed  map[string]string `json:"failed"`            // 代码 → 原因
	Aborted string            `json:"aborted,omitempty"` // 整批停止的原因
}

func (o USBackfillOptions) norm() USBackfillOptions {
	if o.Pace <= 0 {
		o.Pace = 15 * time.Second
	}
	if o.Cooldown <= 0 {
		o.Cooldown = 10 * time.Minute
	}
	if o.MaxTrips <= 0 {
		o.MaxTrips = 3
	}
	if o.Logf == nil {
		o.Logf = func(string, ...any) {}
	}
	if o.sleep == nil {
		o.sleep = func(ctx context.Context, d time.Duration) error {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(d):
				return nil
			}
		}
	}
	return o
}

// USBackfill 逐只回补 symbols 在 [From, To] 的不复权日线与拆股分红。
func USBackfill(ctx context.Context, st *store.Store, src ds.MarketSource, name string, symbols []string, opt USBackfillOptions) USBackfillResult {
	o := opt.norm()
	res := USBackfillResult{Failed: map[string]string{}}
	if _, err := time.Parse(time.DateOnly, o.From); err != nil {
		res.Aborted = "起始日期不合法"
		return res
	}
	if _, err := time.Parse(time.DateOnly, o.To); err != nil || o.To < o.From {
		res.Aborted = "结束日期不合法"
		return res
	}
	trips := 0
	for i, sym := range symbols {
		if i > 0 {
			if err := o.sleep(ctx, o.Pace); err != nil {
				res.Aborted = err.Error()
				return res
			}
		}
		n, err := usBackfillOne(ctx, st, src, name, sym, o)
		if err == nil {
			trips = 0
			res.OK = append(res.OK, sym)
			o.Logf("%s：%d 根（%d / %d）", sym, n, i+1, len(symbols))
			if o.Done != nil {
				o.Done(sym, n)
			}
			continue
		}
		if ctx.Err() != nil {
			res.Aborted = ctx.Err().Error()
			return res
		}
		res.Failed[sym] = err.Error()
		if errors.Is(err, ds.ErrNotSupported) {
			res.Aborted = fmt.Sprintf("插件 %s 不提供美股日线或公司行动", name)
			return res
		}
		trips++
		o.Logf("%s 失败（%v），熔断第 %d 次", sym, err, trips)
		if trips >= o.MaxTrips {
			res.Aborted = fmt.Sprintf("连续 %d 次失败，整批停止（最后一次：%s %v）", trips, sym, err)
			return res
		}
		if err := o.sleep(ctx, o.Cooldown); err != nil {
			res.Aborted = err.Error()
			return res
		}
	}
	return res
}

func usBackfillOne(ctx context.Context, st *store.Store, src ds.MarketSource, name, sym string, o USBackfillOptions) (int, error) {
	cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	bars, err := src.DailyBars(cctx, USMarketID, sym, o.From, o.To, "none")
	if err != nil {
		return 0, fmt.Errorf("日线：%w", err)
	}
	if len(bars) == 0 {
		return 0, errors.New("日线为空")
	}
	actions, err := src.Actions(cctx, USMarketID, sym, o.From)
	if err != nil {
		return 0, fmt.Errorf("公司行动：%w", err)
	}
	if o.Check != nil {
		if err := o.Check(ctx); err != nil {
			return 0, err
		}
	}
	rows := make([]store.IntlBar, 0, len(bars))
	for _, b := range bars {
		rows = append(rows, store.IntlBar{Date: b.Date, Open: b.Open, High: b.High, Low: b.Low, Close: b.Close, Volume: b.Volume, Amount: b.Amount})
	}
	n, err := st.UpsertIntlBars(ctx, USMarketID, sym, "plugin:"+name, rows)
	if err != nil {
		return 0, err
	}
	if _, err := st.UpsertIntlActions(ctx, USMarketID, sym, "plugin:"+name, mergeActions(actions)); err != nil {
		return 0, err
	}
	return n, nil
}
