package store

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"modernc.org/sqlite"
)

const countMetaTables = `SELECT count(*) FROM sqlite_master WHERE type='table'`

func backupBeforeUpgrade(ctx context.Context, db *sql.DB, path string, version int) error {
	if os.Getenv("MT_SKIP_UPGRADE_BACKUP") == "1" {
		return nil
	}
	var tables int
	if err := db.QueryRowContext(ctx, countMetaTables).Scan(&tables); err != nil || tables == 0 {
		return err // 空文件按新装处理
	}
	dst := path + ".before-v" + strconv.Itoa(version)
	if _, err := os.Lstat(dst); err == nil {
		return fmt.Errorf("%s 已存在，请先移到别处保存再启动", dst)
	} else if !os.IsNotExist(err) {
		return err
	}

	// 临时文件与目标同目录，创建时就是 0600。校验前不暴露正式文件名。
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(dst)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Close(); err != nil {
		return err
	}
	uri := "file:" + filepath.ToSlash(tmp)
	if err := onlineMetaBackup(ctx, db, uri); err != nil {
		return err
	}
	if err := verifyMetaBackup(ctx, uri, tables); err != nil {
		return err
	}
	// 同时启动的另一进程可能已经写好了备份，不能覆盖。
	if err := os.Link(tmp, dst); err != nil {
		return err
	}
	return pruneSchemaBackups(path, version)
}

// SQLite Online Backup API 会读到已提交、还在 WAL 里的数据。
func onlineMetaBackup(ctx context.Context, db *sql.DB, uri string) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	return conn.Raw(func(raw any) error {
		src := raw.(interface {
			NewBackup(string) (*sqlite.Backup, error)
		})
		b, err := src.NewBackup(uri)
		if err != nil {
			return err
		}
		_, err = b.Step(-1)
		finishErr := b.Finish()
		if err != nil {
			return err
		}
		return finishErr
	})
}

func verifyMetaBackup(ctx context.Context, uri string, want int) error {
	db, err := sql.Open("sqlite", uri+"?mode=ro&immutable=1")
	if err != nil {
		return err
	}
	defer db.Close()
	var got int
	if err := db.QueryRowContext(ctx, countMetaTables).Scan(&got); err != nil {
		return fmt.Errorf("打开备份校验: %w", err)
	}
	if got != want {
		return fmt.Errorf("备份只有 %d 张表，原库有 %d 张", got, want)
	}
	return nil
}

// 版本号单调递增，保留本次和上一次。只处理本库精确命名的旧版本普通文件。
func pruneSchemaBackups(path string, version int) error {
	dir, prefix := filepath.Dir(path), filepath.Base(path)+".before-v"
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	previous := -1
	for _, entry := range entries {
		suffix, ok := strings.CutPrefix(entry.Name(), prefix)
		if !ok || !entry.Type().IsRegular() {
			continue
		}
		v, err := strconv.Atoi(suffix)
		if err != nil || v < 0 || v >= version || suffix != strconv.Itoa(v) {
			continue
		}
		if v > previous {
			previous, v = v, previous
		}
		if v >= 0 {
			if err := os.Remove(filepath.Join(dir, prefix+strconv.Itoa(v))); err != nil {
				return err
			}
		}
	}
	return nil
}
