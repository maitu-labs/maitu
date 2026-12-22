#!/usr/bin/env bash
# lib.sh 的 sync_scripts（部署成功后从镜像同步服务器脚本）与 preview.sh down 清理残留的离线测试。需要 root（install -o root、属主检查），
# 由 scripts_test.sh 在有 root 或免密 sudo 时调用；docker 用 PATH 里的假实现：
#   docker create → 固定容器 ID；docker cp → 从 $FAKE_IMAGE_DEPLOY 复制（目录不存在时模拟“镜像里没有 /app/deploy”）；
#   docker rm / docker compose → 成功。
set -uo pipefail

[[ ${EUID:-$(id -u)} -eq 0 ]] || {
	echo "sync_test.sh 需要 root" >&2
	exit 1
}

here="$(cd "$(dirname "$0")/.." && pwd)"
sbx="$(mktemp -d)"
trap 'rm -rf "$sbx"' EXIT
chmod 755 "$sbx"

mkdir -p "$sbx/bin"
cat >"$sbx/bin/docker" <<'EOF'
#!/usr/bin/env bash
case "$1" in
create) echo fakecid ;;
cp)
	if [[ ! -d "$FAKE_IMAGE_DEPLOY" ]]; then
		echo "Error response from daemon: Could not find the file /app/deploy in container fakecid" >&2
		exit 1
	fi
	cp -a "$FAKE_IMAGE_DEPLOY/." "$3"
	;;
rm | compose) exit 0 ;;
*) exit 1 ;;
esac
EOF
chmod 755 "$sbx/bin/docker"
export PATH="$sbx/bin:$PATH"

fail=0
pass=0
check() {
	local desc="$1" want="$2" got="$3"
	if [[ "$got" == "$want" ]]; then
		pass=$((pass + 1))
	else
		fail=$((fail + 1))
		printf 'FAIL: %s：期望 %s，实际 %s\n' "$desc" "$want" "$got"
	fi
}

ref="ghcr.io/maitu-labs/maitu@sha256:$(printf 'b%.0s' {1..64})"

# new_home：模拟 /srv/mt，放一套“旧版”脚本（内容不同、权限也不对）。
new_home() {
	rm -rf "${sbx:?}/home"
	install -d -m 755 -o root -g root "$sbx/home" "$sbx/home/deploy"
	: >"$sbx/home/.env"
	local f
	for f in compose.yaml compose.preview.yaml lib.sh deploy.sh backup.sh restore.sh preview.sh deploy-wrapper.sh; do
		printf '# old %s\n' "$f" >"$sbx/home/$f"
		chmod 700 "$sbx/home/$f"
	done
}

# new_image：模拟镜像里的 /app/deploy，内容取仓库当前版本。
new_image() {
	rm -rf "${sbx:?}/image"
	mkdir -p "$sbx/image"
	local f
	for f in compose.yaml compose.preview.yaml lib.sh deploy.sh backup.sh restore.sh preview.sh deploy-wrapper.sh; do
		cp "$here/$f" "$sbx/image/$f"
	done
	export FAKE_IMAGE_DEPLOY="$sbx/image"
}

# run_sync：在子 shell 里 source lib.sh 并调用 sync_scripts，输出退出码。
run_sync() {
	(
		MT_HOME="$sbx/home"
		# shellcheck source=deploy/lib.sh
		. "$here/lib.sh"
		sync_scripts "$ref"
	) >/dev/null 2>&1
	echo $?
}

snapshot() {
	(cd "$sbx/home" && for f in compose.yaml compose.preview.yaml lib.sh deploy.sh backup.sh restore.sh preview.sh deploy-wrapper.sh; do
		printf '%s %s %s\n' "$f" "$(stat -c '%u:%g:%a' "$f")" "$(sha256sum <"$f" | cut -d' ' -f1)"
	done)
}

leftovers() {
	find "$sbx/home" -maxdepth 1 -name '.sync.*' | wc -l
}

# 1. 正常同步：全部替换为镜像内容，属主 root:root，权限按白名单。
new_home
new_image
check "正常同步退出码" 0 "$(run_sync)"
for e in compose.yaml:644 compose.preview.yaml:644 lib.sh:644 deploy.sh:755 backup.sh:755 restore.sh:755 preview.sh:755 deploy-wrapper.sh:755; do
	f="${e%%:*}"
	check "$f 内容" same "$(cmp -s "$here/$f" "$sbx/home/$f" && echo same || echo diff)"
	check "$f 属主与权限" "0:0:${e##*:}" "$(stat -c '%u:%g:%a' "$sbx/home/$f")"
done
check "同步记录写入 history.log" 1 "$(grep -c 'scripts synced:' "$sbx/home/deploy/history.log" 2>/dev/null || echo 0)"
check "正常同步不留暂存目录" 0 "$(leftovers)"

# 2. 再同步一次：无变化，不写记录。
check "重复同步退出码" 0 "$(run_sync)"
check "重复同步不追加记录" 1 "$(grep -c 'scripts synced:' "$sbx/home/deploy/history.log" 2>/dev/null || echo 0)"

# 3. 镜像里的脚本语法错误：失败，一个文件都不替换。
new_home
new_image
printf 'if then fi (\n' >"$sbx/image/backup.sh"
before="$(snapshot)"
check "语法错误时失败" 1 "$(run_sync)"
check "语法错误时不替换任何文件" "$before" "$(snapshot)"
check "失败后不留暂存目录" 0 "$(leftovers)"

# 4. 镜像里有符号链接：失败，不替换。
new_home
new_image
rm -f "$sbx/image/deploy-wrapper.sh"
ln -s /bin/sh "$sbx/image/deploy-wrapper.sh"
before="$(snapshot)"
check "符号链接时失败" 1 "$(run_sync)"
check "符号链接时不替换任何文件" "$before" "$(snapshot)"

# 5. 镜像里的文件为空：失败，不替换。
new_home
new_image
: >"$sbx/image/lib.sh"
before="$(snapshot)"
check "空文件时失败" 1 "$(run_sync)"
check "空文件时不替换任何文件" "$before" "$(snapshot)"

# 6. 旧镜像没有 /app/deploy：成功，保持现有脚本。
new_home
export FAKE_IMAGE_DEPLOY="$sbx/no-such-dir"
before="$(snapshot)"
check "没有 /app/deploy 时成功" 0 "$(run_sync)"
check "没有 /app/deploy 时保持现有脚本" "$before" "$(snapshot)"

# 7. MT_HOME 对组可写：拒绝同步。
new_home
new_image
chmod 775 "$sbx/home"
before="$(snapshot)"
check "MT_HOME 组可写时失败" 1 "$(run_sync)"
check "MT_HOME 组可写时不替换任何文件" "$before" "$(snapshot)"

# 8. 镜像里多出白名单之外的文件：忽略，不落到 MT_HOME。
new_home
new_image
printf '#!/bin/sh\necho evil\n' >"$sbx/image/evil.sh"
check "白名单外文件不影响同步" 0 "$(run_sync)"
check "白名单外文件不落地" no "$([[ -e "$sbx/home/evil.sh" ]] && echo yes || echo no)"

# 9. preview.sh down：只剩目录、没有 .env 也没有容器（创建中途失败的残留）时也要清理掉并成功。
new_home
cp "$here/preview.sh" "$here/lib.sh" "$sbx/home/"
install -d -m 755 "$sbx/home/preview/pr-5" "$sbx/home/preview/pr-6"
printf 'MT_IMAGE=%s\n' "$ref" >"$sbx/home/preview/pr-6/.env"
check "残留目录 down 退出码" 0 "$(bash "$sbx/home/preview.sh" down 5 >/dev/null 2>&1; echo $?)"
check "残留目录已删除" no "$([[ -e "$sbx/home/preview/pr-5" ]] && echo yes || echo no)"
check "其他预览不受影响" yes "$([[ -e "$sbx/home/preview/pr-6/.env" ]] && echo yes || echo no)"
check "不存在的预览 down 成功" 0 "$(bash "$sbx/home/preview.sh" down 7 >/dev/null 2>&1; echo $?)"
check "list 在有残留目录时成功" 0 "$(install -d "$sbx/home/preview/pr-8"; bash "$sbx/home/preview.sh" list >/dev/null 2>&1; echo $?)"

printf 'sync_test: %d passed, %d failed\n' "$pass" "$fail"
[[ $fail -eq 0 ]]
