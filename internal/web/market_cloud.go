package web

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/datasource/tdx"
	"market-thermometer/internal/job"
	"market-thermometer/internal/store"
)

// v4 P4：云图数据（方案 2.1、7.1）。一次返回“一级行业 → 二级行业 → 个股”三层，个股字段压成数组
// [代码, 名称, 涨跌, 现价, 成交额, 总市值, 流通市值, 振幅]，供 P6 的 Canvas 云图与首页小图使用。
//   - 个股口径：首页全市场扫描（交易时段每 60 秒一轮）；市值 = 最近交易日估值按现价换算；
//   - 行业归属：主行业（二级，level=2，与选股、归因同一口径）→ 一级（按成分包含推导的 parent_code）；
//     没有主行业的股票、推不出一级的二级行业都归“其他”，保证只数与涨跌家数对得上；
//   - 行业涨跌：全市场范围优先用通达信板块指数（二级类型 0、一级类型 7），取不到或非全市场范围时
//     用所示成分按流通市值加权（est=true）；
//   - 结果按（快照版本、板块版本、指数名单版本、范围、面积口径）缓存成 JSON 与 gzip 字节，同一轮扫描内重复请求不再计算。

const (
	cloudOther     = "other" // “其他”分组的代码
	cloudOtherName = "其他"
)

// cloudFields 是个股数组每一列的含义（接口里一并返回，前端按名取列）。
var cloudFields = []string{"code", "name", "pct", "price", "amount", "mv", "floatMv", "amp", "sharesPending"}

// cloudScope 是云图左栏的一个范围。
type cloudScope struct {
	Key       string // 接口参数 scope
	Name      string
	IndexCode string // 对应的实时指数（左栏显示指数涨跌用）；全图与自选为空
	Index     string // 需要成分名单的指数代码（沪深300、中证A500）
}

var cloudScopes = []cloudScope{
	{Key: "all", Name: "A股全图"},
	{Key: "sh", Name: "上证A股", IndexCode: "000001"},
	{Key: "sz", Name: "深证A股", IndexCode: "399001"},
	{Key: "hs300", Name: "沪深300", IndexCode: "000300", Index: "000300"},
	{Key: "a500", Name: "中证A500", IndexCode: "000510", Index: "000510"},
	{Key: "cyb", Name: "创业板", IndexCode: "399006"},
	{Key: "kcb", Name: "科创板", IndexCode: "000688"},
	{Key: "bj", Name: "北交所", IndexCode: "899050"},
	{Key: "mine", Name: "自选与持仓"},
}

var cloudSizes = map[string]bool{"mv": true, "float": true, "amount": true}

func findCloudScope(key string) (cloudScope, bool) {
	for _, sc := range cloudScopes {
		if sc.Key == key {
			return sc, true
		}
	}
	return cloudScope{}, false
}

// cloudScopeMatch 判断个股是否落在按代码段划分的范围里（指数与自选另行按名单判断）。
func cloudScopeMatch(key, code string, st job.HomeStock) bool {
	switch key {
	case "sh":
		return st.Market == tdx.MarketSH
	case "sz":
		return st.Market != tdx.MarketSH && st.Market != tdx.MarketBJ
	case "cyb":
		return ds.IsChiNext(code)
	case "kcb":
		return strings.HasPrefix(code, "688") || strings.HasPrefix(code, "689")
	case "bj":
		return st.Market == tdx.MarketBJ
	}
	return true
}

// cloudSizeOf 是个股在某面积口径下的面积值（元）。
func cloudSizeOf(size string, st job.HomeStock) float64 {
	switch size {
	case "float":
		return st.FloatMV
	case "amount":
		return st.Amount
	}
	return st.TotalMV
}

type cloudBreadth struct {
	Up     int `json:"up"`
	Flat   int `json:"flat"`
	Down   int `json:"down"`
	Halted int `json:"halted"`
}

func (b *cloudBreadth) add(st job.HomeStock) {
	if st.NoTrade() {
		b.Halted++
		return
	}
	diff := math.Round((st.Price-st.PreClose)*1000) / 1000
	switch {
	case diff > 0:
		b.Up++
	case diff < 0:
		b.Down++
	default:
		b.Flat++
	}
}

// cloudNode 是一个行业块（一级或二级）。一级块带 Children，二级块带 Stocks。
type cloudNode struct {
	Code   string  `json:"code"`
	Name   string  `json:"name"`
	Pct    float64 `json:"pct"`    // 涨跌（小数）
	Est    bool    `json:"est"`    // true：不是板块指数，是所示成分按流通市值加权
	Amount float64 `json:"amount"` // 成交额（元）
	Size   float64 `json:"size"`   // 面积（按所选口径，元）
	Count  int     `json:"count"`
	cloudBreadth
	Children []*cloudNode `json:"children,omitempty"`
	Stocks   [][]any      `json:"stocks,omitempty"`

	weighted, weight float64 // 加权涨跌的分子、分母（流通市值，缺时成交额）
	rows             []cloudSecurityRow
}

type cloudSecurityRow struct {
	code string
	st   job.HomeStock
	size float64
}

// cloudModelInput 是构建云图的全部输入（纯函数，便于单测）。
type cloudModelInput struct {
	Stocks  map[string]job.HomeStock
	Names   map[string]string
	Primary map[string]store.Board // 个股 → 主行业（二级）
	Parent  map[string]string      // 二级行业代码 → 一级行业代码
	L1Names map[string]string      // 一级行业代码 → 名称
	L2Pct   map[string]float64     // 二级板块指数涨跌（只在全市场范围使用）
	L1Pct   map[string]float64     // 一级板块指数涨跌（只在全市场范围使用）
	Size    string
	Keep    func(code string, st job.HomeStock) bool // 范围过滤；nil 表示全部
}

// cloudModel 是一次构建的结果。
type cloudModel struct {
	Groups  []*cloudNode
	Breadth cloudBreadth
	Amount  float64
	Count   int
	Pct     float64 // 范围加权涨跌（流通市值）
	NoSize  int     // 面积口径下没有数值的股票（例如缺估值），面积为 0，前端不画
}

// stockWeight 是加权涨跌的权重：流通市值，缺时用成交额。
func stockWeight(st job.HomeStock) float64 {
	if st.FloatMV > 0 {
		return st.FloatMV
	}
	return st.Amount
}

func roundTo(v float64, digits int) float64 {
	p := math.Pow10(digits)
	return math.Round(v*p) / p
}

func buildCloudModel(in cloudModelInput) cloudModel {
	l2 := map[string]*cloudNode{}
	var m cloudModel
	var wSum, wPct float64
	for code, st := range in.Stocks {
		if in.Keep != nil && !in.Keep(code, st) {
			continue
		}
		ind, ok := in.Primary[code]
		key, name := cloudOther, cloudOtherName
		if ok {
			key, name = ind.Code, ind.Name
		}
		n := l2[key]
		if n == nil {
			n = &cloudNode{Code: key, Name: name}
			l2[key] = n
		}
		size := cloudSizeOf(in.Size, st)
		if size <= 0 {
			m.NoSize++
			size = 0
		}
		n.rows = append(n.rows, cloudSecurityRow{code: code, st: st, size: size})
		n.Count++
		n.Amount += st.Amount
		n.Size += size
		n.cloudBreadth.add(st)
		m.Breadth.add(st)
		m.Count++
		m.Amount += st.Amount
		if pct, ok := st.Pct(); ok && st.Amount > 0 {
			w := stockWeight(st)
			n.weighted += pct * w
			n.weight += w
			wPct += pct * w
			wSum += w
		}
	}
	if wSum > 0 {
		m.Pct = wPct / wSum
	}
	l1 := map[string]*cloudNode{}
	for code, n := range l2 {
		if p, ok := in.L2Pct[code]; ok {
			n.Pct = p
		} else {
			n.Est = true
			if n.weight > 0 {
				n.Pct = n.weighted / n.weight
			}
		}
		sort.Slice(n.rows, func(i, j int) bool {
			if n.rows[i].size != n.rows[j].size {
				return n.rows[i].size > n.rows[j].size
			}
			return n.rows[i].code < n.rows[j].code
		})
		n.Stocks = make([][]any, 0, len(n.rows))
		for _, r := range n.rows {
			n.Stocks = append(n.Stocks, cloudStockRow(r.code, in.Names[r.code], r.st))
		}
		parent := in.Parent[code]
		if code == cloudOther || parent == "" {
			parent = cloudOther
		}
		g := l1[parent]
		if g == nil {
			name := in.L1Names[parent]
			if parent == cloudOther || name == "" {
				parent, name = cloudOther, cloudOtherName
			}
			g = l1[parent]
			if g == nil {
				g = &cloudNode{Code: parent, Name: name}
				l1[parent] = g
			}
		}
		g.Children = append(g.Children, n)
		g.Count += n.Count
		g.Amount += n.Amount
		g.Size += n.Size
		g.Up += n.Up
		g.Down += n.Down
		g.Flat += n.Flat
		g.Halted += n.Halted
		g.weighted += n.weighted
		g.weight += n.weight
	}
	for code, g := range l1 {
		if p, ok := in.L1Pct[code]; ok {
			g.Pct = p
		} else {
			g.Est = true
			if g.weight > 0 {
				g.Pct = g.weighted / g.weight
			}
		}
		sortCloudNodes(g.Children)
		m.Groups = append(m.Groups, g)
	}
	sortCloudNodes(m.Groups)
	for _, g := range m.Groups {
		g.Pct = roundTo(g.Pct, 5)
		for _, c := range g.Children {
			c.Pct = roundTo(c.Pct, 5)
		}
	}
	m.Pct = roundTo(m.Pct, 5)
	return m
}

// sortCloudNodes 按面积降序（面积相同按成交额、代码），“其他”排最后。
func sortCloudNodes(nodes []*cloudNode) {
	sort.Slice(nodes, func(i, j int) bool {
		a, b := nodes[i], nodes[j]
		if (a.Code == cloudOther) != (b.Code == cloudOther) {
			return b.Code == cloudOther
		}
		if a.Size != b.Size {
			return a.Size > b.Size
		}
		if a.Amount != b.Amount {
			return a.Amount > b.Amount
		}
		return a.Code < b.Code
	})
}

// cloudStockRow 把一只股票压成数组：[代码, 名称, 涨跌(小数，停牌为 null), 现价, 成交额(元), 总市值(元), 流通市值(元), 振幅(小数), 股本待核(1/0)]。
// 没有的数值写 null（不用 0 冒充）。
func cloudStockRow(code, name string, st job.HomeStock) []any {
	var pct, amp, mv, fmv any
	if p, ok := st.Pct(); ok && st.Amount > 0 {
		pct = roundTo(p, 5)
	}
	if a, ok := st.Amp(); ok && st.Amount > 0 {
		amp = roundTo(a, 4)
	}
	if st.TotalMV > 0 {
		mv = math.Round(st.TotalMV)
	}
	if st.FloatMV > 0 {
		fmv = math.Round(st.FloatMV)
	}
	price := st.Price
	if price <= 0 {
		price = st.PreClose
	}
	pending := 0
	if st.SharesPending {
		pending = 1
	}
	return []any{code, name, pct, roundTo(price, 3), math.Round(st.Amount), mv, fmv, amp, pending}
}

// ---- 状态与缓存 ----

// cloudState 是云图接口的进程内缓存。挂在包级表上（按 *Server 区分）而不是 Server 结构体：
// v4 批次 0 多个工作包并行改 server.go，这里避免碰同一文件；行为与字段放在 Server 上等价。
type cloudState struct {
	mu       sync.Mutex
	stamp    string                 // 板块版本（BoardStamp）
	primary  map[string]store.Board // 个股 → 主行业
	parent   map[string]string      // 二级 → 一级
	l1Names  map[string]string
	l2Names  map[string]string
	l2Level  map[string]int // 行业代码 → 层级（sector 接口校验）
	namesFor string         // names 对应的快照版本（HomeMarketSnapshot.Version）
	names    map[string]string
	payloads map[string]*cloudPayload
	syncer   *job.IndexMemberSyncer
}

type cloudPayload struct {
	raw, gz []byte
}

var cloudStates sync.Map // *Server → *cloudState

func (s *Server) cloudState() *cloudState {
	if v, ok := cloudStates.Load(s); ok {
		return v.(*cloudState)
	}
	v, _ := cloudStates.LoadOrStore(s, &cloudState{payloads: map[string]*cloudPayload{}, syncer: job.NewIndexMemberSyncer(s.store)})
	return v.(*cloudState)
}

// loadIndustry 按板块版本缓存主行业与一级归属（板块每天同步一次，版本不变就不重读）。
func (s *Server) cloudIndustry(ctx context.Context, cs *cloudState) (map[string]store.Board, map[string]string, map[string]string, error) {
	stamp, err := s.store.BoardStamp(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	cs.mu.Lock()
	if cs.stamp == stamp && cs.primary != nil {
		p, par, n := cs.primary, cs.parent, cs.l1Names
		cs.mu.Unlock()
		return p, par, n, nil
	}
	cs.mu.Unlock()
	primary, err := s.store.AllPrimaryIndustries(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	boards, err := s.store.IndustryBoards(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	parent, l1Names, l2Names, levels := map[string]string{}, map[string]string{}, map[string]string{}, map[string]int{}
	for _, b := range boards {
		levels[b.Code] = b.Level
		switch b.Level {
		case 1:
			l1Names[b.Code] = b.Name
		case 2:
			l2Names[b.Code] = b.Name
			if b.ParentCode != "" {
				parent[b.Code] = b.ParentCode
			}
		}
	}
	cs.mu.Lock()
	cs.stamp, cs.primary, cs.parent, cs.l1Names, cs.l2Names, cs.l2Level = stamp, primary, parent, l1Names, l2Names, levels
	cs.payloads = map[string]*cloudPayload{}
	cs.mu.Unlock()
	return primary, parent, l1Names, nil
}

// cloudNames 每轮快照批量查一次全部名称（缺名的交给后台补名）。
func (s *Server) cloudNames(ctx context.Context, cs *cloudState, snap *job.HomeMarketSnapshot) map[string]string {
	cs.mu.Lock()
	if cs.names != nil && cs.namesFor == snap.Version() {
		n := cs.names
		cs.mu.Unlock()
		return n
	}
	cs.mu.Unlock()
	secs := make([]store.Security, 0, len(snap.Stocks))
	for code := range snap.Stocks {
		secs = append(secs, store.Security{Kind: store.SecStock, Code: code})
	}
	got := s.secNames(ctx, secs)
	names := make(map[string]string, len(got))
	prefix := store.SecStock + ":"
	for k, v := range got {
		names[strings.TrimPrefix(k, prefix)] = v
	}
	cs.mu.Lock()
	cs.names, cs.namesFor = names, snap.Version()
	cs.mu.Unlock()
	return names
}

// cloudPlainNames：简称带交易所临时前缀（XD 除息等）的股票，在加前缀之前的简称（v4 P18，复评 P2-9）。
// 格子里显示它（没有就由前端去掉前缀显示），浮窗再写出交易所的写法并解释前缀。
func (s *Server) cloudPlainNames(ctx context.Context, names map[string]string) map[string]string {
	var codes []string
	for code, name := range names {
		if p, _ := store.SplitExchangeNamePrefix(name); p != "" {
			codes = append(codes, code)
		}
	}
	if len(codes) == 0 {
		return nil
	}
	plain, err := s.store.PlainNames(ctx, codes)
	if err != nil {
		return nil
	}
	return plain
}

func boardPctMap(quotes []tdx.BoardQuote) map[string]float64 {
	out := map[string]float64{}
	for _, b := range quotes {
		if b.Price > 0 && b.PreClose > 0 {
			out[b.Code] = b.Price/b.PreClose - 1
		}
	}
	return out
}

// cloudScopeView 是左栏一个范围的摘要。
type cloudScopeView struct {
	Key       string  `json:"key"`
	Name      string  `json:"name"`
	IndexCode string  `json:"indexCode,omitempty"`
	Available bool    `json:"available"`
	Reason    string  `json:"reason,omitempty"`
	Count     int     `json:"count"`
	Pct       float64 `json:"pct"` // 范围内按流通市值加权的涨跌（小数）
	Source    string  `json:"source,omitempty"`
	UpdatedAt string  `json:"updatedAt,omitempty"` // 成分名单更新时间
}

// indexScopeReason 把成分名单状态翻成给人看的说明。
func indexScopeReason(meta store.IndexMemberMeta) string {
	if meta.LastError != "" {
		return "成分数据暂时取不到（" + meta.LastError + "），其余范围照常"
	}
	return "成分名单还在获取（中证官网，约 1 分钟），其余范围照常"
}

// codeSetStamp 是代码集合的指纹（排序后拼接），进缓存键用。
func codeSetStamp(set map[string]bool) string {
	codes := make([]string, 0, len(set))
	for c, ok := range set {
		if ok {
			codes = append(codes, c)
		}
	}
	sort.Strings(codes)
	return strings.Join(codes, ",")
}

// cloudKeepers 返回每个范围的过滤函数与状态（指数名单缺失时 available=false）。
func cloudKeepers(members map[string]job.CloudMembers, mine map[string]bool) (map[string]func(string, job.HomeStock) bool, map[string]cloudScopeView, string) {
	keep := map[string]func(string, job.HomeStock) bool{}
	views := map[string]cloudScopeView{}
	var stamp []string
	for _, sc := range cloudScopes {
		v := cloudScopeView{Key: sc.Key, Name: sc.Name, IndexCode: sc.IndexCode, Available: true}
		key := sc.Key
		switch {
		case sc.Index != "":
			set, meta := members[sc.Index].Codes, members[sc.Index].Meta
			stamp = append(stamp, fmt.Sprintf("%s:%d", sc.Index, meta.UpdatedAt))
			if len(set) == 0 {
				v.Available = false
				v.Reason = indexScopeReason(meta)
				break
			}
			v.Source = meta.Source
			v.UpdatedAt = time.UnixMilli(meta.UpdatedAt).In(ds.Shanghai).Format(time.RFC3339)
			if meta.LastError != "" {
				v.Reason = "名单最近一次刷新失败（" + meta.LastError + "），沿用 " + time.UnixMilli(meta.UpdatedAt).In(ds.Shanghai).Format("01-02") + " 的名单"
			}
			keep[key] = func(code string, _ job.HomeStock) bool { return set[code] }
		case key == "mine":
			if len(mine) == 0 {
				v.Available = false
				v.Reason = "还没有自选或持仓：先在看盘页加自选"
				break
			}
			keep[key] = func(code string, _ job.HomeStock) bool { return mine[code] }
		case key == "all":
			keep[key] = nil
		default:
			keep[key] = func(code string, st job.HomeStock) bool { return cloudScopeMatch(key, code, st) }
		}
		views[key] = v
	}
	return keep, views, strings.Join(stamp, ",")
}

// marketCloud GET /api/market/cloud?scope=all|sh|sz|hs300|a500|cyb|kcb|bj|mine&size=mv|float|amount
func (s *Server) marketCloud(w http.ResponseWriter, r *http.Request) {
	s.startHome()
	ctx := r.Context()
	q := r.URL.Query()
	scopeKey := q.Get("scope")
	if scopeKey == "" {
		scopeKey = "all"
	}
	if _, ok := findCloudScope(scopeKey); !ok {
		writeErr(w, http.StatusBadRequest, "scope 只能是 all、sh、sz、hs300、a500、cyb、kcb、bj、mine")
		return
	}
	size := q.Get("size")
	if size == "" {
		size = "mv"
	}
	if !cloudSizes[size] {
		writeErr(w, http.StatusBadRequest, "size 只能是 mv、float、amount")
		return
	}
	// v4 P18（复评 P2-5）：首页小图每个二级行业只画面积最大的 12 只，top=N 时只给每个二级行业前 N 只、少给两列，
	// 体积约为全图的四分之一；全屏云图照常取全量。
	top := 0
	if raw := q.Get("top"); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 1 || v > cloudTopMax {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("top 只能是 1–%d", cloudTopMax))
			return
		}
		top = v
	}
	cs := s.cloudState()
	members := cs.syncer.EnsureFresh(ctx, s.goBackground)

	now := s.now()
	st := s.home.market.DisplayStatus(ctx, now)
	base := map[string]any{"scope": scopeKey, "size": size, "fields": cloudFields, "groups": []any{}, "scanning": st.Scanning, "fix": ""}
	if st.Snapshot == nil {
		s.home.market.Kick()
		base["available"] = false
		base["reason"] = noSnapshotReason(st.HomeMarketStatus, "画出云图")
		base["scanFailed"] = st.LastError != ""
		writeJSON(w, http.StatusOK, base)
		return
	}
	snap := st.Snapshot
	primary, parent, l1Names, err := s.cloudIndustry(ctx, cs)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	if len(primary) == 0 {
		s.missingBoards(ctx, base)
		writeJSON(w, http.StatusOK, base)
		return
	}
	// v7 W1：自选与持仓在任何范围下都要读——左栏那一行要显示它的涨跌与只数。以前只在 scope=mine 时读，
	// 其他范围下传进 cloudKeepers 的是空集，左栏就写成“没有自选”（12-21 主实例 10 只自选、5 只持仓）。
	mine := s.mineStockCodes(ctx)
	keepers, views, idxStamp := cloudKeepers(members, mine)
	// 市值还会不会变多：估值刚写入过，或首次初始化的估值阶段没做完。页面据此决定要不要接着重取；
	// 初始化暂停着也算，否则点“继续”之后，暂停时打开的页面不会再来取。
	capsFilling := snap.LacksCaps() && (st.CapsPending || s.domainFilling(ctx, job.HealthDomainValuation, "valuation") ||
		s.opt.Init != nil && s.opt.Init.Unfinished(ctx, "valuation"))
	phase := cloudPhase(now, snap) // 同一轮快照过了零点会从“已收盘”变成“非交易时段”，要进缓存键
	cacheKey := ""
	if scopeKey != "mine" {
		// 第一段是快照版本：补算名称与市值后行情时间不变，也要换新键；writeCloudJSON 按这一段清掉旧结果。
		// 缓存的整包里有左栏范围列表（含“自选与持仓”），自选变了要换新键。
		cacheKey = strings.Join([]string{snap.Version(), cs.stampValue(), idxStamp, scopeKey, size, fmt.Sprint(st.LastError != "", st.NoTrades, capsFilling, st.Restored, st.LatestClose), phase, strconv.Itoa(top), codeSetStamp(mine)}, "|")
		if p := cs.payload(cacheKey); p != nil {
			writeCloudPayload(w, r, p)
			return
		}
	}
	names := s.cloudNames(ctx, cs, snap)
	payload := map[string]any{
		"scope": scopeKey, "size": size, "fields": cloudFields, "scanning": st.Scanning, "fix": "",
		"asOf": rfc3339OrEmpty(snap.AsOf), "day": snap.Day, "quoteDay": s.snapQuoteDay(snap), "phase": phase,
		"boardsLive": len(snap.Boards) > 0, "l1Live": len(snap.BoardsL1) > 0,
		"capsDay": formatDayInt(snap.CapsDay), "capsFilling": capsFilling, "units": map[string]string{"pct": "小数", "amount": "元", "mv": "元", "amp": "小数"},
	}
	displayScanState(payload, st)
	// 左栏各范围的摘要（加权涨跌、只数）。
	scopeList := make([]cloudScopeView, 0, len(cloudScopes))
	for _, sc := range cloudScopes {
		v := views[sc.Key]
		if v.Available {
			keep := keepers[sc.Key]
			var wSum, wPct float64
			for code, x := range snap.Stocks {
				if keep != nil && !keep(code, x) {
					continue
				}
				v.Count++
				if pct, ok := x.Pct(); ok && x.Amount > 0 {
					wt := stockWeight(x)
					wPct += pct * wt
					wSum += wt
				}
			}
			if wSum > 0 {
				v.Pct = roundTo(wPct/wSum, 5)
			}
		}
		scopeList = append(scopeList, v)
	}
	payload["scopes"] = scopeList
	if plain := s.cloudPlainNames(ctx, names); len(plain) > 0 {
		payload["plainNames"] = plain
	}
	view := views[scopeKey]
	if !view.Available {
		payload["available"] = false
		payload["reason"] = view.Reason
		payload["groups"] = []any{}
		s.writeCloudJSON(w, r, cs, cacheKey, payload)
		return
	}
	isAll := scopeKey == "all"
	in := cloudModelInput{Stocks: snap.Stocks, Names: names, Primary: primary, Parent: parent, L1Names: l1Names, Size: size, Keep: keepers[scopeKey]}
	if isAll {
		in.L2Pct, in.L1Pct = boardPctMap(snap.Boards), boardPctMap(snap.BoardsL1)
	}
	model := buildCloudModel(in)
	summary := map[string]any{"count": model.Count, "up": model.Breadth.Up, "flat": model.Breadth.Flat, "down": model.Breadth.Down,
		"halted": model.Breadth.Halted, "amount": math.Round(model.Amount), "pct": model.Pct, "noSize": model.NoSize}
	// 较昨日同时只有沪深两市合计的曲线：只在全图范围给出，其余范围不编数。
	if isAll {
		summary["amountCompare"] = s.cloudAmountCompare(snap)
	}
	payload["summary"] = summary
	payload["available"] = len(model.Groups) > 0
	if len(model.Groups) == 0 {
		payload["reason"] = "这个范围里还没有能归到行业的股票"
	}
	groups := model.Groups
	if groups == nil {
		groups = []*cloudNode{}
	}
	if top > 0 {
		trimCloudStocks(groups, top)
		payload["fields"], payload["top"] = cloudTopFields, top
	}
	payload["groups"] = groups
	payload["counts"] = map[string]int{"l1": len(groups), "l2": countChildren(groups), "stocks": model.Count}
	s.writeCloudJSON(w, r, cs, cacheKey, payload)
}

// cloudAmountCompare 是云图左栏“较昨日同时”（沪深两市）。没有上一交易日的分钟曲线时与今日页市场带（homeBreadthView）
// 同一兜底：用本地日线的上一交易日全天，收盘后（final）才比全天，盘中只写上一交易日全天，不拿半天和全天比放量缩量。
func (s *Server) cloudAmountCompare(snap *job.HomeMarketSnapshot) map[string]any {
	a := s.homeAmountFor(snap)
	cmp := map[string]any{"basis": "沪深两市", "today": math.Round(a.Today), "comparable": a.Comparable}
	if a.PrevDay != "" {
		cmp["prevDay"] = a.PrevDay
	}
	if a.PrevTotal > 0 {
		cmp["prevTotal"] = math.Round(a.PrevTotal)
	}
	if a.Comparable {
		cmp["prevSame"], cmp["delta"] = math.Round(a.PrevSame), math.Round(a.Today-a.PrevSame)
	}
	if a.Daily {
		cmp["prevSource"] = "daily"
	}
	if a.Final {
		cmp["final"] = true
	}
	if a.Filling {
		cmp["prevFilling"] = true
	}
	return cmp
}

// cloudTopMax：top 参数的上限（首页小图用 12）。
const cloudTopMax = 50

// cloudTopFields 是 top=N 时个股数组的列（小图不用流通市值与振幅）。
var cloudTopFields = []string{"code", "name", "pct", "price", "amount", "mv", "sharesPending"}

// trimCloudStocks 每个二级行业只留面积最大的前 top 只（行已按面积降序），并去掉小图用不到的列。
// 行业的只数、成交额、涨跌家数仍是全部成分的。
func trimCloudStocks(groups []*cloudNode, top int) {
	keep := make([]int, len(cloudTopFields))
	for i, f := range cloudTopFields {
		keep[i] = slices.Index(cloudFields, f)
	}
	for _, g := range groups {
		for _, c := range g.Children {
			rows := c.Stocks[:min(top, len(c.Stocks))]
			out := make([][]any, len(rows))
			for i, row := range rows {
				r := make([]any, len(keep))
				for j, k := range keep {
					r[j] = row[k]
				}
				out[i] = r
			}
			c.Stocks = out
		}
	}
}

func countChildren(groups []*cloudNode) int {
	n := 0
	for _, g := range groups {
		n += len(g.Children)
	}
	return n
}

func formatDayInt(d int) string {
	if d <= 0 {
		return ""
	}
	return fmt.Sprintf("%04d-%02d-%02d", d/10000, d/100%100, d%100)
}

// cloudPhase 是数据所处的时段：trading 交易中（每分钟刷新）、closed 当日已收盘定格、offhours 非交易时段（显示最近交易日）。
func cloudPhase(now time.Time, snap *job.HomeMarketSnapshot) string {
	if isCNTradingSession(now) {
		return "trading"
	}
	local := snap.AsOf.In(ds.Shanghai)
	if snap.Day == now.In(ds.Shanghai).Format(time.DateOnly) && local.Hour()*60+local.Minute() >= 15*60 {
		return "closed"
	}
	return "offhours"
}

func (cs *cloudState) stampValue() string {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	return cs.stamp
}

func (cs *cloudState) payload(key string) *cloudPayload {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	return cs.payloads[key]
}

// writeCloudJSON 序列化一次并按需缓存（只保留最近一轮快照的结果）。
func (s *Server) writeCloudJSON(w http.ResponseWriter, r *http.Request, cs *cloudState, key string, payload map[string]any) {
	raw, err := json.Marshal(payload)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	p := &cloudPayload{raw: append(raw, '\n')}
	if key != "" {
		p.gz = gzipBytes(p.raw)
		prefix, _, _ := strings.Cut(key, "|")
		cs.mu.Lock()
		for k := range cs.payloads {
			if !strings.HasPrefix(k, prefix+"|") {
				delete(cs.payloads, k)
			}
		}
		cs.payloads[key] = p
		cs.mu.Unlock()
	}
	writeCloudPayload(w, r, p)
}

// writeCloudPayload 写缓存好的字节；客户端接受 gzip 时直接写预压缩的版本（同一轮快照只压缩一次）。
func writeCloudPayload(w http.ResponseWriter, r *http.Request, p *cloudPayload) {
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Add("Vary", "Accept-Encoding")
	if p.gz != nil && strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		h.Set("Content-Encoding", "gzip")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(p.gz)
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(p.raw)
}

// ---- 子行业成分（浮窗） ----

// marketCloudSector GET /api/market/cloud/sector?code=<二级或一级行业代码>
// 返回该行业的全部成分（排序字段齐全）与每只股票当天的迷你分时（每分钟一点，相对昨收的万分比整数，缺口为 null）。
func (s *Server) marketCloudSector(w http.ResponseWriter, r *http.Request) {
	s.startHome()
	ctx := r.Context()
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	if code == "" {
		writeErr(w, http.StatusBadRequest, "缺少行业代码 code")
		return
	}
	cs := s.cloudState()
	primary, parent, l1Names, err := s.cloudIndustry(ctx, cs)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	cs.mu.Lock()
	l2Names, levels := cs.l2Names, cs.l2Level
	cs.mu.Unlock()
	level := levels[code]
	name := l2Names[code]
	switch {
	case code == cloudOther:
		level, name = 2, cloudOtherName
	case level == 1:
		name = l1Names[code]
	case level == 2:
	default:
		writeErr(w, http.StatusNotFound, "找不到这个行业（只支持一级、二级行业代码）")
		return
	}
	st := s.home.market.DisplayStatus(ctx, s.now())
	payload := map[string]any{"code": code, "name": name, "level": level, "fields": cloudFields, "stocks": []any{}, "spark": []any{}}
	if level == 2 && code != cloudOther {
		if p := parent[code]; p != "" {
			payload["parent"] = map[string]string{"code": p, "name": l1Names[p]}
		}
	}
	if st.Snapshot == nil {
		s.home.market.Kick()
		payload["available"] = false
		payload["reason"] = noSnapshotReason(st.HomeMarketStatus, "列出成分股")
		writeJSON(w, http.StatusOK, payload)
		return
	}
	snap := st.Snapshot
	displayScanState(payload, st)
	names := s.cloudNames(ctx, cs, snap)
	keep := func(c string, _ job.HomeStock) bool {
		ind, ok := primary[c]
		switch {
		case code == cloudOther:
			return !ok
		case !ok:
			return false
		case level == 1:
			return parent[ind.Code] == code
		}
		return ind.Code == code
	}
	model := buildCloudModel(cloudModelInput{Stocks: snap.Stocks, Names: names, Primary: primary, Parent: parent, L1Names: l1Names,
		L2Pct: boardPctMap(snap.Boards), L1Pct: boardPctMap(snap.BoardsL1), Size: "mv", Keep: keep})
	var node *cloudNode
	for _, g := range model.Groups {
		if level == 1 && g.Code == code {
			node = g
		}
		for _, c := range g.Children {
			if level == 2 && c.Code == code {
				node = c
			}
		}
	}
	payload["available"] = node != nil
	if node == nil {
		payload["reason"] = "这个行业现在没有成分股行情"
		writeJSON(w, http.StatusOK, payload)
		return
	}
	payload["pct"], payload["est"] = node.Pct, node.Est
	payload["up"], payload["down"], payload["flat"], payload["halted"] = node.Up, node.Down, node.Flat, node.Halted
	payload["amount"], payload["count"] = math.Round(node.Amount), node.Count
	var rows [][]any
	if level == 1 {
		for _, c := range node.Children {
			rows = append(rows, c.Stocks...)
		}
	} else {
		rows = node.Stocks
	}
	minutes := s.home.market.Minutes()
	if st.Restored {
		minutes = job.NewMinuteBook() // 不把刚扫到的分时叠到旧行情上
	}
	spark := make([]any, 0, len(rows))
	for _, row := range rows {
		c, _ := row[0].(string)
		_, series := minutes.Series(c)
		spark = append(spark, sparkBasisPoints(series, snap.Stocks[c].PreClose))
	}
	if rows == nil {
		rows = [][]any{}
	}
	payload["stocks"], payload["spark"] = rows, spark
	if plain := s.cloudPlainNames(ctx, names); len(plain) > 0 {
		payload["plainNames"] = plain
	}
	payload["minutes"] = map[string]any{"day": minutes.Day(), "slots": job.MinuteSlots, "unit": "每分钟一点，相对昨收的万分比", "live": !st.Restored && isCNTradingSession(s.now())}
	payload["asOf"], payload["day"] = rfc3339OrEmpty(snap.AsOf), snap.Day
	// 盘中带分时时一个大行业可达几百 KB：客户端接受 gzip 就压缩后再写（不缓存，每次按当前快照现算）。
	raw, err := json.Marshal(payload)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	p := &cloudPayload{raw: append(raw, '\n')}
	if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		p.gz = gzipBytes(p.raw)
	}
	writeCloudPayload(w, r, p)
}

// sparkBasisPoints 把分时价格换成相对昨收的万分比整数（缺口为 nil），压缩浮窗数据体积。
func sparkBasisPoints(series []float32, preClose float64) []any {
	if len(series) == 0 || preClose <= 0 {
		return []any{}
	}
	out := make([]any, len(series))
	for i, v := range series {
		if math.IsNaN(float64(v)) || v <= 0 {
			continue
		}
		out[i] = int(math.Round((float64(v)/preClose - 1) * 10000))
	}
	return out
}

// gzipBytes 用最快档压缩；失败返回 nil（调用方退回写原文）。
func gzipBytes(raw []byte) []byte {
	var buf bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	_, _ = zw.Write(raw)
	if zw.Close() != nil {
		return nil
	}
	return buf.Bytes()
}
