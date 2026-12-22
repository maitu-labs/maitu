#!/usr/bin/env bash
# 用 backup.sh 生成的归档恢复数据目录。原数据目录改名为 data.replaced-<时间> 保留，确认无误后手动删除。
#
# 用法：sudo /srv/mt/restore.sh <backup/xxx.tar.zst> [--no-start]
#   默认：恢复前容器在运行则恢复后重新启动；--no-start 时保持停止（deploy.sh 回滚时使用）。
# 和 deploy.sh 一样脱离 SSH 会话运行，断线后照样跑完，过程见 deploy/logs/restore-*.log。
set -euo pipefail

MT_HOME="$(cd "$(dirname "$(readlink -f "$0")")" && pwd)"
# shellcheck source=deploy/lib.sh
. "$MT_HOME/lib.sh"

archive="${1:-}"
start_after=1
[[ "${2:-}" == "--no-start" ]] && start_after=0
[[ -n "$archive" ]] || die "用法：$0 <backup.tar.zst> [--no-start]" 64

require_root
run_detached restore "$@"
acquire_lock

[[ -f "$archive" ]] || die "归档不存在：$archive"
log "校验归档 $archive"
zstd -q -t "$archive" || die "归档损坏：$archive"

was_running=0
if container_running; then
	was_running=1
	stop_container
fi

ts="$(date +%Y%m%d-%H%M%S)"
staging="$MT_HOME/data.restoring-$ts"
mkdir -m 750 "$staging"
log "解压到 $staging"
zstd -q -dc "$archive" | tar -C "$staging" -xpf -
chown "$APP_UID:$APP_GID" "$staging"
chmod 750 "$staging"

if [[ -f "$staging/mt.db" ]] && command -v sqlite3 >/dev/null 2>&1; then
	# 在副本上检查，避免以 root 身份在正式数据目录里留下 root 所有的 -wal / -shm。
	probe="$(mktemp -d)"
	cp -a "$staging"/mt.db* "$probe"/
	check="$(sqlite3 "$probe/mt.db" 'PRAGMA quick_check;' 2>&1 || true)"
	rm -rf "$probe"
	[[ "$check" == "ok" ]] || die "归档里的 mt.db 完整性检查失败：$check（原数据目录未改动，解压结果在 $staging）"
fi

# 两次改名紧挨着做，中间不写日志：停在中间时数据目录会不在原位。
replaced=""
if [[ -d "$DATA_DIR" ]]; then
	replaced="$MT_HOME/data.replaced-$ts"
	mv "$DATA_DIR" "$replaced"
fi
mv "$staging" "$DATA_DIR"
[[ -z "$replaced" ]] || log "原数据目录已保留为 $replaced"
log "已从 $archive 恢复 $DATA_DIR"

if [[ $start_after == 1 && $was_running == 1 ]]; then
	log "重新启动容器 $CONTAINER"
	docker start "$CONTAINER" >/dev/null
fi
