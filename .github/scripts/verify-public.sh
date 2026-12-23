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
