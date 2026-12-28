#!/usr/bin/env bash
# deploy/ 脚本的离线测试（CI 的 deploy-scripts job 执行，不需要 docker；有 root 或免密 sudo 时顺带跑 sync_test.sh 与 rollback_test.sh）：
#   - deploy-wrapper.sh 只放行 <ref> / deploy <ref>，
#     其余（空、tag、别的仓库、拼接命令、换行、多余空格、大写）一律拒绝；
#   - 放行时把各字段作为独立参数交给 sudo -n /srv/mt/deploy.sh（用 PATH 里的假 sudo 捕获）；
#   - deploy.sh / backup.sh / restore.sh 在参数错误时以 64 退出，且不需要 root 就能判定。
set -uo pipefail

here="$(cd "$(dirname "$0")/.." && pwd)"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

mkdir -p "$tmp/bin"
cat >"$tmp/bin/sudo" <<'EOF'
#!/usr/bin/env bash
printf '%s\n' "$@" >"$FAKE_SUDO_LOG"
EOF
cat >"$tmp/bin/logger" <<'EOF'
#!/usr/bin/env bash
exit 0
EOF
chmod +x "$tmp/bin/sudo" "$tmp/bin/logger"
export FAKE_SUDO_LOG="$tmp/sudo.log"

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

digest="sha256:$(printf 'a%.0s' {1..64})"
good="ghcr.io/maitu-labs/maitu@$digest"
old="ghcr.io/mistquay/market-thermometer@$digest"

run_wrapper() {
	rm -f "$FAKE_SUDO_LOG"
	SSH_ORIGINAL_COMMAND="$1" PATH="$tmp/bin:$PATH" bash "$here/deploy-wrapper.sh" >/dev/null 2>&1
	echo $?
}

# 两种命令写法都只放行当前仓库的 digest。
for cmd in "$good" "deploy $good"; do
	check "合法命令退出码 [$cmd]" 0 "$(run_wrapper "$cmd")"
	check "只把 ref 传给 deploy.sh [$cmd]" "$(printf '%s\n' -n /srv/mt/deploy.sh "$good")" "$(cat "$FAKE_SUDO_LOG" 2>/dev/null)"
done

# 拒绝
rejects=(
	"$old"
	"deploy $old"
	""
	"ghcr.io/someone/market-thermometer@$digest"
	"ghcr.io/maitu-labs/market-thermometer@$digest"
	"ghcr.io/mistquay/maitu@$digest"
	"ghcr.io/maitu/maitu@$digest"
	"ghcr.io/maitu-labs/maitu-plugins@$digest"
	"ghcr.io/maitu-labs/maitu/maitu@$digest"
	"ghcr.io/maitu-labs/maitu/x@$digest"
	"ghcr.io/evil/maitu-labs/maitu@$digest"
	"ghcr.io/maitu-labsmaitu@$digest"
	"ghcr.io/Maitu-Labs/maitu@$digest"
	"ghcr.io/maitu-labs/maitu|mistquay/market-thermometer@$digest"
	"ghcr.io/@$digest"
	"ghcr.io.evil.com/maitu-labs/maitu@$digest"
	"evil.com/ghcr.io/maitu-labs/maitu@$digest"
	"$good $old"
	"deploy $good $old"
	"deploy ghcr.io/maitu/maitu@$digest"
	"\$(id)"
	"/bin/sh"
	"$good $good"
	"deploy"
	"deploy "
	"deploy  $good"
	"deploy $good extra"
	"deploy	$good"
	"DEPLOY $good"
	"deploy ghcr.io/someone/market-thermometer@$digest"
)
# 拒绝标签、短 digest、大写、首尾空格、拼接命令、换行、相近的仓库名和域名。
repo=maitu-labs/maitu
rejects+=(
	"ghcr.io/$repo:main"
	"ghcr.io/$repo:sha-1234567"
	"ghcr.io/$repo@sha256:abc"
	"ghcr.io/$repo@sha256:$(printf 'A%.0s' {1..64})"
	"ghcr.io/$repo@$digest "
	" ghcr.io/$repo@$digest"
	"ghcr.io/$repo@$digest; id"
	"ghcr.io/$repo@$digest && id"
	"ghcr.io/$repo@$digest"$'\n'"id"
	"ghcr.io/$repo@${digest}0"
	"ghcr.io/$repo-evil@$digest"
	"docker.io/$repo@$digest"
	"ghcrXio/$repo@$digest"
	"deploy ghcr.io/$repo:main"
)
for r in "${rejects[@]}"; do
	check "拒绝 [${r//$'\n'/\\n}]" 64 "$(run_wrapper "$r")"
	check "拒绝 [${r//$'\n'/\\n}] 未调用 sudo" "no" "$([[ -e "$FAKE_SUDO_LOG" ]] && echo yes || echo no)"
done

# 未设置 SSH_ORIGINAL_COMMAND（交互登录）也拒绝
rm -f "$FAKE_SUDO_LOG"
(unset SSH_ORIGINAL_COMMAND; PATH="$tmp/bin:$PATH" bash "$here/deploy-wrapper.sh" >/dev/null 2>&1)
check "无 SSH_ORIGINAL_COMMAND" 64 "$?"

# 各脚本参数校验
for args in "" "ghcr.io/maitu-labs/maitu:main" "ghcr.io/maitu-labs/maitu@sha256:abc" "$good extra"; do
	# shellcheck disable=SC2086  # 故意按空格拆分成多个参数
	bash "$here/deploy.sh" $args >/dev/null 2>&1
	check "deploy.sh 拒绝 [$args]" 64 "$?"
done
bash "$here/backup.sh" weekly >/dev/null 2>&1
check "backup.sh 拒绝未知类型" 64 "$?"
bash "$here/restore.sh" >/dev/null 2>&1
check "restore.sh 缺少参数" 64 "$?"

printf '%d passed, %d failed\n' "$pass" "$fail"

# 脚本自同步与回滚演练需要 root（install -o root、chown、属主检查），CI runner 有免密 sudo。
sync_rc=0
for t in sync_test.sh rollback_test.sh; do
	if [[ ${EUID:-$(id -u)} -eq 0 ]]; then
		bash "$here/tests/$t" || sync_rc=$?
	elif sudo -n true 2>/dev/null; then
		sudo -n bash "$here/tests/$t" || sync_rc=$?
	else
		echo "SKIP: $t 需要 root 或免密 sudo"
	fi
done

[[ $fail -eq 0 && $sync_rc -eq 0 ]]
