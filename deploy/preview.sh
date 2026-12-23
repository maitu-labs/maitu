#!/usr/bin/env bash
# PR 预览实例：每个 PR 一个独立的 compose 项目 mt-pr-<编号>，空库启动，-schedule=false -news=off。
#
# 用法：sudo /srv/mt/preview.sh up <PR 编号> <registry/owner/repo@sha256:<64 位十六进制>>
#       sudo /srv/mt/preview.sh down <PR 编号>
#       sudo /srv/mt/preview.sh list
# 经 SSH 部署密钥调用时走 deploy-wrapper.sh → sudo deploy.sh preview-up|preview-down → 本脚本（sudoers 只放行 deploy.sh）。
#
# up：
#   - 同一 PR 再次 up 视为更新：沿用原端口、内存上限和数据目录，只换镜像；
#   - 新建时检查实例数上限（.env 的 MT_PREVIEW_MAX，默认 2），按 ss -ltn 在
#     MT_PREVIEW_PORT_BASE 起的 MT_PREVIEW_PORT_COUNT 个端口里选一个空闲端口（跳过主实例端口和其他预览的端口），
#     按 /proc/meminfo 的 MemAvailable 减去保留量（MT_PREVIEW_MEM_RESERVE_MIB）再按剩余名额平分，
#     不超过 MT_PREVIEW_MEM_MAX_MIB，低于 MT_PREVIEW_MEM_MIN_MIB 则拒绝；
#   - 数据目录 /srv/mt/preview/pr-<编号>/data 是空库：预览跑的是未合入的 PR 代码，不给它任何主库数据或密钥；
#   - /healthz 在 MT_HEALTH_TIMEOUT（默认 180）秒内不通就保存日志、销毁实例并以 1 退出。
# down：compose down、删除数据目录、清理不再使用的预览镜像；实例不存在时直接成功（幂等）。
# 预览镜像绝不会被同步成服务器脚本（脚本自同步只在主实例 deploy 成功后发生）。
# 退出码：0 成功；1 失败；64 参数错误。
set -euo pipefail
export LC_ALL=C

readonly REF_RE='^[a-z0-9.-]+(:[0-9]+)?/[a-z0-9._/-]+@sha256:[0-9a-f]{64}$'
readonly PR_RE='^[1-9][0-9]{0,5}$'

usage() {
	echo "用法：$0 up <PR 编号> <registry/owner/repo@sha256:<64 位十六进制>> | down <PR 编号> | list" >&2
	exit 64
}

cmd="${1:-}"
case "$cmd" in
up) [[ $# -eq 3 && "$2" =~ $PR_RE && "$3" =~ $REF_RE ]] || usage ;;
down) [[ $# -eq 2 && "$2" =~ $PR_RE ]] || usage ;;
list) [[ $# -eq 1 ]] || usage ;;
*) usage ;;
esac

MT_HOME="$(cd "$(dirname "$(readlink -f "$0")")" && pwd)"
# shellcheck source=deploy/lib.sh
. "$MT_HOME/lib.sh"

require_root
acquire_lock

[[ -f "$ENV_FILE" ]] || die "缺少 $ENV_FILE，请先按 README-deploy.md 初始化服务器"
PREVIEW_ROOT="$MT_HOME/preview"
PREVIEW_COMPOSE="$MT_HOME/compose.preview.yaml"

# setting <KEY> <默认值> <正则>：从主 .env 读预览设置，格式不对直接报错（这些值会进算术和 compose）。
setting() {
	local v
	v="$(env_get "$1")"
	v="${v:-$2}"
	[[ "$v" =~ $3 ]] || die ".env 里 $1=$v 格式不对"
	printf '%s' "$v"
}
max_previews="$(setting MT_PREVIEW_MAX 2 '^[0-9]+$')"
port_base="$(setting MT_PREVIEW_PORT_BASE 18181 '^[1-9][0-9]{0,4}$')"
port_count="$(setting MT_PREVIEW_PORT_COUNT 20 '^[1-9][0-9]{0,3}$')"
mem_max="$(setting MT_PREVIEW_MEM_MAX_MIB 2048 '^[1-9][0-9]*$')"
mem_min="$(setting MT_PREVIEW_MEM_MIN_MIB 768 '^[1-9][0-9]*$')"
mem_reserve="$(setting MT_PREVIEW_MEM_RESERVE_MIB 4096 '^[0-9]+$')"
cpus="$(setting MT_PREVIEW_CPUS 1 '^[0-9]+(\.[0-9]+)?$')"
health_timeout="$(setting MT_HEALTH_TIMEOUT "${MT_HEALTH_TIMEOUT:-180}" '^[1-9][0-9]*$')"
main_port="$(env_get MT_HOST_PORT)"
main_port="${main_port:-8080}"

pv_dir() { printf '%s/pr-%s' "$PREVIEW_ROOT" "$1"; }

# pv_env_get <编号> <KEY>：读预览实例自己的 .env；文件不存在（半途失败留下的目录）时输出空串并成功，
# 否则在 set -e + pipefail 下 `x="$(pv_env_get …)"` 会直接中止，down 就清理不掉残留。
pv_env_get() {
	local f
	f="$(pv_dir "$1")/.env"
	[[ -f "$f" ]] || return 0
	sed -n "s/^$2=//p" "$f" | tail -n 1
}

pv_compose() {
	local n="$1" dir
	shift
	dir="$(pv_dir "$n")"
	docker compose -p "mt-pr-$n" --project-directory "$dir" -f "$PREVIEW_COMPOSE" --env-file "$dir/.env" "$@"
}

# other_previews <编号>：输出其他已存在的预览编号（目录即状态，在锁内创建和删除）。
other_previews() {
	local d n
	for d in "$PREVIEW_ROOT"/pr-*; do
		[[ -d "$d" ]] || continue
		n="${d##*/pr-}"
		[[ "$n" =~ $PR_RE && "$n" != "$1" ]] && printf '%s\n' "$n"
	done
	return 0
}

port_in_use() {
	[[ -n "$(ss -ltnH "sport = :$1" 2>/dev/null)" ]]
}

# pick_port <其他预览编号…>：选一个没人监听、也没分配给主实例或其他预览的端口。
pick_port() {
	local taken=" $main_port " n p
	for n in "$@"; do
		taken+="$(pv_env_get "$n" MT_HOST_PORT) "
	done
	for ((p = port_base; p < port_base + port_count && p <= 65535; p++)); do
		[[ "$taken" == *" $p "* ]] && continue
		port_in_use "$p" && continue
		printf '%s' "$p"
		return 0
	done
	return 1
}

# pick_mem <剩余名额>：按当前可用内存给出 mem_limit（MiB，256 对齐），不够则失败。
pick_mem() {
	local slots="$1" avail limit
	avail="$(awk '/^MemAvailable:/ { print int($2 / 1024) }' /proc/meminfo)"
	[[ "$avail" =~ ^[0-9]+$ ]] || return 1
	limit=$(((avail - mem_reserve) / slots))
	((limit > mem_max)) && limit=$mem_max
	limit=$((limit / 256 * 256))
	if ((limit < mem_min)); then
		log "可用内存 ${avail}MiB，扣除保留 ${mem_reserve}MiB 后按 $slots 个名额平分不足 ${mem_min}MiB"
		return 1
	fi
	printf '%s' "$limit"
}

# remove_image_if_unused <ref>：不是主实例的 current / previous 时尝试删除；仍有容器在用时 docker 会拒绝，忽略即可。
remove_image_if_unused() {
	local img="$1"
	[[ -n "$img" ]] || return 0
	if grep -qxF -- "$img" "$STATE_DIR/current" "$STATE_DIR/previous" 2>/dev/null; then
		return 0
	fi
	if docker image rm "$img" >/dev/null 2>&1; then
		log "已清理预览镜像 $img"
	fi
	return 0
}

# teardown <编号>：停掉并删除容器、数据目录和不再使用的镜像。路径只由校验过的编号拼出。
teardown() {
	local n="$1" dir img label
	dir="$(pv_dir "$n")"
	img="$(pv_env_get "$n" MT_IMAGE)"
	if [[ -f "$dir/.env" && -f "$PREVIEW_COMPOSE" ]]; then
		pv_compose "$n" down --remove-orphans --timeout 30 >/dev/null 2>&1 || log "WARN: compose down mt-pr-$n 失败，改为直接删除容器"
	fi
	# compose 文件缺失或 down 失败时兜底；只删带本预览标签的容器，不碰机器上的其他容器。
	label="$(docker inspect -f '{{index .Config.Labels "mt.preview.pr"}}' "mt-pr-$n" 2>/dev/null || true)"
	if [[ "$label" == "$n" ]]; then
		docker rm -f "mt-pr-$n" >/dev/null 2>&1 || true
	fi
	rm -rf -- "$dir"
	remove_image_if_unused "$img"
}

save_logs() {
	local n="$1" dir="$STATE_DIR/logs" f
	install -d -m 700 "$dir"
	f="$dir/preview-pr-$n-failed-$(date +%Y%m%d-%H%M%S).log"
	(
		umask 077
		{
			docker inspect -f 'status={{.State.Status}} exit={{.State.ExitCode}} restarts={{.RestartCount}}' "mt-pr-$n" 2>&1 || true
			docker logs --tail 1000 "mt-pr-$n" 2>&1 || true
		} >"$f"
	)
	find "$dir" -maxdepth 1 -name 'preview-*.log' | sort -r | tail -n +21 | xargs -r rm -f --
	printf '%s' "$f"
}

wait_healthy() {
	local n="$1" want="$2" port="$3" deadline image restarts
	deadline=$((SECONDS + health_timeout))
	while ((SECONDS < deadline)); do
		image="$(docker inspect -f '{{.Config.Image}}' "mt-pr-$n" 2>/dev/null || true)"
		if [[ "$image" == "$want" ]]; then
			if curl -fsS --max-time 5 "http://127.0.0.1:$port/healthz" >/dev/null 2>&1; then
				return 0
			fi
			restarts="$(docker inspect -f '{{.RestartCount}}' "mt-pr-$n" 2>/dev/null || echo 0)"
			if ((restarts >= 3)); then
				log "容器已重启 $restarts 次，判定启动失败"
				return 1
			fi
		fi
		sleep 3
	done
	log "等待 /healthz 超过 ${health_timeout} 秒"
	return 1
}

cmd_up() {
	local n="$1" ref="$2" dir others=() port mem old_image="" tmp
	dir="$(pv_dir "$n")"
	[[ -f "$PREVIEW_COMPOSE" ]] || die "缺少 $PREVIEW_COMPOSE"
	install -d -m 755 -o root -g root "$PREVIEW_ROOT"
	mapfile -t others < <(other_previews "$n")

	if [[ -f "$dir/.env" ]]; then
		port="$(pv_env_get "$n" MT_HOST_PORT)"
		mem="$(pv_env_get "$n" MT_MEM_LIMIT)"
		old_image="$(pv_env_get "$n" MT_IMAGE)"
		[[ "$port" =~ ^[0-9]+$ && "$mem" =~ ^[0-9]+m$ ]] || die "$dir/.env 损坏，请先 preview-down $n"
		log "更新预览实例 mt-pr-$n（端口 $port，内存 $mem）"
	else
		if ((${#others[@]} >= max_previews)); then
			die "已有 ${#others[@]} 个预览实例（上限 $max_previews）：$(printf 'pr-%s ' "${others[@]}")，请先销毁不用的"
		fi
		port="$(pick_port "${others[@]}")" || die "端口 $port_base–$((port_base + port_count - 1)) 都已被占用"
		mem="$(pick_mem $((max_previews - ${#others[@]})))" || die "可用内存不足，拒绝创建预览实例"
		mem="${mem}m"
		log "创建预览实例 mt-pr-$n（端口 $port，内存 $mem）"
	fi

	log "拉取镜像 $ref"
	pull_image "$ref" || die "拉取 $ref 失败，未做任何改动"

	install -d -m 755 -o root -g root "$dir"
	if [[ ! -d "$dir/data" ]]; then
		install -d -m 750 -o "$APP_UID" -g "$APP_GID" "$dir/data"
	fi
	tmp="$(mktemp "$dir/.env.XXXXXX")"
	{
		echo "# 由 preview.sh 生成，不要手改"
		echo "MT_IMAGE=$ref"
		echo "MT_PREVIEW_NAME=mt-pr-$n"
		echo "MT_PREVIEW_PR=$n"
		echo "MT_HOST_PORT=$port"
		echo "MT_MEM_LIMIT=$mem"
		echo "MT_CPUS=$cpus"
		echo "MT_PREVIEW_DATA=$dir/data"
	} >"$tmp"
	chmod 600 "$tmp"
	mv -f "$tmp" "$dir/.env"

	if pv_compose "$n" up -d --remove-orphans && wait_healthy "$n" "$ref" "$port"; then
		record "$ref" "preview pr-$n ok (port $port, mem $mem)"
		if [[ -n "$old_image" && "$old_image" != "$ref" ]]; then
			remove_image_if_unused "$old_image"
		fi
		log "预览实例 mt-pr-$n 已就绪：127.0.0.1:$port"
		printf 'mt-pr-%s 127.0.0.1:%s\n' "$n" "$port"
		return 0
	fi

	log "健康检查失败：$(docker inspect -f 'status={{.State.Status}} exit={{.State.ExitCode}} restarts={{.RestartCount}}' "mt-pr-$n" 2>/dev/null || echo '容器不存在')"
	log "容器日志已保存到服务器 $(save_logs "$n")"
	teardown "$n"
	record "$ref" "preview pr-$n failed, removed"
	die "预览实例 mt-pr-$n 启动失败，已销毁"
}

cmd_down() {
	local n="$1" label img
	label="$(docker inspect -f '{{index .Config.Labels "mt.preview.pr"}}' "mt-pr-$n" 2>/dev/null || true)"
	if [[ ! -e "$(pv_dir "$n")" && "$label" != "$n" ]]; then
		log "没有预览实例 mt-pr-$n，无需销毁"
		return 0
	fi
	img="$(pv_env_get "$n" MT_IMAGE)"
	teardown "$n"
	record "${img:--}" "preview pr-$n removed"
	log "预览实例 mt-pr-$n 已销毁"
}

cmd_list() {
	local d n status
	printf '%-10s %-6s %-7s %-10s %s\n' PR PORT MEM STATUS IMAGE
	for d in "$PREVIEW_ROOT"/pr-*; do
		[[ -d "$d" ]] || continue
		n="${d##*/pr-}"
		status="$(docker inspect -f '{{.State.Status}}' "mt-pr-$n" 2>/dev/null || echo missing)"
		printf '%-10s %-6s %-7s %-10s %s\n' "pr-$n" "$(pv_env_get "$n" MT_HOST_PORT)" "$(pv_env_get "$n" MT_MEM_LIMIT)" "$status" "$(pv_env_get "$n" MT_IMAGE)"
	done
}

case "$cmd" in
up) cmd_up "$2" "$3" ;;
down) cmd_down "$2" ;;
list) cmd_list ;;
esac
