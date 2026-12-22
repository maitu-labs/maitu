#!/usr/bin/env bash
# 备份数据目录为 backup/<kind>-<时间>.tar.zst，成功后在 stdout 输出归档路径（唯一一行 stdout）。
#
# 用法：sudo /srv/mt/backup.sh [daily|predeploy]
#   daily      每日备份（systemd timer 23:30 Asia/Shanghai 触发），保留 14 天
#   predeploy  deploy.sh 拉新镜像后、切换前的快照，保留最近 5 份
#
# DuckDB 文件在进程打开期间不能直接复制，所以采用“冷备”：容器在运行就先停止，复制到暂存目录后立即
# 重新启动（停机时间只有复制耗时），再在容器外做 mt.db 完整性检查和 zstd 压缩。
# 备份里有 AI 密钥、Webhook、管理员口令哈希，归档权限 600，异地保存前必须加密（docs/deploy.md 第 3 节）。
set -euo pipefail

MT_HOME="$(cd "$(dirname "$(readlink -f "$0")")" && pwd)"
# shellcheck source=deploy/lib.sh
. "$MT_HOME/lib.sh"

kind="${1:-daily}"
case "$kind" in
daily | predeploy) ;;
*) die "用法：$0 [daily|predeploy]" 64 ;;
esac

require_root
acquire_lock

[[ -d "$DATA_DIR" ]] || die "数据目录 $DATA_DIR 不存在"
install -d -m 700 "$BACKUP_DIR"

ts="$(date +%Y%m%d-%H%M%S)"
stage="$BACKUP_DIR/.staging-$kind-$ts"
archive="$BACKUP_DIR/$kind-$ts.tar.zst"

restart_needed=0
cleanup() {
	if [[ $restart_needed == 1 ]]; then
		log "重新启动容器 $CONTAINER"
		docker start "$CONTAINER" >/dev/null || log "WARN: 容器重新启动失败，请手动检查"
		restart_needed=0
	fi
	rm -rf "$stage" "$archive.part"
}
trap cleanup EXIT

if container_running; then
	restart_needed=1
	stop_container
fi

log "复制 $DATA_DIR → 暂存目录"
mkdir -m 700 "$stage"
# 插件下载缓存与日志不备份。
tar -C "$DATA_DIR" --exclude=./plugin-cache --exclude='./*.log' --exclude='./*.log.*' -cf - . | tar -C "$stage" -xpf -

if [[ $restart_needed == 1 ]]; then
	log "重新启动容器 $CONTAINER"
	docker start "$CONTAINER" >/dev/null || log "WARN: 容器重新启动失败，请手动检查"
	restart_needed=0
fi

if [[ -f "$stage/mt.db" ]] && command -v sqlite3 >/dev/null 2>&1; then
	check="$(sqlite3 "$stage/mt.db" 'PRAGMA quick_check;' 2>&1 || true)"
	[[ "$check" == "ok" ]] || die "mt.db 完整性检查失败：$check"
	# 数据结构升级到一半的库（internal/store/schema_version.go）：备份本身完整，但旧版本程序打不开。
	upgrading="$(sqlite3 "$stage/mt.db" "SELECT value FROM meta WHERE key='schema_upgrading_to';" 2>/dev/null || true)"
	if [[ -n "$upgrading" ]]; then
		log "WARN: 这份备份里的数据正升级到结构版本 ${upgrading//[^0-9]/}、还没做完，只有认识该版本的程序能打开，不能用来退回旧版本：$archive"
	fi
fi

log "压缩为 $archive"
tar -C "$stage" -cf - . | zstd -q -T0 -3 -o "$archive.part"
chmod 600 "$archive.part"
mv -f "$archive.part" "$archive"
rm -rf "$stage"

case "$kind" in
daily) find "$BACKUP_DIR" -maxdepth 1 -name 'daily-*.tar.zst' -mtime +13 -delete ;;
predeploy)
	# 文件名带时间戳，按名字倒序即按时间倒序。
	find "$BACKUP_DIR" -maxdepth 1 -name 'predeploy-*.tar.zst' | sort -r | tail -n +6 | xargs -r rm -f --
	;;
esac

log "备份完成：$archive（$(du -h "$archive" | cut -f1)）"
printf '%s\n' "$archive"
