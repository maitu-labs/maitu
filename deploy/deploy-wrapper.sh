#!/usr/bin/env bash
# SSH 强制命令：部署密钥在 authorized_keys 里被限定为只能执行本脚本，例如
#   command="/srv/mt/deploy-wrapper.sh",restrict,no-pty,no-port-forwarding,no-agent-forwarding,no-X11-forwarding ssh-ed25519 AAAA… mt-deploy
# 客户端传来的命令行（SSH_ORIGINAL_COMMAND）只接受以下格式（单个空格分隔，无多余字符），其余一律拒绝：
#   deploy <ref>                 部署主实例（等价的旧写法：只传 <ref>，保留给旧版 deploy.yml 与手动执行）
# <ref> 只接受 ghcr.io/maitu-labs/maitu@sha256:<64 位小写十六进制>。
# 通过校验后，以 sudo 调用 root 所有、部署用户不可写的
# /srv/mt/deploy.sh（sudoers 只放行这一个脚本）。
set -euo pipefail
export LC_ALL=C

readonly DEPLOY_SCRIPT="/srv/mt/deploy.sh"
readonly REF='ghcr\.io/maitu-labs/maitu@sha256:[0-9a-f]{64}'

req="${SSH_ORIGINAL_COMMAND-}"
args=()
if [[ "$req" =~ ^($REF)$ ]]; then
	args=("${BASH_REMATCH[1]}")
elif [[ "$req" =~ ^deploy\ ($REF)$ ]]; then
	args=("${BASH_REMATCH[1]}")
else
	logger -t mt-deploy "rejected deploy request" 2>/dev/null || true
	echo "deploy-wrapper: 只接受 deploy <ref>，<ref> 为 ghcr.io/maitu-labs/maitu@sha256:<64 位十六进制>" >&2
	exit 64
fi

logger -t mt-deploy "request: ${args[*]}" 2>/dev/null || true
exec sudo -n "$DEPLOY_SCRIPT" "${args[@]}"
