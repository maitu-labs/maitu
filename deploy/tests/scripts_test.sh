#!/usr/bin/env bash
# deploy/ 脚本的离线测试（CI 的 deploy-scripts job 执行，不需要 docker；有 root 或免密 sudo 时顺带跑 sync_test.sh 与 rollback_test.sh）：
#   - deploy-wrapper.sh 只放行 <ref> / deploy <ref> / preview-up <PR> <ref> / preview-down <PR>（按密钥角色区分，主实例要验签），
#     其余（空、tag、别的仓库、拼接命令、换行、多余空格、大写、前导 0 的编号）一律拒绝；
#   - 放行时把各字段作为独立参数交给 sudo -n /srv/mt/deploy.sh（用 PATH 里的假 sudo 捕获）；
#   - deploy.sh / preview.sh / backup.sh / restore.sh 在参数错误时以 64 退出，且不需要 root 就能判定。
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
cat >"$tmp/bin/cosign" <<'EOF'
#!/usr/bin/env bash
[[ "$1" == verify && "$*" == *image.yml@refs/heads/main* && "${!#}" == "$SIGNED_REF" ]]
EOF
chmod +x "$tmp/bin/cosign" "$tmp/bin/sudo" "$tmp/bin/logger"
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
	SIGNED_REF="$good" SSH_ORIGINAL_COMMAND="$1" PATH="$tmp/bin:$PATH" bash "$here/deploy-wrapper.sh" "${2-main}" >/dev/null 2>&1
	echo $?
}

for cmd in "$good" "deploy $good"; do
	check "签名通过 [$cmd]" 0 "$(run_wrapper "$cmd")"
	check "只传 ref" "$(printf '%s\n' -n /srv/mt/deploy.sh "$good")" "$(cat "$FAKE_SUDO_LOG" 2>/dev/null)"
	check "预览密钥不能部署主实例" 64 "$(run_wrapper "$cmd" preview)"
done
check "无签名" 1 "$(run_wrapper "deploy ${good%?}b")"
check "无签名未调用 sudo" no "$([[ -e "$FAKE_SUDO_LOG" ]] && echo yes || echo no)"
check "不接受旧地址" 64 "$(run_wrapper "$old")"
check "未指定角色" 64 "$(run_wrapper "$good" '')"
check "主密钥不能开预览" 64 "$(run_wrapper "preview-up 17 $good")"
check "主密钥不能关预览" 64 "$(run_wrapper "preview-down 17")"
check "preview-up" 0 "$(run_wrapper "preview-up 999999 $good" preview)"
check "preview-up 参数" "$(printf '%s\n' -n /srv/mt/deploy.sh preview-up 999999 "$good")" "$(cat "$FAKE_SUDO_LOG" 2>/dev/null)"
check "preview-down" 0 "$(run_wrapper "preview-down 17" preview)"
check "preview-down 参数" "$(printf '%s\n' -n /srv/mt/deploy.sh preview-down 17)" "$(cat "$FAKE_SUDO_LOG" 2>/dev/null)"

# 拒绝
rejects=(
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
	"preview-up 17 ghcr.io/maitu/maitu@$digest"
	"preview-up 17 ghcr.io/maitu-labs/market-thermometer@$digest"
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
	"deploy $good"$'\n'"preview-down 1"
	"preview-up"
	"preview-up 17"
	"preview-up $good"
	"preview-up 0 $good"
	"preview-up 017 $good"
	"preview-up -1 $good"
	"preview-up 1234567 $good"
	"preview-up 17  $good"
	"preview-up 17 $good extra"
	"preview-up 17 ghcr.io/someone/market-thermometer@$digest"
	"preview-up 17;id $good"
	"preview-up \$(id) $good"
	"preview-down"
	"preview-down 0"
	"preview-down 07"
	"preview-down abc"
	"preview-down 17 $good"
	"preview-down 17; id"
	"preview-down 17 "
	"preview-down 17"$'\n'
	"preview-down ../17"
	"preview-down 1e3"
	"PREVIEW-DOWN 17"
	"preview-list"
	"preview 17"
)
# 两个放行地址各自的畸形写法：标签、短 digest、大写、首尾空格、拼接命令、换行、相近的仓库名和域名
for repo in maitu-labs/maitu mistquay/market-thermometer; do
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
		"preview-up 17 ghcr.io/$repo:pr-17"
	)
done
for r in "${rejects[@]}"; do
	check "预览拒绝 [$r]" 64 "$(run_wrapper "$r" preview)"
	check "拒绝 [${r//$'\n'/\\n}]" 64 "$(run_wrapper "$r")"
	check "拒绝 [${r//$'\n'/\\n}] 未调用 sudo" "no" "$([[ -e "$FAKE_SUDO_LOG" ]] && echo yes || echo no)"
done

# 未设置 SSH_ORIGINAL_COMMAND（交互登录）也拒绝
rm -f "$FAKE_SUDO_LOG"
(unset SSH_ORIGINAL_COMMAND; PATH="$tmp/bin:$PATH" bash "$here/deploy-wrapper.sh" >/dev/null 2>&1)
check "无 SSH_ORIGINAL_COMMAND" 64 "$?"

# 各脚本参数校验
for args in "" "ghcr.io/mistquay/market-thermometer:main" "ghcr.io/mistquay/market-thermometer@sha256:abc" "$good extra"; do
	# shellcheck disable=SC2086  # 故意按空格拆分成多个参数
	bash "$here/deploy.sh" $args >/dev/null 2>&1
	check "deploy.sh 拒绝 [$args]" 64 "$?"
done
for args in "preview-up" "preview-up 17" "preview-up 0 $good" "preview-up 17 ghcr.io/mistquay/market-thermometer:main" \
	"preview-up 17 $good extra" "preview-down" "preview-down 0" "preview-down abc" "preview-down 17 extra"; do
	# shellcheck disable=SC2086
	bash "$here/deploy.sh" $args >/dev/null 2>&1
	check "deploy.sh 拒绝 [$args]" 64 "$?"
done
for args in "" "up" "up 17" "up 0 $good" "up 17 ghcr.io/mistquay/market-thermometer:main" "up 17 $good extra" \
	"down" "down 0" "down 17 extra" "down ../x" "list extra" "destroy 17"; do
	# shellcheck disable=SC2086
	bash "$here/preview.sh" $args >/dev/null 2>&1
	check "preview.sh 拒绝 [$args]" 64 "$?"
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
