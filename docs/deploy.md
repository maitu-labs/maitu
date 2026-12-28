# 部署说明

> 推荐方式是 **Docker Compose**（第 1 节）。老的“二进制 + systemd”方式保留为备选（第 8 节）。
>
> 部署产物的存储是三个文件：`mt.db`（SQLite 主库）、`market.duckdb`（分析库）、`tick.duckdb`（高频盘口库），都在数据目录下。
> 正式版有两种镜像。默认用普通版：`:latest` / `:vX.Y.Z`（以及 `:nightly` 和 Releases 里的单文件程序）是 `CGO_ENABLED=0` 构建，分析库走纯 Go SQLite 回退（启动日志显示 `分析引擎: sqlite-fallback`），
> 内存 2 GB 就够；功能与 DuckDB 引擎基本相同，全市场数据取齐后选股、市场广度、因子研究和回测都能用，回测和因子计算慢一些，不支持 Parquet 快照导出。经常跑回测和因子研究、想更快的，用 DuckDB 版，内存要 4 GB：`:latest-duckdb` / `:vX.Y.Z-duckdb`（启动日志显示 `分析引擎: duckdb`）。
> 两种都建议给数据目录留 10 GB 磁盘：全市场数据取齐后，普通版的行情库约 2–3 GB，DuckDB 版约 2 GB，整理空间、换版本和升级前备份时还要再放一两份。
> 两种的数据文件不能直接互换，换之前先看第 3 节。`:main` / `:sha-<7位>` 是开发版的 DuckDB 镜像，给项目自己的测试机用（第 7.1 节）。

> ⚠️ **首次设置登录口令前，不要把端口暴露到公网。** 新实例在设置登录口令之前，谁先访问谁就能设置。

## 1. Docker Compose（推荐）

仓库根目录的 `docker-compose.yml` 是完整示例：

- 镜像：`ghcr.io/maitu-labs/maitu:latest`（开发版可用 `:nightly`；用自己 fork 构建的镜像时换成 `ghcr.io/<owner>/<repo>`，全部小写）。
- 端口：`"127.0.0.1:8080:8080"`，**只绑定宿主机回环地址**。容器内仍监听 `0.0.0.0:8080`（`MT_LISTEN`），否则端口映射无法转发。
- 数据：`./data` 挂载到 `/app/data`。镜像以 distroless nonroot（UID/GID `65532`）运行，宿主机目录无写权限时执行 `chown -R 65532:65532 ./data`。
- 首次启动不需要 `config.yaml`，全部配置在 Web 设置页里完成并保存在 `mt.db`。

```bash
mkdir -p data && sudo chown -R 65532:65532 data
docker compose up -d
docker compose logs -f mt        # 确认“分析引擎: …”和监听地址
```

**设置登录口令**：端口只绑在服务器本机，从自己电脑上通过 SSH 隧道或 Tailscale 等内网通道访问：

```bash
ssh -L 8080:127.0.0.1:8080 <user>@<server>
# 然后在本机浏览器打开 http://127.0.0.1:8080 设置登录口令
```

**初始化令牌（setup token）**：尚未设置口令时，`mt serve` 启动时在数据目录生成一次性令牌文件 `setup-token`（权限 0600），日志只提示文件路径，不打印令牌本身。Docker 部署时在宿主机直接读挂载卷里的文件：`sudo cat data/setup-token`，把内容填进初始化页面。设置成功后文件自动删除、令牌失效。口令设置前重启会沿用已有令牌（文件必须是普通文件、权限不对组和其他用户开放、内容格式正确，否则重新生成）；想作废令牌时，停服务后删除该文件再启动。只有本机回环直连（未经反向代理、未开 `-trust-proxy`）的请求可以免令牌，`mt serve -setup-loopback=false` 可关闭这项放行。Docker 的端口映射到容器内时来源不是回环，因此始终需要令牌。

登录口令设置完成后，再按第 2 节配置反代，对外提供 HTTPS。

常用参数（写在 compose 的 `command` 里，例如 `command: ["serve", "-trust-proxy", "-log", "/app/data/serve.log"]`）：

- `-trust-proxy`（或环境变量 `MT_TRUST_PROXY=true`）：登录限速按访客 IP 计数，必须在反代之后才开。只有来源属于 `-trusted-proxies` 的请求，才按 `Cf-Connecting-IP` → `X-Real-IP` 的顺序取访客 IP，并采信 `X-Forwarded-Proto`；`X-Forwarded-For` 一律不采信。反代要设置 `X-Real-IP`（见第 2 节）或是 Cloudflare Tunnel（见第 2.1 节）。直接暴露端口时不要开，否则客户端可以伪造 IP 绕过限速。
- `-client-ip-header`（或环境变量 `MT_CLIENT_IP_HEADER`）：可信反代下只采信哪一个访客 IP 头。Cloudflare Tunnel 填 `Cf-Connecting-IP`，Caddy / Nginx 填 `X-Real-IP`，另一个头即使带了也忽略；默认 `auto` 依次尝试两者。反代只覆盖自己发的那个头，另一个会原样透传客户端伪造的值，所以**经 Caddy / Nginx 时必须填 `X-Real-IP`**，否则客户端自带的 `Cf-Connecting-IP` 会被优先采信，换着填就能绕过按来源的限制。
- `-trusted-proxies`（或环境变量 `MT_TRUSTED_PROXIES`）：可信反代的来源网段，逗号分隔的 CIDR 或 IP，默认 `127.0.0.1/32,::1/128`（只认同机直接监听回环的反代）。Docker 端口映射进容器的请求来源是 docker 网关，只填实际网关 IP，见第 2 节。命令行参数优先于环境变量，环境变量为空视为未设置。
- `-schedule=false`：关闭内置的每日任务（交易日 17:30 同步，不完整时每 30 分钟重试，22:00 截止，完成后推送；极速同步部分失败时的处理见 docs/design.md“调度”），也关闭美股插件的后台同步（日历、清单、日线），只在看盘页打开某只美股时按需补它的日线。只有在别处负责同步时才关。
- `-news=auto|on|off`：新闻采集默认跟随 `-schedule`。`-news=on` 只覆盖调度开关，`news.enabled=false` 时仍不采集，`-news=off` 强制关闭新闻请求。
- `-log <path>`：日志写入文件（按 20MB 轮转，保留 5 份），为空时输出到容器标准错误。
- `MT_ALLOWED_HOSTS`：反代域名，逗号分隔。IP 字面量与 `localhost` 自动允许；域名必须加入，否则同源校验会拒绝请求。

### 1.1 登录失败的限制

| 范围 | 规则 | 超出后 |
|---|---|---|
| 单个来源地址（IPv6 按 /64 归并） | 1 分钟内最多输错 5 次 | 该来源等到这 1 分钟结束 |
| 单个 IPv6 /48 | 1 分钟内最多输错 30 次 | 该网段等到这 1 分钟结束 |
| 登录成功过的设备 | 每台 1 分钟最多输错 5 次；累计输错 20 次（登录成功清零）标识作废 | 等到这 1 分钟结束；作废后按普通来源处理 |
| 全站 | 1 分钟内输错满 30 次 | 只放慢，不锁定：之后 5 分钟内，同一来源输错后要隔 30 秒才能再试；公共名额降到 1 个、每次至少占半秒，全站试口令最多约每秒 2 次 |
| 口令校验（bcrypt）并发 | 公共名额平时最多占一半的核、不超过 2 个；登录过的设备与本机直连、登录后的口令确认各有 1 个单独名额 | 排队，见下 |

- **登录成功过的设备优先**：登录成功时浏览器会得到一个长期随机标识（`mt_device`，HttpOnly、Secure、SameSite=Strict，只随登录请求发送，180 天有效，最多记 10 台，服务端只存哈希）。带着有效标识的登录走单独名额，全站被人试口令时不用和外人排队。它不能代替口令，单个来源与 /48 的限制照旧。改口令或在“设置 → 账户与安全”点“退出所有设备”时全部作废。局域网明文 HTTP 存不下 Secure Cookie，不发标识。
- **新设备按来源轮转**：公共名额按来源排队（IPv6 按 /48），每个来源一次只轮到一个请求，刚输错过的来源排在新来源后面，发再多请求也不会多占。没轮到的来源保留位置 30 秒，登录页会自动接着排。有 K 个来源排在前面时最多等约 K 轮（放慢时约 K/2 秒）：40 个来源约 20 秒以内，300 个来源约 2 分钟。同时超过 1 万个来源时记不下新的位置，不再保证。
- 已登录的会话不受影响；登录后的口令确认（改口令、装插件、签发令牌、备份）单独计数、单独排队。
- 页面会写明原因并倒计时；接口返回 `reason`（`source` / `network` / `slow` / `busy`）、`retryAfterSec` 与 `Retry-After` 头。
- 失败次数在“设置 → 操作记录 → 登录与密码”里看：开始放慢时立即记一条，之后最多每 30 分钟汇总一条，含错误次数、来源数、次数最多的来源和被拦次数；打开操作记录时会先写入最新的次数。
- 新设的登录口令至少 10 位，并拒绝约 1000 个常见口令；已有的不受影响。经 Cloudflare 暴露时仍建议加 Access（见第 2.1 节）。

## 2. Caddy 反代（自动 HTTPS）

**宿主机反代到 Docker 的共用步骤**。Caddy 和 Cloudflare Tunnel 都要先在本机设好登录口令，再查实际网关。只信任这个 IP，网络重建后重新核对。宿主机上的其他进程也能连接回环端口，因此只适用于可信主机。

```bash
docker inspect -f '{{range .NetworkSettings.Networks}}{{println .Gateway}}{{end}}' "$(docker compose ps -q mt)"
```

把以下配置合入仓库 `docker-compose.yml` 的 `services.mt.environment`，保留原来的环境变量。把占位符换成刚查到的网关 IP，多网络时先确认转发所用的网关。Tunnel 把最后一项改成 `Cf-Connecting-IP`。

```yaml
services:
  mt:
    environment:
      MT_ALLOWED_HOSTS: mt.example.com
      MT_TRUST_PROXY: "true"
      MT_TRUSTED_PROXIES: "<网关 IP>"
      MT_CLIENT_IP_HEADER: X-Real-IP
```

执行 `docker compose up -d`。通过 HTTPS 域名重新登录，在浏览器开发者工具中检查 `mt_session` 是否有 `Secure`，只检查标记，不复制 Cookie 值。若未生效，核对网关和转发协议，否则用户还会共用登录限速。

宿主机 Caddy 配置如下。

```caddy
mt.example.com {
	encode gzip
	reverse_proxy 127.0.0.1:8080 {
		header_up X-Real-IP {remote_host}
		header_up -Cf-Connecting-IP
	}
}
```

- **必须**设 `MT_CLIENT_IP_HEADER=X-Real-IP`（或 `-client-ip-header X-Real-IP`），程序就只认 Caddy / Nginx 写的这个头。
- `header_up -Cf-Connecting-IP` 删掉客户端自带的同名头：这是第二道保险：没有指定 `-client-ip-header` 时程序优先采信它，不删就能被客户端伪造。Nginx 对应写 `proxy_set_header Cf-Connecting-IP "";` 与 `proxy_set_header X-Real-IP $remote_addr;`。
- 使用单文件程序时按第 8.3 节配置允许的域名和可信代理头。
- 大陆服务器的域名需要 ICP 备案，80 / 443 端口才能正常访问。
- 安全组只开放 22、80、443，不要开放 8080。
- Caddy 默认透传 `Host`，程序的同源校验（写接口检查 `Origin` 与 `Host` 一致）不需要额外配置。
- 只在内网使用时，也可以不配反代，直接通过 Tailscale 等通道访问 `127.0.0.1:8080` 所在主机。

### 2.1 经 Cloudflare Tunnel 暴露

`cloudflared` 跑在宿主机、转发到回环端口时，程序看到的来源都是 docker 网关，不配置的话所有公网访客共用一个登录限速桶，别人输错口令会把管理员的新登录一起挡住。步骤（测试机的完整版本见 `deploy/README-deploy.md` 第七节）：

1. 先经 SSH 隧道或本机设好登录口令，再开隧道。
2. cloudflared ingress 的 `service` 指向 `http://127.0.0.1:<宿主机端口>`，不要改写 Host（不设 `httpHostHeader`）。
3. `MT_ALLOWED_HOSTS=<你的域名>`。
4. 按本节开头的共用步骤填实际网关和 `MT_CLIENT_IP_HEADER=Cf-Connecting-IP`，重建并检查 Cookie。
5. 建议在 Cloudflare Zero Trust 给该域名加 Access 应用，只放行自己；若同一域名给远程 MCP 用，`/api/mcp` 需要 Service Token 或单独的放行策略。

Cloudflare 边缘会覆盖 `Cf-Connecting-IP`，所以经隧道到达的值可信；宿主机上能直接连该端口的进程则可以伪造，只在可信的机器上这样配置。网关填错可能误信其他容器，网络重建后请重新检查。

### 2.2 首页与静态分块的缓存（v4 P1）

- `assets/` 下的分块文件名带内容哈希，返回 `Cache-Control: public, max-age=31536000, immutable`，Cloudflare 默认按扩展名缓存。
- 首页 `index.html` 返回 `Cache-Control: public, max-age=0, must-revalidate` 与内容哈希 `ETag`：浏览器每次带 `If-None-Match` 再校验，未变时 304。另带 `Cloudflare-CDN-Cache-Control: public, max-age=0, stale-while-revalidate=60`，只对 Cloudflare 生效。Cloudflare 默认不缓存 HTML，想让边缘先回首页、后台再校验，要为该域名的 `/`（URI 路径等于 `/`）加一条 Cache Rule：Eligible for cache，Edge TTL 选“Use cache-control header if present”。不加这条规则也能正常使用，只是首页每次回源（有 304 时很小）。
- 首页里没有任何个人数据（登录状态、配置都由 `/api/*` 取，`/api/*` 一律 `no-store`），可以被边缘共享缓存。
- 部署切换时边缘可能在 60 秒内仍回旧首页，而新二进制里已经没有旧分块：缺失的 `assets/*` 返回 404（不再回落为首页 HTML），前端 boot 脚本捕获分块加载失败后带 `?r=` 参数整页刷新一次（换一个边缘缓存键），拿到新首页后去掉这个参数；30 秒内只自动刷新一次，不会循环。

## 3. 数据备份

### 找回升级前的个人数据

只有数据结构版本号要升高时，程序才会在改动数据前用 SQLite 在线备份保存 `data/mt.db.before-v旧版本号`（无版本号的旧库为 `v0`）。备份包含已提交到 WAL 的内容，写完会重新打开并核对表数。文件权限为 0600，仅保留最近两份（重做过的，旁边会多留一份 `.old`，一起轮换）。新装、普通重启和单独重算估值不触发备份。升级中断后再启动会接着升级，保留原副本。

每份备份旁的 `.maitu` 文件记录文件名、大小和 SHA-256。备份完成后、升级开始前中断，再启动时会和原库比对：内容没变就沿用；这期间又用旧版写过数据的，会重做一份，原来那份改名为 `.old` 留着。轮换只清理已登记且仍匹配的旧副本，清理失败只告警。请勿单独删除登记文件。恢复个人数据时只需数据库副本。

备份失败会停止升级。请检查磁盘空间、数据目录写权限和硬链接支持（部分共享挂载不支持）。同名文件无法核实时，请把副本和对应的 `.maitu` 一起移到别处保管。已经另行备份整个目录时，可以临时设置环境变量 `MT_SKIP_UPGRADE_BACKUP=1` 跳过这一步，升级后撤下。

要找回当时的自选、策略、模拟盘、设置和笔记，先停服务，把原目录完整留在一边，**只把备份复制到空数据目录，改名为 `mt.db`，在首次启动前重置行情进度**。下面用 Compose 举例，需要带有 `rebuild-market` 命令的版本（v1.1.0 起）。把 `v1` 换成实际的文件后缀，先确认 `data-old` 不存在。若另设了盘口路径，先取消 `MT_TICK_DB`、`-tick-db` 和配置文件里的 `tick_db_path`，避免接回旧的盘口库。

```bash
docker compose stop &&
sudo mv -T data data-old &&
sudo install -d -m 700 -o 65532 -g 65532 data &&
sudo install -m 600 -o 65532 -g 65532 data-old/mt.db.before-v1 data/mt.db &&
docker compose run --rm --no-deps mt rebuild-market -yes &&
docker compose up -d
```

直接用二进制时，在启动服务前执行 `mt rebuild-market -db data/mt.db -yes`。这条命令只处理单独放在空目录的副本，清除旧日线日期、取数进度、打分和回测缓存，保留个人数据和已发出的信号。普通启动不会替你重置。命令本身不联网，启动后才重新取数，关闭定时任务的用户可以在今日页点“开始初始化”。若中途失败，先保留失败目录，重新从原副本复制到另一个空目录再试。

行情和盘口需要重新获取，插件文件需另行恢复。副本含登录信息和密钥，转存前要加密。**不要用这份文件回滚原目录**。三个库共用版本号，把它和已升级的行情库混用会让版本检查失效。要退回旧版本并保留行情，按下面的办法备份和恢复整个目录。

### 备份和恢复整个目录

**最简单的办法是停下来整个目录一起备份**，两种镜像都适用，也包含插件。在 compose 所在的目录里：

```bash
docker compose stop &&
sudo cp -a data "data-backup-$(date +%Y%m%d-%H%M)"
docker compose start
```

复制时报错（例如磁盘满了）的那份不完整，不要用来恢复，原数据没有动。升级前顺便记下 ⚙ 菜单底部的版本号，退回时要用同一版本、同一引擎的镜像。

恢复时先把现在的目录改名留着，再放回备份。第三行的目录名换成你的，先确认没有上次留下的 `data-old`：

```bash
docker compose stop &&
sudo mv -T data data-old &&
sudo cp -a data-backup-20260101-0930 data &&
docker compose start
```

哪一步报错都会停住，原来的数据在 `data` 或 `data-old` 里。已经改过名的，把没复制完的 `data` 移走，再把 `data-old` 改回 `data` 就复原了。确认恢复没问题后再删 `data-old`。

**退回旧版本**时，先把 compose 里的 `image` 固定为备份时的版本（例如 `:v1.0.1`，DuckDB 版是 `:v1.0.1-duckdb`），最后一行换成 `docker compose up -d`。用 `start` 会启动原来的新版容器，把刚放回的数据又升级一次。

用 README 的 `docker run` 安装的，把 `docker compose stop` / `start` 换成 `docker stop maitu` / `docker start maitu`；退回旧版本时，最后一行换成 `docker rm maitu`，再用旧版本的镜像运行当初的 `docker run`。

不想停服务时，普通版可以逐个备份数据库文件，也适合每天自动跑。三个文件不是同一时刻的，备份时不要跑同步；升级、退回之前仍用上面的整目录备份。数据目录下有三个库：

| 文件 | 内容 | 备份方式 |
|---|---|---|
| `mt.db`（SQLite WAL） | 配置、AI 密钥、推送渠道、策略、模拟盘、新闻、会话等 | 在线 `sqlite3 .backup` |
| `market.duckdb` | 全市场日线、估值、财报分红、加密 K 线、因子截面 | CGO=0 镜像下实际是 SQLite 文件，可同样 `.backup`；DuckDB 构建下进程打开期间不能直接复制，需先停服务 |
| `tick.duckdb` | Polymarket 高频盘口与现货快照 | 同上 |

**不要直接 `cp` 正在使用的数据库文件**（可能拷到不一致的状态）。镜像是 distroless，容器里没有 shell，备份在宿主机上执行：

```bash
sudo apt install sqlite3
cd /srv/mt   # compose 所在目录，按实际调整
mkdir -p backup
for f in mt market tick; do
  src=data/$f.db; [ "$f" != mt ] && src=data/$f.duckdb
  sudo sqlite3 -readonly "$src" ".backup 'backup/$f-$(date +%F).db'"   # 数据目录属于 65532，需要 sudo
done
```

- 每天 05:30（北京时间）备份：这时美股已收盘，A 股没开盘，也避开了 17:30 起的每日同步。保留 14 天，异地保存前用 `zstd -T0` 压缩。
- **备份文件含敏感数据**：`mt.db` 中有 AI 密钥、推送渠道的 Webhook 与 Secret、登录口令哈希。异地备份必须先加密（例如 `age` 或 `rclone crypt`）。
- Web 设置页的「备份个人配置与笔记」需要再次输入登录口令，默认剔除 AI 密钥、推送渠道、登录会话、代理凭据与插件配置中的密钥字段；勾选「包含密钥」并二次确认后才导出完整库。AI 副驾会话（包括为后续轮次回传而保存的模型思考内容）存在 `mt.db` 里，会随这两种备份一起导出。
- 用上面逐个备份出来的文件恢复（日期换成你的，三个库用同一天的）：

  ```bash
  docker compose stop &&
  sudo mv -T data data-old && sudo mkdir data &&
  sudo cp backup/mt-2026-01-01.db data/mt.db &&
  sudo cp backup/market-2026-01-01.db data/market.duckdb &&
  sudo cp backup/tick-2026-01-01.db data/tick.duckdb &&
  { sudo cp -a data-old/plugins data/ || true; } &&   # 没装过插件会提示找不到，忽略即可
  sudo chown -R 65532:65532 data &&
  docker compose start
  ```

- 升级前先备份一次：启动时会自动升级数据结构，之后旧版本可能拒绝打开（第 6 节）。三个库要一起备份、一起恢复，不要只换回其中一个。
- 两种引擎的数据文件格式不同。从 CGO=0 镜像换成 DuckDB 构建时，先备份整个数据目录，DuckDB 版第一次启动会自动转换 `market.duckdb` / `tick.duckdb`，原文件留为 `*.sqlite-fallback.bak`。全市场数据通常几分钟到十几分钟（2026-12-24 在我们的测试机上，2 核、2 GB 内存，3,600 万行用了不到 4 分钟；磁盘慢会更久），转换期间要再空出一份行情库的大小。每张表转完都核对，对不上就停下，原文件不动。要换到 v1.0.0 或更新的 DuckDB 版：更早的 DuckDB 构建转换不了整理过的普通版数据库（新装的普通版也是这种存法）。期间网页显示“正在转换行情库，请等待”，转完自动打开，`/healthz` 返回 503；进度看 `docker compose logs -f mt`。中途停掉后，再用 DuckDB 版启动会从备份重新转换；这时改用 CGO=0 版会拒绝启动，数据还在 `.bak` 里，因为转换没做完、`mt.db` 还没动过，可以按启动提示把 `.bak` 改回原名。
- 用旧版本建的普通版行情库，升级后可以在“系统设置 → 存储与备份”点一次“整理空间”，换成更小、更快的存法（实测 3.1 GB 变 2.2 GB）；新装的不用点。全市场数据要十几分钟到半小时（看机器忙不忙），期间能看页面，新行情等整理完再写入；要空出的磁盘大约是现在行情库的两倍，不够时不会开始。
- **转换完成后，换回普通版只有一种做法**。按本节“退回旧版本”的步骤，恢复转换前的整目录备份，并换回当时的普通版镜像。三个库共用数据结构版本，不能只换两个分析库，也不能用转换过程留下的单库文件拼凑。转换后新增的配置、持仓和行情不在旧备份中，回退前先另做一次整目录备份。找不到完整备份或对应镜像时，请继续使用 DuckDB 版。

## 4. 首次启动自动初始化（V3）

空库启动（`-schedule=true`，默认）后不需要点任何同步按钮：服务发现核心指标历史为空或不全，就自动分九个阶段补齐数据，每完成一个阶段解锁对应功能，首页显示进度。

| 阶段 | 内容 | 解锁 |
|---|---|---|
| 1 核心指标 | 7 项指标完整历史（不套极速同步的预算） | 温度、估值、仓位建议 |
| 2 证券清单与名称 | 通达信三市场清单 | 证券名称、搜索 |
| 3 自选、持仓与核心 ETF | 这些标的的日线 | 看盘、首页“我的” |
| 4 指数日线 | 境内宽基和海外指数的日线 | 指数走势、风格罗盘、全球市场 |
| 5 选股预备 | 每只股票只取最近约 560 天的日线（通达信一页日线加一次除权），当场算成选股的一行，只留在内存里；同时下载财报文件，取完后算出当天的市值、PE、PB。全部取完才一次存成一份“新装预备”截面。不写正式的日线表 | 选股先用近期数据：涨跌、均线、成交额、当天市值与估值 |
| 6 全市场日线 | 按 5 分钟分片回填，并发不超过 4，可暂停、可续传 | 选股、市场广度、因子 |
| 7 个股估值 | 通达信股本与专业财务数据按本地日线推算市值、PE(TTM)、PB，同时写入 2013 年以来的财报历史（见 [valuation.md](valuation.md)） | 选股市值与估值、财务因子、预设回测 |
| 8 财报与分红（东财） | 重点股票（市值前 300 只与自选、持仓）最近几期财报与确认的现金分红 | 财报类预设的最近几期 |
| 9 广度与因子快照 | 覆盖率 ≥95% 后计算广度、重算温度、生成因子排名 | 温度第四维、选股方案 |

- **选股预备和正式数据是隔开的。** 它不写日线、不建临时表：全部股票取完、都截到同一个交易日、估值也算完，并且覆盖够 95%，才一次存成一份标着“新装预备”和日期的选股截面；在这之前选股页和没有这一步时一样显示“初始化中”。只有选股页“最新一天”的截面读它，并且只在它的日期还是最新一个交易日、正式数据还建不出同一天的完整截面时才读；过了这一天或正式数据够全之后就删掉，用正式的。它只管股票，场内基金照旧来自正式数据。历史截面、回测、因子、市场广度、告警、留档、AI 工具都不读它。预备截面里近 5 年估值分位和股息率是空的并写“历史还在补”（这两项要用完整的正式历史才算得准），用到它们的筛选、排序、方案和综合排名暂时不给名单。中断、取数失败或中途换了交易日，整份作废重来，最多重来两次；从第一次开始算起超过 60 分钟（重启不重新计时）、或全市场日线已经取了一多半（例如旧版本回填到一半时升级）就放弃这一步，直接进全市场日线回填。代价是全部做完的时间多出预备的这二十多分钟。单只股票的股本和财报文件照旧写正式表。
- 状态落在 `mt.db`，重启后接着做；阶段失败按 1/5/15/30/60 分钟退避重试（全市场阶段只数连续无进展的失败），不挡住后面的阶段。
- 接口：`GET /api/init` 查看进度，`POST /api/init/start|pause|resume` 开始、暂停、继续。`-schedule=false` 时不自动开始，只响应手动开始（首页与新手向导会给出“开始初始化”按钮）。
- 初始化进行中，调度器不再启动整段的全市场同步（交给初始化分片），每日同步到点时分片让路。22:00 的最后一次如果撞上不能分片的阶段（例如财报与分红），每分钟再试一次，直到 23:30。
- 升级：已完成初始化的实例换到加了新阶段的版本后，启动时只补做新阶段（不重跑已完成的），不需要手动触发。
- 内存：DuckDB 默认按本机内存的 80% 设上限、按本机核数开线程，看不到容器限制；有 cgroup 内存限制时自动把行情库（`market.duckdb`）设为限制的 45%、盘口库（`tick.duckdb`）也是 45%，小于 3GB 的容器（评审）里盘口库只取 10%（超出时落盘），
  有 CPU 限制（`--cpus`）时线程数跟随限制。也可以用环境变量 `MT_DUCKDB_MEMORY_LIMIT`（如 `2GB`，两个库都用这个值）与 `MT_DUCKDB_THREADS` 指定；启动日志会打印两个库最终的上限与线程数。4GB 的容器实测：全市场因子研究峰值约 1.9GB，同时打开别的页面时最高 2.2GB。普通版在 2GB 的容器里，同样的情况最高约 1.3GB。
- 首次要多久（只是我们测试机上的数字，快慢取决于网络和机器）：核心指标 1–4 分钟；全市场日线约 7,900 只，2026-12-24 用普通版空库测了两次，全部阶段做完分别用了 1 小时 48 分（零点开始）和 3 小时 34 分（21:42 开始）。慢的那次晚上到通达信的网络慢：日线用了 2 小时 20 分，另一次是 1 小时 23 分；估值阶段下载 55 个财报文件又用了 52 分钟。瓶颈是到通达信服务器的往返延迟，不是 CPU 或内存：境内网络好时只同步日线可以快到 9 分钟（见下一节），延迟高的境外机器曾要 7–10 小时。
- 中证官网对部分出口 IP 会整段 403（WAF）。长历史按 2 年一段、同一时刻只发一个请求，已拿到的分段先落库、下次续拉；全市场成交额另有东财中证全指日 K 作备用源。沪深300 PE 目前没有可用的免费日频历史备用源，中证官网不可达时首页显示“缺沪深300 市盈率 → 补齐”，不给仓位建议。

## 5. 服务器上的个股数据源（2026-11-26 改为通达信）

服务器上没有 stockdb，个股和场内基金用通达信行情插件 `tdx`。它是纯 Go 实现，免注册，首次启动可以自己回填。内置默认配置的 `stocks.sources` 已是 `[tdx, stockdb, tencent]`（按顺序回退），一般不用改。需要调整时，先停服务并按第 3 节备份整个数据目录，再按[配置说明](configuration.md#3-高级选项)操作。查看与导入都要用同版本、同引擎的程序，显式指定同一个主库路径。下面只展示完整 YAML 中要改的部分，**不要单独导入**。导入会整份替换配置，省略的代理、插件、AI 接口等可能丢失。

```yaml
stocks:
  sources: [tdx, tencent]
  fund_sources: [tdx]
  skip_funds: false
  options:
    tdx: {connections: 4}
```

- 实测（2026-11-26）：全量同步 7,820 只股票和场内基金用时约 9 分钟，没有被断开；与 stockdb 重叠的日线收盘价和除权乘数一致。
- 服务器上**没有已退市股票的历史**，也没有 PE / PB（tdx 能提供扩展字段中的开高低收，但不含估值）。要让市场广度不带幸存者偏差，第一次部署时从本机拷一份库上去，之后只做增量。注意本机库与服务器的引擎必须一致（见第 3 节）。
- 个别证券缺早期日线（例如全市场回填之前先打开过它的个股页，旧版本只取了最近五年就不再补）：运行 `mt breadth -refetch 600519,000001`，这次同步会把列出的证券从头取一遍。先停掉服务再运行（同一个行情库不要两个进程同时写）。新版本里按需只取过一段的证券会自动记下，下一次全市场同步自己补，不用手动处理。
- 通达信协议是逆向得来的，数据没有使用授权，服务器地址也可能变化。自用没问题；对外商用应换成有授权的付费源。
- `http_proxy` 只用于需要出境的请求（Telegram、加密行情、Polymarket、AI、插件下载等，插件见第 9 节），大陆服务器直连不了 `api.telegram.org`。可以填海外 HTTP 代理，或者不用 Telegram 渠道。A 股数据源一律直连。

## 6. 升级与降级

**升级**。先按第 3 节备份整个数据目录，并记下现在的版本号。检查 Compose 的 `image` 使用原引擎，普通版用 `:latest`，DuckDB 版用 `:latest-duckdb`。保留原端口、挂载和环境变量，再执行下面的命令。

```bash
docker compose pull && docker compose up -d
```

启动时会自动升级数据结构，并按生效参数重算得分。生产环境建议在 compose 里固定镜像 digest（或版本标签），而不是 `:latest`，便于退回。

**数据只会向前升级，不支持直接降级。** `mt.db` 里记着数据结构版本号，三个库共用一个。程序启动时先看这个号，再决定要不要碰数据：

| 库的情况 | 程序怎么做 |
|---|---|
| 没有版本号（加这个功能之前的版本写的） | 正常升级，全部成功后写入版本号 |
| 版本号比程序低 | 同上 |
| 版本号相同 | 正常启动 |
| 版本号比程序高 | 拒绝启动，说明原因和办法，不改动数据 |
| 更新版本的程序升级到一半没做完 | 同上；换回那个更新的版本启动，会接着做完 |

不是每次发版都会改版本号。版本号没变时，换回旧版本可以直接启动。

**看到“这份数据已经被更新版本的程序升级过”时**，两个办法选一个：

1. 换回更新的版本。数据没有被动过，换回去就能用。
2. 一定要用旧版本：停服务，把整个数据目录换成**升级前**的备份，再启动旧版本。升级之后新增的数据会丢。

用 `deploy/` 脚本部署的机器，主动降级按这个顺序做（`--no-start` 不能省，否则新版本会先启动，把刚恢复的库又升级一遍）：

```bash
sudo ls -lt /srv/mt/backup/                    # 找升级前的 predeploy-*（只保留最新 1 份）或 daily-*（保留最近 3 份）
sudo /srv/mt/restore.sh /srv/mt/backup/<升级前的备份>.tar.zst --no-start
sudo /srv/mt/deploy.sh <旧版本的 digest 引用>    # 上一个版本记在 /srv/mt/deploy/previous
```

**自动部署失败时**，`deploy.sh` 不需要人工参与也能恢复服务：

| 情况 | 结果 | 退出码 |
|---|---|---|
| 新版本启动失败，还没开始升级数据（或这次升级不涉及数据结构） | 换回旧版本，数据不动 | 1 |
| 新版本升级了数据之后才失败，或升级到一半 | 旧版本拒绝打开，自动恢复部署前快照，再启动旧版本 | 2 |
| 新版本已经在用，又去部署一个旧版本 | 旧版本拒绝打开，自动换回正在用的版本，数据不动 | 1 |

部署前快照是停掉旧版本之后、启动新版本之前做的，所以第二种情况丢的只有新版本试运行那几分钟写入的数据。恢复需要和数据目录一样大的空闲磁盘；失败现场保留在 `data.replaced-<时间>`，确认后手动删除，否则会一直占空间。

**恢复要多久。** 按主实例 2026-12-22 的数据估算（数据目录 3.3 GB，备份归档约 1.1 GB）：

| 步骤 | 用时 | 来源 |
|---|---|---|
| 部署前快照（复制 + 压缩） | 约 41 秒 | 当天部署日志 |
| 校验归档 | 约 14 秒 | 实测 |
| 解压、检查、换目录 | 约 30–45 秒 | 按复制同样数据的速度估算，没有实测 |

一次“升级后失败、恢复快照”的部署，如果新版本要等满 180 秒才判失败，总共约 5–6 分钟；每一步都等到上限（停容器 60 秒、三次健康等待各 180 秒）约 14 分钟（不含拉镜像；正好撞上每日备份时还要等它做完，现在不到 1 分钟，上限 15 分钟）。正常都在 `deploy.yml` 的 30 分钟以内。备份加恢复大约每 GB 30 秒，数据涨到现在的 5 倍也还够。

**SSH 中途断开不影响部署。** `deploy.sh` 和 `restore.sh` 在服务器上脱离 SSH 会话运行，网络断开、Actions 超时或被取消时，服务器上的过程照样跑完（以前会在下一次写日志时被杀，可能停在恢复到一半）。这时 Actions 显示失败，不代表部署失败，要到服务器上看结果：

```bash
tail -n 3 /srv/mt/deploy/history.log              # 最终结果；还没有新的一行就是还在跑
sudo sh -c 'tail -f "$(ls -t /srv/mt/deploy/logs/run-*.log | head -1)"'   # 过程
```

手动执行时按 Ctrl+C 也只是不再看日志，不会停止部署。不要去杀服务器上的 `deploy.sh`，等它跑完再处理。服务器重启或断电仍会中断：如果数据目录不见了，把 `data.replaced-<时间>` 改名回 `data`，或者重新运行 `restore.sh`。

**升级数据要很久的版本怎么部署。** 新版本默认要在 180 秒内通过健康检查，数据升级也算在内，超时就按失败处理并恢复快照。需要更久时：

1. 先在数据副本上跑一遍，量出升级用时。
2. 选不影响使用的时段，升级期间服务不可用。
3. 在服务器的 `/srv/mt/.env` 里写 `MT_HEALTH_TIMEOUT=<秒数>`，取实测用时的 2–3 倍，再照常合并或触发部署。自动部署也会用这个值。
4. 部署成功后删掉这一行，恢复默认的 180 秒，否则以后启动失败要等更久才回滚。

这个值超过约 20 分钟（1200 秒）时，失败回滚的总时间可能超过 Actions 的 30 分钟，页面会显示失败，以服务器上的 `history.log` 为准。

**备份告警**：`backup.sh` 遇到升级到一半的库会照常备份，并在日志里写一行 `WARN`，说明这份备份只有哪个结构版本以上的程序能打开。退回旧版本时不要用这样的备份。

把一个改过版本号的提交从 `main` 上撤销（revert）等于部署旧版本：服务不会停，但之后每次部署都会失败，直到先按上面的步骤恢复升级前的备份，或者改成再发一个修复版本。

**命令行工具**：

- `mt mcp`（本地模式）、`mt config show` 和其他会打开本地库的命令，遇到更新的库同样拒绝，退出码 1，原因写到标准错误；`mt mcp` 的标准输出不会混进这句话。
- 这些命令遇到旧库会像 `mt serve` 一样升级它。旧版本的服务还在用某个数据目录时，不要拿新版本的命令行去开同一个目录，否则服务下次重启会被拒绝。
- `mt doctor` 照常运行，把“库太新”报成失败项（退出码 1）。
- `mt healthcheck` 和 `mt mcp -remote` 不打开本地库，不受影响。程序拒绝启动时没有端口在监听，`mt healthcheck` 自然是失败。
- 网页上的导出和备份由运行中的服务提供，服务能启动就能用。导出的 `mt.db` 带着版本号，恢复时按同样的规则检查。

## 7. GitHub Actions 多架构构建发布

项目内置分阶段 CI/CD 流水线（`.github/workflows/build-release.yml`）与多架构容器封装（`Dockerfile.runtime` + 完整多阶段 `Dockerfile` + `docker-compose.yml`）：

1. **发布流程**
   - `Stage 1 · build-web`：Node 24 + pnpm 构建前端，上传 `internal/webui/dist` 产物。
   - `Stage 2` 并行跑嵌入真实前端的检查和编译。手动发布和演练还会调用同一提交的完整 CI。以 `CGO_ENABLED=0` 交叉编译 `linux/amd64`、`linux/arm64`、`windows/amd64`、`darwin/arm64` 单文件二进制并生成 `SHA256SUMS.txt`。每个压缩包里都有程序、`LICENSE` 和 `THIRD_PARTY_NOTICES`。
   - `smoke`：在 amd64、arm64 原生 runner 上封装镜像，原样执行 README“快速开始”的命令，`/healthz` 和 `mt healthcheck` 都通过才往下走。
   - `Stage 3 · duckdb`（只在发正式版和候选版时跑）：调用 `duckdb-image.yml`，用 `Dockerfile.duckdb` 在两个架构上原生构建 DuckDB 版，冒烟通过后推送 `:vX.Y.Z-duckdb`。冒烟里会检查许可证文件齐全、程序里没有 TPC 组件。
   - `Stage 3 · build-docker` 用冒烟通过的两个架构摘要组合普通版索引，核对匿名拉取、平台和子摘要。发布的两种索引以及压缩包均有 GitHub 来源证明。基础镜像由 Dependabot 跟踪，升级 pnpm 时同步修改两个构建 Dockerfile 和 CI、发布、漏洞检查工作流。
   - `Stage 4 · release`：将 Stage 2 的独立二进制包与校验和发布到 GitHub Release。正式版的说明取自 `CHANGELOG.md` 对应版本那一段，后面附上 README 的安装命令（镜像换成这个版本）。
   - `Stage 5 · latest`（只在正式版时跑）：两种镜像的版本号标签都推送成功、不登录也拉得到、Release 也建好之后，才一起移动 `:X.Y`、`:latest`、`:latest-duckdb`。前面哪一步失败，用户拉 `:latest` 拿到的都还是上一版。

2. **版本触发规则**
   - **默认推送 `master` / `main`**：仅打 `nightly` 滚动版本（Docker 标签 `:nightly`；GitHub Release 滚动覆盖 `nightly` Pre-release）。
   - **手动运行 Action（`workflow_dispatch`）**：
     - `version` 留空：基于仓库最新正式 SemVer tag（`vX.Y.Z`）按 `bump`（`patch` / `minor` / `major`，无历史 tag 时默认 `v0.1.0`）自动递增，自动打 tag、发正式 Release 并推送 `:vX.Y.Z`、`:X.Y.Z`、`:X.Y`、`:latest` 镜像，以及 DuckDB 版的 `:vX.Y.Z-duckdb`、`:latest-duckdb`；
     - `version` 填写指定版本号（如 `v1.2.0` 或 `1.2.0`）：校验格式与去重后直接按指定版本发布。尾部的 `-duckdb` 保留给镜像，正式版和候选版的版本号都不能以它结尾。
     - 勾选预发布时必须手填带后缀的版本号。带后缀的版本（如 `v1.0.0-rc.1`）自动标为预发布，不移动 `:latest` 和 `:latest-duckdb`；正式版只能从 `main` 发；
     - 勾选 `dry_run` 只演练：照常构建、打包、冒烟、生成说明，不推镜像、不打 tag、不建 Release。
   - 发正式版之前：在 `CHANGELOG.md` 写好这一版，把标题里的“待发布”改成日期。没写或没改，流水线第一步就会失败。
   - 一次只发一个正式版。正在发时再触发的会排队，只留最后触发的那一个，中间的会被取消。
   - **发到一半失败**。排除故障后，在原运行里点“重跑失败任务”（Re-run failed jobs）。如果 Release 已发布，只有移动 latest 失败，隔日仍只重跑失败任务。这一步使用已有镜像摘要，不需要中间产物，重跑所有任务会被已发布检查拦截。只有 Release 尚未发布且所需中间产物已过期（1 天）时，才在原运行里点“重跑所有任务”（Re-run all jobs），确保沿用原提交。
   - **流水线说 git tag 或镜像标签已存在、属于别的提交**：上次没发完，之后代码又变了。换一个新版本号发；已经推出去的版本号不要覆盖。

3. **镜像说明**
   - 基于 `gcr.io/distroless/static-debian12:nonroot`（无 shell、自带 CA 证书、Go 二进制内嵌 `time/tzdata` 与 `mt healthcheck`），内置 `MT_DB=/app/data/mt.db`、`MT_LISTEN=0.0.0.0:8080`、`TZ=Asia/Shanghai`，以非 root 用户（UID/GID `65532`）运行。
   - 因为是 `CGO_ENABLED=0` 静态二进制，分析库走 SQLite 回退。
   - DuckDB 版基于 `distroless/cc-debian12:nonroot`，环境变量、端口和用户都一样。
   - 两种镜像都在 `/usr/share/doc/maitu/` 下附有 `LICENSE` 和 `THIRD_PARTY_NOTICES`。

### 7.1 DuckDB 镜像与测试机自动部署

> 这一节讲开发版的 DuckDB 镜像和项目自己的测试机。自己部署请用正式版的 `:latest-duckdb`。它们用同一套构建和冒烟（`duckdb-image.yml`），只是版本号和标签不同。

| Workflow | 触发 | 作用 |
|---|---|---|
| `image.yml`（*Image (DuckDB)*） | push main、PR、手动 | 用 `Dockerfile.duckdb` 在 `ubuntu-24.04-arm` / `ubuntu-latest` 上原生构建 `CGO_ENABLED=1` 镜像（运行时 `distroless/cc-debian12:nonroot`），每个架构先冒烟（`/healthz`、启动日志 `分析引擎: duckdb`、`setup-token`、`mt healthcheck`、`mt mcp` 的 `tools/list`），通过后才推送。main 推 `:main` 和 `:sha-<7位>`，所有 PR 只构建和冒烟，不推送 |
| `deploy.yml`（*Deploy (test server)*） | `image.yml` 在 main push 上成功后（`workflow_run`）；在 main 上手动指定 digest（迁移前的 digest 要在“镜像地址”里选旧地址） | 按 `image.yml` 产出的 manifest digest（不按标签）SSH 到测试机执行 `deploy.sh` |

- 部署脚本、compose 文件、服务器初始化和恢复步骤见 [`deploy/README-deploy.md`](../deploy/README-deploy.md)。`deploy.sh` 部署前先冷备，`/healthz` 180 秒内不通就切回上一个 digest，旧版本也起不来时恢复部署前快照。
- 部署密钥在服务器上被 `authorized_keys` 的强制命令限定为只能执行 `deploy-wrapper.sh`，wrapper 只接受 `deploy <ref>`（兼容旧写法 `<ref>`），`<ref>` 必须是 `ghcr.io/maitu-labs/maitu@sha256:<64 位十六进制>`，过渡期也接受迁移前的旧地址 `ghcr.io/mistquay/market-thermometer@sha256:…`。
- `deploy.sh` 部署成功后会从新镜像的 `/app/deploy` 校验并原子替换服务器上的脚本与 compose 文件（失败只告警，不影响部署），服务器脚本不用再手动更新。
- 需要在仓库 **Settings → Secrets and variables → Actions** 配置的 Secrets（只列名字）：`DEPLOY_SSH_KEY`、`DEPLOY_HOST`、`DEPLOY_PORT`、`DEPLOY_USER`、`DEPLOY_KNOWN_HOSTS`。Variables 只有可选的 `IMAGE_CLEANUP_DELETE`（见 7.2 节），不使用 Environment 审批（无人值守部署）。
- `:sha-<7位>` 和 `:main` 只属于开发版 DuckDB 镜像；nightly 只推 `:nightly`，不出 DuckDB 版。DuckDB 镜像的数据文件与 CGO=0 镜像互不兼容（见第 3 节）。
- 部署成功后，`deploy.yml` 把测试机当前和上一个版本标为 `:test-server`、`:test-server-previous`，清理时据此保留。在服务器上手工执行 `deploy.sh` 或 `restore.sh` 不会更新这两个标签。
- 2026-12-23 起，仓库在 `maitu-labs/maitu`，上面这些工作流构建的镜像推到 `ghcr.io/maitu-labs/maitu`。迁移前的仓库地址 `mistquay/market-thermometer` 由 GitHub 自动跳转到新地址；迁移前构建的镜像仍留在 `ghcr.io/mistquay/market-thermometer`，新地址里没有，回滚到那些版本时按上表在“镜像地址”里选旧地址。

### 7.2 镜像清理、漏洞检查与依赖更新

| Workflow | 触发 | 作用 |
|---|---|---|
| `image-cleanup.yml`（*Image cleanup*） | 每天、手动 | 清理已关闭 PR 的历史标签；`:sha-*` 留最近 20 个；无标签的超过 7 天删（多架构镜像的组成部分除外）；其他标签（两种镜像的正式版、`latest`、`latest-duckdb`、`nightly`、`main`、`test-server*`）永不删 |
| `vuln.yml`（*Vulnerabilities*） | PR 改到依赖、push main、每周一、手动 | `govulncheck`（两种引擎）与 `pnpm audit`（high 以上才失败） |
| `quickstart.yml`（*Quickstart*） | 每个 PR、手动 | 从源码构建镜像，原样执行 README“快速开始”，再用真实浏览器设登录口令、登录。它的检查 `README quickstart` 是合入 `main` 的必需检查。手动运行时勾选 `published` 时直接拉已发布的 `:latest` |

- **镜像清理默认只列不删。** 看过运行日志里的清单没问题后，在 **Settings → Secrets and variables → Actions → Variables** 新建 `IMAGE_CLEANUP_DELETE`，值为 `true`，才会真删；删掉这个变量就回到只列。没有 `:test-server` 标签时，`:sha-*` 和无标签版本一个都不删。
- 依赖更新由 `.github/dependabot.yml` 每周一合成一个 PR，不含大版本。工作流里的动作都固定到提交号，`ci.yml` 会检查。

## 8. 备选：二进制 + systemd

不使用 Docker 时，可以直接运行单个二进制。

### 8.1 获取二进制

从 GitHub Release 下载（`CGO_ENABLED=0`，SQLite 回退引擎），或从源码构建：

```bash
pnpm --dir web install && pnpm --dir web build     # 前端产物输出到 internal/webui/dist，嵌入二进制
```

以下二选一。普通版可以交叉编译。

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o mt ./cmd/mt
```

DuckDB 版需要目标平台的 C 编译器，建议在目标架构上原生构建。

```bash
CGO_ENABLED=1 go build -trimpath -ldflags "-s -w" -o mt ./cmd/mt
```

PowerShell 下设置环境变量：`$env:CGO_ENABLED='0'; $env:GOOS='linux'; $env:GOARCH='amd64'; go build ...`，构建完记得 `Remove-Item Env:CGO_ENABLED, Env:GOOS, Env:GOARCH`。

### 8.2 目录与用户

```
/opt/mt/
├── mt                      # 二进制
└── data/                   # mt.db、market.duckdb、tick.duckdb（及 WAL 文件）、日志
```

```bash
sudo useradd --system --home /opt/mt --shell /usr/sbin/nologin mt
sudo install -d -o root -g root -m 755 /opt/mt
sudo install -o root -g root -m 755 ./mt /opt/mt/mt
sudo install -d -o mt -g mt -m 750 /opt/mt/data
```

不需要 `config.yaml`：全部配置保存在 `mt.db`，首次访问 Web 时设置登录口令。一次性导入和每次指定 `-c` 的区别见[配置说明](configuration.md#3-高级选项)。

### 8.3 systemd

`/etc/systemd/system/mt.service`：

```ini
[Unit]
Description=market thermometer
After=network-online.target
Wants=network-online.target

[Service]
User=mt
Group=mt
WorkingDirectory=/opt/mt
ExecStart=/opt/mt/mt serve -db /opt/mt/data/mt.db -listen 127.0.0.1:8080 -trust-proxy -client-ip-header X-Real-IP -allowed-hosts mt.example.com
Restart=on-failure
RestartSec=5
# 加固
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
ReadWritePaths=/opt/mt/data
PrivateTmp=true

[Install]
WantedBy=multi-user.target
```

```bash
sudo systemctl daemon-reload && sudo systemctl enable --now mt
journalctl -u mt -f        # 调度、推送的日志都在这里（“调度：…”开头）
```

- 监听 `127.0.0.1:8080`，由第 2 节的 Caddy 对外提供 HTTPS。设置登录口令同样通过 SSH 隧道完成（见第 1 节）。
- 参数说明见第 1 节；`-trust-proxy` 只在反代之后开启。
- 首次部署可以先在本机跑完回填，再把数据目录拷上去（见第 3、4 节），不用在服务器上从零回填。

### 8.4 备份与升级

- 升级前用 `sudo systemctl stop mt` 停机，备份整个 `/opt/mt/data`、旧程序和 unit 文件，确认成功后再替换。恢复时一并还原对应版本和配置，数据目录属主用 `mt:mt`，再运行 `sudo systemctl start mt`。
- 升级：

```bash
scp mt server:/tmp/mt.new
ssh server 'sudo install -o root -g root -m 755 /tmp/mt.new /opt/mt/mt && sudo systemctl restart mt'
```

## 9. 插件

美股行情（`us-market`）、同花顺金融数据（`ths-finance`）等功能以外部插件提供，不装不影响核心功能。插件是独立的子进程，只通过协议返回数据，不打开 `mt.db`、`market.duckdb`、`tick.duckdb`；协议见 [plugin-protocol.md](plugin-protocol.md)。插件页在“系统 → 插件”。

### 9.1 官方插件源

- 主程序内置官方源 `https://maitu-labs.github.io/maitu-plugins/registry.json`（插件仓库 [maitu-plugins](https://github.com/maitu-labs/maitu-plugins) 的 GitHub Pages），不可删除。
- 启动时只登记、不联网，索引在管理员点插件页的 **“检查更新”** 时才拉取。新部署或升级主程序后，先点一次“检查更新”，才能看到官方源的新插件和新版本。
- **签名**：索引 `registry.json` 带 minisign（Ed25519）签名 `registry.json.minisig`，主程序用内置公钥验签（`internal/plugin/market/trust.go`，最多同时内置 2 把，方便换钥）。验签失败、取不到签名、`serial` 比上次见过的小（疑似拿旧索引做降级）时都拒绝，并保留上一次验签通过的索引。索引里每个安装包都带 SHA256，安装时逐个核对。
- **签名密钥**：内置的公钥（密钥 ID `FE15898B30F1F254`）就是官方插件源正在使用的那把。私钥只在插件仓库的 Actions Secret 里，没有备份。签名只能证明索引来自官方插件仓库、没有被改过；信不信任这个来源、装不装插件，由你自己决定。
- **换钥**：只在私钥丢失或泄露时才需要。生成密钥、配置插件仓库 Secret、手工验签、换钥顺序都见插件仓库 README 的[“签名密钥与仓库配置”](https://github.com/maitu-labs/maitu-plugins#签名密钥与仓库配置)。要点是先发一版同时内置新旧两把公钥的主程序，再让插件仓库改用新私钥重签，最后删掉旧公钥。顺序反了，已部署的主程序会拒绝新索引（见 9.4）。
- **第三方插件源**：在插件页添加，可以填对方的 minisign 公钥（填了就固定下来，之后按同样规则验签）。不填的是“未签名源”，安装时要二次确认，并写进操作记录。
- **联网**：需要能访问 `maitu-labs.github.io`（索引）、`github.com` 和 `release-assets.githubusercontent.com`（Release 里的安装包，下载时会跳转过去）。配置了出站代理 `http_proxy`（第 5 节）时，插件源索引和安装包的下载也走这个代理，代理地址还会通过 `MT_HTTP_PROXY` 传给插件；A 股数据源仍然直连。

### 9.2 安装、升级、回滚、卸载

| 操作 | 插件页入口 | 说明 |
|---|---|---|
| 安装 | 插件卡片“安装” | 需要再输一次登录口令。依次是：下载当前平台的压缩包 → 核对 SHA256 → 核对包内 `plugin.json` 的 ID、类型、版本与索引一致 → 检查协议版本与 `minHostVersion` → Linux 下检查是静态链接的 ELF → 用临时进程调用 `initialize` 和 `health.check` → 通过后才挂载、写库。任何一步失败都不留下安装记录 |
| 升级 | 有新版本时卡片显示“升级” | 新版本装到单独的版本目录，健康检查通过才切换并停掉旧进程；不通过时继续用旧版本，并提示原因。插件配置随升级保留。主程序不会自动升级插件 |
| 安装指定版本 | 卡片上的版本按钮 | 从索引保留的历史版本里选（官方源每个插件保留最近 5 个版本），检查同上 |
| 回滚 | “回滚到 vX.Y.Z” | 切回上一个版本，同样先做健康检查。需要再输一次登录口令。回滚后要回到原版本，点“升级”；插件源里已没有更新的版本时，按钮写“切回 vX.Y.Z” |
| 卸载 | “卸载” | 停止子进程，删除该插件的目录（含全部旧版本）和安装记录；已入库的数据保留，之后可以重新安装 |
| 填写设置 | 卡片上的“配置”，或“待填写设置”提示里的“去填写” | 需要 Key 的插件（如同花顺金融数据）装好后卡片状态是“待填写设置”，写明缺什么；填好保存即生效，不用重启。Key 等 `secret` 项只存在本机 `mt.db` 的插件安装记录里，页面上打码显示，不进日志 |

- 目录：`data/plugins/<类型>__<名称>/<版本>/`，例如 `data/plugins/market_source__us-market/0.1.0/`。除当前版本和回滚目标外，最多再留 1 个旧版本，更早的自动清理。插件自己的缓存只能写 `data/plugin-cache/<插件>/`。
- 重启或换容器后，主程序按 `mt.db` 里的安装记录自动挂载已安装的插件，不联网。插件按需懒启动：第一次用到时才起进程，之后每分钟做一次 `health.check`，结果显示在数据健康页的“插件：…”一行。
- 安装、升级、回滚、卸载、改配置都写审计日志（`plugin.install`、`plugin.upgrade`、`plugin.rollback`、`plugin.uninstall`、`plugin.config`，失败时带 `.failed` 后缀和原因）。
- 应急：插件出问题时直接卸载，核心功能不受影响。

### 9.3 数据卷要求

插件是数据目录里的可执行文件，由 `mt` 进程以子进程方式启动（Docker 里是 UID `65532`）。所以：

- **数据目录所在的文件系统不能带 `noexec`**。用 `findmnt -T <数据目录> -o TARGET,OPTIONS` 检查。不要用 `noexec` 的 tmpfs 或网络盘单独挂 `data/plugins`；systemd 部署（第 8 节）不要给数据目录加 `NoExecPaths=`。
- 数据目录属于 `65532:65532`（见第 1 节），插件目录由主程序自己创建。
- 官方镜像是 distroless（没有 shell、Python 和动态库），只能运行 `CGO_ENABLED=0` 静态编译的插件。`runtime: python` 的插件和依赖动态库的程序在镜像里跑不了，安装时会被拒绝。
- 备份：`deploy/backup.sh` 的冷备包含 `plugins/`，不含 `plugin-cache/`（缓存可以重建）。按第 3 节只备份数据库时，把 `data/plugins/` 一起备份；恢复后如果缺了插件目录，插件无法挂载，在插件页卸载后重新安装即可（插件配置需要重新填写）。

实测（2026-12-17，测试机，`main-673d007` 的 DuckDB 镜像，主实例数据副本，`-schedule=false`）：

- 数据目录 bind 挂载、文件系统不带 `noexec` 时：`us-market` 0.1.0 安装 → 健康检查与报价、搜索调用正常 → 卸载 → 重新安装；`hello` 0.1.0 → 0.1.1 升级 → 回滚到 0.1.0，配置保留。`docker restart` 和删掉容器后用同一数据目录重建，两个插件都自动挂载。
- 演练前后对比 `mt.db`：配置、自选、模拟盘、参数集、插件源、历史得分都没有变化。
- 把 `data/plugins` 改挂成 `noexec` 的 tmpfs 后，安装报 `fork/exec …/plugin: permission denied`，被拒绝，没有留下安装记录。

### 9.4 排障

| 现象 | 原因 | 处理 |
|---|---|---|
| 插件页看不到官方源的新插件或新版本 | 索引只在点“检查更新”时拉取 | 点“检查更新”。刚发版时 Pages 部署要几分钟 |
| “插件源索引……已拒绝并保留上一次的索引” | 签名不对：索引被改、下载不完整，或插件仓库已经换钥但主程序还没内置新公钥 | 先升级主程序。不要为了绕过而把官方源换成未签名源 |
| “没有取到 registry.json.minisig” | 网络不通，或 Pages 正在部署 | 稍后再点“检查更新”，确认能访问 `maitu-labs.github.io` |
| “serial … 比上次见过的 … 更旧” | CDN 缓存了旧索引，或有人回放旧索引 | 过几分钟再检查；持续出现时核对插件仓库的 `pages` 工作流 |
| “需要插件协议 vN”“需要先升级主程序” | 插件声明的协议版本或 `minHostVersion` 高于当前主程序 | 升级主程序，或安装旧一些的插件版本 |
| 安装报 `fork/exec …/plugin: permission denied` | 数据卷带 `noexec` | 去掉 `noexec`（见 9.3） |
| 安装报“动态链接”“依赖动态库”“不是 Linux ELF”“架构不符” | 插件不是 `CGO_ENABLED=0` 静态编译，或平台不对 | 换用官方源的版本；自己写的插件按 [plugin-protocol.md](plugin-protocol.md) 静态编译 |
| “新版本 x 没有通过检查，仍使用 y” | 新版本健康检查失败 | 旧版本照常工作；看提示里的原因，等插件发修复版本 |
| 数据健康页显示“插件还没有运行” | 插件懒启动，还没有页面用到它 | 正常，用到时自动启动 |
| 卡片状态是“未检查”（灰色） | 插件按需启动：重启或改配置之后还没有页面用到它，宿主还不知道它能不能用（刚装好、健康检查通过的插件写“已就绪”） | 正常。打开首页或看盘页等用到它的页面后，变成“运行中 / 已就绪”，或者“待填写设置” |
| 卡片状态是“待填写设置” | 插件需要 Key 等必填设置，或插件自报“未配置”（同花顺没填 Key 时首页照旧是“盘中异动”，不显示同花顺模块） | 点“去填写”填写后保存；Key 由主人自己申请，不要贴进日志或工单 |
| 插件状态异常 | 子进程崩溃、上游接口不可用 | 插件卡片显示最近的错误输出；仍不行就卸载 |
