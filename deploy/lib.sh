# shellcheck shell=bash
# deploy.sh / backup.sh / restore.sh / preview.sh 共用的路径与小工具。由脚本 source，不单独执行。
# 约定：调用方先设置 MT_HOME（脚本所在目录，测试机上为 /srv/mt）。
# shellcheck disable=SC2034  # 这里定义的变量由各脚本使用

: "${MT_HOME:?MT_HOME 未设置}"

DATA_DIR="$MT_HOME/data"
BACKUP_DIR="$MT_HOME/backup"
STATE_DIR="$MT_HOME/deploy"
ENV_FILE="$MT_HOME/.env"
LOCK_FILE="$MT_HOME/.lock"
# 与 compose.yaml 的 container_name 保持一致。
CONTAINER="market-thermometer"
# 镜像以 distroless nonroot 运行，数据目录必须归属 65532。
APP_UID=65532
APP_GID=65532

log() {
	printf '%s [%s] %s\n' "$(date '+%F %T %z')" "${0##*/}" "$*" >&2
}

# die <消息> [退出码，默认 1]
die() {
	log "ERROR: $1"
	exit "${2:-1}"
}

require_root() {
	[[ ${EUID:-$(id -u)} -eq 0 ]] || die "需要 root 权限运行（sudo $0 …）"
}

# 只检查冷备副本。主库连同 WAL 再复制一份，避免 root 在待恢复目录里创建日志文件。
check_backup_data() (
	local dir="$1" db probe check upgrading bytes header
	for db in mt.db market.duckdb tick.duckdb; do
		[[ -f "$dir/$db" && -s "$dir/$db" && -r "$dir/$db" && ! -L "$dir/$db" ]] ||
			die "缺少可读的非空数据库 $db，请核对数据卷。若转换中断，请先单独保留完整目录和转换原件"
	done
	# 只读文件头。SQLite 至少有一页，DuckDB 至少有三个 4 KiB 文件头。
	for db in market.duckdb tick.duckdb; do
		bytes="$(stat -c %s "$dir/$db")"
		header="$(od -An -tx1 -N16 "$dir/$db" | tr -d '[:space:]')"
		case "$header" in
		53514c69746520666f726d6174203300) ((bytes >= 512)) || die "$db 的 SQLite 文件被截断" ;;
		????????????????4455434b????????) ((bytes >= 12288)) || die "$db 的 DuckDB 文件被截断" ;;
		*) die "$db 文件头无法识别" ;;
		esac
	done
	command -v sqlite3 >/dev/null || die "需要 sqlite3 才能检查备份"
	probe="$(mktemp -d)"
	trap 'rm -rf "$probe"' EXIT
	cp -- "$dir/mt.db" "$probe/"
	for db in mt.db-wal mt.db-journal; do
		if [[ -e "$dir/$db" ]]; then
			[[ -f "$dir/$db" && ! -L "$dir/$db" ]] || die "无效的数据库日志文件 $db"
			cp -- "$dir/$db" "$probe/"
		fi
	done
	check="$(sqlite3 "$probe/mt.db" 'PRAGMA quick_check;' 2>/dev/null)" || die "mt.db 完整性检查失败"
	[[ "$check" == ok ]] || die "mt.db 完整性检查失败"
	upgrading="$(sqlite3 "$probe/mt.db" "SELECT value FROM meta WHERE key='schema_upgrading_to';" 2>/dev/null)" || die "无法读取 mt.db 的升级状态"
	if [[ -n "$upgrading" ]]; then
		log "WARN: 数据正升级到结构版本 ${upgrading//[^0-9]/}，只有认识该版本的程序能打开，不能用来退回旧版本"
	fi
)

# 部署、备份、恢复互斥。子脚本通过 MT_LOCK_HELD 继承父脚本已持有的锁，避免自锁。
acquire_lock() {
	if [[ ${MT_LOCK_HELD:-} == 1 ]]; then
		return 0
	fi
	exec 9>"$LOCK_FILE"
	if ! flock -w "${MT_LOCK_WAIT:-900}" 9; then
		die "等待锁 $LOCK_FILE 超时：另一个部署 / 备份 / 恢复正在运行"
	fi
	export MT_LOCK_HELD=1
}

compose() {
	docker compose --project-directory "$MT_HOME" -f "$MT_HOME/compose.yaml" --env-file "$ENV_FILE" "$@"
}

# run_detached <名字> <参数…>：让当前脚本脱离 SSH 会话重跑一遍，本进程只负责转播日志和传回退出码。
# 不脱离的话，SSH 一断（网络、Actions 超时或取消），脚本下一次写日志就会被 SIGPIPE 杀掉，可能停在恢复数据到一半。
# 日志在 deploy/logs/<名字>-<时间>-<PID>.log，保留最近 20 份。已经脱离（MT_DETACHED=1，子脚本会继承）时直接返回。
run_detached() {
	local name="$1" dir="$STATE_DIR/logs" out pid rc=0
	shift
	[[ ${MT_DETACHED:-} != 1 ]] || return 0
	install -d -m 755 "$STATE_DIR"
	install -d -m 700 "$dir"
	out="$dir/$name-$(date +%Y%m%d-%H%M%S)-$$.log"
	(umask 077 && : >"$out")
	find "$dir" -maxdepth 1 -name "$name-*.log" | sort -r | tail -n +21 | xargs -r rm -f --
	MT_DETACHED=1 setsid -w "$BASH" "$(readlink -f "$0")" "$@" >"$out" 2>&1 </dev/null &
	pid=$!
	tail --pid="$pid" -s 0.5 -n +1 -f "$out" || true
	wait "$pid" || rc=$?
	exit "$rc"
}

# 仅明确已停或不存在时输出空串。其他 inspect 故障不能按停机处理。
running_image() {
	local running image
	if ! running="$(docker inspect --type container -f '{{.State.Running}}' "$CONTAINER" 2>&1)"; then
		case "${running##*$'\n'}" in
		"Error: No such container: $CONTAINER" | "Error: No such object: $CONTAINER") return 0 ;;
		*) log "无法查询容器状态，中止操作"; return 1 ;;
		esac
	fi
	case "$running" in
	false) return 0 ;;
	true)
		if ! image="$(docker inspect -f '{{.Config.Image}}' "$CONTAINER" 2>/dev/null)" || [[ -z "$image" ]]; then
			log "无法确认运行中的容器镜像"
			return 1
		fi
		printf '%s\n' "$image"
		;;
	*) log "容器状态未知，中止操作"; return 1 ;;
	esac
}

stop_container() {
	log "停止容器 $CONTAINER"
	docker stop -t 60 "$CONTAINER" >/dev/null || { log "停止容器失败"; return 1; }
}

load_health_config() {
	port="$(env_get MT_HOST_PORT)"
	port="${port:-8080}"
	health_timeout="${MT_HEALTH_TIMEOUT:-$(env_get MT_HEALTH_TIMEOUT)}"
	health_timeout="${health_timeout:-180}"
	[[ "$health_timeout" =~ ^[1-9][0-9]{0,4}$ ]] || die "MT_HEALTH_TIMEOUT 应为 1–99999 的整数秒，未做任何改动" 64
}

# wait_main_healthy <ref>：等待容器以指定镜像运行且 /healthz 返回 2xx。
wait_main_healthy() {
	local want="$1" deadline image restarts
	deadline=$((SECONDS + health_timeout))
	while ((SECONDS < deadline)); do
		image="$(docker inspect -f '{{.Config.Image}}' "$CONTAINER" 2>/dev/null)" || { log "无法确认容器镜像"; return 1; }
		if [[ "$image" == "$want" ]]; then
			if curl -fsS --max-time 5 "http://127.0.0.1:$port/healthz" >/dev/null 2>&1; then
				return 0
			fi
			restarts="$(docker inspect -f '{{.RestartCount}}' "$CONTAINER" 2>/dev/null)" || { log "无法确认容器重启次数"; return 1; }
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

start_healthy() {
	log "重新启动容器 $CONTAINER"
	docker start "$CONTAINER" >/dev/null || { log "ERROR: 容器启动命令失败，请立即检查"; return 1; }
	wait_main_healthy "$1" || { log "ERROR: 容器启动后未通过健康检查，请立即检查"; return 1; }
}

# pull_image <ref>：拉取镜像，每次最多 MT_PULL_TIMEOUT 秒，失败或超时重试一次（已下载的层会接着用）；都不成功返回 1。
# 上限 420 秒：两次加起来不到 15 分钟，排队等锁的备份（MT_LOCK_WAIT 默认 900 秒）不会因此超时。环境变量只给测试和手动执行用。
pull_image() {
	local n limit="${MT_PULL_TIMEOUT:-420}"
	for n in 1 2; do
		if timeout -k 10 "$limit" docker pull -q "$1" >/dev/null; then
			return 0
		fi
		[[ $n == 2 ]] || log "拉取失败或超过 $limit 秒，重试一次"
	done
	return 1
}

# env_get <KEY>：读取 .env 中的值（去掉首尾引号），不存在时输出空串。
env_get() {
	local v
	v="$(sed -n "s/^$1=//p" "$ENV_FILE" 2>/dev/null | tail -n 1)"
	v="${v%\"}"
	v="${v#\"}"
	v="${v%\'}"
	v="${v#\'}"
	printf '%s' "$v"
}

# env_set <KEY> <VALUE>：原子地替换 .env 中的一行，其余行保持不变。
env_set() {
	local tmp
	tmp="$(mktemp "$ENV_FILE.XXXXXX")"
	grep -v "^$1=" "$ENV_FILE" >"$tmp" 2>/dev/null || true
	printf '%s=%s\n' "$1" "$2" >>"$tmp"
	chmod 600 "$tmp"
	mv -f "$tmp" "$ENV_FILE"
}

# record <ref> <结果>：追加一行到 deploy/history.log。
record() {
	install -d -m 755 "$STATE_DIR"
	printf '%s\t%s\t%s\n' "$(date '+%F %T %z')" "$1" "$2" >>"$STATE_DIR/history.log"
}

# 服务器脚本自同步（deploy.sh 部署成功后调用）的白名单：<文件名>:<权限>。
# 与 Dockerfile.duckdb 复制到 /app/deploy 的清单一致，image-smoke.sh 会核对。只同步这些文件，.env、sudoers、authorized_keys、systemd 单元一律不碰。
readonly SYNC_FILES=(
	compose.yaml:644 compose.preview.yaml:644 lib.sh:644
	deploy.sh:755 backup.sh:755 restore.sh:755 preview.sh:755 deploy-wrapper.sh:755
)

# sync_scripts <ref>：从镜像 <ref>（刚部署成功的 digest）的 /app/deploy 取出服务器脚本，校验后原子替换 $MT_HOME 下的副本。
#   - 只在主实例部署成功后调用，绝不从预览镜像（未合入的 PR 代码）同步；
#   - 从全新 docker create 的容器里取文件，不从运行中的容器复制（运行中的 /app 归应用用户所有）；
#   - 每个文件必须是普通文件（非符号链接）、非空、小于 1 MiB，脚本先过 bash -n，compose 文件先过 compose config；
#   - 全部通过后才在 $MT_HOME 内（同一文件系统）逐个 rename 替换，属主固定 root:root、权限按白名单，
#     正在执行的 deploy.sh 被替换也不影响本次运行（bash 仍读旧 inode）。
# 返回 0：已同步、无需同步或镜像里没有 /app/deploy；1：失败（校验阶段失败时不替换任何文件）。
# 调用方写成 `if ! sync_scripts …`，函数内 set -e 不生效，所以每一步都显式 `|| return 1`。
sync_scripts() {
	local img="$1" work rc
	work="$(mktemp -d "$MT_HOME/.sync.XXXXXX")" || return 1
	sync_scripts_in "$img" "$work"
	rc=$?
	rm -rf "$work"
	return "$rc"
}

sync_scripts_in() {
	local img="$1" work="$2" owner mode cid err rc size entry name want src staged dst changed=()
	owner="$(stat -c '%u' "$MT_HOME")" || return 1
	mode="$(stat -c '%a' "$MT_HOME")" || return 1
	if [[ "$owner" != 0 ]] || ((8#$mode & 8#022)); then
		log "WARN: $MT_HOME 的属主或权限不安全（uid=$owner mode=$mode），跳过脚本同步"
		return 1
	fi
	mkdir -m 700 "$work/src" "$work/stage" || return 1
	cid="$(docker create --network none "$img" 2>/dev/null)" || {
		log "WARN: docker create 失败，跳过脚本同步"
		return 1
	}
	err="$(docker cp "$cid:/app/deploy/." "$work/src" 2>&1 >/dev/null)"
	rc=$?
	docker rm "$cid" >/dev/null 2>&1 || true
	if ((rc != 0)); then
		if [[ "$err" == *"Could not find"* || "$err" == *"No such"* ]]; then
			log "镜像里没有 /app/deploy（旧版本镜像），保留现有服务器脚本"
			return 0
		fi
		log "WARN: 从镜像取出 /app/deploy 失败：$err"
		return 1
	fi

	for entry in "${SYNC_FILES[@]}"; do
		name="${entry%%:*}"
		want="${entry##*:}"
		src="$work/src/$name"
		staged="$work/stage/$name"
		dst="$MT_HOME/$name"
		if [[ ! -e "$src" && ! -L "$src" ]]; then
			log "镜像里没有 $name，保留现有副本"
			continue
		fi
		if [[ -L "$src" || ! -f "$src" ]]; then
			log "WARN: 镜像里的 $name 不是普通文件，放弃同步"
			return 1
		fi
		size="$(stat -c '%s' "$src")" || return 1
		if ((size == 0 || size > 1048576)); then
			log "WARN: 镜像里的 $name 大小异常（$size 字节），放弃同步"
			return 1
		fi
		case "$name" in
		*.sh)
			bash -n "$src" 2>/dev/null || {
				log "WARN: 镜像里的 $name 语法检查失败，放弃同步"
				return 1
			}
			;;
		compose.yaml)
			docker compose --project-directory "$MT_HOME" -f "$src" --env-file "$ENV_FILE" config -q >/dev/null 2>&1 || {
				log "WARN: 镜像里的 $name 未通过 compose config，放弃同步"
				return 1
			}
			;;
		compose.preview.yaml)
			env MT_IMAGE="example.invalid/mt@sha256:$(printf '0%.0s' {1..64})" MT_PREVIEW_NAME=mt-pr-0 MT_PREVIEW_PR=0 \
				MT_HOST_PORT=1 MT_MEM_LIMIT=1g MT_CPUS=1 MT_PREVIEW_DATA=/nonexistent \
				docker compose -p mt-pr-0 -f "$src" --env-file /dev/null config -q >/dev/null 2>&1 || {
				log "WARN: 镜像里的 $name 未通过 compose config，放弃同步"
				return 1
			}
			;;
		esac
		install -o root -g root -m "$want" "$src" "$staged" || return 1
		if [[ -f "$dst" && ! -L "$dst" ]] && cmp -s "$staged" "$dst" &&
			[[ "$(stat -c '%u:%g:%a' "$dst")" == "0:0:$want" ]]; then
			rm -f "$staged"
			continue
		fi
		changed+=("$name")
	done

	if ((${#changed[@]} == 0)); then
		log "服务器脚本已与镜像一致"
		return 0
	fi
	for name in "${changed[@]}"; do
		mv -f "$work/stage/$name" "$MT_HOME/$name" || {
			log "WARN: 替换 $name 失败"
			return 1
		}
	done
	log "已从镜像同步服务器脚本：${changed[*]}"
	record "$img" "scripts synced: ${changed[*]}"
	return 0
}
