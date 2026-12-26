#!/usr/bin/env bash
# 只组合经原生 runner 冒烟通过的两份子摘要。调用方直接用 create 的摘要，避免重新解析可变标签。
set -euo pipefail
image="${1:?image}"
shift
sources=()
for arch in amd64 arm64; do
	d="$(cat "$RUNNER_TEMP/digests/$arch")"
	[[ "$d" =~ ^sha256:[a-f0-9]{64}$ ]] || exit 1
	sources+=("$image@$d")
done
args=()
for tag in "$@"; do
	args+=(-t "$tag")
done
docker buildx imagetools create --metadata-file "$RUNNER_TEMP/index.json" "${args[@]}" "${sources[@]}"
digest="$(jq -er '."containerimage.descriptor".digest' "$RUNNER_TEMP/index.json")"
[[ "$digest" =~ ^sha256:[a-f0-9]{64}$ ]] || exit 1
echo "digest=$digest" >> "$GITHUB_OUTPUT"
echo "### $image@$digest" >> "$GITHUB_STEP_SUMMARY"
printf -- '- %s\n' "$@" >> "$GITHUB_STEP_SUMMARY"
EXPECTED_DIGESTS="$RUNNER_TEMP/digests" bash "$(dirname "$0")/verify-public.sh" "$digest" "$@"
