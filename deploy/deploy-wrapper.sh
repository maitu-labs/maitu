#!/usr/bin/env bash
# 角色只能来自 authorized_keys 的强制命令，不能从 SSH_ORIGINAL_COMMAND 指定。
set -euo pipefail
export LC_ALL=C

readonly DEPLOY_SCRIPT="/srv/mt/deploy.sh"
readonly REF='ghcr\.io/maitu-labs/maitu@sha256:[0-9a-f]{64}'
readonly PR='[1-9][0-9]{0,5}'
role="${1-}"
req="${SSH_ORIGINAL_COMMAND-}"
if [[ "$role" == main && "$req" =~ ^(deploy\ )?($REF)$ ]]; then
	args=("${BASH_REMATCH[2]}")
	cosign verify --certificate-oidc-issuer https://token.actions.githubusercontent.com \
		--certificate-identity https://github.com/maitu-labs/maitu/.github/workflows/image.yml@refs/heads/main \
		"${args[0]}" >/dev/null
elif [[ "$role" == preview && "$req" =~ ^preview-up\ ($PR)\ ($REF)$ ]]; then
	args=(preview-up "${BASH_REMATCH[1]}" "${BASH_REMATCH[2]}")
elif [[ "$role" == preview && "$req" =~ ^preview-down\ ($PR)$ ]]; then
	args=(preview-down "${BASH_REMATCH[1]}")
else
	logger -t mt-deploy "rejected deploy request" 2>/dev/null || true
	echo "deploy-wrapper: 命令格式错误或密钥角色不匹配" >&2
	exit 64
fi

logger -t mt-deploy "request: ${args[*]}" 2>/dev/null || true
exec sudo -n "$DEPLOY_SCRIPT" "${args[@]}"
