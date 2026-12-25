#!/usr/bin/env bash
# 快速开始冒烟：在干净的 runner 上原样执行 README“快速开始”的 Docker 命令，等 /healthz 通，跑 mt healthcheck，
# 最后用真实浏览器设口令、登录（quickstart_browser.py）。
# 用法：quickstart-smoke.sh [本地镜像]
#   带参数：先把这个本地镜像打上 README 里的镜像名，docker run 直接用它（发版前、PR 上用，此时正式镜像还不存在）；
#   不带参数：docker run 自己去拉 README 里的镜像，也就是真实用户的路径（发版后用）。
# 环境变量 SKIP_BROWSER=1：跳过浏览器检查。只给没有 Chrome 的 arm64 runner 用，同一份网页在 amd64 上查过。
# 会占用 8080 端口、创建名为 maitu 的容器，只在一次性的 runner 上跑。
# 初始化令牌不打进日志：命令的标准输出只存文件，这里只报告令牌文件在不在。
set -euo pipefail

root="$(cd "$(dirname "$0")/../.." && pwd)"
readme="$root/README.md"
work="$(mktemp -d)"
name=maitu
health="http://127.0.0.1:8080/healthz"

if docker container inspect "$name" >/dev/null 2>&1; then
	echo "::error::已经有名为 $name 的容器，只能在干净的机器上跑"
	exit 1
fi
cleanup() {
	docker rm -f "$name" >/dev/null 2>&1 || true
	sudo rm -rf "$work"
}
trap cleanup EXIT

python3 "$root/.github/scripts/quickstart.py" "$readme" >"$work/quickstart.sh"
image="$(python3 "$root/.github/scripts/quickstart.py" "$readme" --print-image)"
if [[ -n "${1:-}" ]]; then
	docker tag "$1" "$image"
	echo "用本地镜像 $1 代替 $image"
fi

echo "==> 执行 README 快速开始："
cat "$work/quickstart.sh"
start=$SECONDS
rc=0
(cd "$work" && bash quickstart.sh >"$work/out.log") || rc=$?

fail() {
	echo "::error file=README.md::$1"
	docker logs "$name" 2>&1 | tail -n 100 || true
	exit 1
}
docker container inspect "$name" >/dev/null 2>&1 || fail "快速开始的命令没有建出容器 $name"

ok=0
for _ in $(seq 1 60); do
	if curl -fsS --max-time 5 "$health" >"$work/healthz.json" 2>/dev/null; then
		ok=1
		break
	fi
	sleep 2
done
[[ $ok == 1 ]] || fail "$health 两分钟内没有通"
echo "healthz 通了（从执行第一行算起 $((SECONDS - start)) 秒）：$(cat "$work/healthz.json")"

if [[ -n "${EXPECTED_ENGINE:-}" ]]; then
	docker logs "$name" >"$work/serve.log" 2>&1
	grep -Fq "分析引擎: $EXPECTED_ENGINE" "$work/serve.log" || fail "分析引擎与 $EXPECTED_ENGINE 不符"
fi

docker exec "$name" /usr/local/bin/mt healthcheck || fail "mt healthcheck 失败"
echo "mt healthcheck ✓"

# 命令最后一行是读令牌。README 写了“没有就等几秒再运行一次”，所以第一次没读到只提醒，文件最终没有才算失败。
sudo test -s "$work/maitu/data/setup-token" || fail "没有生成初始化令牌 data/setup-token"
echo "初始化令牌已生成 ✓"
if [[ $rc != 0 ]]; then
	echo "::warning file=README.md::照着执行一遍时还读不到令牌（退出码 $rc），用户要按说明再运行一次；经常出现就把 sleep 调长"
fi

# 端口只能绑在回环地址上。
bind="$(docker inspect -f '{{range $p, $b := .HostConfig.PortBindings}}{{range $b}}{{.HostIp}} {{end}}{{end}}' "$name")"
[[ "$bind" == "127.0.0.1 " ]] || fail "端口绑定不是只有 127.0.0.1：$bind"
echo "端口只绑 127.0.0.1 ✓"

if [[ "${SKIP_BROWSER:-}" == 1 ]]; then
	echo "跳过浏览器检查（SKIP_BROWSER=1）"
	exit 0
fi
# 令牌文件归容器用户，权限 0600，复制一份给浏览器检查读。
sudo install -m 600 -o "$(id -u)" "$work/maitu/data/setup-token" "$work/token"
python3 "$root/.github/scripts/quickstart_browser.py" "http://127.0.0.1:8080/" "$work/token" || fail "浏览器里设不了口令或登录不了，原因见上一行"
