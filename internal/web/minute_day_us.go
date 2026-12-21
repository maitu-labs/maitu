package web

// 美股日 K 双击弹出的“历史某一天分时”（v7 历史分时第二步）：
//   - 主源：通达信扩展行情历史分时 ExGetHistoryTickChart（美股个股、ETF 类别 74；纳斯达克综合 / 100、费城半导体在类别 12，
//     代码 A_IXIC / A_NDX / A_SOX；标普 500、道指扩展行情里没有）。价格是当天实际成交价（未按拆股调整），量是股。
//     2026-12-21 实测：近 7 个月的日子稳定可取；再往前同一个日期有时有、有时是 390 个全 0 的点（换主站重试偶尔能取到），
//     2025-06 以前基本取不到。所以按“依次换主站、取到非 0 即停”的办法取，最多试 minuteDayUSHostTries 台，
//     最近取到过早期日子的主站排在前面。
//   - 兜底：美股插件已有的 bars.intraday（Yahoo 1 分钟线，只有最近约 30 天，标普 500、道指也有）。不改插件协议。
//   - 开高低收与昨收：本地美股日线（intl_bar，未复权原始价）；拆股当天昨收按 intl_action 的拆股比例折算；
//     没有拆股记录、开盘跳空又正好接近整数倍（疑似拆股）时不算涨跌。
//   - 时区：一天是美东常规时段（09:30–16:00，提前收盘日到 13:00），分时点按美东的分钟结束时刻（09:31 … 16:00）。

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/bensema/gotdx"
	"github.com/bensema/gotdx/proto"
	"github.com/bensema/gotdx/types"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/quote"
	"market-thermometer/internal/store"
)

const (
	// minuteDayUSHostTries：一个日期最多换几台扩展行情主站去取（取到非 0 即停）。
	minuteDayUSHostTries = 6
	// minuteDayUSYahooDays：Yahoo 1 分钟线能回看的天数（插件按 29 天截断）。
	minuteDayUSYahooDays = 29
	minuteDayUSRangeNote = "这一天的分时没取到：美股分时稳定可回看约半年，更早的日子时有时无，可以稍后重试"
)

// usExTarget 把美股代码换成通达信扩展行情的类别与代码；标普 500、道指没有（只能靠 Yahoo）。
func usExTarget(code string) (uint8, string, bool) {
	switch code {
	case "IXIC":
		return types.ExCategoryIntlIndex, "A_IXIC", true
	case "NDX":
		return types.ExCategoryIntlIndex, "A_NDX", true
	case "SOX":
		return types.ExCategoryIntlIndex, "A_SOX", true
	case "SPX", "DJI":
		return 0, "", false
	}
	return types.ExCategoryUSStock, code, true
}

// usIndexCode 判断是不是美股指数（插件的指数代码）。
func usIndexCode(code string) bool {
	switch code {
	case "SPX", "NDX", "DJI", "IXIC", "SOX":
		return true
	}
	return false
}

// usExHostOrder 记住最近取到过数据的扩展行情主站，下次排在前面。
type usExHostOrder struct {
	mu    sync.Mutex
	order []string
	// miss：10 分钟内已经换遍主站都没取到的“代码|日期”，不再自动重试（超出范围的日子要试满 6 台，约 7 秒）；用户点“重试”时跳过。
	miss map[string]time.Time
}

const minuteDayUSMissTTL = 10 * time.Minute

func (o *usExHostOrder) missed(key string, now time.Time) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	at, ok := o.miss[key]
	return ok && now.Sub(at) < minuteDayUSMissTTL
}

func (o *usExHostOrder) markMiss(key string, now time.Time) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.miss == nil || len(o.miss) > 500 {
		o.miss = map[string]time.Time{}
	}
	o.miss[key] = now
}

func (o *usExHostOrder) hosts() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.order) == 0 {
		o.order = gotdx.ExHostAddresses()
	}
	return slices.Clone(o.order)
}

func (o *usExHostOrder) promote(host string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if i := slices.Index(o.order, host); i > 0 {
		o.order = append([]string{host}, slices.Delete(o.order, i, i+1)...)
	}
}

// usExFetch 取某天的扩展行情历史分时；没有数据（全 0）时 list 为空、err 为 nil。attempts 是试了几台主站
// （取到时即命中的是第几台）。测试里替换。
type usExFetch func(ctx context.Context, date uint32, category uint8, code string) (list []proto.ExTickChartData, src string, attempts int, err error)

// usExConnIdle：上次取到数据的那台主站的连接留多久复用（连着翻几天时不用每次重新建连）。
const usExConnIdle = 45 * time.Second

// usExConn 是留着复用的一条扩展行情连接（同一时刻只给一个请求用：取走即从这里拿掉，用完再放回）。
type usExConn struct {
	mu     sync.Mutex
	host   string
	client *gotdx.Client
	at     time.Time
}

// take 取走 host 的空闲连接（超过 usExConnIdle 的断开丢掉）；没有时返回 nil。
func (c *usExConn) take(host string, now time.Time) *gotdx.Client {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.client == nil {
		return nil
	}
	if now.Sub(c.at) > usExConnIdle {
		_ = c.client.Disconnect()
		c.client = nil
		return nil
	}
	if c.host != host {
		return nil
	}
	cl := c.client
	c.client = nil
	return cl
}

// put 放回一条可复用的连接（原来留着的断开）。
func (c *usExConn) put(host string, cl *gotdx.Client, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.client != nil {
		_ = c.client.Disconnect()
	}
	c.host, c.client, c.at = host, cl, now
}

// fetchUSExHistory 依次换主站取，取到非 0 的点即停；全部失败时返回最后一个错误，都只是全 0 时返回空结果。
// 取到数据的那台主站排到最前，连接留 usExConnIdle 复用；其余连接用完即断。
func (s *Server) fetchUSExHistory(ctx context.Context, date uint32, category uint8, code string) ([]proto.ExTickChartData, string, int, error) {
	var lastErr error
	tried := 0
	for _, host := range s.usExHosts.hosts() {
		if tried >= minuteDayUSHostTries || ctx.Err() != nil {
			break
		}
		tried++
		started := time.Now()
		c := s.usExConn.take(host, started)
		if c == nil {
			c = gotdx.New(gotdx.WithExTCPAddress(host), gotdx.WithTimeoutSec(4), gotdx.WithEmptyNodeSwitchDisabled(true))
		}
		list, err := c.ExTickChart(category, code, date)
		ds.RecordTCPHealth(context.Background(), "tdx-ex", started, err)
		if err != nil {
			_ = c.Disconnect()
			lastErr = err
			continue
		}
		if usExNonZero(list) {
			s.usExHosts.promote(host)
			s.usExConn.put(host, c, time.Now())
			return list, "tdx-ex", tried, nil
		}
		_ = c.Disconnect()
	}
	if lastErr != nil && tried > 0 {
		return nil, "", tried, lastErr
	}
	return nil, "", tried, nil
}

func usExNonZero(list []proto.ExTickChartData) bool {
	for _, p := range list {
		if p.Price > 0 {
			return true
		}
	}
	return false
}

// securityUSMinuteDay：GET /api/securities/us/{code}/minute-day?date=YYYY-MM-DD（美东日期）。
func (s *Server) securityUSMinuteDay(w http.ResponseWriter, r *http.Request) {
	code, ok := normalizeUSCode(r.PathValue("code"))
	if !ok {
		writeErr(w, http.StatusBadRequest, "美股代码应为字母，如 AAPL、BRK.B")
		return
	}
	m := &market.USMeta
	day, ok := parseMinuteDayDate(r.URL.Query().Get("date"), m.Location())
	if !ok {
		writeErr(w, http.StatusBadRequest, "日期无效（格式 YYYY-MM-DD，美东日期）")
		return
	}
	ctx := r.Context()
	date := day.Format(time.DateOnly)
	now := s.now()
	today := m.LocalDate(now)
	index := usIndexCode(code)
	base := MinuteDay{Market: "us", Kind: "us", Code: code, Date: date, Session: "us", HasAvg: !index, VolKind: "shares", Points: []quote.MinutePoint{}}
	if date > today {
		writeErr(w, http.StatusBadRequest, "还没到这一天")
		return
	}
	ivs := m.SessionsOn(s.us.Day(ctx, date))
	if len(ivs) == 0 {
		base.Reason = "这一天美股休市"
		writeJSON(w, http.StatusOK, base)
		return
	}
	open, closeAt := ivs[0].Open, ivs[len(ivs)-1].Close
	_, off := open.Zone()
	base.SessionOpen, base.Slots, base.TZOffset = open.Unix(), int(closeAt.Sub(open)/time.Minute), off
	if date == today && now.Before(closeAt.Add(30*time.Minute)) {
		base.Live, base.Reason = true, "当天的分钟走势在“1分”页实时更新"
		writeJSON(w, http.StatusOK, base)
		return
	}
	if body, err := s.store.MinuteDayCached(ctx, "us", code, date, now); err == nil && body != nil {
		var md MinuteDay
		if json.Unmarshal(body, &md) == nil {
			md.Cached = true
			writeJSON(w, http.StatusOK, md)
			return
		}
	}
	retry := r.URL.Query().Get("retry") == "1"
	v, err, _ := s.mday.sf.Do("us|"+code+"|"+date, func() (any, error) {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 25*time.Second)
		defer cancel()
		// 全局并发上限：同时最多 2 个美股历史分时在取（每个最多依次连 6 台公共扩展行情主站），排队超时按“请求太多”返回。
		if err := s.mday.acquireUS(cctx); err != nil {
			return nil, err
		}
		defer s.mday.releaseUS()
		md, err := s.fetchMinuteDayUS(cctx, code, day, open, closeAt, base, retry)
		if err != nil {
			return nil, err
		}
		if md.Available {
			if body, err := json.Marshal(md); err == nil {
				_ = s.store.SaveMinuteDay(context.WithoutCancel(cctx), "us", code, date, body, s.now())
			}
		}
		return md, nil
	})
	if errors.Is(err, errMinuteDayBusy) {
		writeErr(w, http.StatusServiceUnavailable, "查看历史分时的请求太多，稍后再试")
		return
	}
	if err != nil {
		writeErr(w, http.StatusBadGateway, "美股历史分时暂时取不到（通达信扩展行情与 Yahoo 都没有响应），稍后再试")
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// fetchMinuteDayUS 先问通达信扩展行情，没有再在 Yahoo 的回看范围内问插件；然后用本地日线补开高低收与昨收。
func (s *Server) fetchMinuteDayUS(ctx context.Context, code string, day, open, closeAt time.Time, md MinuteDay, retry bool) (MinuteDay, error) {
	date := day.Format(time.DateOnly)
	var upstreamErr error
	missKey := code + "|" + date
	if cat, exCode, ok := usExTarget(code); ok && (retry || !s.usExHosts.missed(missKey, s.now())) {
		fetch := s.usExFetch
		if fetch == nil {
			fetch = s.fetchUSExHistory
		}
		dateInt := uint32(day.Year()*10000 + int(day.Month())*100 + day.Day())
		list, src, attempts, err := fetch(ctx, dateInt, cat, exCode)
		md.Attempts = attempts
		if err != nil {
			upstreamErr = err
		} else if len(list) > 0 {
			md.Points, md.Source = usPointsFromEx(list, open, md.Slots, md.HasAvg), src
		} else {
			s.usExHosts.markMiss(missKey, s.now())
		}
	}
	if len(md.Points) == 0 && s.now().Sub(day) < minuteDayUSYahooDays*24*time.Hour {
		if src, _, installed := s.us.Source(); installed {
			bars, err := src.IntradayBars(ctx, job.USMarketID, code, "1m", open.UnixMilli(), closeAt.UnixMilli())
			if err != nil {
				upstreamErr = errors.Join(upstreamErr, err)
			} else {
				md.Points, md.Source = usPointsFromBars(bars, open, md.Slots, md.HasAvg), "yahoo"
			}
		}
	}
	if len(md.Points) == 0 {
		if upstreamErr != nil {
			return md, upstreamErr
		}
		md.Reason, md.Retryable = minuteDayUSRangeNote, true
		if _, _, ok := usExTarget(code); !ok {
			md.Reason = "标普 500、道指的分时只能回看最近约 30 天（通达信扩展行情没有这两个指数），这一天没取到"
			md.Retryable = false
		} else if s.now().Sub(day) < minuteDayUSYahooDays*24*time.Hour {
			md.Reason = "这一天没有分钟数据（可能停牌，或行情源暂时没有）"
		}
		return md, nil
	}
	md.Available = true
	if !md.HasAvg {
		// 指数：不画均价线；扩展行情与 Yahoo 给指数的“量”口径不明，不画量柱。
		for i := range md.Points {
			md.Points[i].Avg, md.Points[i].Vol = 0, 0
		}
	}
	// 开高低收、昨收：本地日线（原始价）；拆股当天昨收按拆股比例折算。
	from := day.AddDate(0, 0, -14).Format(time.DateOnly)
	bars, _ := s.store.IntlBars(ctx, job.USMarketID, code, from, date)
	last := md.Points[len(md.Points)-1].Price
	md.Open, md.Close, md.High, md.Low = md.Points[0].Price, last, last, last
	for _, p := range md.Points {
		md.High, md.Low = math.Max(md.High, p.Price), math.Min(md.Low, p.Price)
		md.Volume += p.Vol
		md.Amount += p.Vol * p.Avg
	}
	found := false
	for i, b := range bars {
		if b.Date != date {
			continue
		}
		found = true
		if b.Open > 0 && b.High > 0 && b.Low > 0 {
			md.Open, md.High, md.Low = b.Open, math.Max(b.High, b.Close), math.Min(b.Low, b.Close)
		}
		md.Close = b.Close
		// 收盘竞价：提前收盘日扩展行情最后一分钟的价格没更新到官方收盘价（AAPL 2026-11-27：357.80，官方 358.54），
		// 与 Yahoo 插件并入收盘竞价同一口径，末点价格对齐日线收盘（相差 2% 以内才对齐，防止日线与分时不是同一天）。
		if lp := &md.Points[len(md.Points)-1]; b.Close > 0 && lp.Price != b.Close && math.Abs(lp.Price/b.Close-1) < 0.02 {
			lp.Price = b.Close
		}
		if b.Volume > 0 {
			md.Volume = b.Volume
		}
		if b.Amount > 0 {
			md.Amount = b.Amount
		}
		if i > 0 {
			md.PreClose = bars[i-1].Close
		}
	}
	if !found {
		md.OHLCNote = "本地日线还没有这一天，开高低按分钟收盘价估算"
	}
	if usIndexCode(code) {
		md.Volume, md.Amount = 0, 0
	}
	actions, _ := s.store.IntlActions(ctx, job.USMarketID, code)
	if usSplitAfter(actions, date) {
		md.PriceNote = "分时为当时的实际成交价；这一天之后发生过拆股，与按拆股前复权的日 K 刻度不同"
	}
	if md.PreClose > 0 {
		if ratio, ok := usSplitOn(actions, date); ok {
			md.PreClose = math.Round(md.PreClose/ratio*10000) / 10000
			md.PreCloseNote = "拆股当天：昨收按拆股比例折算（" + splitText(ratio) + "）"
		} else if usSuspectedSplit(md.PreClose, md.Open) {
			md.PreClose = 0
			md.PreCloseNote = "开盘价与上一交易日收盘差了接近整数倍，可能是还没同步到的拆股，这一天不算涨跌"
		}
	}
	md.fillChange()
	return md, nil
}

// usSplitOn 返回 date 当天的拆股比例（新股数 / 旧股数）。
func usSplitOn(actions []store.IntlAction, date string) (float64, bool) {
	for _, a := range actions {
		if a.ExDate == date && a.SplitRatio > 0 && a.SplitRatio != 1 {
			return a.SplitRatio, true
		}
	}
	return 0, false
}

// usSuspectedSplit：没有拆股记录，但开盘相对昨收差了 45% 以上、且比值接近整数倍（2、3、4、5、10…，或其倒数），疑似拆股。
func usSuspectedSplit(pre, open float64) bool {
	if pre <= 0 || open <= 0 {
		return false
	}
	r := pre / open
	if r < 1 {
		r = 1 / r
	}
	if r < 1.8 {
		return false
	}
	n := math.Round(r)
	return math.Abs(r-n)/n < 0.06
}

// usPointsFromEx 把扩展行情的历史分时（第 k 个点是开盘后第 k 分钟，时间是北京时间）放到美东分钟槽上。
func usPointsFromEx(list []proto.ExTickChartData, open time.Time, slots int, hasAvg bool) []quote.MinutePoint {
	n := min(len(list), slots)
	out := make([]quote.MinutePoint, 0, n)
	for k := range n {
		p := list[k]
		if p.Price <= 0 {
			continue
		}
		end := open.Add(time.Duration(k+1) * time.Minute)
		mp := quote.MinutePoint{I: k, T: end.Unix(), Label: end.Format("15:04"), Price: p.Price, Vol: float64(p.Vol)}
		if hasAvg {
			mp.Avg = p.Avg
		}
		out = append(out, mp)
	}
	// 提前收盘日扩展行情仍给 390 个点：13:00 之后是平线，收盘竞价的量记在最后一个点（AAPL 2026-11-27 第 390 个点 664 万股）。
	// 时段外的量并到最后一分钟，平线不画。
	if len(out) > 0 && len(list) > n {
		for _, p := range list[n:] {
			out[len(out)-1].Vol += float64(p.Vol)
		}
	}
	return out
}

// usPointsFromBars 把插件的 1 分钟线（t 为这根的开始时刻，毫秒）放到美东分钟槽上；均价按分钟收盘价与量估算（VWAP）。
func usPointsFromBars(bars []ds.IntradayBar, open time.Time, slots int, hasAvg bool) []quote.MinutePoint {
	// 先按时间排序、同一根只留一个，再按时间顺序累计均价（插件给的顺序不保证，重复的一根不能算两次量）。
	sorted := slices.Clone(bars)
	slices.SortStableFunc(sorted, func(a, b ds.IntradayBar) int { return int(a.T - b.T) })
	sorted = slices.CompactFunc(sorted, func(a, b ds.IntradayBar) bool { return a.T == b.T })
	out := make([]quote.MinutePoint, 0, len(sorted))
	var cumV, cumA float64
	for _, b := range sorted {
		k := int((b.T - open.UnixMilli()) / time.Minute.Milliseconds())
		if k < 0 || k >= slots || b.Close <= 0 {
			continue
		}
		cumV += b.Volume
		cumA += b.Close * b.Volume
		end := open.Add(time.Duration(k+1) * time.Minute)
		mp := quote.MinutePoint{I: k, T: end.Unix(), Label: end.Format("15:04"), Price: b.Close, Vol: b.Volume}
		if hasAvg {
			mp.Avg = b.Close
			if cumV > 0 {
				mp.Avg = cumA / cumV
			}
		}
		out = append(out, mp)
	}
	return out
}

// usSplitAfter 判断 date 之后是否发生过拆股（这时卡片里的实际成交价与前复权日 K 的刻度不同）。
func usSplitAfter(actions []store.IntlAction, date string) bool {
	for _, a := range actions {
		if a.ExDate > date && a.SplitRatio > 0 && a.SplitRatio != 1 {
			return true
		}
	}
	return false
}
