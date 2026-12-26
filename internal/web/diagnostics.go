package web

import (
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
)

// DiagnosticLog 旁听 serve 的标准日志。原文即使脱敏后仍可能有域名、证券或用户输入，
// 因此只留本机生成的时间、固定的来源类别（diagnosticSources）和 PlainError 的固定分类，不保存原文或任何捕获组。
type DiagnosticLog struct {
	mu    sync.Mutex
	lines []string
}

var diagnosticError = regexp.MustCompile(`(?i)失败|错误|异常|超时|拒绝|不可用|✗|\b(error|failed|panic|timeout|fatal)\b|deadline exceeded`)

// diagnosticSources 把一行日志归到来源类别，从上到下取第一个对上的。只输出这里写死的名字，对不上写“其他”。
// 先认写明了用途的日志开头，再认数据源的名字和域名：同一个网站（如东财）既供资讯也供行情，开头更准。
var diagnosticSources = []struct {
	re   *regexp.Regexp
	name string
}{
	{regexp.MustCompile(`web: request`), "页面请求"},
	{regexp.MustCompile(`(?i)\bai (call|insight|tool)\b|模型调用|模型整理|AI 密钥`), "AI 模型"},
	{regexp.MustCompile(`推送`), "消息推送"},
	{regexp.MustCompile(`新闻源|资讯|(?i)news source`), "资讯源"},
	{regexp.MustCompile(`(?i)polymarket|盘口采集|预测市场`), "预测市场源"},
	{regexp.MustCompile(`美股|(?i)us-market`), "美股插件"},
	{regexp.MustCompile(`永续|(?i)\b(okx|binance|bybit|gate|hyperliquid|coinbase|kraken)\b`), "加密行情源"},
	{regexp.MustCompile(`交易日历|事件日历`), "日历源"},
	{regexp.MustCompile(`中证官网|指数成分|(?i)csindex`), "指数官网"},
	{regexp.MustCompile(`财报|个股估值|股本`), "财报源"},
	{regexp.MustCompile(`数据库|写库|保存|写入|(?i)database is locked|sqlite|duckdb`), "本地数据"},
	{regexp.MustCompile(`插件|专题数据|(?i)pmarket|plugin`), "插件"},
	{regexp.MustCompile(`国债|中债|(?i)chinabond`), "国债收益率源"},
	{regexp.MustCompile(`行情|板块|异动|日线|证券名称|证券清单|基金|通达信|腾讯|东财|新浪|(?i)\b(tdx|tencent|eastmoney|stockdb|sina)\b|gtimg`), "行情源"},
}

func diagnosticSource(line string) string {
	for _, s := range diagnosticSources {
		if s.re.MatchString(line) {
			return s.name
		}
	}
	return "其他"
}

func (l *DiagnosticLog) Write(p []byte) (int, error) {
	for line := range strings.SplitSeq(string(p), "\n") {
		if !diagnosticError.MatchString(line) {
			continue
		}
		category := job.PlainError(job.SanitizeError(line))
		if category == "同步失败" {
			category = "其他错误"
		}
		entry := time.Now().In(ds.Shanghai).Format("01-02 15:04:05 ") + diagnosticSource(line) + "：" + category
		l.mu.Lock()
		if len(l.lines) == 20 {
			l.lines = l.lines[1:]
		}
		l.lines = append(l.lines, entry)
		l.mu.Unlock()
	}
	return len(p), nil
}

func (l *DiagnosticLog) summary() string {
	if l == nil {
		return "暂无记录"
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.lines) == 0 {
		return "暂无记录"
	}
	return strings.Join(l.lines, "\n")
}

// 只认发行流程生成的版本格式和内置数据项。插件名、数据项说明、错误原文和文件路径都不能导出。
var diagnosticVersion = regexp.MustCompile(`^(dev|main-[a-f0-9]{7,12}|nightly-[0-9]{8}-[a-f0-9]{7,12}|v?[0-9]+\.[0-9]+\.[0-9]+(-(rc|beta|alpha)\.?[0-9]+)?)$`)

var diagnosticDomains = map[string]string{
	"core": "核心指标", "core.hs300_close": "沪深300收盘价", "core.hs300_pe": "沪深300市盈率", "core.hs300_tr": "沪深300全收益",
	"core.bond_y10": "十年期国债收益率", "core.amount": "成交额", "core.float_mv": "流通市值", "core.margin_buy": "融资买入额",
	"core.breadth": "市场广度", healthDomainTemperature: "当日温度", healthDomainDailySync: "今日例行同步",
	job.HealthDomainStocks: "全市场日线", job.HealthDomainNames: "证券清单", job.HealthDomainOHLC: "日线开高低与成交量",
	job.HealthDomainFundamental: "财报与分红", job.HealthDomainValuation: "个股估值", job.HealthDomainCNIndices: "境内指数",
	job.HealthDomainGlobal: "海外与宏观指数", job.HealthDomainBoards: "板块", job.HealthDomainQuotes: "实时行情",
	job.HealthDomainNews: "资讯", job.HealthDomainCrypto: "加密行情", job.HealthDomainUSEarnings: "美股财报",
	job.HealthDomainOverseasPair: "海外指数核对", job.HealthDomainVolumeDrift: "成交量核对", job.HealthDomainZeroVolume: "零成交量",
	job.HealthDomainIntradayBars: "分钟线", job.HealthDomainAmountPair: "成交额核对", job.HealthDomainIndexOffDays: "休市日指数",
}

func diagnosticText(v versionView, paths [3]string, domains []job.HealthDomain, logs *DiagnosticLog) string {
	var b strings.Builder
	if !diagnosticVersion.MatchString(v.Version) {
		v.Version = "未知"
	}
	edition := "普通版（SQLite）"
	if v.Engine == "duckdb" {
		edition = "DuckDB 版"
	}
	fmt.Fprintf(&b, "版本 %s · %s\n", v.Version, edition)
	for i, name := range []string{"主库", "行情库", "盘口库"} {
		if info, err := os.Stat(paths[i]); err == nil && info.Mode().IsRegular() {
			fmt.Fprintf(&b, "%s %d 字节\n", name, info.Size())
		} else {
			fmt.Fprintf(&b, "%s 大小未知\n", name)
		}
	}
	status := map[string]string{job.HealthMissing: "缺失", job.HealthPartial: "不完整", job.HealthStale: "已过期", job.HealthSuspect: "可疑"}
	issues := []string{}
	for _, d := range domains {
		if d.Syncing || status[d.Status] == "" {
			continue
		}
		name := diagnosticDomains[d.Domain]
		if name == "" {
			name = "其他数据项"
			if strings.HasPrefix(d.Domain, "plugin:") {
				name = "插件"
			}
		}
		issues = append(issues, name+"（"+status[d.Status]+"）")
	}
	if len(issues) == 0 {
		issues = append(issues, "无")
	}
	fmt.Fprintf(&b, "数据异常：%s\n最近错误（本次启动后，最多 20 条，北京时间）\n%s", strings.Join(issues, "、"), logs.summary())
	return b.String()
}

func (s *Server) diagnostics(w http.ResponseWriter, r *http.Request) {
	meta, market, tick := s.store.AllPaths()
	text := diagnosticText(s.versionDefaults(), [3]string{meta, market, tick}, s.cachedDataHealth(r.Context()).Domains, s.opt.DiagnosticLog)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]string{"text": text})
}
