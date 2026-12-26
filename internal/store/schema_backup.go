package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"slices"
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
		// 上次备份好了却没开始升级：分析库可能暂时被占用，也可能中断。是不是还能用，由 createSchemaBackup 判断。
		if err := checkBackupReceipt(dst); err != nil {
			return fmt.Errorf("%s 已存在，无法确认是本程序的完整备份，请先移到别处保存再启动：%w", dst, err)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := createSchemaBackup(ctx, db, dst, tables); err != nil {
		return err
	}
	if err := pruneSchemaBackups(path, version); err != nil {
		log.Printf("警告：升级前备份已就绪，清理旧备份失败：%v", err)
	}
	return nil
}

// createSchemaBackup 总是先从原库做一份新副本。dst 已有登记过的副本时拿内容比：一样就沿用，
// 不一样说明备份之后原库又变过（例如没升级成、用旧版又跑了一阵），换成新的，旧的改名为 .old 留一份。
func createSchemaBackup(ctx context.Context, db *sql.DB, dst string, tables int) error {
	// 临时文件与目标同目录，创建时就是 0600。校验前不暴露正式文件名。
	f, err := os.CreateTemp(filepath.Dir(dst), filepath.Base(dst)+".tmp-*")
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
	// 先发布登记文件，再发布数据库。中断在两次发布之间时可复用同一份登记。
	receipt, err := backupReceipt(tmp, dst)
	if err != nil {
		return err
	}
	record := dst + receiptSuffix
	switch err := matchBackupReceipt(record, receipt); {
	case err == nil:
		// 内容没变。副本还在就沿用；只剩登记文件（上次断在两次发布之间）时往下补上副本。
		if _, err := os.Lstat(dst); err == nil {
			return nil
		}
	case !errors.Is(err, os.ErrNotExist):
		if err := retireSchemaBackup(dst); err != nil {
			return err
		}
	}
	if err := writeBackupReceipt(record, receipt); err != nil {
		return err
	}
	return publishBackupFile(tmp, dst)
}

const (
	receiptSuffix = ".maitu"
	retiredSuffix = ".old"
)

// retireSchemaBackup 先核对整个留底，再移走过时的副本和登记。只用硬链接发布，不能覆盖同名文件。
func retireSchemaBackup(dst string) error {
	old, record := dst+retiredSuffix, dst+receiptSuffix
	conflict := func(path string) error {
		return fmt.Errorf("无法核实 %s 或对应的登记文件，请先把同名文件移到别处保存再启动", path)
	}
	src, err := os.Lstat(dst)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	prev, err := os.Lstat(old)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if src == nil {
		// 上次只挪走了副本。必须用原登记核对留底，不能给陌生文件补登记。
		if prev != nil && prev.Mode().IsRegular() {
			receipt, err := backupReceipt(old, dst)
			if err != nil {
				return err
			}
			if matchBackupReceipt(record, receipt) == nil {
				if err := writeBackupReceipt(old+receiptSuffix, receipt); err != nil {
					return conflict(old)
				}
				return os.Remove(record)
			}
		}
		// 只剩登记且对不上新副本或留底：不能凭登记格式就删掉它。
		return conflict(record)
	}
	if prev != nil && !os.SameFile(src, prev) {
		if err := checkBackupReceiptAs(old, dst); err != nil {
			return conflict(old)
		}
		if err := os.Remove(old); err != nil {
			return err
		}
		if err := os.Remove(old + receiptSuffix); err != nil {
			return err
		}
	} else if _, err := os.Lstat(old + receiptSuffix); !os.IsNotExist(err) {
		return conflict(old)
	}
	if prev == nil || !os.SameFile(src, prev) {
		if err := publishBackupFile(dst, old); err != nil {
			return err
		}
	}
	if err := os.Remove(dst); err != nil {
		return err
	}
	if err := publishBackupFile(record, old+receiptSuffix); err != nil {
		return err
	}
	return os.Remove(record)
}

func backupReceipt(path, dst string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	size, err := io.Copy(h, f)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("maitu-backup-v1 %q %d %x\n", filepath.Base(dst), size, h.Sum(nil)), nil
}

func writeBackupReceipt(path, receipt string) error {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.WriteString(receipt); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err := publishBackupFile(f.Name(), path); err != nil {
		if errors.Is(err, os.ErrExist) {
			return matchBackupReceipt(path, receipt)
		}
		return err
	}
	return nil
}

// 使用硬链接原子发布，不覆盖其他进程刚刚生成的文件。
func publishBackupFile(tmp, dst string) error {
	if err := os.Link(tmp, dst); err != nil {
		return fmt.Errorf("无法发布 %s，请确认数据目录支持硬链接（部分共享目录不支持）：%w", dst, err)
	}
	return nil
}

func checkBackupReceipt(path string) error { return checkBackupReceiptAs(path, path) }

// checkBackupReceiptAs 核对 path 与它旁边的登记文件；name 是登记时的文件名（.old 仍是原来的名字）。
func checkBackupReceiptAs(path, name string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
		return fmt.Errorf("%s 文件类型或权限不符", path)
	}
	receipt, err := backupReceipt(path, name)
	if err != nil {
		return err
	}
	return matchBackupReceipt(path+receiptSuffix, receipt)
}

func matchBackupReceipt(path, want string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode().IsRegular() && info.Size() == int64(len(want)) {
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if string(raw) == want {
			return nil
		}
	}
	return fmt.Errorf("与备份登记 %s 不符", path)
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

// 版本号单调递增，保留本次和上一次。未登记的文件及后来被替换的副本不参与轮换。
func pruneSchemaBackups(path string, version int) error {
	dir, prefix := filepath.Dir(path), filepath.Base(path)+".before-v"
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var versions []int
	for _, entry := range entries {
		name, ok := strings.CutSuffix(entry.Name(), receiptSuffix)
		if !ok || !entry.Type().IsRegular() {
			continue
		}
		suffix, ok := strings.CutPrefix(name, prefix)
		v, err := strconv.Atoi(suffix)
		if !ok || err != nil || v < 0 || v >= version || suffix != strconv.Itoa(v) {
			continue
		}
		versions = append(versions, v)
	}
	slices.Sort(versions)
	slices.Reverse(versions)
	kept := false
	for _, v := range versions {
		old := filepath.Join(dir, prefix+strconv.Itoa(v))
		if err := checkBackupReceipt(old); err != nil {
			log.Printf("警告：旧备份 %s 无法核实，保留原件：%v", old, err)
			continue
		}
		if !kept {
			kept = true
			continue
		}
		remove := []string{old, old + receiptSuffix}
		if retired := old + retiredSuffix; checkBackupReceiptAs(retired, old) == nil {
			remove = append(remove, retired, retired+receiptSuffix)
		}
		for _, name := range remove {
			if err := os.Remove(name); err != nil {
				return err
			}
		}
	}
	return nil
}
