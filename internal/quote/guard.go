package quote

import (
	"context"
	"log"
	"math"
	"strings"
	"sync"
	"time"
)

// RefCloser 返回一只个股或场内基金在本地日线里最近一根的收盘价与日期（YYYY-MM-DD）；没有日线时 close 为 0。
// 查询出错时返回 err（不缓存，下一轮重查）。
// 引擎用它核对行情源的价格单位：源把价格放大 10 倍（2026-12-21 通达信场内基金）之类的错误，单看源自己的昨收发现不了。
type RefCloser func(ctx context.Context, k Key) (close float64, date string, err error)

// refMaxAge：本地日线最后一根离今天超过这么多天（长期停牌、数据没同步）就不拿它核对，避免误杀复牌行情。
const refMaxAge = 15 * 24 * time.Hour

// 合理范围：
//   - 源给的昨收 / 本地最近收盘：除权除息只会让昨收变低（送转 10 转 30 也只到 1/4），不会高于本地收盘的 1.5 倍、也不会低于 1/15；
//     本地日线落后 n 个交易日时（同步晚了），中间可能连续涨停或跌停，上下限再按涨跌幅限制放宽 n 次（见 SanePriceAged），
//     但上限最多放到 5 倍、下限最低到 1/50：再宽就拦不住 10 倍（或 1/10）的单位错了；
//   - 现价 / 昨收：A 股涨跌幅限制最宽 ±30%（北交所），新股上市前 5 日不设限但本地还没有日线（不核对）；留足余量按 0.5–2 倍。
const (
	refPreHigh   = 1.5
	refPreLow    = 1.0 / 15
	refPreCap    = 5.0      // 放宽后的昨收上限封顶：低于 10 倍，单位错 ×10 总能拦住
	refPreFloor  = 1.0 / 50 // 放宽后的昨收下限保底
	refPriceLow  = 0.5
	refPriceHigh = 2.0
)

type refEntry struct {
	lag   int
	day   string // 查询那天（北京时间日期），每天重查一次
	close float64
	date  string
	ok    bool
}

// refInfo 是核对用的参考：本地最近收盘、落后的交易日数与该证券的涨跌幅限制。
type refInfo struct {
	close float64
	lag   int
	limit float64
}

// priceGuard 缓存每只证券的本地参考收盘，并记录被拒的快照。
type priceGuard struct {
	ref          RefCloser
	isTradingDay func(context.Context, string) bool

	mu       sync.Mutex
	cache    map[Key]refEntry
	logged   map[Key]string // 当天已写过日志的证券，避免刷屏
	rejected map[string]int // 源名 → 当天被拒笔数
	lastBad  string         // 最近一次被拒的说明（状态接口展示）
	day      string
}

func newPriceGuard(ref RefCloser) *priceGuard {
	return &priceGuard{ref: ref, cache: map[Key]refEntry{}, logged: map[Key]string{}, rejected: map[string]int{}}
}

// refClose 取参考收盘（同一天内缓存；查询在锁外进行）。
func (g *priceGuard) refClose(k Key, now time.Time) (refInfo, bool) {
	if g == nil || g.ref == nil || k.Kind == KindIndex {
		return refInfo{}, false
	}
	day := tradingDate(now)
	g.mu.Lock()
	e, hit := g.cache[k]
	g.mu.Unlock()
	if !hit || e.day != day {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		c, d, err := g.ref(ctx, k)
		if err != nil {
			return refInfo{}, false // 查询出错：这一轮不核对，也不缓存
		}
		e = refEntry{day: day, close: c, date: d, ok: c > 0}
		if at, err := time.ParseInLocation(time.DateOnly, d, Shanghai); e.ok && err == nil && now.Sub(at) <= refMaxAge {
			e.lag = MissingSessions(d, now, func(day time.Time) bool {
				if g.isTradingDay == nil {
					return day.Weekday() != time.Saturday && day.Weekday() != time.Sunday
				}
				return g.isTradingDay(ctx, day.Format(time.DateOnly))
			})
		}
		g.mu.Lock()
		g.cache[k] = e
		g.mu.Unlock()
	}
	if !e.ok {
		return refInfo{}, false
	}
	at, err := time.ParseInLocation("2006-01-02", e.date, Shanghai)
	if err != nil || now.Sub(at) > refMaxAge {
		return refInfo{}, false
	}
	return refInfo{close: e.close, lag: e.lag, limit: DailyLimit(k.Market(), k.Symbol())}, true
}

// DailyLimit 返回一只个股或场内基金的日涨跌幅限制（小数）：北交所 30%，创业板（30 开头）与科创板（688/689）20%，
// 其余（主板、场内基金）10%。主板 ST 在 2026-07-06 前是 5%，按 10% 算只会更宽松，不会误拦。
func DailyLimit(market uint8, code string) float64 {
	switch {
	case market == MarketBJ:
		return 0.30
	case strings.HasPrefix(code, "30"), strings.HasPrefix(code, "688"), strings.HasPrefix(code, "689"):
		return 0.20
	}
	return 0.10
}

// MissingSessions 返回本地日线最后一根（refDate）之后、今天之前还缺几个交易日：refDate 是上一个交易日时为 0。
func MissingSessions(refDate string, now time.Time, open func(time.Time) bool) int {
	ref, err := time.ParseInLocation("2006-01-02", refDate, Shanghai)
	if err != nil {
		return 0
	}
	today := now.In(Shanghai)
	end := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, Shanghai)
	n := 0
	for d := ref.AddDate(0, 0, 1); d.Before(end); d = d.AddDate(0, 0, 1) {
		if open(d) {
			n++
		}
	}
	return n
}

// SanePrice 判断一笔实时价格是否可信（对外复用：凡是要拿实时价写日线、算持仓估值的地方都应先过这一关）。
// price、preClose 为行情源给的现价与昨收（preClose 可为 0），refClose 为本地日线最近一根的不复权收盘（≤0 时不核对）。
// 不可信时返回 false 与原因：“昨收偏离本地收盘”（如单位错放大 10 倍）或“现价偏离昨收”。
func SanePrice(price, preClose, refClose float64) (bool, string) {
	return SanePriceAged(price, preClose, refClose, 0, 0)
}

// SanePriceAged 与 SanePrice 相同，但考虑本地日线落后：lag 为本地最近收盘之后、今天之前缺的交易日数（MissingSessions），
// limit 为日涨跌幅限制（DailyLimit）。昨收的上下限按 (1±limit)^lag 放宽，连板股在本地日线晚同步几天时不会被误拦；
// 放宽后上限封顶 5 倍、下限保底 1/50，所以无论落后几天、哪个板块，单位错 ×10 都能拦住；
// 代价是本地日线落后很多天时，累计涨幅超过 5 倍的真实行情会被判为“报价待核”，等收盘同步更新本地日线后恢复。
func SanePriceAged(price, preClose, refClose float64, lag int, limit float64) (bool, string) {
	ref := refClose
	if !(ref > 0) || !(price > 0) {
		return true, ""
	}
	high, low := refPreHigh, refPreLow
	if lag > 0 && limit > 0 {
		high = min(refPreCap, high*math.Pow(1+limit, float64(lag)))
		low = max(refPreFloor, low*math.Pow(1-limit, float64(lag)))
	}
	pre := preClose
	if pre > 0 && (pre > ref*high || pre < ref*low) {
		return false, "昨收偏离本地收盘"
	}
	if !(pre > 0) {
		pre = ref
	}
	if r := price / pre; r < refPriceLow || r > refPriceHigh {
		return false, "现价偏离昨收"
	}
	return true, ""
}

// filter 去掉价格不合理的快照（交给下一个源补），把去掉的证券与其参考收盘记进 rejected。
func (g *priceGuard) filter(src string, got map[Key]Quote, now time.Time, rejected map[Key]float64) {
	if g == nil || g.ref == nil {
		return
	}
	for k, q := range got {
		ref, ok := g.refClose(k, now)
		if !ok {
			continue
		}
		if fine, why := SanePriceAged(q.Price, q.PreClose, ref.close, ref.lag, ref.limit); !fine {
			delete(got, k)
			rejected[k] = ref.close
			g.note(src, k, q, ref.close, why, now)
		}
	}
}

// suspectQuote 是所有源的价格都不合理时推给页面的占位快照：不带任何价格（页面不显示错价），
// 昨收用本地收盘，Suspect 标记让页面写明“报价待核”。
func suspectQuote(k Key, ref float64, now time.Time) Quote {
	at := now.In(Shanghai)
	return Quote{Kind: k.Kind, Code: k.Code, PreClose: ref, Date: at.Format("2006-01-02"), Time: at.Format("2006-01-02 15:04:05"), Suspect: true}
}

func (g *priceGuard) note(src string, k Key, q Quote, ref float64, why string, now time.Time) {
	day := tradingDate(now)
	g.mu.Lock()
	if g.day != day {
		g.day, g.rejected, g.logged = day, map[string]int{}, map[Key]string{}
	}
	g.rejected[src]++
	g.lastBad = time.Now().In(Shanghai).Format("15:04:05") + " " + src + " " + k.String() + " " + why
	first := g.logged[k] != day
	g.logged[k] = day
	g.mu.Unlock()
	if first {
		log.Printf("行情源异常：%s %s %s（现价 %.4f、昨收 %.4f，本地最近收盘 %.4f），不采用该笔，改用下一个源", src, k, why, q.Price, q.PreClose, ref)
	}
}

// GuardStatus 是价格护栏状态（GET /api/quote/status）。
type GuardStatus struct {
	Rejected map[string]int `json:"rejected,omitempty"` // 源名 → 今天被拒的快照笔数
	Last     string         `json:"last,omitempty"`
}

func (g *priceGuard) status(now time.Time) GuardStatus {
	if g == nil {
		return GuardStatus{}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.day != tradingDate(now) {
		return GuardStatus{}
	}
	out := GuardStatus{Rejected: map[string]int{}, Last: g.lastBad}
	for k, v := range g.rejected {
		out.Rejected[k] = v
	}
	return out
}
