#!/usr/bin/env bash
# 用专用部署密钥 SSH 到测试机。服务器 authorized_keys 用强制命令把这把密钥限定为只能执行 deploy-wrapper.sh，
# 这里传的参数（按单个空格拼接）就是 wrapper 收到的 SSH_ORIGINAL_COMMAND，只接受：
#   deploy <ref> | preview-up <PR 编号> <ref> | preview-down <PR 编号>
# 用法：deploy-ssh.sh deploy ghcr.io/<owner>/<repo>@sha256:<64 位十六进制>
# 需要的环境变量（来自 Actions secrets，不要写进仓库）：
#   DEPLOY_SSH_KEY  DEPLOY_HOST  DEPLOY_PORT  DEPLOY_USER  DEPLOY_KNOWN_HOSTS
set -euo pipefail

[[ $# -ge 1 ]] || {
	echo "用法：$0 <deploy|preview-up|preview-down> …" >&2
	exit 64
}
for v in DEPLOY_SSH_KEY DEPLOY_HOST DEPLOY_PORT DEPLOY_USER DEPLOY_KNOWN_HOSTS; do
	[[ -n "${!v:-}" ]] || {
		echo "::error::缺少 secret $v"
		exit 1
	}
done

dir="$(mktemp -d "${RUNNER_TEMP:-/tmp}/ssh.XXXXXX")"
trap 'rm -rf "$dir"' EXIT
(
	umask 077
	printf '%s\n' "$DEPLOY_SSH_KEY" >"$dir/key"
	printf '%s\n' "$DEPLOY_KNOWN_HOSTS" >"$dir/known_hosts"
)

ssh -i "$dir/key" -p "$DEPLOY_PORT" \
	-o BatchMode=yes -o IdentitiesOnly=yes \
	-o StrictHostKeyChecking=yes -o UserKnownHostsFile="$dir/known_hosts" \
	-o ConnectTimeout=20 -o ServerAliveInterval=30 -o ServerAliveCountMax=10 \
	"$DEPLOY_USER@$DEPLOY_HOST" "$*"
