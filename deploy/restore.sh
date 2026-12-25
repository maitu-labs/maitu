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

ts="$(date +%Y%m%d-%H%M%S)"
staging="$(mktemp -d "$MT_HOME/data.restoring-$ts.XXXXXX")"
replaced="$MT_HOME/data.replaced-$ts"
was_running=0
switched=0
cleanup() {
	local rc=$?
	if [[ $switched == 0 ]]; then
		if [[ ! -d "$DATA_DIR" && -d "$replaced" && $moved == 1 ]]; then
			mv -T "$replaced" "$DATA_DIR" || die "切换失败，原目录仍在 $replaced，请手动复位"
		fi
		if [[ $was_running == 1 && $start_after == 1 ]]; then
			docker start "$CONTAINER" >/dev/null || die "原目录已保留，服务重启失败，请立即手动检查"
		fi
	fi
	rm -rf "$staging"
	exit "$rc"
}
moved=0
trap cleanup EXIT

log "解压到 $staging"
zstd -q -dc "$archive" | tar -C "$staging" -xpf -
check_backup_data "$staging"
chown "$APP_UID:$APP_GID" "$staging"
chmod 750 "$staging"

[[ ! -e "$replaced" ]] || die "已有同名原目录 $replaced，未切换"
if container_running; then
	was_running=1
	stop_container
fi

# 只有两次改名需要停机。后一步失败时由 EXIT 把原目录放回去。
if [[ -d "$DATA_DIR" ]]; then
	moved=1
	mv -T "$DATA_DIR" "$replaced"
fi
mv -T "$staging" "$DATA_DIR"
switched=1
[[ $moved == 0 ]] || log "原数据目录已保留为 $replaced"
log "已从 $archive 恢复 $DATA_DIR"

if [[ $start_after == 1 && $was_running == 1 ]]; then
	log "重新启动容器 $CONTAINER"
	docker start "$CONTAINER" >/dev/null || die "数据已恢复，容器启动失败，请立即手动检查"
fi
