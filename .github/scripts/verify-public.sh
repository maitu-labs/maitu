#!/usr/bin/env bash
# 推送之后，用不登录的方式确认每个标签都拉得到、并且指向刚推送的 digest。用户就是不登录直接拉的。
# 用法：verify-public.sh <sha256:…> <镜像地址:标签>…
set -euo pipefail

digest="${1:?用法：$0 <digest> <image:tag>…}"
shift
[[ $# -gt 0 ]] || {
	echo "::error::没有给出要检查的标签"
	exit 1
}
DOCKER_CONFIG="$(mktemp -d)"
export DOCKER_CONFIG
trap 'rm -rf "$DOCKER_CONFIG"' EXIT

for t in "$@"; do
	got="$(docker buildx imagetools inspect "$t" --format '{{json .Manifest}}' | jq -r .digest)" || {
		echo "::error::不登录拉不到 $t，检查镜像包是不是公开的"
		exit 1
	}
	[[ "$got" == "$digest" ]] || {
		echo "::error::$t 指向 $got，不是刚推送的 $digest"
		exit 1
	}
	echo "$t → $got ✓"
done

# 首次组合时，核对索引中的平台和子摘要，并匿名拉取每个子镜像的所有层。
# 后续移动 latest 时只需确认索引摘要没有变。
if [[ -n "${EXPECTED_DIGESTS:-}" ]]; then
	ref="${1%:*}@$digest"
	manifest="$(docker buildx imagetools inspect "$ref" --raw)"
	jq -e '.manifests | length == 2' <<<"$manifest" >/dev/null
	for arch in amd64 arm64; do
		child="$(jq -er --arg arch "$arch" '.manifests[] | select(.platform.os == "linux" and .platform.architecture == $arch) | .digest' <<<"$manifest")"
		[[ "$child" == "$(cat "$EXPECTED_DIGESTS/$arch")" ]] || exit 1
		docker pull --platform "linux/$arch" "${1%:*}@$child"
	done
fi
