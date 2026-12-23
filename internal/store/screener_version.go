package store

import (
	"context"
	"database/sql"
	"strconv"
	"time"
)

const screenerDataVersionKey = "screener.data_version"

// bumpScreenerDataVersion 在行情库提交之后调用。两个库没法放进同一个事务，所以不跟着请求或同步任务取消：
// 数据已经写进去了，版本号没加的话，按版本缓存的结果（选股快照、因子研究）会一直是旧的。
func (s *Store) bumpScreenerDataVersion(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var raw string
	err = tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key=?`, screenerDataVersionKey).Scan(&raw)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	version, _ := strconv.ParseInt(raw, 10, 64)
	if _, err := tx.ExecContext(ctx, `INSERT INTO meta(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, screenerDataVersionKey, strconv.FormatInt(version+1, 10)); err != nil {
		return err
	}
	return tx.Commit()
}

// screenerAlgoVersion 跟在数据版本后面组成快照版本：选股的计算口径变了（例如 v5-D 股息率 TTM 不再重复计入下一年同期）
// 时改它，升级后已存的快照自动作废、按新口径重算，不用等下一次数据同步。
const screenerAlgoVersion = "a3"

func (s *Store) screenerDataVersion(ctx context.Context) (string, error) {
	var value string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key=?`, screenerDataVersionKey).Scan(&value)
	if err == sql.ErrNoRows {
		return "0+" + screenerAlgoVersion, nil
	}
	return value + "+" + screenerAlgoVersion, err
}
