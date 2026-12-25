// Package tdxfin 下载并解析通达信“专业财务数据”文件（gpcw{报告期}.zip），供个股估值（V-D）使用。
//
// 来源与格式（2026-12-10 测试机实测，境外服务器可访问）：
//   - 文件清单 http://down.tdx.com.cn:8001/tdxfin/gpcw.txt：每行“文件名,MD5,字节数”，1988 年至今每个报告期一个文件；
//     尚无数据的报告期是 164 字节左右的空壳。通达信客户端“专业财务数据”用的就是这批文件，免费、无需注册。
//   - 服务器经常挂起请求（响应头到了、正文传一半不动），对 Go 默认 UA 也会不响应：统一带浏览器 UA，
//     空闲看门狗 + Range 续传（见 Client），并按清单中的 MD5 校验；行情主机（7709）的文件下载接口取不到这批文件。
//   - zip 内一个 gpcw{报告期}.dat：20 字节头（[2:6] 报告期 uint32、[6:8] 股票数 uint16、[12:16] 每只股票记录字节数），
//     随后每只股票 11 字节索引（6 位代码 + 1 字节市场 + uint32 记录偏移），记录为 float32 小端数组，字段号从 1 起。
//   - 用到的字段（与 2023 年报核对：贵州茅台归母净利润 747.34 亿、归母净资产 2156.69 亿、公告日 2024-04-03；
//     平安银行公告日 2024-03-15）：
//     096 归属于母公司所有者的净利润（元，报告期累计值）、271 归属于母公司股东权益（元）、
//     072 所有者权益合计、069 少数股东权益（271 缺失时用 072−069）、299 其他权益工具（优先股、永续债）、
//     238 总股本（股）、314 财报公告日期（YYMMDD）。
//   - 净资产按“归属于普通股股东”口径：271 − 299。银行、券商与发了永续债的公司其他权益工具很大，
//     不扣除时 PB 比主流行情软件低 7%–35%（2026-12-10 与腾讯行情 313 只抽样：扣除后 91% 误差 ≤1%，不扣 81%）。
//   - 财务指标（百分点）：281 加权净资产收益率、184 归母净利润同比、183 营业收入同比、210 资产负债率。
//     2026-12-11 与东财数据中心（WEIGHTAVG_ROE、SJLTZ、YSTZ、DEBT_ASSET_RATIO、NOTICE_DATE）核对 2016–2025 年四个报告期
//     各 43 只：每项 39–43 只一致（差异为事后更正）；006 是摊薄 ROE，与东财口径不同，不用。
//   - 同一代码可能出现多次（A+H、A+B 公司），内容相同，取第一条。
package tdxfin

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/md5"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	ds "market-thermometer/internal/datasource"
)

const (
	// DefaultBaseURL 是文件清单与财务文件所在目录。
	DefaultBaseURL = "http://down.tdx.com.cn:8001/tdxfin/"
	listName       = "gpcw.txt"

	headerSize = 20
	indexSize  = 11
	// maxEntry 单个解压文件上限（真实文件约 15MB），防压缩炸弹。
	maxEntry = 96 << 20
	// maxDownload 单个下载上限（真实 zip 约 6MB）。
	maxDownload = 64 << 20
	// minFileSize 小于这个字节数的文件是尚无数据的空壳，不下载。
	minFileSize = 1024
)

// 字段号（从 1 起）。
const (
	fieldMinority      = 69
	fieldEquityTotal   = 72
	fieldNetProfitPar  = 96
	fieldTotalShares   = 238
	fieldEquityParent  = 271
	fieldOtherEquity   = 299
	fieldPublishedDate = 314
	fieldRevenueYoY    = 183
	fieldProfitYoY     = 184
	fieldDebtRatio     = 210
	fieldROEWeighted   = 281
)

// File 是清单中的一个财务文件。
type File struct {
	Name   string // gpcw20231231.zip
	Period string // 2023-12-31
	MD5    string
	Size   int64
}

// ParseList 解析 gpcw.txt，按报告期升序返回（跳过无法识别的行）。
func ParseList(body []byte) ([]File, error) {
	var out []File
	for line := range strings.SplitSeq(string(body), "\n") {
		parts := strings.Split(strings.TrimSpace(line), ",")
		if len(parts) < 3 {
			continue
		}
		name := strings.TrimSpace(parts[0])
		period, ok := periodOf(name)
		if !ok {
			continue
		}
		size, err := strconv.ParseInt(strings.TrimSpace(parts[2]), 10, 64)
		if err != nil || size < 0 {
			continue
		}
		out = append(out, File{Name: name, Period: period, MD5: strings.ToLower(strings.TrimSpace(parts[1])), Size: size})
	}
	if len(out) == 0 {
		return nil, errors.New("tdxfin: 财务文件清单为空或格式已变")
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Period < out[j].Period })
	return out, nil
}

// periodOf 从 gpcwYYYYMMDD.zip 取出报告期（只认季末日期）。
func periodOf(name string) (string, bool) {
	if !strings.HasPrefix(name, "gpcw") || !strings.HasSuffix(name, ".zip") || len(name) != len("gpcw20231231.zip") {
		return "", false
	}
	t, err := time.Parse("20060102", name[4:12])
	if err != nil {
		return "", false
	}
	switch t.Format("01-02") {
	case "03-31", "06-30", "09-30", "12-31":
		return t.Format(time.DateOnly), true
	}
	return "", false
}

// HasData 表示文件不是空壳（尚无数据的报告期只有一百多字节）。
func (f File) HasData() bool { return f.Size >= minFileSize }

// Parse 解析财务文件 zip，返回报告期内每只沪深京 A 股的财报摘要。
func Parse(content []byte) ([]ds.FinReport, error) {
	if !bytes.HasPrefix(content, []byte("PK")) {
		return nil, errors.New("tdxfin: 财务文件不是 zip，可能是错误页")
	}
	zr, err := zip.NewReader(bytes.NewReader(content), int64(len(content)))
	if err != nil {
		return nil, fmt.Errorf("tdxfin: 无法解压: %w", err)
	}
	var dat *zip.File
	for _, f := range zr.File {
		if strings.HasSuffix(strings.ToLower(f.Name), ".dat") {
			dat = f
			break
		}
	}
	if dat == nil {
		return nil, errors.New("tdxfin: zip 中没有 .dat 文件，格式可能已变")
	}
	if dat.UncompressedSize64 > maxEntry {
		return nil, fmt.Errorf("tdxfin: %s 解压后过大（%d 字节）", dat.Name, dat.UncompressedSize64)
	}
	rc, err := dat.Open()
	if err != nil {
		return nil, fmt.Errorf("tdxfin: 无法打开 %s: %w", dat.Name, err)
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, maxEntry+1))
	if err != nil {
		return nil, fmt.Errorf("tdxfin: 无法解压 %s: %w", dat.Name, err)
	}
	if len(data) > maxEntry {
		return nil, fmt.Errorf("tdxfin: %s 解压后过大", dat.Name)
	}
	return parseDat(data)
}

func parseDat(b []byte) ([]ds.FinReport, error) {
	if len(b) < headerSize {
		return nil, errors.New("tdxfin: 文件头不完整")
	}
	periodRaw := binary.LittleEndian.Uint32(b[2:6])
	period, err := time.Parse("20060102", strconv.FormatUint(uint64(periodRaw), 10))
	if err != nil {
		return nil, fmt.Errorf("tdxfin: 文件头报告期 %d 非法", periodRaw)
	}
	count := int(binary.LittleEndian.Uint16(b[6:8]))
	recSize := int(binary.LittleEndian.Uint32(b[12:16]))
	if recSize < fieldPublishedDate*4 || recSize%4 != 0 {
		return nil, fmt.Errorf("tdxfin: 每只股票记录 %d 字节，少于用到的字段，格式可能已变", recSize)
	}
	if headerSize+count*indexSize > len(b) {
		return nil, errors.New("tdxfin: 索引区被截断")
	}
	periodStr := period.Format(time.DateOnly)
	seen := make(map[string]bool, count)
	out := make([]ds.FinReport, 0, count)
	for i := range count {
		idx := b[headerSize+i*indexSize : headerSize+(i+1)*indexSize]
		code := string(idx[0:6])
		if !isStockCode(code) || seen[code] {
			continue
		}
		off := int(binary.LittleEndian.Uint32(idx[7:11]))
		if off < 0 || off+recSize > len(b) {
			return nil, fmt.Errorf("tdxfin: %s 记录越界（偏移 %d）", code, off)
		}
		seen[code] = true
		rec := b[off : off+recSize]
		field := func(n int) float64 {
			v := float64(math.Float32frombits(binary.LittleEndian.Uint32(rec[(n-1)*4:])))
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return 0
			}
			return v
		}
		r := ds.FinReport{Code: code, Period: periodStr, Published: publishedDate(field(fieldPublishedDate))}
		if v := field(fieldNetProfitPar); v != 0 {
			r.NetProfitParent = &v
		}
		equity := field(fieldEquityParent)
		if equity == 0 {
			if total := field(fieldEquityTotal); total != 0 {
				equity = total - field(fieldMinority)
			}
		}
		if equity != 0 {
			equity -= field(fieldOtherEquity) // 普通股股东口径
		}
		if equity != 0 {
			r.EquityParent = &equity
		}
		if v := field(fieldTotalShares); v > 0 {
			r.TotalShares = &v
		}
		ratio := func(n int) *float64 { // 百分点；恰为 0 视为缺失（文件里没有的字段都是 0）
			if v := field(n); v != 0 {
				return &v
			}
			return nil
		}
		r.ROE, r.ProfitYoY, r.RevenueYoY, r.DebtRatio = ratio(fieldROEWeighted), ratio(fieldProfitYoY), ratio(fieldRevenueYoY), ratio(fieldDebtRatio)
		if r.NetProfitParent == nil && r.EquityParent == nil {
			continue
		}
		out = append(out, r)
	}
	return out, nil
}

// publishedDate 把 YYMMDD（float32 存储）转为 YYYY-MM-DD；0 或非法时返回空串。
func publishedDate(v float64) string {
	n := int(math.Round(v))
	if n <= 0 || n > 991231 {
		return ""
	}
	yy, mm, dd := n/10000, n/100%100, n%100
	year := 2000 + yy
	if yy >= 80 {
		year = 1900 + yy
	}
	t := time.Date(year, time.Month(mm), dd, 0, 0, 0, 0, time.UTC)
	if t.Year() != year || int(t.Month()) != mm || t.Day() != dd {
		return ""
	}
	return t.Format(time.DateOnly)
}

// isStockCode 只保留沪深京 A 股（0/3/6 开头，以及北交所 92 号段）。
func isStockCode(code string) bool {
	if len(code) != 6 {
		return false
	}
	for i := range 6 {
		if code[i] < '0' || code[i] > '9' {
			return false
		}
	}
	switch code[0] {
	case '0', '3', '6':
		return true
	}
	return strings.HasPrefix(code, "92")
}

// Client 下载财务文件清单与文件。
//
// 服务器（2026-12-10 测试机实测）常在响应头已到、正文传到一半时挂起，同一文件有时 3 秒下完、有时连续三次挂起；
// 它支持 Range。所以下载用“空闲看门狗”：连续 IdleTimeout 没有收到字节就断开，用 Range 从已收到的位置续传。
type Client struct {
	HTTP        *http.Client
	BaseURL     string
	Attempts    int           // 每个文件最多请求次数（含续传，默认 15）
	IdleTimeout time.Duration // 多久收不到字节算挂起（默认 20 秒）
	Backoff     time.Duration // 两次请求之间的等待（默认 2 秒）
}

// New 返回默认客户端。
func New() *Client {
	return &Client{HTTP: &http.Client{}, BaseURL: DefaultBaseURL}
}

// List 下载并解析文件清单。
func (c *Client) List(ctx context.Context) ([]File, error) {
	body, err := c.download(ctx, listName, 1<<20)
	if err != nil {
		return nil, fmt.Errorf("tdxfin 文件清单：%w", err)
	}
	return ParseList(body)
}

// parseGate 让解压和解析一次只做一个文件（见 Fetch）。
var parseGate sync.Mutex

// Fetch 下载一个财务文件，校验 MD5 后解析。MD5 不符（清单与文件不同步，或续传拼错）时整文件重下一次。
func (c *Client) Fetch(ctx context.Context, f File) ([]ds.FinReport, error) {
	var lastErr error
	for range 2 {
		body, err := c.download(ctx, f.Name, maxDownload)
		if err != nil {
			return nil, fmt.Errorf("tdxfin %s：%w", f.Name, err)
		}
		if f.MD5 != "" {
			sum := md5.Sum(body)
			if got := hex.EncodeToString(sum[:]); got != f.MD5 {
				lastErr = fmt.Errorf("tdxfin %s：MD5 不符（清单 %s，实际 %s）", f.Name, f.MD5, got)
				continue
			}
		}
		// 一次只解压一个：下载可以几个同时进行（压缩包约 6 MB），解压后的内容约 15 MB、上限 96 MB，
		// 几个同时展开会把峰值内存乘上并发数。解析本身只要几十毫秒，排队不耽误什么。
		parseGate.Lock()
		reports, err := Parse(body)
		parseGate.Unlock()
		return reports, err
	}
	return nil, lastErr
}

func (c *Client) attempts() int {
	if c.Attempts > 0 {
		return c.Attempts
	}
	return 15
}

// minProgress：看门狗一个周期内至少要收到的字节数。
const minProgress = 32 << 10

// attemptTimeout：单次请求最长时间（正常 6MB 文件 3–7 秒）。
const attemptTimeout = 2 * time.Minute

// errStalled 表示连接挂起（空闲超时），可以续传。
var errStalled = errors.New("下载挂起")

// download 带浏览器 UA 下载一个文件；挂起、网络错误与 5xx 时续传或重试，其他状态码直接返回。
func (c *Client) download(ctx context.Context, name string, limit int64) ([]byte, error) {
	base := c.BaseURL
	if base == "" {
		base = DefaultBaseURL
	}
	backoff := c.Backoff
	if backoff <= 0 {
		backoff = 2 * time.Second
	}
	var buf bytes.Buffer
	var lastErr error
	for attempt := range c.attempts() {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(backoff):
			}
		}
		done, retry, err := c.fetchFrom(ctx, base+name, &buf, limit)
		if done {
			return buf.Bytes(), nil
		}
		lastErr = err
		if !retry || ctx.Err() != nil {
			break
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return nil, fmt.Errorf("%d 次请求后仍未下完（已收到 %d 字节）：%w", c.attempts(), buf.Len(), lastErr)
}

// fetchFrom 从 buf 已有的长度续传到文件末尾。
func (c *Client) fetchFrom(ctx context.Context, url string, buf *bytes.Buffer, limit int64) (done, retry bool, err error) {
	idle := c.IdleTimeout
	if idle <= 0 {
		idle = 20 * time.Second
	}
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	started := time.Now()
	// 单次请求最长 attemptTimeout：慢速漏字节时也要断开重连，已收到的部分保留续传。
	reqCtx, cancel := context.WithTimeout(ctx, attemptTimeout)
	defer cancel()
	var stalled atomic.Bool
	watchdog := time.AfterFunc(idle, func() { stalled.Store(true); cancel() })
	defer watchdog.Stop()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, url, nil)
	if err != nil {
		return false, false, err
	}
	req.Header.Set("User-Agent", ds.UserAgent)
	offset := int64(buf.Len())
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}
	resp, err := hc.Do(req)
	if err != nil {
		ds.RecordSourceHealth(url, 0, time.Since(started), true)
		if stalled.Load() {
			err = errStalled
		}
		return false, true, err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusOK:
		buf.Reset() // 服务器没理会 Range：从头来
	case resp.StatusCode == http.StatusPartialContent && offset > 0:
		if !strings.HasPrefix(resp.Header.Get("Content-Range"), fmt.Sprintf("bytes %d-", offset)) {
			buf.Reset()
			return false, true, fmt.Errorf("续传位置不符（%s）", resp.Header.Get("Content-Range"))
		}
	case resp.StatusCode == http.StatusRequestedRangeNotSatisfiable:
		if offset > 0 && resp.Header.Get("Content-Range") == fmt.Sprintf("bytes */%d", offset) {
			return true, false, nil // 上次已收完最后一个字节，只是没等到连接结束
		}
		buf.Reset() // 文件变短了（刚被替换）：从头来
		return false, true, &ds.HTTPError{Status: resp.StatusCode}
	default:
		ds.RecordSourceHealth(url, resp.StatusCode, time.Since(started), true)
		return false, resp.StatusCode >= 500, &ds.HTTPError{Status: resp.StatusCode}
	}
	// 看门狗只在收到足够多的字节后才重置：服务器挂起时偶尔会一点一点地漏字节，不能算作在传输。
	chunk := make([]byte, 64<<10)
	mark := buf.Len()
	for {
		n, rerr := resp.Body.Read(chunk)
		if n > 0 {
			buf.Write(chunk[:n])
			if buf.Len()-mark >= minProgress {
				watchdog.Reset(idle)
				mark = buf.Len()
			}
			if int64(buf.Len()) > limit {
				return false, false, fmt.Errorf("响应超过 %d 字节", limit)
			}
		}
		if rerr == io.EOF {
			ds.RecordSourceHealth(url, resp.StatusCode, time.Since(started), false)
			return true, false, nil
		}
		if rerr != nil {
			if stalled.Load() || reqCtx.Err() != nil && ctx.Err() == nil {
				rerr = errStalled
			}
			ds.RecordSourceHealth(url, 0, time.Since(started), true)
			return false, true, rerr
		}
	}
}
