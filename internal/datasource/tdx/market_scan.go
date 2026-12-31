package tdx

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bensema/gotdx"
	"github.com/bensema/gotdx/types"

	ds "market-thermometer/internal/datasource"
)

// V8 首页“今日”：全市场排序行情列表（涨跌家数、涨跌停、成交额、行业热力的个股口径）与 MAC 行业板块行情。
// V9a 实测（docs/realtime-probe.md 第 7、9 节）：GetQuotesList 单页最多 80 条、超出静默截断，全部 A 股约 70 页；
// MAC 行业板块列表一次请求取全 128 个板块。两者各用一条独立单连接，与异动、看盘的连接互不阻塞。
// 翻页间隔与单轮上限由 job.HomeMarket 控制；失败写入源健康（tdx-quote / tdx-mac）。

// ScanPageSize 是排序行情列表单页条数（服务端上限 80）。
const ScanPageSize = 80

// ListQuote 是排序行情列表里的一只股票（单位：价格元，成交额元）。
type ListQuote struct {
	Market   uint8
	Code     string
	Price    float64
	PreClose float64
	Open     float64
	High     float64
	Low      float64
	Amount   float64
}

// BoardQuote 是一个 MAC 行业板块的自身行情（板块指数现价与昨收）。
type BoardQuote struct {
	Code     string
	Name     string
	Price    float64
	PreClose float64
}

// MarketScanClient 抽象首页全市场扫描的底层接口，供 job.HomeMarket 用假实现测试（不真连网络）。
type MarketScanClient interface {
	// ListPage 按代码排序取全部 A 股排序行情的一页（start 为偏移）。
	ListPage(start, count uint16) ([]ListQuote, error)
	// IndustryBoards 取全部通达信行业板块的自身行情。
	IndustryBoards() ([]BoardQuote, error)
	Close() error
}

type marketScanClient struct {
	mu    sync.Mutex
	quote *gotdx.Client
	avoid string // 上次断开的行情主站
	mac   *gotdx.Client
}

// NewMarketScanClient 构造扫描客户端（不立即联网，首次调用各接口时懒连接对应主站）。
func NewMarketScanClient() MarketScanClient { return &marketScanClient{} }

func scanHosts(hosts []string, avoid string) []string {
	if avoid == "" {
		return hosts
	}
	return slices.DeleteFunc(slices.Clone(hosts), func(host string) bool { return host == avoid })
}

func (m *marketScanClient) ensureQuote() (*gotdx.Client, error) {
	if m.quote != nil {
		return m.quote, nil
	}
	addrs := scanHosts(gotdx.MainHostAddresses(), m.avoid)
	if len(addrs) == 0 {
		return nil, fmt.Errorf("tdx: 没有行情主站地址")
	}
	c := gotdx.New(
		gotdx.WithTCPAddress(addrs[0]),
		gotdx.WithTCPAddressPool(addrs[1:]...),
		gotdx.WithSingleConnectionMode(),
		gotdx.WithTimeoutSec(8),
	)
	if _, err := c.Connect(); err != nil {
		_ = c.Disconnect()
		return nil, fmt.Errorf("tdx 行情连接：%w", err)
	}
	m.quote, m.avoid = c, ""
	return c, nil
}

func (m *marketScanClient) ListPage(start, count uint16) ([]ListQuote, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, err := m.ensureQuote()
	if err != nil {
		return nil, err
	}
	t0 := time.Now()
	reply, err := c.GetQuotesList(types.CategoryA, start, count, types.SortCode, false, 0)
	if err != nil {
		ds.RecordSourceHealth("tdx-quote", 0, time.Since(t0), true)
		m.avoid = c.CurrentAddress()
		_ = c.Disconnect()
		m.quote = nil
		return nil, err
	}
	// 不能过滤坏行再交给调用方，否则短页会被当作清单结尾，下一页偏移也会错。
	if reply == nil || reply.Count > count || int(reply.Count) != len(reply.List) {
		ds.RecordSourceHealth("tdx-quote", 0, time.Since(t0), true)
		return nil, fmt.Errorf("tdx 行情页条数不符")
	}
	out := make([]ListQuote, 0, len(reply.List))
	for _, it := range reply.List {
		code := normalizeMemberCode(it.Code)
		if code == "" {
			ds.RecordSourceHealth("tdx-quote", 0, time.Since(t0), true)
			return nil, fmt.Errorf("tdx 行情页包含无效代码")
		}
		price := it.Price
		if price <= 0 {
			price = it.Close
		}
		out = append(out, ListQuote{
			Market: it.Market, Code: code,
			Price: round4(price), PreClose: round4(it.PreClose), Open: round4(it.Open),
			High: round4(it.High), Low: round4(it.Low), Amount: it.Amount,
		})
	}
	ds.RecordSourceHealth("tdx-quote", 200, time.Since(t0), false)
	return out, nil
}

func (m *marketScanClient) IndustryBoards() ([]BoardQuote, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.mac == nil {
		c, err := dialMAC()
		if err != nil {
			return nil, err
		}
		m.mac = c
	}
	t0 := time.Now()
	reply, err := m.mac.GetMACBoardList(BoardTypeIndustry, 0, 200)
	if err != nil {
		ds.RecordSourceHealth("tdx-mac", 0, time.Since(t0), true)
		_ = m.mac.Disconnect()
		m.mac = nil
		return nil, err
	}
	ds.RecordSourceHealth("tdx-mac", 200, time.Since(t0), false)
	out := make([]BoardQuote, 0, len(reply.List))
	for _, it := range reply.List {
		code := strings.TrimSpace(it.Code)
		if code == "" {
			continue
		}
		out = append(out, BoardQuote{Code: code, Name: strings.TrimSpace(it.Name), Price: round4(it.Price), PreClose: round4(it.PreClose)})
	}
	return out, nil
}

func (m *marketScanClient) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.quote != nil {
		_ = m.quote.Disconnect()
		m.quote = nil
	}
	if m.mac != nil {
		_ = m.mac.Disconnect()
		m.mac = nil
	}
	return nil
}

// dialMAC 逐台尝试内置 MAC 主站，用一页板块列表确认协议可用（与 NewMACBoardClient 同法）。
func dialMAC() (*gotdx.Client, error) {
	addrs := gotdx.MACHostAddresses()
	if len(addrs) == 0 {
		return nil, fmt.Errorf("tdx: 没有 MAC 主站地址")
	}
	var lastErr error
	for i, addr := range addrs {
		pool := append([]string(nil), addrs[:i]...)
		pool = append(pool, addrs[i+1:]...)
		c := gotdx.NewMAC(
			gotdx.WithMacTCPAddress(addr),
			gotdx.WithMacTCPAddressPool(pool...),
			gotdx.WithSingleConnectionMode(),
			gotdx.WithTimeoutSec(8),
		)
		if err := c.ConnectMAC(); err != nil {
			lastErr = err
			_ = c.Disconnect()
			continue
		}
		t0 := time.Now()
		if _, err := c.GetMACBoardList(BoardTypeIndustry, 0, 1); err != nil {
			ds.RecordSourceHealth("tdx-mac", 0, time.Since(t0), true)
			lastErr = err
			_ = c.Disconnect()
			continue
		}
		ds.RecordSourceHealth("tdx-mac", 200, time.Since(t0), false)
		return c, nil
	}
	return nil, fmt.Errorf("tdx MAC 连接：%w", lastErr)
}

// round4 去掉协议 float32 转 float64 的噪声（价格精度最多 3 位小数）。
func round4(x float64) float64 {
	if math.IsNaN(x) || math.IsInf(x, 0) {
		return 0
	}
	return math.Round(x*1e4) / 1e4
}
