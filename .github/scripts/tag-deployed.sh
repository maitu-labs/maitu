#!/usr/bin/env bash
# 部署成功后，在镜像包里记下测试机当前和上一个版本（与服务器上 deploy/current、previous 的更新规则一致）：
#   :test-server           现在跑的
#   :test-server-previous  上一个，回滚用
# image_cleanup.py 靠这两个标签知道哪些不能删。
# 用法：tag-deployed.sh <镜像地址，不带标签> <部署的引用 <镜像地址>@sha256:…>
set -euo pipefail

image="${1:?用法：$0 <image> <ref>}"
ref="${2:?用法：$0 <image> <ref>}"
err="$(mktemp)"
trap 'rm -f "$err"' EXIT

digest_of() {
	docker buildx imagetools inspect "$1" --format '{{json .Manifest}}' | jq -r .digest
}

if [[ "$ref" != "$image@sha256:"* ]]; then
	echo "::error::部署引用与本仓库的镜像地址不匹配" >&2
	exit 1
fi

current="$(digest_of "$image:test-server" 2>"$err")" || {
	# 第一次部署时还没有这个标签；其他错误不能当成“没有”，否则会丢掉上一个版本的记录。
	grep -qiE 'not found|manifest unknown' "$err" || {
		cat "$err"
		echo "::error::读不到 $image:test-server"
		exit 1
	}
	current=""
}
if [[ "$image@$current" == "$ref" ]]; then
	echo "重新部署同一个版本，标签不变"
	exit 0
fi
if [[ -n "$current" ]]; then
	docker buildx imagetools create -t "$image:test-server-previous" "$image@$current"
fi
docker buildx imagetools create -t "$image:test-server" "$ref"

# imagetools 要是重新生成了清单，digest 会变，标签就保护不到真正部署的版本，所以核对一遍。
got="$(digest_of "$image:test-server")"
[[ "$image@$got" == "$ref" ]] || {
	echo "::error::test-server 指向 $got，不是部署的 $ref"
	exit 1
}
echo "test-server → ${ref#*@}，test-server-previous → ${current:-（没有）}"
