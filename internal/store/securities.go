package store

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const securitySchema = `
CREATE TABLE IF NOT EXISTS security_name (code TEXT PRIMARY KEY, name TEXT NOT NULL, updated_at TEXT NOT NULL) WITHOUT ROWID;
`

func (s *Store) migrateSecurities() error {
	if _, err := s.db.Exec(securitySchema); err != nil {
		return err
	}
	// v4 P18：plain_name 记住交易所给简称临时加前缀（XD、XR、DR、N、C）之前的写法（见 SaveNames）。
	var has int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('security_name') WHERE name='plain_name'`).Scan(&has); err != nil {
		return err
	}
	if has == 0 {
		if _, err := s.db.Exec(`ALTER TABLE security_name ADD COLUMN plain_name TEXT NOT NULL DEFAULT ''`); err != nil {
			return fmt.Errorf("security_name 加列 plain_name: %w", err)
		}
	}
	return s.cleanStoredNames()
}

// cleanStoredNames 把库里已有的“五 粮 液”改成“五粮液”（通达信清单把三字简称用空格补齐到固定宽度）。
// 新写入的由 SaveNames 规整；这里只在启动时处理存量，没有带空格的名称时不写库。
func (s *Store) cleanStoredNames() error {
	rows, err := s.db.Query(`SELECT code, name, plain_name FROM security_name WHERE name LIKE '% %' OR name LIKE '%　%' OR plain_name LIKE '% %' OR plain_name LIKE '%　%'`)
	if err != nil {
		return err
	}
	var dirty [][3]string
	for rows.Next() {
		var code, name, plain string
		if err := rows.Scan(&code, &name, &plain); err != nil {
			rows.Close()
			return err
		}
		if n, p := CleanSecurityName(name), CleanSecurityName(plain); n != name || p != plain {
			dirty = append(dirty, [3]string{code, n, p})
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, d := range dirty {
		if _, err := s.db.Exec(`UPDATE security_name SET name=?, plain_name=? WHERE code=?`, d[1], d[2], d[0]); err != nil {
			return fmt.Errorf("规整证券名称 %s: %w", d[0], err)
		}
	}
	return nil
}

// CleanSecurityName 去掉首尾空白与汉字之间的空白（“五 粮 液”→“五粮液”，“万 科Ａ”→“万科Ａ”）；
// 汉字与数字、字母之间的空格保留（“万家 180”）。与前端 cleanSecName 同一规则。
func CleanSecurityName(name string) string {
	rs := []rune(strings.TrimSpace(name))
	out := make([]rune, 0, len(rs))
	for i := 0; i < len(rs); i++ {
		if unicode.IsSpace(rs[i]) {
			j := i
			for j < len(rs) && unicode.IsSpace(rs[j]) {
				j++
			}
			if unicode.Is(unicode.Han, out[len(out)-1]) && unicode.Is(unicode.Han, rs[j]) {
				i = j - 1
				continue
			}
		}
		out = append(out, rs[i])
	}
	return string(out)
}

// exchangeNamePrefix 是交易所在简称前临时加的标记：XD 除息、XR 除权、DR 除权除息（都只在当天），N 上市首日、C 上市初期。
// 后面紧跟汉字才算（TCL科技、ST海王之类不是临时标记）。
var exchangeNamePrefix = regexp.MustCompile(`^(XD|XR|DR|N|C)(\p{Han}.*)$`)

// SplitExchangeNamePrefix 拆出临时前缀：“XD中国银” → ("XD", "中国银")；没有临时前缀时 prefix 为空、base 为原名。
func SplitExchangeNamePrefix(name string) (prefix, base string) {
	if m := exchangeNamePrefix.FindStringSubmatch(name); m != nil {
		return m[1], m[2]
	}
	return "", name
}

const (
	SecStock = "stock"
	SecFund  = "fund"
	SecOFund = "ofund"
	// SecUS 是美股（方案 8.7）：自选同样存在 stock_watch（kind=us），但 A 股的读路径（StockWatched 等）一律排除它，
	// 美股自选只经 IntlWatched 读，保证美股代码不进 A 股的选股、广度、因子、资讯匹配与补名。
	SecUS = "us"
)

// truncatedNameBytes 是通达信证券名称字段的长度（GBK 字节）：名称正好占满时多半被截断（如“沪深300ETF华泰柏瑞”→“沪深300ETF华泰柏”）。
const truncatedNameBytes = 16

// LooksTruncated 判断名称是否正好占满通达信名称字段（GBK 计：ASCII 1 字节、汉字 2 字节）。
func LooksTruncated(name string) bool {
	n := 0
	for _, r := range name {
		if r < 0x80 {
			n++
		} else {
			n += 2
		}
	}
	return n == truncatedNameBytes
}

// SaveNames 写入证券名称。可能被截断的名称（LooksTruncated）不会覆盖库里以它开头的更长全称：
// 通达信清单与日线顺带的名称都会截断，全称来自腾讯报价补名。
func (s *Store) SaveNames(ctx context.Context, names map[string]string, now time.Time) error {
	s.strategyEditMu.Lock()
	defer s.strategyEditMu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	st, err := tx.PrepareContext(ctx, `INSERT INTO security_name(code,name,updated_at) VALUES(?,?,?)
		ON CONFLICT(code) DO UPDATE SET name=excluded.name, updated_at=excluded.updated_at, plain_name=''`)
	if err != nil {
		return err
	}
	defer st.Close()
	keepLonger, err := tx.PrepareContext(ctx, `INSERT INTO security_name(code,name,updated_at) VALUES(?,?,?)
		ON CONFLICT(code) DO UPDATE SET name=CASE
			WHEN length(security_name.name) > length(excluded.name) AND substr(security_name.name, 1, length(excluded.name)) = excluded.name
			THEN security_name.name ELSE excluded.name END, updated_at=excluded.updated_at, plain_name=''`)
	if err != nil {
		return err
	}
	defer keepLonger.Close()
	// v4 P18（复评 P2-9）：除息日等交易所给简称临时加前缀，还会截掉末尾（“中国银行”→“XD中国银”）。
	// 把加前缀之前的简称记进 plain_name（库里原来的简称以去掉前缀的部分开头才算同一个名字），云图格子显示它，浮窗再写出前缀。
	// v5 终审 P2-6：记得原简称时，名称存“前缀 + 原简称”（“XD中国银行”），各处读名称都拿到完整简称，前端 SecName 把前缀拆成小标签；
	// 记不得（首次见到、或前缀后的部分对不上，多半是改了名）时照存交易所的写法。次日恢复原简称时整行改回、plain_name 清空。
	// 库里已是同一前缀加更长的写法（补全称任务从东财 F10 换来的“XD贵州茅台”）时，同一天再来的截断写法不能把它冲掉，
	// 原简称就取前缀之后的部分。
	// ?4 是去掉前缀后的字数，?5 是去掉前缀后的部分，?6 是前缀，?7 是前缀字数；UPSERT 的 SET 里引用的都是更新前的值。
	const plainExpr = `CASE
			WHEN security_name.plain_name<>'' AND substr(security_name.plain_name, 1, ?4)=?5 THEN security_name.plain_name
			WHEN substr(security_name.name, 1, ?7)=?6 AND length(security_name.name)>?7+?4 AND substr(security_name.name, ?7+1, ?4)=?5
				THEN substr(security_name.name, ?7+1)
			WHEN security_name.name<>excluded.name AND substr(security_name.name, 1, ?4)=?5 THEN security_name.name
			ELSE '' END`
	prefixed, err := tx.PrepareContext(ctx, `INSERT INTO security_name(code,name,updated_at) VALUES(?1,?2,?3)
		ON CONFLICT(code) DO UPDATE SET plain_name=`+plainExpr+`,
			name=CASE WHEN (`+plainExpr+`)<>'' THEN ?6 || (`+plainExpr+`) ELSE excluded.name END,
			updated_at=excluded.updated_at`)
	if err != nil {
		return err
	}
	defer prefixed.Close()
	lookup, err := tx.PrepareContext(ctx, `SELECT COALESCE((SELECT name FROM security_name WHERE code=?),'')`)
	if err != nil {
		return err
	}
	defer lookup.Close()
	changed := false
	for c, n := range names {
		if n = CleanSecurityName(n); c == "" || n == "" {
			continue
		}
		var before, after string
		if !changed {
			if err := lookup.QueryRowContext(ctx, c).Scan(&before); err != nil {
				return err
			}
		}
		if p, base := SplitExchangeNamePrefix(n); p != "" {
			_, err = prefixed.ExecContext(ctx, c, n, ts(now), utf8.RuneCountInString(base), base, p, utf8.RuneCountInString(p))
		} else if LooksTruncated(n) {
			_, err = keepLonger.ExecContext(ctx, c, n, ts(now))
		} else {
			_, err = st.ExecContext(ctx, c, n, ts(now))
		}
		if err != nil {
			return err
		}
		if !changed && before != n {
			if err := lookup.QueryRowContext(ctx, c).Scan(&after); err != nil {
				return err
			}
			changed = before != after
		}
	}
	if changed {
		if err := advanceScreenerVersions(ctx, tx, screenerHistoryBefore(time.Now())); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.names.invalidate()
	return nil
}

// PlainNames 返回简称带交易所临时前缀的证券在加前缀之前的简称（code → 简称，只含记得的）。
func (s *Store) PlainNames(ctx context.Context, codes []string) (map[string]string, error) {
	out := map[string]string{}
	err := s.queryNames(ctx, `SELECT code, plain_name FROM security_name WHERE plain_name<>'' AND code IN (%s)`, codes, func(code, name string) { out[code] = name })
	return out, err
}

func (s *Store) NameCount(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM security_name`).Scan(&n)
	return n, err
}

type Security struct {
	Code     string `json:"code"`
	Kind     string `json:"kind"`
	Name     string `json:"name"`
	Type     string `json:"type,omitempty"`
	HasData  bool   `json:"hasData"`
	Delisted bool   `json:"delisted,omitempty"`
}

func (s *Store) SearchSecurities(ctx context.Context, q string, limit int) ([]Security, error) {
	q = strings.TrimSpace(q)
	out := []Security{}
	if q == "" {
		return out, nil
	}
	hasFundNAV := map[string]bool{}
	if navRows, err := s.duckRead.QueryContext(ctx, `SELECT DISTINCT code FROM fund_nav`); err == nil {
		for navRows.Next() {
			var c string
			if navRows.Scan(&c) == nil {
				hasFundNAV[c] = true
			}
		}
		navRows.Close()
	}

	like := "%" + strings.NewReplacer("%", "", "_", "").Replace(q) + "%"
	rows, err := s.db.QueryContext(ctx, `
		SELECT l.code, l.kind, COALESCE(n.name,''), '', l.last_date IS NOT NULL, l.delisted
		  FROM stock_list l LEFT JOIN security_name n ON n.code=l.code
		 WHERE l.code LIKE ? OR n.name LIKE ?
		UNION ALL
		SELECT f.code, 'ofund', f.name, COALESCE(f.type,''), 0, 0
		  FROM fund_info f
		 WHERE f.code LIKE ? OR f.name LIKE ?
		 ORDER BY 1, 2 LIMIT ?`, q+"%", like, q+"%", like, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var x Security
		if err := rows.Scan(&x.Code, &x.Kind, &x.Name, &x.Type, &x.HasData, &x.Delisted); err != nil {
			return nil, err
		}
		if x.Kind == SecOFund {
			x.HasData = hasFundNAV[x.Code]
		}
		out = append(out, x)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// V7：纯字母的搜索词再按拼音首字母找（gzmt → 贵州茅台），排在代码与名称命中之后。
	if IsPinyinQuery(q) && len(out) < limit {
		skip := make(map[string]bool, len(out))
		for _, x := range out {
			skip[x.Kind+":"+x.Code] = true
		}
		more, err := s.searchPinyin(ctx, q, limit-len(out), skip)
		if err != nil {
			return nil, err
		}
		out = append(out, more...)
	}
	return out, nil
}

// SecurityNames 批量查证券名称，返回 "kind:code" → 名称（只含查到且非空的）。
// 场外基金查 fund_info，其余查 security_name（按代码，股票与场内基金代码段不重叠）。
// 一次 IN 查询（超长时分块），查到的名称放进进程内缓存；SaveNames / ReplaceFundInfo 后整体失效，
// 另有 TTL 兜底（如备份恢复替换了数据库文件）。
func (s *Store) SecurityNames(ctx context.Context, items []Security) (map[string]string, error) {
	out := make(map[string]string, len(items))
	var stockCodes, fundCodes []string
	seen := map[string]bool{}
	for _, it := range items {
		key := it.Kind + ":" + it.Code
		if it.Code == "" || seen[key] {
			continue
		}
		seen[key] = true
		if n, ok := s.names.get(key, time.Now()); ok {
			out[key] = n
			continue
		}
		if it.Kind == SecOFund {
			fundCodes = append(fundCodes, it.Code)
		} else {
			stockCodes = append(stockCodes, it.Code)
		}
	}
	gen := s.names.generation()
	found := map[string]string{}
	if err := s.queryNames(ctx, `SELECT code, name FROM security_name WHERE code IN (%s)`, stockCodes, func(code, name string) {
		found[code] = name
	}); err != nil {
		return out, err
	}
	ofound := map[string]string{}
	if err := s.queryNames(ctx, `SELECT code, name FROM fund_info WHERE code IN (%s)`, fundCodes, func(code, name string) {
		ofound[code] = name
	}); err != nil {
		return out, err
	}
	fill := map[string]string{}
	for _, it := range items {
		key := it.Kind + ":" + it.Code
		if _, done := out[key]; done {
			continue
		}
		src := found
		if it.Kind == SecOFund {
			src = ofound
		}
		if n := src[it.Code]; n != "" {
			out[key] = n
			fill[key] = n
		}
	}
	s.names.put(gen, fill, time.Now())
	return out, nil
}

// nameQueryChunk 是单条 IN 查询的参数上限（SQLite 默认上限 32766，留足余量）。
const nameQueryChunk = 500

func (s *Store) queryNames(ctx context.Context, query string, codes []string, each func(code, name string)) error {
	db := s.readDB
	if db == nil {
		db = s.db
	}
	for start := 0; start < len(codes); start += nameQueryChunk {
		chunk := codes[start:min(start+nameQueryChunk, len(codes))]
		args := make([]any, len(chunk))
		for i, c := range chunk {
			args[i] = c
		}
		rows, err := db.QueryContext(ctx, fmt.Sprintf(query, strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")), args...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var code, name string
			if err := rows.Scan(&code, &name); err != nil {
				rows.Close()
				return err
			}
			if name = CleanSecurityName(name); name != "" {
				each(code, name)
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

// MissingNameCodes 返回在市清单、自选、指数成分与板块成分里还没有名称的场内证券代码（最多 limit 个），供后台补名。
func (s *Store) MissingNameCodes(ctx context.Context, limit int) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT code FROM (
			SELECT w.code FROM stock_watch w WHERE w.kind NOT IN ('ofund','us')
			UNION
			SELECT l.code FROM stock_list l WHERE l.delisted=0
			UNION
			SELECT m.stock_code FROM index_member m
			UNION
			SELECT b.stock_code FROM board_member b
		) c WHERE NOT EXISTS (SELECT 1 FROM security_name n WHERE n.code=c.code AND n.name<>'')
		ORDER BY code LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// nameCacheTTL 是名称缓存的最长有效期（名称很少变化，主动失效之外的兜底）。
const nameCacheTTL = 10 * time.Minute

// nameCache 缓存 "kind:code" → 名称（只缓存查到的；查不到的每次都查库，补名后立即可见）。
type nameCache struct {
	mu  sync.RWMutex
	m   map[string]string
	at  time.Time
	gen uint64
}

func (c *nameCache) get(key string, now time.Time) (string, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.m == nil || now.Sub(c.at) > nameCacheTTL {
		return "", false
	}
	n, ok := c.m[key]
	return n, ok
}

func (c *nameCache) generation() uint64 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.gen
}

// put 写入一批查询结果；查询期间缓存被失效过（generation 变了）则丢弃，避免把旧名称写回。
func (c *nameCache) put(gen uint64, names map[string]string, now time.Time) {
	if len(names) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if gen != c.gen {
		return
	}
	if c.m == nil || now.Sub(c.at) > nameCacheTTL {
		c.m, c.at = map[string]string{}, now
	}
	maps.Copy(c.m, names)
}

func (c *nameCache) invalidate() {
	c.mu.Lock()
	c.m = nil
	c.gen++
	c.mu.Unlock()
}
