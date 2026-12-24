package store

import (
	"errors"
	"log"
	"os"
	"runtime"
)

// restrictMetaFile 让 mt.db（连同 -wal、-shm）只有属主能读写：里面有 AI 密钥、推送机器人地址和登录口令的哈希。
// SQLite 新建文件用 0644，所以没有时先按 0600 建一个空文件（SQLite 当成新库）；-wal、-shm 由 SQLite 按主文件的权限建。
// 已有的只去掉同组和其他用户的权限，属主自己的权限不动，不会让原来能打开的程序打不开。
// 全程尽力而为：文件不归运行程序的用户、只读挂载、不支持权限的文件系统上改不了，就保持原样照常打开。
// Windows 的权限由文件夹继承，不处理。
func restrictMetaFile(path string) {
	if runtime.GOOS == "windows" || isMemoryPath(path) {
		return
	}
	if f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600); err == nil {
		f.Close()
	}
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		st, err := os.Stat(p)
		if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0o077 == 0 {
			continue
		}
		if err := os.Chmod(p, st.Mode().Perm()&^0o077); err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Printf("store: 没能收紧 %s 的权限（其他用户仍可能读到），不影响使用：%v", p, err)
		}
	}
}
