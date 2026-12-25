#!/usr/bin/env bash
# 部署指定 digest 的镜像，失败自动回滚；成功后从新镜像同步服务器脚本。
#
# 用法：sudo /srv/mt/deploy.sh <registry/owner/repo@sha256:<64 位十六进制>>
#       sudo /srv/mt/deploy.sh preview-up <PR 编号> <ref>     转交 preview.sh up（PR 预览实例，见 README-deploy.md）
#       sudo /srv/mt/deploy.sh preview-down <PR 编号>         转交 preview.sh down
# sudoers 只放行本脚本，所以预览也经由这里进入；参数在这里和 preview.sh 里各校验一次。
#
# 流程：
#   1. 拉取新镜像（有超时，重试一次；仍失败则什么都不改，退出 1）；
#   2. 停止当前容器，做部署前快照（backup.sh predeploy）。启动时会自动执行不可逆的表结构迁移，
#      只换回旧镜像不一定能回滚，所以必须先备份；
#   3. 把 .env 的 MT_IMAGE 换成新 digest，compose up -d，轮询 /healthz（默认最多 180 秒）；
#   4. 失败：切回上一个 digest（deploy/current）；旧版本也起不来时恢复部署前快照再启动旧版本。
#      新版本已经升级过数据结构时，旧版本会主动拒绝打开（docs/deploy.md“升级与降级”），走的就是恢复快照这条路；
#   5. 成功：从新镜像的 /app/deploy 取出服务器脚本，校验后原子替换 $MT_HOME 下的副本（sync_scripts）。
#      同步失败只记告警，不影响已成功的部署；镜像里没有 /app/deploy（旧版本、CGO=0 镜像）时保持现有脚本。
#
# 健康检查失败时完整容器日志写到 deploy/logs/failed-<时间>-<digest 前 12 位>.log，标准输出（即公开的 Actions 日志）只给状态和路径。
# 退出码：0 成功；1 失败但服务已回到原状态（或首次部署失败已停止）；2 回滚过程中需要恢复快照或仍未恢复，需要人工处理；
#         64 参数错误。
# 健康等待上限：MT_HEALTH_TIMEOUT 秒，默认 180。写在 .env 里对自动部署也生效；手动执行时可用同名环境变量临时覆盖
# （经 deploy-wrapper 的 sudo 调用会重置环境变量）。长时间的数据升级怎么部署见 docs/deploy.md 第 6 节。
# 主实例部署脱离 SSH 会话运行（lib.sh 的 run_detached）：连接断开后照样跑完，过程见 deploy/logs/run-*.log，结果见 deploy/history.log。
set -euo pipefail
export LC_ALL=C

readonly REF_RE='^[a-z0-9.-]+(:[0-9]+)?/[a-z0-9._/-]+@sha256:[0-9a-f]{64}$'
readonly PR_RE='^[1-9][0-9]{0,5}$'

usage() {
	echo "用法：$0 <registry/owner/repo@sha256:<64 位十六进制>>（只接受 digest，不接受 tag）" >&2
	echo "      $0 preview-up <PR 编号> <ref> | preview-down <PR 编号>" >&2
	exit 64
}

case "${1:-}" in
preview-up)
	[[ $# -eq 3 && "$2" =~ $PR_RE && "$3" =~ $REF_RE ]] || usage
	exec "$(dirname "$(readlink -f "$0")")/preview.sh" up "$2" "$3"
	;;
preview-down)
	[[ $# -eq 2 && "$2" =~ $PR_RE ]] || usage
	exec "$(dirname "$(readlink -f "$0")")/preview.sh" down "$2"
	;;
esac

ref="${1:-}"
if [[ $# -ne 1 || ! "$ref" =~ $REF_RE ]]; then
	usage
fi

MT_HOME="$(cd "$(dirname "$(readlink -f "$0")")" && pwd)"
# shellcheck source=deploy/lib.sh
. "$MT_HOME/lib.sh"

require_root
run_detached run "$ref"
acquire_lock

[[ -f "$ENV_FILE" ]] || die "缺少 $ENV_FILE，请先按 README-deploy.md 初始化服务器"
[[ -f "$MT_HOME/compose.yaml" ]] || die "缺少 $MT_HOME/compose.yaml"
install -d -m 755 "$STATE_DIR"
if [[ ! -d "$DATA_DIR" ]]; then
	install -d -m 750 -o "$APP_UID" -g "$APP_GID" "$DATA_DIR"
fi

port="$(env_get MT_HOST_PORT)"
port="${port:-8080}"
health_timeout="${MT_HEALTH_TIMEOUT:-$(env_get MT_HEALTH_TIMEOUT)}"
health_timeout="${health_timeout:-180}"
[[ "$health_timeout" =~ ^[1-9][0-9]{0,4}$ ]] || die "MT_HEALTH_TIMEOUT 应为 1–99999 的整数秒，未做任何改动" 64
current="$(cat "$STATE_DIR/current" 2>/dev/null || true)"
previous="$(cat "$STATE_DIR/previous" 2>/dev/null || true)"

# wait_healthy <ref>：等待容器以指定镜像运行且 /healthz 返回 2xx。
wait_healthy() {
	local want="$1" deadline image restarts
	deadline=$((SECONDS + health_timeout))
	while ((SECONDS < deadline)); do
		image="$(docker inspect -f '{{.Config.Image}}' "$CONTAINER" 2>/dev/null || true)"
		if [[ "$image" == "$want" ]]; then
			if curl -fsS --max-time 5 "http://127.0.0.1:$port/healthz" >/dev/null 2>&1; then
				return 0
			fi
			restarts="$(docker inspect -f '{{.RestartCount}}' "$CONTAINER" 2>/dev/null || echo 0)"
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

# up_and_check <ref>：切换 .env 的 MT_IMAGE 并启动，返回是否健康。
up_and_check() {
	env_set MT_IMAGE "$1"
	log "启动 $1"
	if ! compose up -d --remove-orphans; then
		log "compose up 失败"
		return 1
	fi
	if wait_healthy "$1"; then
		log "健康检查通过：http://127.0.0.1:$port/healthz"
		return 0
	fi
	# 仓库公开、Actions 日志公开：这里只输出容器状态和服务器上的日志路径，完整日志留在服务器（root 600）。
	log "健康检查失败：$(docker inspect -f 'status={{.State.Status}} exit={{.State.ExitCode}} restarts={{.RestartCount}}' "$CONTAINER" 2>/dev/null || echo '容器不存在')"
	log "容器日志已保存到服务器 $(save_failure_logs "$1")"
	return 1
}

# save_failure_logs <ref>：把失败容器的日志写到 deploy/logs/，输出文件路径；只保留最近 20 份。
save_failure_logs() {
	local dir="$STATE_DIR/logs" digest="${1##*sha256:}" f
	install -d -m 700 "$dir"
	f="$dir/failed-$(date +%Y%m%d-%H%M%S)-${digest:0:12}.log"
	(
		umask 077
		{
			echo "# image: $1"
			docker inspect -f 'status={{.State.Status}} exit={{.State.ExitCode}} restarts={{.RestartCount}} started={{.State.StartedAt}} finished={{.State.FinishedAt}}' "$CONTAINER" 2>&1 || true
			docker logs --tail 1000 "$CONTAINER" 2>&1 || true
		} >"$f"
	)
	find "$dir" -maxdepth 1 -name 'failed-*.log' | sort -r | tail -n +21 | xargs -r rm -f --
	printf '%s' "$f"
}

# prune_images：只清理本仓库的旧镜像（保留 current / previous），绝不动机器上其他项目的镜像。
# 按镜像 ID 逐个看 RepoDigests（containerd 镜像存储下 `docker image ls` 的 Digest 列为空，不能直接用）。
# 被其他标签引用或仍有容器使用的镜像，docker image rm 不带 -f 会拒绝删除，这里忽略失败。
prune_images() {
	local repo="${ref%@*}" id digests
	docker image ls -q --no-trunc "$repo" 2>/dev/null | sort -u | while read -r id; do
		digests="$(docker image inspect -f '{{join .RepoDigests " "}}' "$id" 2>/dev/null || true)"
		[[ -n "$digests" ]] || continue
		case " $digests " in
		*" $current "* | *" $previous "*) continue ;;
		esac
		if docker image rm "$id" >/dev/null 2>&1; then
			log "已清理旧镜像 $digests"
		fi
	done
}

log "部署 $ref（当前：${current:-无}）"

log "拉取镜像"
pull_image "$ref" || die "拉取 $ref 失败，未做任何改动"

snapshot=""
if [[ -n "$current" || -n "$(find "$DATA_DIR" -mindepth 1 -maxdepth 1 -print -quit)" ]]; then
	was_running=0
	container_running && was_running=1
	stop_container
	if ! snapshot="$("$MT_HOME/backup.sh" predeploy)"; then
		if [[ $was_running == 1 ]]; then
			docker start "$CONTAINER" >/dev/null || true
		fi
		record "$ref" "aborted: predeploy backup failed"
		die "部署前备份失败，已放弃本次部署"
	fi
	log "部署前快照：$snapshot"
fi

if up_and_check "$ref"; then
	if [[ "$ref" != "$current" ]]; then
		previous="$current"
		[[ -n "$previous" ]] && printf '%s\n' "$previous" >"$STATE_DIR/previous"
		current="$ref"
		printf '%s\n' "$current" >"$STATE_DIR/current"
	fi
	record "$ref" "ok"
	prune_images
	if ! sync_scripts "$ref"; then
		record "$ref" "warn: script sync failed, kept existing scripts"
		log "WARN: 部署已成功，但服务器脚本同步失败，保留现有脚本"
	fi
	log "部署成功：$ref"
	exit 0
fi

if [[ -z "$current" ]]; then
	compose down || true
	env_set MT_IMAGE ""
	record "$ref" "failed: first deploy, nothing to roll back"
	die "首次部署失败，没有可回滚的版本，服务已停止"
fi

log "回滚到上一个版本 $current"
if up_and_check "$current"; then
	record "$ref" "failed: rolled back to $current"
	die "部署失败，已回滚到 $current"
fi

if [[ -n "$snapshot" ]]; then
	log "旧版本也无法启动（新版本可能已迁移表结构），恢复部署前快照 $snapshot"
	stop_container
	if "$MT_HOME/restore.sh" "$snapshot" --no-start && up_and_check "$current"; then
		record "$ref" "failed: rolled back to $current after restoring $snapshot"
		die "部署失败，已恢复部署前快照并回滚到 $current，请检查数据" 2
	fi
fi

record "$ref" "failed: rollback failed, service down"
die "部署失败且回滚未成功，服务可能不可用，需要人工处理（快照：${snapshot:-无}）" 2
