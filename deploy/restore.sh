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
old_image=""
moved=0
switched=0
cleanup() {
	local rc=$? active
	if ((rc != 0)); then
		# 新目录启动失败：先确认副本已停，不能在状态未知时挪动运行中的数据库。
		if [[ $switched == 1 && $moved == 1 ]]; then
			active="$(running_image)" || die "无法安全回退，原目录保留在 $replaced" 2
			if [[ -n "$active" ]]; then
				stop_container || die "无法停止恢复副本，原目录保留在 $replaced" 2
			fi
			mv -T "$DATA_DIR" "$staging" || die "无法移开恢复副本，原目录保留在 $replaced" 2
		fi
		if [[ ! -d "$DATA_DIR" && -d "$replaced" && $moved == 1 ]]; then
			mv -T "$replaced" "$DATA_DIR" || die "切换失败，原目录仍在 $replaced，请手动复位" 2
		fi
		if [[ -n "$old_image" ]] && ! start_healthy "$old_image"; then
			log "ERROR: 原服务未恢复，请立即检查"
			rc=2
		fi
	fi
	rm -rf "$staging"
	exit "$rc"
}
trap cleanup EXIT

log "解压到 $staging"
zstd -q -dc "$archive" | tar -C "$staging" -xpf -
check_backup_data "$staging"
chown "$APP_UID:$APP_GID" "$staging"
chmod 750 "$staging"

[[ ! -e "$replaced" ]] || die "已有同名原目录 $replaced，未切换"
load_health_config
old_image="$(running_image)"
if [[ -n "$old_image" ]]; then
	stop_container
fi

# 只有两次改名需要停机。后一步失败时由 EXIT 把原目录放回去。
if [[ -d "$DATA_DIR" ]]; then
	moved=1
	mv -T "$DATA_DIR" "$replaced"
fi
mv -T "$staging" "$DATA_DIR"
switched=1
if [[ $start_after == 1 && -n "$old_image" ]]; then
	start_healthy "$old_image"
fi
[[ $moved == 0 ]] || log "原数据目录已保留为 $replaced"
log "已从 $archive 恢复 $DATA_DIR"
