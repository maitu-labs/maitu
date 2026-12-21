package store

import (
	"context"
	"log"
	"sort"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// v7 N2b：资讯“与我相关”纳入模拟盘持仓。
//
// 以前“与我相关”只看自选（stock_watch）和目标组合（portfolio_item），模拟盘里持有的票出了公告反而不算和我相关，
// 和分类说明（“自选和持仓的公告、资讯”）以及全站别处的“我的”不一致（Fable 评审 #151）。
//
// 做法：news_mine_held 记下“因模拟盘持仓而与我相关”的资讯 id，newsMineSQL / newsMineFilterSQL 各加一个 OR 引用它，
// 其余查询（计数、筛选、铃铛、推送）不用改。
//   - 个股：关联代码在持仓里的资讯都算；
//   - 场内基金：按 v6.1 P2-4 的规则（NewsMentionsFund）只收标题里带它代码或名称“××ETF”的，挂在宽基 ETF 上的大盘新闻不算。
// 持仓 = SimHeldCodes（全部模拟账户当前持有或待买入）。资讯入库、委托增改撤、删账户之后重算；启动时全量重算一次。

const newsMineHeldSchema = `CREATE TABLE IF NOT EXISTS news_mine_held (id TEXT PRIMARY KEY, code TEXT NOT NULL) WITHOUT ROWID`

func (s *Store) migrateNewsMineHeld() error {
	if _, err := s.db.Exec(newsMineHeldSchema); err != nil {
		return err
	}
	return s.RefreshNewsMineHeld(context.Background(), nil)
}

var (
	newsMineHeldMu sync.Mutex
	// newsMineHeldSig 是上次全量重算时的持仓（排序后的 code:kind）。增量重算前比一下：持仓变了（例如按提案调仓在自己的事务里
	// 写了委托，没经过下面挂的几个入口）就改为全量，最多晚一个资讯采集周期。
	newsMineHeldSig string
)

// RefreshNewsMineHeld 重算“因模拟盘持仓而与我相关”的资讯。ids 为 nil 时全量重算；否则只重算这些资讯（资讯入库后用）。
// 先读完再开事务：主库是单连接，事务里再查会自锁。
func (s *Store) RefreshNewsMineHeld(ctx context.Context, ids []string) error {
	if ids != nil && len(ids) == 0 {
		return nil
	}
	newsMineHeldMu.Lock()
	defer newsMineHeldMu.Unlock()
	held, err := s.SimHeldCodes(ctx)
	if err != nil {
		return err
	}
	sig := heldSignature(held)
	if ids != nil && sig != newsMineHeldSig {
		ids = nil
	}
	matched := map[string]string{}
	if len(held) > 0 {
		names := map[string]string{}
		codes := make([]any, 0, len(held))
		for code, kind := range held {
			codes = append(codes, code)
			if kind == "fund" {
				var name string
				_ = s.db.QueryRowContext(ctx, `SELECT name FROM security_name WHERE code=?`, code).Scan(&name)
				names[code] = name
			}
		}
		query := `SELECT c.code, n.id, n.title FROM news_code c JOIN news_item n ON n.id=c.id WHERE c.code IN (` + placeholders(len(codes)) + `)`
		args := codes
		if ids != nil {
			query += ` AND n.id IN (` + placeholders(len(ids)) + `)`
			for _, id := range ids {
				args = append(args, id)
			}
		}
		rows, err := s.db.QueryContext(ctx, query, args...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var code, id, title string
			if err := rows.Scan(&code, &id, &title); err != nil {
				rows.Close()
				return err
			}
			if held[code] == "fund" && !NewsMentionsFund(title, code, names[code]) {
				continue
			}
			if _, ok := matched[id]; !ok {
				matched[id] = code
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if ids == nil {
		if _, err := tx.ExecContext(ctx, `DELETE FROM news_mine_held`); err != nil {
			return err
		}
	} else {
		args := make([]any, len(ids))
		for i, id := range ids {
			args[i] = id
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM news_mine_held WHERE id IN (`+placeholders(len(ids))+`)`, args...); err != nil {
			return err
		}
	}
	for id, code := range matched {
		if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO news_mine_held(id, code) VALUES(?,?)`, id, code); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if ids == nil {
		newsMineHeldSig = sig
	}
	return nil
}

func heldSignature(held map[string]string) string {
	keys := make([]string, 0, len(held))
	for code, kind := range held {
		keys = append(keys, code+":"+kind)
	}
	sort.Strings(keys)
	return strings.Join(keys, ",")
}

// refreshNewsMineHeldAfter 在写入之后重算；失败只记日志，不影响写入本身（下次资讯入库会再算）。
func (s *Store) refreshNewsMineHeldAfter(ctx context.Context, ids []string) {
	if err := s.RefreshNewsMineHeld(ctx, ids); err != nil && ctx.Err() == nil {
		log.Printf("资讯“与我相关”（模拟盘持仓）重算失败：%v", err)
	}
}

// NewsMentionsFund（v6.1 P2-4，与持仓页 portfolioModel.ts 的 newsMentionsFund 同一规则；v7 W1 写在 internal/web，
// N2b 挪到这里供“与我相关”的判定共用，web 那边改为调用它）：资讯算不算这只基金的——标题里有它的代码，或有它名称里
// “××ETF”这一段（“沪深300ETF华泰柏瑞”取“沪深300ETF”）；名称里没有 ETF 的基金要有完整名称（至少 4 个字）。
// 只写指数名（“沪深300 收跌”）的大盘新闻不算。
func NewsMentionsFund(title, code, name string) bool {
	squash := func(s string) string {
		return strings.Map(func(r rune) rune {
			if unicode.IsSpace(r) {
				return -1
			}
			return r
		}, strings.ToUpper(s))
	}
	t := squash(title)
	if code != "" && strings.Contains(t, code) {
		return true
	}
	n := squash(name)
	stem := n
	if at := strings.Index(n, "ETF"); at > 0 {
		stem = n[:at+3]
	}
	return utf8.RuneCountInString(stem) >= 4 && strings.Contains(t, stem)
}
