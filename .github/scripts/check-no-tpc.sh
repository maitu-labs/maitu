#!/usr/bin/env bash
# 检查 DuckDB 版的成品程序里没有 TPC-H、TPC-DS 扩展。
# 它们适用 TPC 自己的协议，和 AGPL-3.0 不兼容。上游的静态库文件里有（libtpch_extension.a、libtpcds_extension.a），
# 只是没有代码引用，所以没链接进来；升级 duckdb-go 后可能变，每次构建都查。
# 查的是 C++ 类型名，去掉符号表（-s -w）后仍在。用 IcuExtension 作对照：它一定在，查不到说明这个办法失效了。
# 不查 dsdgen、tpch_queries 这些字样，DuckDB 核心的扩展名对照表里本来就有。
# 用法：check-no-tpc.sh <mt 程序>
set -euo pipefail

bin="${1:?用法：$0 <mt 程序>}"
[[ -s "$bin" ]] || {
	echo "::error::找不到程序 $bin"
	exit 1
}
count() { { grep -a -o "$1" "$bin" || true; } | wc -l | tr -d ' '; }

icu="$(count IcuExtension)"
if [[ "$icu" == 0 ]]; then
	echo "::error::程序里连 IcuExtension 都找不到：不是 DuckDB 版，或者类型名的写法变了，这个检查要跟着改"
	exit 1
fi
for name in TpchExtension TpcdsExtension; do
	n="$(count "$name")"
	if [[ "$n" != 0 ]]; then
		echo "::error::程序里有 $n 处 $name：TPC 组件被链接进来了，它的许可证和 AGPL-3.0 不兼容，不能发布"
		exit 1
	fi
done
echo "没有 TPC 组件（对照 IcuExtension $icu 处）✓"
