package web

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"slices"
	"sort"
	"time"
	"unicode"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/store"
)

// v4 P10：资讯 AI 摘要与影响判断（方案 7.4，决策 D4）。
//   - 列表与详情里的 AI 摘要只在“模型已配置且资讯 AI 开关打开”时返回；关闭后同一位置退回规则摘要
//     （原文前 60 字 + 规则分类，前端生成），并且不返回任何方向（与 AI 解读卡的 Peek 一致：看当前状态，不看库里存过什么）；
//   - GET /api/news/ai        AI 状态（是否生效、为什么没生效）与方向判断战绩（1/5/20 日相对行业超额）；
//   - GET /api/news/today-top “今天与你有关的 3 件事”：规则排序取前 3 条，一句话用该条的 AI 摘要（没有就由前端取原文前 60 字）。

// newsAIStatus 是资讯 AI 当前是否生效。
type newsAIStatus struct {
	Configured bool   `json:"configured"` // 投研模型已配置
	LLMTags    bool   `json:"llmTags"`    // 资讯 AI 开关（news.llmTags）
	Enabled    bool   `json:"enabled"`    // 两者都满足才生成、才展示 AI 摘要与方向
	Reason     string `json:"reason,omitempty"`
}

const (
	newsAIReasonNoModel = "还没有配置 AI 模型：摘要显示原文前 60 字和规则分类，不给方向判断"
	newsAIReasonOff     = "资讯 AI 摘要没有打开（系统设置 · AI 里的“资讯 AI 摘要与打标”）：摘要显示原文前 60 字和规则分类，不给方向判断"
)

func (s *Server) newsAIState(ctx context.Context) newsAIStatus {
	st := newsAIStatus{Configured: s.ai != nil && s.ai.Status().EffectiveConfigured}
	if cfg, err := s.currentConfig(ctx); err == nil {
		st.LLMTags = cfg.News.LLMTags
	}
	st.Enabled = st.Configured && st.LLMTags
	switch {
	case !st.Configured:
		st.Reason = newsAIReasonNoModel
	case !st.LLMTags:
		st.Reason = newsAIReasonOff
	}
	return st
}

// gateNewsAI 在资讯 AI 未生效时去掉 AI 摘要、方向与旧的情感标签，只留规则信息。
func gateNewsAI(items []store.NewsRecord, enabled bool) {
	if enabled {
		return
	}
	for i := range items {
		items[i].AI = nil
		items[i].LLMSentiment, items[i].LLMsectors, items[i].LLMConfidence = "", nil, 0
	}
}

// newsAIHorizon 是方向判断在某个前瞻期的上线战绩。样本不足时比率为 nil。
type newsAIHorizon struct {
	Horizon   int      `json:"horizon"`
	N         int      `json:"n"` // 已到期、已评估的次数
	HitRate   *float64 `json:"hitRate"`
	AvgExcess *float64 `json:"avgExcess"`
}

type newsAITrack struct {
	Count      int             `json:"count"` // 已累计的方向判断次数（含未到期）
	Since      string          `json:"since,omitempty"`
	MinSamples int             `json:"minSamples"`
	Horizon    int             `json:"horizon"` // 文案用的前瞻期
	Sufficient bool            `json:"sufficient"`
	Horizons   []newsAIHorizon `json:"horizons"`
	Text       string          `json:"text"`
	Basis      string          `json:"basis"`
}

type newsAIResponse struct {
	newsAIStatus
	Track newsAITrack `json:"track"`
}

// newsAITrackHorizons 是界面展示的前瞻期（评估仍按全部期限算，60 日不展示）。
var newsAITrackHorizons = []int{1, 5, 20}

const newsAITrackHeadline = 5

// newsAITrackText 是方向判断战绩的一句话（决策 D4）：样本不足 TrackMinSamples 时只说累计次数。
func newsAITrackText(count int, h newsAIHorizon) string {
	if h.N < job.TrackMinSamples || h.HitRate == nil {
		return fmt.Sprintf("方向判断，尚无战绩（已累计 %d 次）", count)
	}
	return fmt.Sprintf("这类判断过去 %d 次，方向对了 %d%%（%d 个交易日后相对行业的超额看）", h.N, int(math.Round(*h.HitRate*100)), h.Horizon)
}

func (s *Server) newsAITrack(ctx context.Context) (newsAITrack, error) {
	out := newsAITrack{MinSamples: job.TrackMinSamples, Horizon: newsAITrackHeadline, Horizons: []newsAIHorizon{},
		Basis: "利好 / 利空判断记入信号表现：个股按它所属行业的等权成分算超额，行业按沪深300 算超额；方向与超额同号算“方向对了”。每个交易日收盘后评估。"}
	var headline newsAIHorizon
	for _, h := range newsAITrackHorizons {
		live, sufficient, err := job.LiveTrackRecord(ctx, s.store, store.SignalNewsAI, "", "", h)
		if err != nil {
			return out, err
		}
		out.Count, out.Since = live.Count, live.Since
		row := newsAIHorizon{Horizon: h, N: live.N}
		if sufficient {
			row.HitRate, row.AvgExcess = live.HitRate, live.AvgExcess
		}
		out.Horizons = append(out.Horizons, row)
		if h == newsAITrackHeadline {
			headline = row
			out.Sufficient = sufficient && row.HitRate != nil
		}
	}
	out.Text = newsAITrackText(out.Count, headline)
	return out, nil
}

// newsAI GET /api/news/ai
func (s *Server) newsAI(w http.ResponseWriter, r *http.Request) {
	track, err := s.newsAITrack(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, newsAIResponse{newsAIStatus: s.newsAIState(r.Context()), Track: track})
}

type newsTodayTopResponse struct {
	Items    []store.NewsRecord `json:"items"`
	Total    int                `json:"total"`    // 窗口内与我相关的事件数（同一事件已合并）
	Watching int                `json:"watching"` // 自选与持仓证券数（0 时前端引导去加自选）
	Since    int64              `json:"since"`
	AI       newsAIStatus       `json:"ai"`
}

const newsTodayTopN = 3

// rankTodayTop 是“今天与你有关的 3 件事”的规则排序（纯函数）：重要度高的在前；同级里没读过的在前；
// 再按有方向判断的 AI 摘要在前（模型认为对你的证券有影响）；最后按时间新的在前。
func rankTodayTop(items []store.NewsRecord, n int) []store.NewsRecord {
	out := append([]store.NewsRecord(nil), items...)
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Importance != b.Importance {
			return a.Importance > b.Importance
		}
		if a.Read != b.Read {
			return !a.Read
		}
		ad, bd := a.AI != nil && a.AI.Directional(), b.AI != nil && b.AI.Directional()
		if ad != bd {
			return ad
		}
		if a.TS != b.TS {
			return a.TS > b.TS
		}
		return a.ID > b.ID
	})
	// v4 P18（复评 P2-8）：同一事件的不同来源有时没能聚成一簇（例如两家媒体对同一公告的两种标题），
	// 这里按“关联证券相同、时间接近、标题大半相同”再合并一次：留排在前面的一条，来源并进去，空出的位置往后补。
	picked := make([]store.NewsRecord, 0, n)
	for _, item := range out {
		dup := -1
		for i := range picked {
			if sameNewsEvent(picked[i], item) {
				dup = i
				break
			}
		}
		if dup >= 0 {
			picked[dup].Sources = mergeNewsSources(picked[dup], item)
			continue
		}
		if len(picked) < n {
			picked = append(picked, item)
		}
	}
	return picked
}

// sameNewsEvent：两条资讯是不是同一件事（规则见 rankTodayTop）。同一簇的已在查询里合并过，这里只处理没聚上的。
func sameNewsEvent(a, b store.NewsRecord) bool {
	if a.ClusterID != "" && a.ClusterID == b.ClusterID {
		return true
	}
	if d := a.TS - b.TS; d > newsSameEventWindow.Milliseconds() || -d > newsSameEventWindow.Milliseconds() {
		return false
	}
	if !sameNewsCodes(a.Codes, b.Codes) {
		return false
	}
	return titleSimilarity(a.Title, b.Title) >= newsSameEventSimilarity
}

const (
	newsSameEventWindow     = 12 * time.Hour
	newsSameEventSimilarity = 0.5
)

// sameNewsCodes：两条都没有关联证券，或至少有一只相同。
func sameNewsCodes(a, b []string) bool {
	if len(a) == 0 || len(b) == 0 {
		return len(a) == len(b)
	}
	for _, x := range a {
		if slices.Contains(b, x) {
			return true
		}
	}
	return false
}

// titleSimilarity 是两个标题的字符二元组 Dice 系数（去掉空白与标点后比较），0–1。
func titleSimilarity(a, b string) float64 {
	ga, gb := titleBigrams(a), titleBigrams(b)
	if len(ga) == 0 || len(gb) == 0 {
		return 0
	}
	common := 0
	for g, ca := range ga {
		common += min(ca, gb[g])
	}
	total := 0
	for _, c := range ga {
		total += c
	}
	for _, c := range gb {
		total += c
	}
	return 2 * float64(common) / float64(total)
}

func titleBigrams(title string) map[string]int {
	runes := make([]rune, 0, len(title))
	for _, r := range title {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			runes = append(runes, unicode.ToLower(r))
		}
	}
	out := map[string]int{}
	for i := 0; i+1 < len(runes); i++ {
		out[string(runes[i:i+2])]++
	}
	return out
}

func mergeNewsSources(keep, drop store.NewsRecord) []string {
	out := append([]string(nil), keep.Sources...)
	if len(out) == 0 && keep.Source != "" {
		out = append(out, keep.Source)
	}
	for _, src := range append(append([]string(nil), drop.Sources...), drop.Source) {
		if src != "" && !slices.Contains(out, src) {
			out = append(out, src)
		}
	}
	return out
}

// newsTodayTop GET /api/news/today-top
func (s *Server) newsTodayTop(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	now := s.now()
	local := now.In(ds.Shanghai)
	since := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, ds.Shanghai)
	if now.Sub(since) < 12*time.Hour { // 上午还没什么新消息：看最近 24 小时
		since = now.Add(-24 * time.Hour)
	}
	items, err := s.store.News(ctx, store.NewsQuery{Category: store.NewsCatMine, SinceTS: since.UnixMilli(), Collapse: "cluster", Limit: 200, Now: now.UnixMilli()})
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	state := s.newsAIState(ctx)
	gateNewsAI(items, state.Enabled)
	top := rankTodayTop(items, newsTodayTopN)
	s.fillNewsNames(ctx, top)
	watching, err := s.store.NewsMineUniverse(ctx)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, newsTodayTopResponse{Items: top, Total: len(items), Watching: watching, Since: since.UnixMilli(), AI: state})
}
