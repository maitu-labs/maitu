#!/usr/bin/env bash
# deploy.sh 遇到“新库给旧程序开”（v9 L10 数据结构版本号）的离线演练：真跑 deploy-wrapper.sh / deploy.sh / backup.sh / restore.sh，docker、curl、sudo 用假实现。
# 需要 root（restore.sh 要 chown），由 scripts_test.sh 在有 root 或免密 sudo 时调用。
# 另外覆盖：SSH 断线后照样跑完、健康等待上限、备份到升级到一半的库时告警、旧备份按份数清理。
# 假程序：数据目录里的 schema 文件是库的版本，rows 是用户数据；旧镜像认识到 1，新镜像认识到 2，库更新时旧镜像一直重启。
set -uo pipefail

[[ ${EUID:-$(id -u)} -eq 0 ]] || {
	echo "rollback_test.sh 需要 root" >&2
	exit 1
}

here="$(cd "$(dirname "$0")/.." && pwd)"
sbx="$(mktemp -d)"
trap 'rm -rf "$sbx"' EXIT
chmod 755 "$sbx"
mkdir -p "$sbx/bin"

old="ghcr.io/maitu-labs/maitu@sha256:$(printf 'a%.0s' {1..64})"
new="ghcr.io/maitu-labs/maitu@sha256:$(printf 'b%.0s' {1..64})"
export SBX="$sbx"

cat >"$sbx/bin/docker" <<'EOS'
#!/usr/bin/env bash
s="$SBX/state"
get() { cat "$s/$1" 2>/dev/null; }
put() { printf '%s\n' "$2" >"$s/$1"; }
# boot：模拟容器启动，结果写到 healthy / restarts。
boot() {
	local data="$SBX/home/data" ver known=2
	ver="$(cat "$data/schema" 2>/dev/null || echo 0)"
	[[ "$(get image)" == "$OLD_REF" ]] && known=1
	put running true
	put restarts 0
	put healthy 1
	put healthy_at 0
	if ((ver > known)); then
		put healthy 0 # 拒绝打开：不动数据，按 restart: unless-stopped 反复重启
		put restarts 3
		return
	fi
	if ((known == 2)) && [[ "$(get new_mode)" == fail-before ]]; then
		put healthy 0
		put restarts 3
		return
	fi
	echo "$known" >"$data/schema"
	if ((known == 2)) && [[ "$(get new_mode)" == slow-boot ]]; then
		put healthy_at $(($(date +%s) + 5)) # 模拟长时间迁移：5 秒后才通过健康检查
	fi
	if ((known == 2)) && [[ "$(get new_mode)" == fail-after ]]; then
		echo "written by new" >>"$data/rows"
		put healthy 0
		put restarts 3
	fi
}
case "$1" in
pull)
	echo pull >>"$s/pulls"
	case "$(get pull_mode)" in
	hang) exec sleep 30 ;;
	hang-once) [[ "$(wc -l <"$s/pulls")" -ge 2 ]] || exec sleep 30 ;;
	fail) exit 1 ;;
	esac
	;;
rm | logs) ;;
create) echo fakecid ;;
cp)
	echo "Could not find the file /app/deploy" >&2
	exit 1
	;;
image) ;;
stop)
	echo stop >>"$s/stops"
	[[ ! -e "$s/slow_stop" ]] || sleep 3
	put running false
	[[ ! -e "$s/stop_fail" ]] || exit 1
	;;
start)
	[[ ! -e "$s/start_fail" ]] || exit 1
	boot
	if [[ -e "$s/start_unhealthy" || -e "$SBX/home/data/broken" ]]; then
		put healthy 0
		put restarts 3
	fi
	;;
inspect)
	[[ ! -e "$s/inspect_fail" ]] || exit 1
	[[ -e "$s/image" ]] || exit 1
	case "$*" in
	*State.Status*) echo "status=restarting exit=1 restarts=$(get restarts)" ;;
	*State.Running*) get running ;;
	*Config.Image*) get image ;;
	*RestartCount*) get restarts ;;
	esac
	;;
compose)
	if [[ " $* " == *" up "* ]]; then
		put image "$(sed -n 's/^MT_IMAGE=//p' "$SBX/home/.env")"
		boot
	fi
	;;
*) exit 1 ;;
esac
EOS
cat >"$sbx/bin/mv" <<'EOS'
#!/usr/bin/env bash
if [[ -e "$SBX/state/move_fail" && "$*" == *data.restoring-* ]]; then exit 1; fi
exec /bin/mv "$@"
EOS
cat >"$sbx/bin/curl" <<'EOS'
#!/usr/bin/env bash
echo probe >>"$SBX/state/probes"
[[ "$(cat "$SBX/state/running")" == true && "$(cat "$SBX/state/healthy")" == 1 ]] &&
	(($(date +%s) >= $(cat "$SBX/state/healthy_at")))
EOS
# 真 sudo 会重置环境变量，这里只去掉脚本认的那一个；logger 不写系统日志。
cat >"$sbx/bin/sudo" <<'EOS'
#!/usr/bin/env bash
[[ "$1" == -n ]] && shift
exec env -u MT_HEALTH_TIMEOUT "$@"
EOS
printf '#!/bin/sh\nexit 0\n' >"$sbx/bin/logger"
chmod 755 "$sbx"/bin/*
export PATH="$sbx/bin:$PATH"
# 脚本里的容器名是主实例的真名，绝不能误用真 docker。
[[ "$(command -v docker)" == "$sbx/bin/docker" ]] || exit 1

fail=0
pass=0
check() {
	local desc="$1" want="$2" got="$3"
	if [[ "$got" == "$want" ]]; then
		pass=$((pass + 1))
	else
		fail=$((fail + 1))
		printf 'FAIL: %s：期望 %s，实际 %s\n' "$desc" "$want" "$got"
		tail -n 20 "$sbx/out.log" 2>/dev/null
	fi
}

# new_case <new_mode> [旧镜像引用]：旧版本正在运行，库是版本 1。
new_case() {
	export OLD_REF="${2:-$old}"
	rm -rf "${sbx:?}/home" "${sbx:?}/state"
	install -d -m 755 "$sbx/home" "$sbx/home/deploy" "$sbx/home/data" "$sbx/state"
	cp "$here"/*.sh "$here/compose.yaml" "$sbx/home/"
	sed -i "s#/srv/mt/deploy.sh#$sbx/home/deploy.sh#" "$sbx/home/deploy-wrapper.sh"
	printf 'MT_IMAGE=%s\n' "$OLD_REF" >"$sbx/home/.env"
	printf '%s\n' "$OLD_REF" >"$sbx/home/deploy/current"
	sqlite3 "$sbx/home/data/mt.db" "CREATE TABLE meta(key TEXT PRIMARY KEY, value TEXT); INSERT INTO meta VALUES('schema_version','1');" || exit 1
	for db in market.duckdb tick.duckdb; do
		sqlite3 "$sbx/home/data/$db" 'CREATE TABLE sample(n INTEGER);' || exit 1
	done
	echo 1 >"$sbx/home/data/schema"
	echo "user data" >"$sbx/home/data/rows"
	echo "$1" >"$sbx/state/new_mode"
	echo "$OLD_REF" >"$sbx/state/image"
	echo true >"$sbx/state/running"
	echo 1 >"$sbx/state/healthy"
	echo 0 >"$sbx/state/restarts"
	echo 0 >"$sbx/state/healthy_at"
}

# deploy <ref>：和 Actions 一样经 SSH 强制命令进入。
deploy() {
	SSH_ORIGINAL_COMMAND="deploy $1" bash "$sbx/home/deploy-wrapper.sh" >"$sbx/out.log" 2>&1
	echo $?
}

# expect <场景> <运行的镜像> <库版本>：服务健康、current 与运行的镜像一致、用户数据还在。
expect() {
	check "$1：运行的镜像" "$2" "$(cat "$sbx/state/image")"
	check "$1：current" "$2" "$(cat "$sbx/home/deploy/current")"
	check "$1：容器在运行" true "$(cat "$sbx/state/running")"
	check "$1：服务健康" 1 "$(cat "$sbx/state/healthy")"
	check "$1：库版本" "$3" "$(cat "$sbx/home/data/schema")"
	check "$1：用户数据" "user data" "$(cat "$sbx/home/data/rows")"
}
replaced() { find "$sbx/home" -maxdepth 1 -name 'data.replaced-*' | wc -l; }

# 1. 新版本升级了库以后启动失败：旧版本拒绝打开 → 自动恢复部署前快照 → 旧版本恢复服务。
# 旧仓库的引用只来自已安装的版本。SSH 请求部署新仓库的镜像，自动恢复走本机记录。
legacy="ghcr.io/mistquay/market-thermometer@sha256:$(printf 'a%.0s' {1..64})"
new_case fail-after "$legacy"
check "升级后失败：退出码" 2 "$(deploy "$new")"
expect "升级后失败" "$legacy" 1
check "升级后失败：日志经 wrapper 传回" 1 "$(grep -c '部署失败，已恢复部署前快照并回滚' "$sbx/out.log")"
check "升级后失败：失败现场保留一份" 1 "$(replaced)"
check "升级后失败：有记录" 1 "$(grep -c 'after restoring' "$sbx/home/deploy/history.log")"

# 2. 新版本没动库就失败：直接换回旧版本，不恢复快照。
new_case fail-before
check "升级前失败：退出码" 1 "$(deploy "$new")"
expect "升级前失败" "$old" 1
check "升级前失败：不恢复快照" 0 "$(replaced)"

# 3. 升级成功后误部署旧版本：旧版本拒绝，自动换回新版本，数据不动。
new_case ok
check "升级成功：退出码" 0 "$(deploy "$new")"
expect "升级成功" "$new" 2
check "误部署旧版本：退出码" 1 "$(deploy "$old")"
expect "误部署旧版本" "$new" 2
check "误部署旧版本：不恢复快照" 0 "$(replaced)"

# 4. 按文档主动降级：先恢复升级前快照（--no-start），再部署旧版本。
new_case ok
check "主动降级：先升级" 0 "$(deploy "$new")"
snap="$(find "$sbx/home/backup" -name 'predeploy-*.tar.zst')"
bash "$sbx/home/restore.sh" "$snap" --no-start >"$sbx/out.log" 2>&1
check "主动降级：恢复快照" 0 "$?"
check "主动降级：恢复后不启动" false "$(cat "$sbx/state/running")"
check "主动降级：部署旧版本" 0 "$(deploy "$old")"
expect "主动降级" "$old" 1

# 5. SSH 在刚开始恢复快照时断开：输出没人读了、前台进程也被杀，仍要恢复完并启动旧版本（否则停在恢复到一半，服务不可用）。
new_case fail-after
touch "$sbx/state/slow_stop"
SSH_ORIGINAL_COMMAND="deploy $new" bash "$sbx/home/deploy-wrapper.sh" > >(sed '/恢复部署前快照/q' >/dev/null; touch "$sbx/state/cut") 2>&1 &
fg=$!
for _ in {1..60}; do
	[[ -e "$sbx/state/cut" ]] && break
	sleep 0.5
done
check "断线：断开时部署还没做完" no "$([[ -e "$sbx/home/deploy/history.log" ]] && echo yes || echo no)"
kill -HUP "$fg"
wait "$fg" 2>/dev/null
for _ in {1..30}; do
	[[ -e "$sbx/home/deploy/history.log" ]] && break
	sleep 1
done
flock -w 30 "$sbx/home/.lock" true
expect "断线" "$old" 1
check "断线：有记录" 1 "$(grep -c 'after restoring' "$sbx/home/deploy/history.log")"
check "断线：过程日志完整" 1 "$(cat "$sbx"/home/deploy/logs/run-*.log | grep -c '已恢复部署前快照并回滚')"

# 6. 健康等待上限：.env 里的 MT_HEALTH_TIMEOUT 生效；写错时什么都不动。
new_case slow-boot
echo 'MT_HEALTH_TIMEOUT=2' >>"$sbx/home/.env"
check "上限太短：判失败并恢复" 2 "$(deploy "$new")"
expect "上限太短" "$old" 1
new_case slow-boot
echo 'MT_HEALTH_TIMEOUT=30' >>"$sbx/home/.env"
check "上限够长：部署成功" 0 "$(deploy "$new")"
expect "上限够长" "$new" 2
new_case ok
echo 'MT_HEALTH_TIMEOUT=30m' >>"$sbx/home/.env"
check "上限写错：退出码" 64 "$(deploy "$new")"
expect "上限写错" "$old" 1

# 7. 拉镜像卡住：到时限就停，重试一次；仍不行时什么都不动，当前版本继续运行。
for mode in hang fail; do
	new_case ok
	echo "$mode" >"$sbx/state/pull_mode"
	check "拉取 $mode：退出码" 1 "$(MT_PULL_TIMEOUT=1 deploy "$new")"
	expect "拉取 $mode" "$old" 1
	check "拉取 $mode：试了两次" 2 "$(wc -l <"$sbx/state/pulls")"
	check "拉取 $mode：提示不变" 1 "$(grep -c '拉取 .* 失败，未做任何改动' "$sbx/out.log")"
	check "拉取 $mode：没有停服务做快照" 0 "$(find "$sbx/home" -name 'predeploy-*' | wc -l)"
done
new_case ok
echo hang-once >"$sbx/state/pull_mode"
check "第二次拉取成功：退出码" 0 "$(MT_PULL_TIMEOUT=1 deploy "$new")"
expect "第二次拉取成功" "$new" 2

# 8. 备份到升级到一半的库时告警，正常的库不告警。
new_case ok
bash "$sbx/home/backup.sh" daily >"$sbx/out.log" 2>&1
check "正常的库备份" 0 "$?"
check "正常的库不告警" 0 "$(grep -c 'WARN' "$sbx/out.log")"
sqlite3 "$sbx/home/data/mt.db" "INSERT INTO meta VALUES('schema_upgrading_to','2');"
bash "$sbx/home/backup.sh" daily >"$sbx/out.log" 2>&1
check "升级到一半的库照常备份" 0 "$?"
check "升级到一半的库告警一行" 1 "$(grep -c 'WARN: .*结构版本 2' "$sbx/out.log")"

# 9. 旧备份按份数清理：每日留 3 份、部署前快照留 1 份，留最新的，两类互不影响；备份失败时一份都不删。
# 修改时间故意和文件名相反（越旧的名字越新），并且都在一个月以前：只看文件名，不看修改时间。
new_case ok
bk="$sbx/home/backup"
install -d -m 700 "$bk"
for d in 1 2 3 4 5; do
	touch -d "$((40 - d)) days ago" "$bk/daily-2026010$((6 - d))-053000.tar.zst"
done
for d in 1 2 3 4; do
	touch -d "$((40 - d)) days ago" "$bk/predeploy-2026010$((5 - d))-120000.tar.zst"
done
# backups <类型>：现有备份的文件名，从新到旧，空格分隔。
backups() { find "$bk" -maxdepth 1 -name "$1-*" -printf '%f\n' | sort -r | paste -sd' '; }
all_daily="$(backups daily)"
all_predeploy="$(backups predeploy)"

cp "$sbx/home/data/mt.db" "$sbx/valid.db"
echo "这不是数据库" >"$sbx/home/data/mt.db"
bash "$sbx/home/backup.sh" daily >"$sbx/out.log" 2>&1
check "备份失败：退出码" 1 "$?"
check "备份失败：是完整性检查没通过" 1 "$(grep -c 'mt.db 完整性检查失败' "$sbx/out.log")"
check "备份失败：不删每日备份" "$all_daily" "$(backups daily)"
check "备份失败：不删部署前快照" "$all_predeploy" "$(backups predeploy)"
cp "$sbx/valid.db" "$sbx/home/data/mt.db"

for file in mt.db market.duckdb tick.duckdb; do
	mv "$sbx/home/data/$file" "$sbx/held"
	for kind in daily predeploy; do
		bash "$sbx/home/backup.sh" "$kind" >"$sbx/out.log" 2>&1
		check "$kind 缺 $file 失败" 1 "$?"
		check "缺库不轮换每日备份" "$all_daily" "$(backups daily)"
		check "缺库不轮换部署前快照" "$all_predeploy" "$(backups predeploy)"
	done
	tar -C "$sbx/home/data" -cf - . | zstd -q -f -o "$sbx/bad.tar.zst"
	mv "$sbx/held" "$sbx/home/data/$file"
	MT_DETACHED=1 bash "$sbx/home/restore.sh" "$sbx/bad.tar.zst" >"$sbx/out.log" 2>&1
	check "拒绝恢复缺 $file 的归档" 1 "$?"
	check "未替换原目录" 0 "$(replaced)"
	check "原库还在" yes "$([[ -s "$sbx/home/data/$file" ]] && echo yes)"
done

made="$(bash "$sbx/home/backup.sh" daily 2>"$sbx/out.log")"
check "每日备份：留下新的和最近两份旧的" "${made##*/} daily-20260105-053000.tar.zst daily-20260104-053000.tar.zst" "$(backups daily)"
check "每日备份：不动部署前快照" "$all_predeploy" "$(backups predeploy)"
kept_daily="$(backups daily)"
made="$(bash "$sbx/home/backup.sh" predeploy 2>"$sbx/out.log")"
check "部署前快照：只留下新的一份" "${made##*/}" "$(backups predeploy)"
check "部署前快照：不动每日备份" "$kept_daily" "$(backups daily)"

# 10. 冷备重启失败要报错，但完整的归档仍然可用。
new_case ok
touch "$sbx/state/start_fail"
bash "$sbx/home/backup.sh" daily >"$sbx/out.log" 2>&1
check "重启失败返回非零" 1 "$?"
snap="$(find "$sbx/home/backup" -name 'daily-*.tar.zst')"
zstd -q -t "$snap"
check "可用归档保留" 0 "$?"

# 11. 解包失败、第二次改名失败都保留原目录和运行状态。
new_case ok
printf 'invalid tar' | zstd -q -o "$sbx/not-tar.zst"
MT_DETACHED=1 bash "$sbx/home/restore.sh" "$sbx/not-tar.zst" >"$sbx/out.log" 2>&1
rc=$?
check "解包失败" failed "$([[ $rc -ne 0 ]] && echo failed)"
expect "解包失败" "$old" 1
new_case ok
snap="$(bash "$sbx/home/backup.sh" daily 2>"$sbx/out.log")"
echo 'original' >"$sbx/home/data/marker"
touch "$sbx/state/move_fail"
MT_DETACHED=1 bash "$sbx/home/restore.sh" "$snap" >"$sbx/out.log" 2>&1
check "切换失败" 1 "$?"
check "旧目录复位" original "$(cat "$sbx/home/data/marker")"
expect "切换失败" "$old" 1

# 12. 状态不明时不能复制、停机或替换，部署也不能切换镜像。
new_case ok
tar -C "$sbx/home/data" -cf - . | zstd -q -o "$sbx/good.tar.zst"
touch "$sbx/state/inspect_fail"
bash "$sbx/home/backup.sh" daily >"$sbx/out.log" 2>&1
check "inspect 失败拒绝备份" 1 "$?"
MT_DETACHED=1 bash "$sbx/home/restore.sh" "$sbx/good.tar.zst" >"$sbx/out.log" 2>&1
check "inspect 失败拒绝恢复" 1 "$?"
check "inspect 失败未替换" 0 "$(replaced)"
check "inspect 失败拒绝部署" 1 "$(MT_HEALTH_TIMEOUT=1 deploy "$new")"
check "inspect 失败未停机" no "$([[ -f "$sbx/state/stops" ]] && echo yes || echo no)"
check "inspect 失败未归档" 0 "$(find "$sbx/home/backup" -name '*.tar.zst' | wc -l)"

# 13. 两字节假库、长度足够但文件头错误、截断的 DuckDB 都不能参与轮换和恢复。
for mode in tiny unknown truncated; do
	new_case ok
	file="$sbx/home/data/tick.duckdb"
	case "$mode" in
	tiny) printf 'xx' >"$file" ;;
	unknown) truncate -s 0 "$file"; truncate -s 16384 "$file" ;;
	truncated) printf '12345678DUCK' >"$file" ;;
	esac
	tar -C "$sbx/home/data" -cf - . | zstd -q -f -o "$sbx/invalid.tar.zst"
	bash "$sbx/home/backup.sh" daily >"$sbx/out.log" 2>&1
	check "$mode 假库拒绝备份" 1 "$?"
	cp "$sbx/home/data/market.duckdb" "$file"
	MT_DETACHED=1 bash "$sbx/home/restore.sh" "$sbx/invalid.tar.zst" >"$sbx/out.log" 2>&1
	check "$mode 假库拒绝恢复" 1 "$?"
	check "$mode 原目录未替换" 0 "$(replaced)"
done

# 14. 部署前快照失败必须恢复旧服务，并确认健康。
for mode in start_fail start_unhealthy ok; do
	new_case ok
	rm "$sbx/home/data/tick.duckdb"
	touch "$sbx/state/$mode"
	if [[ $mode == ok ]]; then
		check "备份失败旧服务已恢复" 1 "$(deploy "$new")"
		expect "备份失败" "$old" 1
		check "恢复后做了健康检查" yes "$([[ -s "$sbx/state/probes" ]] && echo yes || echo no)"
	else
		check "$mode 旧服务未恢复" 2 "$(deploy "$new")"
		check "$mode 记录恢复失败" 1 "$(grep -c 'service recovery failed' "$sbx/home/deploy/history.log")"
	fi
done
new_case ok
touch "$sbx/state/stop_fail"
check "停止命令报错" 1 "$(deploy "$new")"
expect "停止后报错仍恢复服务" "$old" 1

# 15. 恢复副本启动不健康时，停止副本，复位原目录并验证原服务。
new_case ok
touch "$sbx/home/data/broken"
tar -C "$sbx/home/data" -cf - . | zstd -q -o "$sbx/unhealthy.tar.zst"
rm "$sbx/home/data/broken"
echo original >"$sbx/home/data/marker"
MT_DETACHED=1 bash "$sbx/home/restore.sh" "$sbx/unhealthy.tar.zst" >"$sbx/out.log" 2>&1
check "副本不健康返回失败" 1 "$?"
check "副本不健康恢复原件" original "$(cat "$sbx/home/data/marker")"
expect "原服务健康" "$old" 1
new_case ok
touch "$sbx/state/start_unhealthy"
bash "$sbx/home/backup.sh" daily >"$sbx/out.log" 2>&1
check "每日备份重启不健康" 1 "$?"

# 16. 两次部署前备份固定在同一秒。只有持锁等待一秒，假时钟才会走到下一秒。
new_case ok
echo 20261225-120000 >"$sbx/state/clock"
cat >"$sbx/bin/date" <<'EOS'
#!/usr/bin/env bash
if [[ "$1" == +%Y%m%d-%H%M%S ]]; then
	cat "$SBX/state/clock"
else
	exec /bin/date "$@"
fi
EOS
cat >"$sbx/bin/sleep" <<'EOS'
#!/usr/bin/env bash
[[ "$1" == 1 && "$(cat "$SBX/state/clock")" == 20261225-120000 ]] || exit 1
if flock -n "$SBX/home/.lock" true; then exit 1; fi
echo 20261225-120001 >"$SBX/state/clock"
EOS
chmod 755 "$sbx/bin/date" "$sbx/bin/sleep"
for second in 0 1; do
	echo "$second" >"$sbx/home/data/marker"
	made="$(bash "$sbx/home/backup.sh" predeploy 2>"$sbx/out.log")"
	check "同秒备份 $second：退出码" 0 "$?"
	check "同秒备份 $second：归档路径" "$sbx/home/backup/predeploy-20261225-12000$second.tar.zst" "$made"
	check "同秒备份 $second：只留下本次快照" "${made##*/}" "$(backups predeploy)"
	check "同秒备份 $second：归档内容" "$second" "$(tar --zstd -xOf "$made" ./marker)"
done

printf 'rollback_test: %d passed, %d failed\n' "$pass" "$fail"
[[ $fail -eq 0 ]]
