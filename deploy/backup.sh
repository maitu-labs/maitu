#!/usr/bin/env bash
# 备份数据目录为 backup/<kind>-<时间>.tar.zst，成功后在 stdout 输出归档路径（唯一一行 stdout）。
#
# 用法：sudo /srv/mt/backup.sh [daily|predeploy]
#   daily      每日备份（systemd timer 05:30 Asia/Shanghai 触发），保留最近 3 份
#   predeploy  deploy.sh 拉新镜像后、切换前的快照，只保留最新 1 份
# 两类各自按文件名（带时间戳）从新到旧数份数，不按天数删：备份连续失败时，旧的不会被删光。
#
# DuckDB 文件在进程打开期间不能直接复制，所以采用“冷备”：容器在运行就先停止，复制到暂存目录后立即
# 重新启动（停机时间只有复制耗时），再在容器外做 mt.db 完整性检查和 zstd 压缩。
# 备份里有 AI 密钥、Webhook、登录口令哈希，归档权限 600，异地保存前必须加密（docs/deploy.md 第 3 节）。
set -euo pipefail

MT_HOME="$(cd "$(dirname "$(readlink -f "$0")")" && pwd)"
# shellcheck source=deploy/lib.sh
. "$MT_HOME/lib.sh"

kind="${1:-daily}"
case "$kind" in
daily) keep=3 ;;
predeploy) keep=1 ;;
*) die "用法：$0 [daily|predeploy]" 64 ;;
esac

require_root
acquire_lock

[[ -d "$DATA_DIR" ]] || die "数据目录 $DATA_DIR 不存在"
install -d -m 700 "$BACKUP_DIR"

# 连续部署可能落在同一秒。持锁等到文件名可用，避免覆盖前一次快照。
while true; do
	ts="$(date +%Y%m%d-%H%M%S)"
	archive="$BACKUP_DIR/$kind-$ts.tar.zst"
	[[ ! -e "$archive" && ! -L "$archive" ]] && break
	sleep 1
done
command -v sqlite3 >/dev/null || die "需要 sqlite3 才能检查备份"
stage="$(mktemp -d "$BACKUP_DIR/.staging-$kind-$ts.XXXXXX")"
restart_image=""
restart_failed=0
restart_container() {
	if [[ -n "$restart_image" ]]; then
		start_healthy "$restart_image" || restart_failed=1
		restart_image=""
	fi
}
cleanup() {
	restart_container
	rm -rf "$stage" "$archive.part"
}
trap cleanup EXIT

load_health_config
restart_image="$(running_image)"
if [[ -n "$restart_image" ]]; then
	stop_container
fi

log "复制 $DATA_DIR → 暂存目录"
# 插件下载缓存与日志不备份。
tar -C "$DATA_DIR" --exclude=./plugin-cache --exclude='./*.log' --exclude='./*.log.*' -cf - . | tar -C "$stage" -xpf -

restart_container
check_backup_data "$stage"

log "压缩为 $archive"
tar -C "$stage" -cf - . | zstd -q -T0 -3 -o "$archive.part"
zstd -q -t "$archive.part"
chmod 600 "$archive.part"
mv "$archive.part" "$archive"
if [[ $restart_failed == 1 ]]; then
	die "已保留归档 $archive，服务重启失败，未轮换旧备份"
fi

# 新备份已经写好，才删同类里多出来的旧备份。文件名带时间戳，按名字倒序即按时间倒序。
find "$BACKUP_DIR" -maxdepth 1 -type f -name "$kind-*.tar.zst" -print0 | sort -zr | tail -z -n +"$((keep + 1))" | xargs -0 -r rm -f --

log "备份完成：$archive（$(du -h "$archive" | cut -f1)）"
printf '%s\n' "$archive"
