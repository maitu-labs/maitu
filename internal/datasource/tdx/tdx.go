// Package tdx 是通达信行情协议的个股 / 场内基金日线插件（TCP 7709，经 github.com/bensema/gotdx）。
//
// 实测（2026-11-26）：
//   - 每页最多稳定取 400 根日线（800 根时库解析失败）；600000 全历史 6,435 根约 0.9 秒；
//   - 同一连接连续 838 次请求、平均 69 毫秒，没有被断开；
//   - 已退市股票取不到日线（除权记录还在）：退市股的历史只能来自其他来源（如 stockdb）或本地已有数据；
//   - 场内基金从上市日起都有，除权事件里有 ETF 分红与扩缩股（腾讯没有）；
//   - 2005 年以来 600000 的收盘价与 stockdb 一致（只有 stockdb 未校对的最近两天不同），按除权事件算出的乘数
//     与 stockdb 一致（stockdb 只保留 3 位小数）；
//   - 部分深市老股票 1991 年前后的页面日期解析失败（库的问题），我们只取 2005 年以后，不受影响。
//
// 协议是逆向得来的，数据没有使用授权，服务器地址可能变化：只作为可替换的数据来源之一。
package tdx

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bensema/gotdx"
	"github.com/bensema/gotdx/proto"
	"github.com/bensema/gotdx/types"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/datasource/tdxfin"
	"market-thermometer/internal/plugin"
)

const (
	Name     = "tdx"
	pageSize = 400 // 每页日线根数（800 时库解析失败）
)

func init() {
	plugin.MustRegister(plugin.Manifest{Name: Name, Kind: plugin.KindStock, Label: "通达信行情",
		Description:  "通达信行情协议（TCP 7709）：证券清单与名称、不复权日线、开高低与成交、除权除息（含 ETF 分红）、股本变迁；通达信专业财务数据（HTTP）提供估值原料；不含已退市股票",
		Capabilities: []string{"list", "bars", "ext", "names", "valuation"},
		Config: []plugin.Field{
			{Key: "hosts", Label: "服务器", Help: "逗号分隔的 IP:端口，空为内置列表"},
			{Key: "connections", Label: "连接数", Type: "number", Help: "默认 4"},
			{Key: "finance_url", Label: "财务数据地址", Help: "专业财务数据文件目录（含 gpcw.txt），空为通达信官方地址"},
		}})
	ds.RegisterStock(Name, func(env ds.Env) (ds.StockSource, error) {
		s := &Source{now: env.Now, hosts: gotdx.MainHostAddresses(), conns: 4, fin: tdxfin.New()}
		if v := strings.TrimSpace(optString(env.Options["finance_url"])); v != "" {
			if !strings.HasSuffix(v, "/") {
				v += "/"
			}
			s.fin.BaseURL = v
		}
		if v := optString(env.Options["hosts"]); v != "" {
			s.hosts = nil
			for h := range strings.SplitSeq(v, ",") {
				if h = strings.TrimSpace(h); h != "" {
					s.hosts = append(s.hosts, h)
				}
			}
		}
		if n, ok := ds.OptInt(env.Options["connections"]); ok && n > 0 && n <= 16 {
			s.conns = n
		}
		if len(s.hosts) == 0 {
			return nil, fmt.Errorf("tdx: 没有可用的服务器地址")
		}
		s.pool = make(chan idleClient, s.conns)
		return s, nil
	})
}

func optString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []any:
		var parts []string
		for _, p := range x {
			parts = append(parts, fmt.Sprint(p))
		}
		return strings.Join(parts, ",")
	}
	return ""
}

type Source struct {
	hosts []string
	conns int
	now   func() time.Time
	pool  chan idleClient // 空闲连接；出错的、闲置太久的直接丢弃

	fin *tdxfin.Client // 专业财务数据文件（估值原料，见 valuation.go）

	mu     sync.Mutex
	names  map[string]string
	ext    map[string][]ds.StockExt
	shares map[string][]ds.ShareChange
}

func (s *Source) Name() string { return Name }

// idleClient 是归还到池里的连接与归还时刻。
type idleClient struct {
	c  *gotdx.Client
	at time.Time
}

const (
	listAttempts = 3 // 证券清单：连接断开时最多换几台主站（清单失败会让整步同步失败）
	barAttempts  = 2 // 单只证券：同上，再失败由调用方回退到次级数据源
)

// client 取一个空闲连接，没有则新建。
func (s *Source) client() (*gotdx.Client, error) {
	for {
		select {
		case x := <-s.pool:
			if time.Since(x.at) <= ds.TDXMaxIdleReuse {
				return x.c, nil
			}
			_ = x.c.Disconnect()
		default:
			return s.dial(nil)
		}
	}
}

// dial 新建连接（随机选起始服务器，分散压力）。avoid 是刚断开过的主站：gotdx 会在给它的地址里随机挑，
// 所以要从地址表里去掉才能保证换一台；全部试过时不再排除。
func (s *Source) dial(avoid map[string]bool) (*gotdx.Client, error) {
	hosts := slices.DeleteFunc(slices.Clone(s.hosts), func(h string) bool { return avoid[h] })
	if len(hosts) == 0 {
		hosts = slices.Clone(s.hosts)
	}
	rand.Shuffle(len(hosts), func(i, j int) { hosts[i], hosts[j] = hosts[j], hosts[i] })
	c := gotdx.New(gotdx.WithTCPAddress(hosts[0]), gotdx.WithTCPAddressPool(hosts[1:]...), gotdx.WithTimeoutSec(10))
	if _, err := c.Connect(); err != nil {
		_ = c.Disconnect()
		return nil, fmt.Errorf("tdx 连接：%w", err)
	}
	return c, nil
}

// release 归还连接；出过错的连接不再复用。
func (s *Source) release(c *gotdx.Client, err error) {
	if err != nil {
		_ = c.Disconnect()
		return
	}
	select {
	case s.pool <- idleClient{c, time.Now()}:
	default:
		_ = c.Disconnect()
	}
}

// withClient 用一个连接执行 fn；连接断开（EOF、重置、超时）或帧超限时换一台主站新建连接，从头重做，最多 attempts 次。
// 重试不从池里取：同一批归还的空闲连接往往一起被断开。
func (s *Source) withClient(ctx context.Context, attempts int, fn func(*gotdx.Client) error) error {
	c, err := s.client()
	avoid := map[string]bool{}
	for try := 1; ; try++ {
		if err != nil {
			return err // 拨号时 gotdx 已把全部主站试过一遍
		}
		addr := c.CurrentAddress()
		ferr := fn(c)
		broken := c.CurrentAddress()
		s.release(c, ferr)
		if ferr == nil || !connBroken(ferr) || ctx.Err() != nil {
			return ferr
		}
		if try >= attempts {
			return fmt.Errorf("%w（已换主站试了 %d 次）", ferr, try)
		}
		// gotdx 建连后可能在后台换到更快的主站，执行前后的地址都排除
		avoid[addr], avoid[broken] = true, true
		c, err = s.dial(avoid)
	}
}

// connBroken 判断错误是否来自连接或这台主站（换一台可能成功），而不是数据内容的问题。
// ErrBadData 也算：个别主站返回不压缩的清单页（1600 条约 59 KB），超过 gotdx 的单帧上限（2026-12-22 实测遇到）。
func connBroken(err error) bool {
	var ne net.Error
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed) ||
		errors.Is(err, types.ErrBadData) ||
		errors.As(err, &ne) || strings.Contains(err.Error(), "no available connection")
}

func market(code string) uint8 {
	if ds.MarketPrefix(code) == "sh" {
		return types.MarketSH.Uint8()
	}
	return types.MarketSZ.Uint8()
}

// 证券清单的市场编号（gotdx types.Market*）。实测（2026-12-10，测试机）：深市约 2.5 万条、沪市约 2.8 万条
// （含债券、指数、板块指数等），北交所约 400 条（920 号段股票 + 899 指数），每页 1600 条，
// 三个市场全部翻完约 11 秒。最后一页不足 1600 条，再请求一次返回空页。
var (
	listMarketSZ = types.MarketSZ.Uint8()
	listMarketSH = types.MarketSH.Uint8()
	listMarketBJ = types.MarketBJ.Uint8()
)

// listMaxPages 防止服务器异常时无限翻页（沪市当前约 18 页）。
const listMaxPages = 200

// securityRow 是证券清单中的一行（代码、名称）。
type securityRow struct{ Code, Name string }

// securityPager 取某市场从 start 起的一页证券清单；抽出来便于单测用假数据驱动。
type securityPager func(market uint8, start uint32) ([]securityRow, error)

func clientPager(c *gotdx.Client) securityPager {
	return func(m uint8, start uint32) ([]securityRow, error) {
		r, err := c.GetSecurityListRange(m, start, types.DefaultSecurityListCount)
		if err != nil {
			return nil, err
		}
		out := make([]securityRow, 0, len(r.List))
		for _, x := range r.List {
			out = append(out, securityRow{Code: x.Code, Name: x.Name})
		}
		return out, nil
	}
}

// listedKind 判断清单中的代码是否为本系统关心的证券（沪深 A 股、沪深场内基金、北交所股票），
// 返回类别；同一代码段在别的市场里可能是指数或其他品种（如沪市清单里的 000001 是上证指数），
// 所以代码格式与市场必须对得上，否则会把指数名称写到同代码的股票上。
func listedKind(m uint8, code string) string {
	if m == listMarketBJ {
		if ds.IsBeijingShare(code) {
			return ds.KindStock
		}
		return ""
	}
	k := ds.KindOf(code)
	if k == "" || (ds.MarketPrefix(code) == "sh") != (m == listMarketSH) {
		return ""
	}
	return k
}

// listMarkets 依次翻完各市场的证券清单，返回关心的证券与名称。翻到空页为止（不以短页判断结束，
// 避免服务器单页上限变小时漏掉后面的证券）。
func listMarkets(ctx context.Context, page securityPager, markets []uint8) ([]ds.Stock, map[string]string, error) {
	var out []ds.Stock
	names := map[string]string{}
	for _, m := range markets {
		start := uint32(0)
		for pages := 0; ; pages++ {
			if err := ctx.Err(); err != nil {
				return nil, nil, err
			}
			if pages >= listMaxPages {
				return nil, nil, fmt.Errorf("tdx 证券清单：市场 %d 超过 %d 页，疑似服务器异常", m, listMaxPages)
			}
			rows, err := page(m, start)
			if err != nil {
				return nil, nil, fmt.Errorf("tdx 证券清单（市场 %d）：%w", m, err)
			}
			if len(rows) == 0 {
				break
			}
			for _, x := range rows {
				code := strings.TrimSpace(x.Code)
				k := listedKind(m, code)
				if k == "" {
					continue
				}
				out = append(out, ds.Stock{Code: code, Kind: k})
				if n := strings.TrimSpace(strings.TrimRight(x.Name, "\x00")); n != "" {
					names[code] = n
				}
			}
			start += uint32(len(rows))
		}
	}
	return out, names, nil
}

// ListStocks 返回沪深两市在市的 A 股与场内基金（不含已退市、不含北交所：日线与除权按沪深市场取），
// 顺带记下名称。
func (s *Source) ListStocks(ctx context.Context) (out []ds.Stock, err error) {
	started := time.Now()
	defer func() { ds.RecordTCPHealth(ctx, ds.TDXHealthHost, started, err) }()
	var names map[string]string
	err = s.withClient(ctx, listAttempts, func(c *gotdx.Client) (err error) {
		out, names, err = listMarkets(ctx, clientPager(c), []uint8{listMarketSZ, listMarketSH})
		return err
	})
	if err != nil {
		return nil, err
	}
	if len(out) < 1000 {
		return nil, fmt.Errorf("tdx 证券清单只有 %d 只，疑似服务器异常", len(out))
	}
	s.mu.Lock()
	s.names = names
	s.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Code < out[j].Code })
	return out, nil
}

// ListNames 实现 ds.NameLister：只拉深、沪、北三个市场的证券清单取名称，不碰日线，独立于全市场同步。
func (s *Source) ListNames(ctx context.Context) (names map[string]string, err error) {
	started := time.Now()
	defer func() { ds.RecordTCPHealth(ctx, ds.TDXHealthHost, started, err) }()
	err = s.withClient(ctx, listAttempts, func(c *gotdx.Client) (err error) {
		_, names, err = listMarkets(ctx, clientPager(c), []uint8{listMarketSZ, listMarketSH, listMarketBJ})
		return err
	})
	if err != nil {
		return nil, err
	}
	if len(names) < 1000 {
		return nil, fmt.Errorf("tdx 证券清单只有 %d 个名称，疑似服务器异常", len(names))
	}
	return names, nil
}

// TakeNames 实现 ds.NameCollector。
func (s *Source) TakeNames() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.names
	s.names = nil
	return out
}

// TakeExt 实现 ds.ExtCollector。
func (s *Source) TakeExt() map[string][]ds.StockExt {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.ext
	s.ext = nil
	return out
}

// Bars 返回 [from, to] 内已定稿的不复权日线与除权乘数，顺带记下开高低与成交（扩展字段）。
func (s *Source) Bars(ctx context.Context, code, from, to string) (bars []ds.StockBar, err error) {
	if ds.KindOf(code) == "" {
		return nil, fmt.Errorf("tdx: bad code %q", code)
	}
	if from == "" {
		from = "1990-01-01"
	}
	if to == "" {
		to = "9999-12-31"
	}
	started := time.Now()
	defer func() { ds.RecordTCPHealth(ctx, ds.TDXHealthHost, started, err) }()
	var raw []proto.SecurityBar
	var x *proto.GetXDXRInfoReply
	err = s.withClient(ctx, barAttempts, func(c *gotdx.Client) (err error) {
		if raw, err = s.daily(ctx, c, code, from); err != nil {
			return fmt.Errorf("tdx %s：%w", code, err)
		}
		if len(raw) == 0 {
			return nil
		}
		if x, err = c.GetXDXRInfo(market(code), code); err != nil {
			return fmt.Errorf("tdx %s 除权：%w", code, err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, nil // 已退市或尚未上市：没有日线
	}
	all, ext := build(raw, events(x.List))
	if ds.KindOf(code) == ds.KindStock {
		if sc := shareChanges(x.List); len(sc) > 0 {
			s.mu.Lock()
			if s.shares == nil {
				s.shares = map[string][]ds.ShareChange{}
			}
			s.shares[code] = sc // 股本变迁顺带记下（估值原料），不额外请求
			s.mu.Unlock()
		}
	}
	bars, outExt := window(all, ext, from, to, ds.LatestFinalDate(s.now()))
	if len(outExt) > 0 && !ds.ReturnRequestExt(ctx, outExt) {
		s.mu.Lock()
		if s.ext == nil {
			s.ext = map[string][]ds.StockExt{}
		}
		s.ext[code] = outExt
		s.mu.Unlock()
	}
	return bars, nil
}

// window 取 [from, to] 内、且不晚于 last（最后一个已定稿的日期）的日线与对应的扩展字段。
func window(all []ds.StockBar, ext []ds.StockExt, from, to, last string) (bars []ds.StockBar, outExt []ds.StockExt) {
	for i, b := range all {
		if b.Date >= from && b.Date <= to && b.Date <= last {
			bars = append(bars, b)
			outExt = append(outExt, ext[i])
		}
	}
	return bars, outExt
}

// daily 从最新一页向前翻，直到 from 之前有一根有成交的日线（计算 from 当天的除权乘数要用前一日收盘）。
func (s *Source) daily(ctx context.Context, c *gotdx.Client, code, from string) ([]proto.SecurityBar, error) {
	return pageDaily(ctx, from, func(start uint16) ([]proto.SecurityBar, error) {
		r, err := c.GetKLine(types.KLINE_TYPE_DAILY, market(code), code, start, pageSize, 1, types.AdjustNone)
		if err != nil {
			return nil, err
		}
		return r.List, nil
	})
}

// pageDaily 是 daily 的翻页逻辑；page 取从最新一根往前数第 start 根起的一页（抽出来便于单测）。
//
// 停在“from 之前有一根有成交的日线”，而不是“from 之前有一根日线”：build 会丢掉没有成交的日线，
// from 之前那几根如果都是停牌的，from 之后第一根就没有前收可用，落在停牌期间的除权会被漏掉（乘数算成 1）。
// 首次初始化第一遍只取最近一段（from 在一年多以前），取到的这一段要和以后从头取全的逐行相同。
func pageDaily(ctx context.Context, from string, page func(start uint16) ([]proto.SecurityBar, error)) ([]proto.SecurityBar, error) {
	var all []proto.SecurityBar
	for start := uint16(0); ; start += pageSize {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		list, err := page(start)
		if err != nil {
			// 库解析不了上世纪 90 年代初部分页面的日期；已取到的部分覆盖了 from 时照常返回
			if len(all) > 0 && strings.Contains(err.Error(), "invalid kline datetime") && dateOf(all[0]) < from {
				break
			}
			return nil, err
		}
		all = append(append([]proto.SecurityBar{}, list...), all...)
		if len(list) < pageSize || tradedBefore(all, from) || start > 65535-2*pageSize {
			break
		}
	}
	return all, nil
}

// tradedBefore 报告 from 之前有没有一根有成交的日线。
func tradedBefore(all []proto.SecurityBar, from string) bool {
	for _, b := range all {
		if dateOf(b) < from && b.Close > 0 && b.Vol > 0 {
			return true
		}
	}
	return false
}

func dateOf(b proto.SecurityBar) string { return b.DateTime.Format("2006-01-02") }

// event 是一次影响价格的除权事件（数值均为每 10 股口径，与通达信一致）。
type event struct {
	date                    string
	fenhong, peigujia       float64 // 每 10 股派现（元）、配股价（元）
	songzhuan, peigu, suogu float64 // 每 10 股送转、每 10 股配股、扩缩股比例（如 1.1456 表示每份变为 1.1456 份）
}

func f32(p *float32) float64 {
	if p == nil {
		return 0
	}
	return float64(*p)
}

// events 取出影响价格的事件：类别 1 除权除息、类别 11 扩缩股（其余为股本变动，不影响价格）。
func events(items []proto.XDXRItem) []event {
	var out []event
	for _, it := range items {
		e := event{date: it.Date.Format("2006-01-02")}
		switch it.Category {
		case 1:
			e.fenhong, e.peigujia, e.songzhuan, e.peigu = f32(it.Fenhong), f32(it.Peigujia), f32(it.Songzhuangu), f32(it.Peigu)
		case 11:
			e.suogu = f32(it.Suogu)
		default:
			continue
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].date < out[j].date })
	return out
}

// mult 按交易所除权公式计算乘数：参考价 = (前收 − 每股派现 + 配股价 × 每股配股) ÷ (1 + 每股送转 + 每股配股)，
// 乘数 = 前收 ÷ 参考价；扩缩股的乘数即比例。无法计算时返回 1。
func (e event) mult(prevClose float64) float64 {
	if e.suogu > 0 {
		return e.suogu
	}
	ref := (prevClose - e.fenhong/10 + e.peigujia*e.peigu/10) / (1 + (e.songzhuan+e.peigu)/10)
	if ref <= 0 || prevClose <= 0 {
		return 1
	}
	return prevClose / ref
}

// build 去掉停牌（无成交）的日线，按日期去重排序，把每个除权事件计入其后第一个交易日的乘数。
func build(raw []proto.SecurityBar, evs []event) ([]ds.StockBar, []ds.StockExt) {
	sort.SliceStable(raw, func(i, j int) bool { return raw[i].DateTime.Before(raw[j].DateTime) })
	bars := make([]ds.StockBar, 0, len(raw))
	ext := make([]ds.StockExt, 0, len(raw))
	k := 0
	for _, r := range raw {
		d := dateOf(r)
		if r.Close <= 0 || r.Vol <= 0 || (len(bars) > 0 && d <= bars[len(bars)-1].Date) {
			continue
		}
		m := 1.0
		for ; k < len(evs) && evs[k].date <= d; k++ {
			if len(bars) > 0 { // 第一根之前的事件（如上市前的扩缩股）没有前收，忽略
				m *= evs[k].mult(bars[len(bars)-1].Close)
			}
		}
		bars = append(bars, ds.StockBar{Date: d, Close: r.Close, Mult: round6(m)})
		ext = append(ext, ds.StockExt{Date: d, Open: r.Open, High: r.High, Low: r.Low, Volume: r.Vol, Amount: r.Amount})
	}
	return bars, ext
}

func round6(x float64) float64 {
	v, _ := strconv.ParseFloat(strconv.FormatFloat(x, 'f', 6, 64), 64)
	return v
}
