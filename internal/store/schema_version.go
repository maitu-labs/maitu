package store

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
)

// SchemaVersion 是本程序认识的数据结构版本，整个数据目录（mt.db、market.duckdb、tick.duckdb）共用一个，记在 mt.db 的 meta 表。
// 没有版本号的库（v9 L10 之前的程序写的）按 0 处理，视为可升级。
//
// 什么时候加 1：改动会让上一版程序读错或写坏数据时——删改表或列、改主键或约束、改已有字段的含义或单位、一次性改写已有数据。
// 只新增表或可空列、旧程序不碰也不会出错的，不用加。加 1 以后，部署失败的自动回滚会走“恢复部署前快照”这条路（deploy/deploy.sh），
// 所以不要顺手加。
// 版本 2 的选股和多因子 signal_outcome.excess 及相应命中改按含分红基准计算。
// 旧程序不会排除待补全收益的结果，也会把新旧两种口径混在一起。
const SchemaVersion = 2

// schemaFingerprint 是建表语句（metaSchema、duckSchema、tickSchema、notifySchema）与迁移名单的指纹，只给 TestSchemaFingerprint 用：改了结构或迁移却没想过要不要加版本号时，
// 测试会失败。它看不到迁移函数内部的改动，那部分仍要靠上面的规则自己判断。
const schemaFingerprint = "2bebbc67ca8cada3"

const (
	schemaVersionKey = "schema_version"
	// schemaUpgradingKey 在迁移开始前写入目标版本，全部成功后与版本号在同一事务里换掉。
	// 迁移分几十步、跨三个文件，没法放进一个事务；中途失败或被杀时靠它让旧程序认出“升级没做完的库”并拒绝打开。
	schemaUpgradingKey = "schema_upgrading_to"
)

type schemaState struct {
	version     int // 0 表示库里没有记录
	upgradingTo int // 0 表示没有未完成的升级
}

// SchemaTooNewError 表示库的结构版本高于本程序认识的版本。Error() 是直接给用户看的话。
type SchemaTooNewError struct {
	Found       int  // 库的版本；Interrupted 时是那次升级的目标版本
	Known       int  // 本程序认识的版本
	Interrupted bool // 新版程序升级到一半没做完
}

func (e *SchemaTooNewError) Error() string {
	what := fmt.Sprintf("这份数据已经被更新版本的程序升级过（数据结构版本 %d，当前程序只认识到 %d）", e.Found, e.Known)
	if e.Interrupted {
		what = fmt.Sprintf("更新版本的程序正在把这份数据升级到数据结构版本 %d，但没有做完（当前程序只认识到 %d）", e.Found, e.Known)
	}
	return what + "。为避免弄坏数据，当前程序没有打开它，也没有改动数据。" +
		"请换回更新版本的程序；如果一定要用当前版本，请先用升级前的备份恢复整个数据目录。步骤见 docs/deploy.md 的“升级与降级”"
}

// check 判断本程序（认识到 known）能不能打开这个库。
func (st schemaState) check(known int) error {
	if st.version > known {
		return &SchemaTooNewError{Found: st.version, Known: known}
	}
	if st.upgradingTo > known {
		return &SchemaTooNewError{Found: st.upgradingTo, Known: known, Interrupted: true}
	}
	return nil
}

// readSchemaState 读取库里的版本记录。没有 meta 表或没有记录都不算错；值读不懂时报错，不当成旧库继续升级。
func readSchemaState(ctx context.Context, db *sql.DB) (schemaState, error) {
	var st schemaState
	var hasMeta int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='meta'`).Scan(&hasMeta); err != nil || hasMeta == 0 {
		return st, err
	}
	rows, err := db.QueryContext(ctx, `SELECT key, value FROM meta WHERE key IN (?,?)`, schemaVersionKey, schemaUpgradingKey)
	if err != nil {
		return st, err
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		var raw sql.NullString
		if err := rows.Scan(&key, &raw); err != nil {
			return st, err
		}
		v, err := strconv.Atoi(strings.TrimSpace(raw.String))
		if err != nil || v < 1 {
			return st, fmt.Errorf("mt.db 里的数据结构版本记录 %s=%q 无法识别，请用备份恢复数据目录", key, raw.String)
		}
		if key == schemaVersionKey {
			st.version = v
		} else {
			st.upgradingTo = v
		}
	}
	return st, rows.Err()
}

// checkSchemaBeforeOpen 只读检查 mt.db 的结构版本，需要升级时先备份。
// 必须最先执行：分析库的格式转换会改名和重写文件，被拒绝的库要原样留给新版程序。
func checkSchemaBeforeOpen(ctx context.Context, path string) (schemaState, error) {
	var st schemaState
	if isMemoryPath(path) {
		return st, nil
	}
	exists, err := fileExists(path)
	if err != nil || !exists {
		return st, err
	}
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?_pragma=busy_timeout(5000)&_pragma=query_only(1)")
	if err != nil {
		return st, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if st, err = readSchemaState(ctx, db); err != nil {
		return st, fmt.Errorf("读取数据结构版本（%s）: %w", path, err)
	}
	if err := st.check(SchemaVersion); err != nil {
		return st, err
	}
	// 已经留下升级标记时，库可能只迁移了一半，不能用它覆盖升级前的副本。
	if st.version < SchemaVersion && st.upgradingTo == 0 {
		if err := backupBeforeUpgrade(ctx, db, path, st.version); err != nil {
			return st, fmt.Errorf("升级前备份个人数据失败，已停止升级：%w。请检查磁盘空间和目录权限；已另行备份时可临时设置 MT_SKIP_UPGRADE_BACKUP=1 跳过", err)
		}
	}
	return st, nil
}

// beginSchemaUpgrade 在第一步迁移之前留下“正在升级”的标记；版本已是最新时什么都不写。
func (s *Store) beginSchemaUpgrade(ctx context.Context, st schemaState) error {
	if st.version >= SchemaVersion {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO meta(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`,
		schemaUpgradingKey, strconv.Itoa(SchemaVersion))
	return err
}

// finishSchemaUpgrade 在全部迁移成功后写入版本号并去掉标记（同一事务，不会只成一半）。
func (s *Store) finishSchemaUpgrade(ctx context.Context, st schemaState) error {
	if st.version >= SchemaVersion {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO meta(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`,
		schemaVersionKey, strconv.Itoa(SchemaVersion)); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM meta WHERE key=?`, schemaUpgradingKey); err != nil {
		return err
	}
	return tx.Commit()
}
