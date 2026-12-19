package tdx

import (
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/bensema/gotdx"
	"github.com/bensema/gotdx/proto"
	"github.com/bensema/gotdx/types"

	ds "market-thermometer/internal/datasource"
)

// T2：通达信资金流（MAC 专用主站）、盘中异动与涨跌排行（普通行情主站）的按需客户端。
// 单连接串行；接口间隔（≥350ms）、缓存与 singleflight 由 job.TDXMonitor 控制。
// 资金流用 MAC 主站（NewMAC/ConnectMAC，与 T1 同源），异动/排行用普通主站（New/Connect，S2 实测可用）。
// 失败写入源健康：资金流 host=tdx-mac，异动/排行 host=tdx-quote。

// 市场编号（gotdx types.Market*）：深 0、沪 1、北 2。
var (
	MarketSZ = types.MarketSZ.Uint8()
	MarketSH = types.MarketSH.Uint8()
	MarketBJ = types.MarketBJ.Uint8()
)

// CapitalFlow 是单只标的当日与五日资金流向（单位：元，gotdx MACCapitalFlow 口径）。
// 当日列序为主力流入/流出、散户流入/流出；五日列序为“主力买入/卖出”、超大/大/中/小单净额。
//
// 两套分类口径不同（v5-D 实测核对）：
//   - 当日只有“主力 / 散户”两分（主力净额 + 散户净额 ≈ 0），没有按单笔金额分档的数据，今日主力净额 = 流入 − 流出。
//   - 五日的超大/大/中/小单四档净额合计 ≈ 0，按单笔金额分档；五日“主力买入/卖出”两列语义没有文档（gotdx 也标“待确认”），
//     买入 − 卖出与四档对不上（600519：−0.05 亿 vs 超大 + 大 −10.1 亿，东财五日主力 −10.7 亿）。
//     所以五日主力净额按行情软件的通行口径取“超大单 + 大单”，与下面四档同一套分类，两列原值只保留不展示。
type CapitalFlow struct {
	TodayMainIn      float64 // 当日主力流入（元）
	TodayMainOut     float64 // 当日主力流出（元）
	TodayMainNetIn   float64 // 当日主力净流入（元）
	TodayRetailIn    float64 // 当日散户流入（元）
	TodayRetailOut   float64 // 当日散户流出（元）
	TodayRetailNetIn float64 // 当日散户净流入（元）
	FiveDayMainBuy   float64 // 五日主力买入（元）
	FiveDayMainSell  float64 // 五日主力卖出（元）
	FiveDayMainNetIn float64 // 五日主力净流入（元）= 五日超大单 + 五日大单
	FiveDaySuperNet  float64 // 五日超大单净额（元）
	FiveDayLargeNet  float64 // 五日大单净额（元）
	FiveDayMediumNet float64 // 五日中单净额（元）
	FiveDaySmallNet  float64 // 五日小单净额（元）
}

// Unusual 是一条盘中异动（主力监控）。Desc/Value 为协议返回的中文纯文本，按纯文本处理。
type Unusual struct {
	Code   string // 六位纯代码
	Market uint8  // 市场编号
	Time   string // 时:分:秒
	Desc   string // 异动描述（纯文本）
	Value  string // 展示数值（纯文本）
	Type   uint8  // 异动类型原始编码
}

// TopBoardItem 是排行榜中的一只证券。Value 口径随榜单变化（涨幅/跌幅/振幅/涨速为百分比，
// 量比为比值，委比/换手为百分比），服务端原样返回。
type TopBoardItem struct {
	Market uint8   // 市场编号
	Code   string  // 六位纯代码
	Price  float64 // 当前价（元）
	Value  float64 // 上榜指标值
}

// TopBoard 是九组榜单（gotdx GetTopBoardReply）。一次调用返回全部榜单。
type TopBoard struct {
	Increase           []TopBoardItem // 涨幅榜
	Decrease           []TopBoardItem // 跌幅榜
	Amplitude          []TopBoardItem // 振幅榜
	RiseSpeed          []TopBoardItem // 涨速榜
	FallSpeed          []TopBoardItem // 跌速榜
	VolRatio           []TopBoardItem // 量比榜
	PosCommissionRatio []TopBoardItem // 正委比榜
	NegCommissionRatio []TopBoardItem // 负委比榜
	Turnover           []TopBoardItem // 换手率榜
}

// MonitorClient 抽象 T2 底层接口，供 job.TDXMonitor 用假实现测试（不真连网络）。
type MonitorClient interface {
	CapitalFlow(code string) (CapitalFlow, error)
	Unusual(market uint8, start, count uint32) ([]Unusual, error)
	TopBoard(size uint8) (TopBoard, error)
	Close() error
}

// monitorClient 是真实客户端：MAC 与行情两条单连接，各自懒连接、出错断开下次重连。
type monitorClient struct {
	mu       sync.Mutex
	mac      *gotdx.Client
	quote    *gotdx.Client
	quoteIdx int // 当前（或下一次建连起始）的行情主站下标
}

// NewMonitorClient 构造 T2 客户端（不立即联网，首次调用各接口时懒连接对应主站）。
func NewMonitorClient() (MonitorClient, error) {
	return &monitorClient{}, nil
}

// ensureMAC 懒连接 MAC 专用主站：逐台探测（拨号成功不代表协议可用），与 T1 NewMACBoardClient 同法。
func (m *monitorClient) ensureMAC() (*gotdx.Client, error) {
	if m.mac != nil {
		return m.mac, nil
	}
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
		m.mac = c
		return c, nil
	}
	return nil, fmt.Errorf("tdx MAC 连接：%w", lastErr)
}

// ensureQuote 懒连接普通行情主站（S2 实测异动/排行可用）。
//
// V2（2026-12-11 盘中实测）：每台主站各自根据自己的行情快照计算异动，不同主站的列表同一时段约有
// 3%–8% 的条目不同、同一秒内顺序也不同。若配置地址池，gotdx 每分钟按测速把连接迁到更快的主站，
// 异动采集器看到的列表就每分钟“变一次”。所以只给 gotdx 一个地址（没有候选可换），
// 由这里在连接或请求失败时按顺序轮换到下一台。
func (m *monitorClient) ensureQuote() (*gotdx.Client, error) {
	if m.quote != nil {
		return m.quote, nil
	}
	addrs := gotdx.MainHostAddresses()
	if len(addrs) == 0 {
		return nil, fmt.Errorf("tdx: 没有行情主站地址")
	}
	var lastErr error
	for _, i := range quoteAddrOrder(len(addrs), m.quoteIdx, quoteConnectTries) {
		// 超时 6 秒：盘中实测尾页请求中位数约 130ms、最大约 5s；超时短一些，失败后换主站重试更快。
		c := gotdx.New(
			gotdx.WithTCPAddress(addrs[i]),
			gotdx.WithSingleConnectionMode(),
			gotdx.WithTimeoutSec(quoteTimeoutSec),
		)
		if _, err := c.Connect(); err != nil {
			_ = c.Disconnect()
			lastErr = err
			continue
		}
		m.quote, m.quoteIdx = c, i
		return c, nil
	}
	m.quoteIdx = (m.quoteIdx + quoteConnectTries) % len(addrs)
	return nil, fmt.Errorf("tdx 行情连接：%w", lastErr)
}

// quoteConnectTries 是一次建连最多尝试的主站数；quoteTimeoutSec 是行情连接与请求超时。
const (
	quoteConnectTries = 4
	quoteTimeoutSec   = 6
)

// quoteAddrOrder 返回从 start 起轮换的 n 个地址下标（不超过 total 个）。
func quoteAddrOrder(total, start, n int) []int {
	if total <= 0 {
		return nil
	}
	n = min(n, total)
	out := make([]int, 0, n)
	for k := range n {
		out = append(out, ((start%total)+total+k)%total)
	}
	return out
}

// dropQuote 断开当前行情连接，下次从下一台主站开始建连（调用方持有 m.mu）。
func (m *monitorClient) dropQuote(c *gotdx.Client) {
	_ = c.Disconnect()
	m.quote = nil
	m.quoteIdx++
}

func (m *monitorClient) CapitalFlow(code string) (CapitalFlow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, err := m.ensureMAC()
	if err != nil {
		return CapitalFlow{}, err
	}
	t0 := time.Now()
	reply, err := c.MACCapitalFlow(market(code), code)
	if err != nil {
		ds.RecordSourceHealth("tdx-mac", 0, time.Since(t0), true)
		_ = c.Disconnect()
		m.mac = nil
		return CapitalFlow{}, err
	}
	ds.RecordSourceHealth("tdx-mac", 200, time.Since(t0), false)
	return CapitalFlow{
		TodayMainIn:      reply.TodayMainIn,
		TodayMainOut:     reply.TodayMainOut,
		TodayMainNetIn:   reply.TodayMainNetIn,
		TodayRetailIn:    reply.TodayRetailIn,
		TodayRetailOut:   reply.TodayRetailOut,
		TodayRetailNetIn: reply.TodayRetailNetIn,
		FiveDayMainBuy:   reply.FiveDayMainBuy,
		FiveDayMainSell:  reply.FiveDayMainSell,
		FiveDayMainNetIn: fiveDayMainNet(reply.FiveDaySuperNet, reply.FiveDayLargeNet),
		FiveDaySuperNet:  reply.FiveDaySuperNet,
		FiveDayLargeNet:  reply.FiveDayLargeNet,
		FiveDayMediumNet: reply.FiveDayMediumNet,
		FiveDaySmallNet:  reply.FiveDaySmallNet,
	}, nil
}

// fiveDayMainNet：五日主力净额 = 超大单净额 + 大单净额（与四档同一套按单笔金额的分类）。
func fiveDayMainNet(super, large float64) float64 { return super + large }

func (m *monitorClient) Unusual(market uint8, start, count uint32) ([]Unusual, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, err := m.ensureQuote()
	if err != nil {
		return nil, err
	}
	t0 := time.Now()
	list, err := c.StockUnusual(market, start, count)
	if err != nil {
		ds.RecordSourceHealth("tdx-quote", 0, time.Since(t0), true)
		m.dropQuote(c)
		return nil, err
	}
	ds.RecordSourceHealth("tdx-quote", 200, time.Since(t0), false)
	out := make([]Unusual, 0, len(list))
	for _, item := range list {
		code := normalizeMemberCode(item.Code)
		if code == "" {
			continue
		}
		out = append(out, Unusual{
			Code:   code,
			Market: uint8(item.Market),
			Time:   strings.TrimSpace(item.Time),
			Desc:   strings.TrimSpace(item.Desc),
			Value:  strings.TrimSpace(item.Value),
			Type:   item.UnusualType,
		})
	}
	return out, nil
}

func (m *monitorClient) TopBoard(size uint8) (TopBoard, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, err := m.ensureQuote()
	if err != nil {
		return TopBoard{}, err
	}
	t0 := time.Now()
	reply, err := c.StockTopBoard(types.CategoryA, size)
	if err != nil {
		ds.RecordSourceHealth("tdx-quote", 0, time.Since(t0), true)
		m.dropQuote(c)
		return TopBoard{}, err
	}
	ds.RecordSourceHealth("tdx-quote", 200, time.Since(t0), false)
	return TopBoard{
		Increase:           convertTopBoardItems(reply.Increase),
		Decrease:           convertTopBoardItems(reply.Decrease),
		Amplitude:          convertTopBoardItems(reply.Amplitude),
		RiseSpeed:          convertTopBoardItems(reply.RiseSpeed),
		FallSpeed:          convertTopBoardItems(reply.FallSpeed),
		VolRatio:           convertTopBoardItems(reply.VolRatio),
		PosCommissionRatio: convertTopBoardItems(reply.PosCommissionRatio),
		NegCommissionRatio: convertTopBoardItems(reply.NegCommissionRatio),
		Turnover:           convertTopBoardItems(reply.Turnover),
	}, nil
}

// convertTopBoardItems 把协议榜单条目转为输出条目。协议价格/指标值为 float32，
// 转 float64 后带噪声（25.24→25.239999771118164）；输出时价格按 2 位、指标值按 4 位
// 四舍五入（北交所、科创板同样 2 位）。非法代码跳过。
func convertTopBoardItems(items []proto.TopBoardItem) []TopBoardItem {
	out := make([]TopBoardItem, 0, len(items))
	for _, it := range items {
		code := normalizeMemberCode(it.Code)
		if code == "" {
			continue
		}
		out = append(out, TopBoardItem{
			Market: it.Market,
			Code:   code,
			Price:  math.Round(it.Price*100) / 100,
			Value:  math.Round(it.Value*10000) / 10000,
		})
	}
	return out
}

func (m *monitorClient) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.mac != nil {
		_ = m.mac.Disconnect()
		m.mac = nil
	}
	if m.quote != nil {
		_ = m.quote.Disconnect()
		m.quote = nil
	}
	return nil
}
