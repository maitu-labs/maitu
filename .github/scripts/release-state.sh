#!/usr/bin/env bash
# 发正式版时看远端状态、决定能不能继续，让失败后的重跑是安全的。build-release.yml 和 duckdb-image.yml 用。
#   release-state.sh check <tag> <提交> <镜像地址>
#       推送之前查：这个版本没发布过；同名 git tag、:<tag> 和 :<tag>-duckdb 要么不存在，要么就是这个提交留下的
#       （上次没发完，接着来）。属于别的提交时停下，不覆盖。
#   release-state.sh push-tag <tag> <提交>
#       打 git tag 并推送；远端已有且指向这个提交就跳过，指向别的提交则报错。
#   release-state.sh move-latest <tag> <镜像地址> <普通版 digest> <DuckDB 版 digest>
#       最后一步：把 :X.Y、:latest 和 :latest-duckdb 移到这个版本。已经有更高的正式版时不往回移。
#   release-state.sh is-latest <tag>
#       输出 true 或 false：这个版本是不是最高的正式版。建 Release 时用它决定要不要标成 Latest，与 move-latest 同一个比较。
# check 要设 GH_TOKEN（只读即可）。读远端失败一律当错误处理，不当成“不存在”。
set -euo pipefail

die() {
	echo "::error::$*" >&2
	exit 1
}

# tag_commit <tag>：远端同名 tag 指向的提交，没有则输出空。带注释的 tag 取 ^{} 那一行，它才是提交。
tag_commit() {
	local out
	out="$(git ls-remote origin "refs/tags/$1" "refs/tags/$1^{}")" || die "读不到远端的 git tag"
	awk '{ if ($2 ~ /\^\{\}$/) peeled = $1; else direct = $1 } END { print (peeled != "" ? peeled : direct) }' <<<"$out"
}

# image_commit <镜像:标签>：镜像标注的构建提交；标签不存在则输出空，没有标注则输出“未知”。
image_commit() {
	local err out
	err="$(mktemp)"
	if ! out="$(docker buildx imagetools inspect "$1" --format '{{json .Image}}' 2>"$err")"; then
		if grep -qiE 'not found|manifest unknown' "$err"; then
			rm -f "$err"
			return 0
		fi
		cat "$err" >&2
		rm -f "$err"
		die "读不到 $1，不能当成不存在"
	fi
	rm -f "$err"
	jq -r '[.. | objects | .Labels? // empty | .["org.opencontainers.image.revision"] // empty] | unique | if length == 1 then .[0] else "未知" end' <<<"$out"
}

check() {
	local tag="$1" sha="$2" image="$3" published got ref
	published="$(gh api --paginate "repos/$GITHUB_REPOSITORY/releases?per_page=100" --jq ".[] | select(.draft | not) | .tag_name")" || die "读不到 Release 列表"
	if grep -qxF "$tag" <<<"$published"; then
		die "$tag 已经发布过，要改动请发新版本号。如果只是最后移动 :latest 失败，到那次运行里点 Re-run failed jobs"
	fi

	got="$(tag_commit "$tag")"
	if [[ -n "$got" && "$got" != "$sha" ]]; then
		die "git tag $tag 已存在，指向 ${got:0:7}，不是这次的 ${sha:0:7}。请换新版本号"
	fi
	[[ -z "$got" ]] || echo "git tag $tag 已存在，就是这个提交，接着上次没发完的继续"

	for ref in "$image:$tag" "$image:$tag-duckdb"; do
		got="$(image_commit "$ref")"
		if [[ -z "$got" ]]; then
			echo "$ref 还不存在"
		elif [[ "$got" == "$sha" ]]; then
			echo "$ref 已存在，就是这个提交构建的，接着上次没发完的继续"
		else
			die "$ref 已存在，由提交 ${got:0:7} 构建，不是这次的 ${sha:0:7}，不能覆盖。请换新版本号；要接着发那个提交，就到上次的运行里点重跑"
		fi
	done
}

push_tag() {
	local tag="$1" sha="$2" got
	got="$(tag_commit "$tag")"
	if [[ "$got" == "$sha" ]]; then
		echo "git tag $tag 已经指向 ${sha:0:7}，跳过"
		return
	fi
	[[ -z "$got" ]] || die "git tag $tag 已存在，指向 ${got:0:7}，不是这次的 ${sha:0:7}。请换新版本号"
	git tag -f -a "$tag" -m "Release $tag" "$sha"
	git push origin "refs/tags/$tag"
}

# stable_tags：远端全部正式版的 tag，从低到高。候选版不算。
stable_tags() {
	local out
	out="$(git ls-remote origin 'refs/tags/v*')" || die "读不到远端的 git tag"
	sed -nE 's#^.*refs/tags/(v[0-9]+\.[0-9]+\.[0-9]+)$#\1#p' <<<"$out" | sort -V
}

is_latest() {
	local tag="$1" stable
	stable="$(stable_tags)"
	if [[ -n "$stable" && "$(tail -n 1 <<<"$stable")" == "$tag" ]]; then echo true; else echo false; fi
}

move_latest() {
	local tag="$1" image="$2" plain="$3" duckdb="$4" stable minor here d
	[[ "$tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "$tag 不是正式版，不能移动 :latest"
	for d in "$plain" "$duckdb"; do
		[[ "$d" =~ ^sha256:[0-9a-f]{64}$ ]] || die "digest 不对：$d"
	done
	here="$(dirname "$0")"
	stable="$(stable_tags)"
	minor="${tag%.*}"

	# 先确认两个版本号标签都在、还指向这次的构建，再动 latest。
	bash "$here/verify-public.sh" "$plain" "$image:$tag"
	bash "$here/verify-public.sh" "$duckdb" "$image:$tag-duckdb"

	if [[ "$(awk -v p="$minor." 'index($0, p) == 1' <<<"$stable" | tail -n 1)" == "$tag" ]]; then
		docker buildx imagetools create -t "$image:${minor#v}" "$image@$plain"
		bash "$here/verify-public.sh" "$plain" "$image:${minor#v}"
	else
		echo "::warning::已经有更高的 $minor.x，:${minor#v} 不动"
	fi
	if [[ "$(tail -n 1 <<<"$stable")" == "$tag" ]]; then
		docker buildx imagetools create -t "$image:latest" "$image@$plain"
		docker buildx imagetools create -t "$image:latest-duckdb" "$image@$duckdb"
		bash "$here/verify-public.sh" "$plain" "$image:latest"
		bash "$here/verify-public.sh" "$duckdb" "$image:latest-duckdb"
	else
		echo "::warning::已经有更高的正式版 $(tail -n 1 <<<"$stable")，:latest 和 :latest-duckdb 不动"
	fi
}

cmd="${1:-}"
shift || true
case "$cmd/$#" in
check/3) check "$@" ;;
push-tag/2) push_tag "$@" ;;
move-latest/4) move_latest "$@" ;;
is-latest/1) is_latest "$@" ;;
*)
	echo "用法见脚本开头" >&2
	exit 64
	;;
esac
