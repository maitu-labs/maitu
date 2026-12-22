#!/usr/bin/env bash
# SSH 强制命令：部署密钥在 authorized_keys 里被限定为只能执行本脚本，例如
#   command="/srv/mt/deploy-wrapper.sh",restrict,no-pty,no-port-forwarding,no-agent-forwarding,no-X11-forwarding ssh-ed25519 AAAA… mt-deploy
# 客户端传来的命令行（SSH_ORIGINAL_COMMAND）只接受下面几种严格格式（单个空格分隔，无多余字符），其余一律拒绝：
#   deploy <ref>                 部署主实例（等价的旧写法：只传 <ref>，保留给旧版 deploy.yml 与手动执行）
#   preview-up <PR 编号> <ref>    创建或更新 PR 预览实例 mt-pr-<编号>
#   preview-down <PR 编号>        销毁 PR 预览实例
# 其中 <ref> 必须是本项目镜像的 digest 引用 <镜像地址>@sha256:<64 位十六进制>，镜像地址只认下面两个（写死，不接受任何其他仓库）：
#   ghcr.io/maitu-labs/maitu                迁移后的地址
#   ghcr.io/mistquay/market-thermometer     迁移前的旧地址，过渡期保留（回滚到迁移前的版本要用），稳定后删掉
# PR 编号为不以 0 开头的 1–6 位数字。通过校验后把各字段作为独立参数，以 sudo 调用 root 所有、部署用户不可写的
# /srv/mt/deploy.sh（sudoers 只放行这一个脚本，预览由 deploy.sh 转交 preview.sh）。
set -euo pipefail
export LC_ALL=C

readonly DEPLOY_SCRIPT="/srv/mt/deploy.sh"
readonly REF='ghcr\.io/(maitu-labs/maitu|mistquay/market-thermometer)@sha256:[0-9a-f]{64}'
readonly PR='[1-9][0-9]{0,5}'

# REF 自带一个分组，排在外层 ($REF) 之后，所以下面取的 BASH_REMATCH 序号不受影响。
req="${SSH_ORIGINAL_COMMAND-}"
args=()
if [[ "$req" =~ ^($REF)$ ]]; then
	args=("${BASH_REMATCH[1]}")
elif [[ "$req" =~ ^deploy\ ($REF)$ ]]; then
	args=("${BASH_REMATCH[1]}")
elif [[ "$req" =~ ^preview-up\ ($PR)\ ($REF)$ ]]; then
	args=(preview-up "${BASH_REMATCH[1]}" "${BASH_REMATCH[2]}")
elif [[ "$req" =~ ^preview-down\ ($PR)$ ]]; then
	args=(preview-down "${BASH_REMATCH[1]}")
else
	logger -t mt-deploy "rejected deploy request" 2>/dev/null || true
	echo "deploy-wrapper: 只接受 deploy <ref> | preview-up <PR 编号> <ref> | preview-down <PR 编号>，<ref> 为 ghcr.io/maitu-labs/maitu@sha256:<64 位十六进制>（或迁移前的 ghcr.io/mistquay/market-thermometer@sha256:…）" >&2
	exit 64
fi

logger -t mt-deploy "request: ${args[*]}" 2>/dev/null || true
exec sudo -n "$DEPLOY_SCRIPT" "${args[@]}"
